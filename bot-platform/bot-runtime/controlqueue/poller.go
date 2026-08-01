package controlqueue

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	defaultPollInterval           = 500 * time.Millisecond
	defaultMaxLineBytes           = 4096
	defaultRememberedRequestCount = 4096
)

// Processor performs the command after resolving its target through a private
// account store. Implementations should use RequestID as an idempotency key.
type Processor interface {
	Process(context.Context, Command) error
}

// ProcessorFunc adapts a function to Processor.
type ProcessorFunc func(context.Context, Command) error

func (function ProcessorFunc) Process(ctx context.Context, command Command) error {
	return function(ctx, command)
}

// CheckpointStore persists the next unread byte offset for each queue file.
// FileCheckpointStore is durable; the default store is in-memory.
type CheckpointStore interface {
	Load(context.Context, string) (int64, error)
	Save(context.Context, string, int64) error
}

// MemoryCheckpointStore is a concurrency-safe checkpoint store for tests and
// short-lived processes.
type MemoryCheckpointStore struct {
	mutex   sync.Mutex
	offsets map[string]int64
}

func NewMemoryCheckpointStore() *MemoryCheckpointStore {
	return &MemoryCheckpointStore{offsets: make(map[string]int64)}
}

func (store *MemoryCheckpointStore) Load(_ context.Context, key string) (int64, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	return store.offsets[key], nil
}

func (store *MemoryCheckpointStore) Save(_ context.Context, key string, offset int64) error {
	if offset < 0 {
		return errors.New("checkpoint offset cannot be negative")
	}
	store.mutex.Lock()
	if store.offsets == nil {
		store.offsets = make(map[string]int64)
	}
	store.offsets[key] = offset
	store.mutex.Unlock()
	return nil
}

type RejectedLine struct {
	File   string
	Offset int64
	Line   string
	Err    error
}

type Stats struct {
	Files      int
	Processed  int
	Rejected   int
	Duplicates int
}

type Config struct {
	Directory             string
	Interval              time.Duration
	MaxLineBytes          int
	MaxRememberedRequests int
	Processor             Processor
	Checkpoints           CheckpointStore
	OnReject              func(RejectedLine)
	OnError               func(error)
}

// Poller consumes complete lines from every commands_gs_<id>.tsv file. It does
// not advance a checkpoint when processing fails, so the command can be retried.
type Poller struct {
	directory    string
	interval     time.Duration
	maxLineBytes int
	processor    Processor
	checkpoints  CheckpointStore
	onReject     func(RejectedLine)
	onError      func(error)

	mutex       sync.Mutex
	seen        map[string]struct{}
	seenOrder   []string
	maxRemember int
}

func NewPoller(config Config) (*Poller, error) {
	if config.Directory == "" {
		return nil, errors.New("control queue directory is required")
	}
	if config.Processor == nil {
		return nil, errors.New("control queue processor is required")
	}
	if config.Interval <= 0 {
		config.Interval = defaultPollInterval
	}
	if config.MaxLineBytes <= 0 {
		config.MaxLineBytes = defaultMaxLineBytes
	}
	if config.MaxRememberedRequests <= 0 {
		config.MaxRememberedRequests = defaultRememberedRequestCount
	}
	if config.Checkpoints == nil {
		config.Checkpoints = NewMemoryCheckpointStore()
	}
	absoluteDirectory, err := filepath.Abs(config.Directory)
	if err != nil {
		return nil, fmt.Errorf("resolve control queue directory: %w", err)
	}

	return &Poller{
		directory:    filepath.Clean(absoluteDirectory),
		interval:     config.Interval,
		maxLineBytes: config.MaxLineBytes,
		processor:    config.Processor,
		checkpoints:  config.Checkpoints,
		onReject:     config.OnReject,
		onError:      config.OnError,
		seen:         make(map[string]struct{}),
		maxRemember:  config.MaxRememberedRequests,
	}, nil
}

// Poll performs one deterministic scan. A missing directory is treated as an
// empty queue because Lua creates it with the first command.
func (poller *Poller) Poll(ctx context.Context) (Stats, error) {
	poller.mutex.Lock()
	defer poller.mutex.Unlock()

	entries, err := os.ReadDir(poller.directory)
	if errors.Is(err, os.ErrNotExist) {
		return Stats{}, nil
	}
	if err != nil {
		return Stats{}, fmt.Errorf("read control queue directory: %w", err)
	}

	var stats Stats
	var pollErrors []error
	for _, entry := range entries {
		serverID, matches := QueueFileServerID(entry.Name())
		if !matches || entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			pollErrors = append(pollErrors, fmt.Errorf("stat queue file %q: %w", entry.Name(), infoErr))
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}

		stats.Files++
		fileStats, fileErr := poller.pollFile(ctx, filepath.Join(poller.directory, entry.Name()), serverID)
		stats.Processed += fileStats.Processed
		stats.Rejected += fileStats.Rejected
		stats.Duplicates += fileStats.Duplicates
		if fileErr != nil {
			pollErrors = append(pollErrors, fileErr)
		}
	}
	return stats, errors.Join(pollErrors...)
}

// Run polls immediately and then at the configured interval until cancellation.
func (poller *Poller) Run(ctx context.Context) error {
	ticker := time.NewTicker(poller.interval)
	defer ticker.Stop()
	for {
		if _, err := poller.Poll(ctx); err != nil {
			if poller.onError == nil {
				return err
			}
			poller.onError(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (poller *Poller) pollFile(ctx context.Context, path string, expectedServerID int) (Stats, error) {
	checkpointKey := filepath.Clean(path)
	offset, err := poller.checkpoints.Load(ctx, checkpointKey)
	if err != nil {
		return Stats{}, fmt.Errorf("load checkpoint for %q: %w", filepath.Base(path), err)
	}
	if offset < 0 {
		return Stats{}, fmt.Errorf("negative checkpoint for %q", filepath.Base(path))
	}

	file, err := os.Open(path)
	if err != nil {
		return Stats{}, fmt.Errorf("open queue file %q: %w", filepath.Base(path), err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return Stats{}, fmt.Errorf("stat queue file %q: %w", filepath.Base(path), err)
	}
	if info.Size() < offset {
		offset = 0
		if err := poller.checkpoints.Save(ctx, checkpointKey, offset); err != nil {
			return Stats{}, fmt.Errorf("reset checkpoint for %q: %w", filepath.Base(path), err)
		}
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return Stats{}, fmt.Errorf("seek queue file %q: %w", filepath.Base(path), err)
	}

	reader := bufio.NewReaderSize(file, poller.maxLineBytes+2)
	var stats Stats
	for {
		lineOffset := offset
		line, consumed, complete, tooLong, readErr := readCompleteLine(reader, poller.maxLineBytes)
		if readErr != nil {
			return stats, fmt.Errorf("read queue file %q at %d: %w", filepath.Base(path), lineOffset, readErr)
		}
		if !complete {
			return stats, nil
		}
		nextOffset := offset + consumed
		if tooLong {
			stats.Rejected++
			poller.reject(path, lineOffset, "", fmt.Errorf("command line exceeds %d bytes", poller.maxLineBytes))
			if err := poller.checkpoints.Save(ctx, checkpointKey, nextOffset); err != nil {
				return stats, fmt.Errorf("save rejected-line checkpoint for %q: %w", filepath.Base(path), err)
			}
			offset = nextOffset
			continue
		}
		if len(line) == 0 {
			if err := poller.checkpoints.Save(ctx, checkpointKey, nextOffset); err != nil {
				return stats, fmt.Errorf("save empty-line checkpoint for %q: %w", filepath.Base(path), err)
			}
			offset = nextOffset
			continue
		}

		command, parseErr := ParseLine(string(line))
		if parseErr == nil && command.ServerID != expectedServerID {
			parseErr = fmt.Errorf("server id %d does not match queue file server id %d", command.ServerID, expectedServerID)
		}
		if parseErr != nil {
			stats.Rejected++
			poller.reject(path, lineOffset, string(line), parseErr)
			if err := poller.checkpoints.Save(ctx, checkpointKey, nextOffset); err != nil {
				return stats, fmt.Errorf("save rejected-line checkpoint for %q: %w", filepath.Base(path), err)
			}
			offset = nextOffset
			continue
		}

		command.SourceFile = filepath.Base(path)
		command.SourceOffset = lineOffset
		if poller.wasSeen(command.RequestID) {
			stats.Duplicates++
			if err := poller.checkpoints.Save(ctx, checkpointKey, nextOffset); err != nil {
				return stats, fmt.Errorf("save duplicate checkpoint for %q: %w", filepath.Base(path), err)
			}
			offset = nextOffset
			continue
		}
		if err := poller.processor.Process(ctx, command); err != nil {
			return stats, fmt.Errorf("process request %q from %q at %d: %w", command.RequestID, filepath.Base(path), lineOffset, err)
		}
		poller.remember(command.RequestID)
		if err := poller.checkpoints.Save(ctx, checkpointKey, nextOffset); err != nil {
			return stats, fmt.Errorf("save processed checkpoint for %q: %w", filepath.Base(path), err)
		}
		offset = nextOffset
		stats.Processed++
	}
}

func readCompleteLine(reader *bufio.Reader, maximum int) ([]byte, int64, bool, bool, error) {
	var consumed int64
	fragment, err := reader.ReadSlice('\n')
	consumed += int64(len(fragment))
	if err == nil {
		line := trimLineEnding(fragment)
		return line, consumed, true, len(line) > maximum, nil
	}
	if errors.Is(err, io.EOF) {
		return nil, consumed, false, false, nil
	}
	if !errors.Is(err, bufio.ErrBufferFull) {
		return nil, consumed, false, false, err
	}

	for {
		fragment, err = reader.ReadSlice('\n')
		consumed += int64(len(fragment))
		if err == nil {
			return nil, consumed, true, true, nil
		}
		if errors.Is(err, io.EOF) {
			return nil, consumed, false, true, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, consumed, false, true, err
		}
	}
}

func trimLineEnding(line []byte) []byte {
	line = line[:len(line)-1]
	if len(line) > 0 && line[len(line)-1] == '\r' {
		line = line[:len(line)-1]
	}
	return line
}

func (poller *Poller) reject(path string, offset int64, line string, err error) {
	if poller.onReject != nil {
		poller.onReject(RejectedLine{File: filepath.Base(path), Offset: offset, Line: line, Err: err})
	}
}

func (poller *Poller) wasSeen(requestID string) bool {
	_, exists := poller.seen[requestID]
	return exists
}

func (poller *Poller) remember(requestID string) {
	if _, exists := poller.seen[requestID]; exists {
		return
	}
	poller.seen[requestID] = struct{}{}
	poller.seenOrder = append(poller.seenOrder, requestID)
	if len(poller.seenOrder) <= poller.maxRemember {
		return
	}
	oldest := poller.seenOrder[0]
	poller.seenOrder = poller.seenOrder[1:]
	delete(poller.seen, oldest)
}
