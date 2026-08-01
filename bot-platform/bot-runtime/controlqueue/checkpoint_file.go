package controlqueue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"kiemthe/bot-platform/bot-runtime/machineprotect"
)

const (
	checkpointFileVersion       = 1
	checkpointProtectionPurpose = "kiemthe.bot.controlqueue.checkpoint.v1"
)

var checkpointFileLocks sync.Map

// FileCheckpointStore persists machine-bound protected queue offsets. Writes
// use a synced temporary file followed by an atomic replacement of old state.
type FileCheckpointStore struct {
	path  string
	mutex *sync.Mutex
}

type checkpointFileState struct {
	Version int              `json:"version"`
	Offsets map[string]int64 `json:"offsets"`
}

// NewFileCheckpointStore creates a durable checkpoint store at path. The file
// is created on the first Save; a missing file represents an empty store.
func NewFileCheckpointStore(path string) (*FileCheckpointStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("checkpoint file path is required")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve checkpoint file path: %w", err)
	}
	absolute = filepath.Clean(absolute)
	lockKey := absolute
	if runtime.GOOS == "windows" {
		lockKey = strings.ToLower(lockKey)
	}
	mutex, _ := checkpointFileLocks.LoadOrStore(lockKey, &sync.Mutex{})
	return &FileCheckpointStore{path: absolute, mutex: mutex.(*sync.Mutex)}, nil
}

// Path returns the absolute path of the checkpoint file.
func (store *FileCheckpointStore) Path() string {
	if store == nil {
		return ""
	}
	return store.path
}

func (store *FileCheckpointStore) Load(ctx context.Context, key string) (int64, error) {
	if store == nil || store.mutex == nil || store.path == "" {
		return 0, errors.New("checkpoint file store is not initialized")
	}
	normalizedKey, err := normalizeCheckpointKey(key)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	store.mutex.Lock()
	defer store.mutex.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	state, err := readCheckpointFile(store.path)
	if err != nil {
		return 0, err
	}
	return state.Offsets[normalizedKey], nil
}

func (store *FileCheckpointStore) Save(ctx context.Context, key string, offset int64) error {
	if store == nil || store.mutex == nil || store.path == "" {
		return errors.New("checkpoint file store is not initialized")
	}
	if offset < 0 {
		return errors.New("checkpoint offset cannot be negative")
	}
	normalizedKey, err := normalizeCheckpointKey(key)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	store.mutex.Lock()
	defer store.mutex.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	state, err := readCheckpointFile(store.path)
	if err != nil {
		return err
	}
	if current, exists := state.Offsets[normalizedKey]; exists && current == offset {
		return nil
	}
	state.Offsets[normalizedKey] = offset
	if err := writeCheckpointFile(store.path, state); err != nil {
		return fmt.Errorf("save checkpoint file: %w", err)
	}
	return nil
}

func normalizeCheckpointKey(key string) (string, error) {
	if strings.TrimSpace(key) == "" {
		return "", errors.New("checkpoint key path is required")
	}
	absolute, err := filepath.Abs(key)
	if err != nil {
		return "", fmt.Errorf("resolve checkpoint key path: %w", err)
	}
	absolute = filepath.Clean(absolute)
	if runtime.GOOS == "windows" {
		absolute = strings.ToLower(absolute)
	}
	return absolute, nil
}

func readCheckpointFile(path string) (checkpointFileState, error) {
	empty := checkpointFileState{
		Version: checkpointFileVersion,
		Offsets: make(map[string]int64),
	}
	protected, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return checkpointFileState{}, fmt.Errorf("read checkpoint file: %w", err)
	}
	plaintext, err := machineprotect.Unprotect(protected, []byte(checkpointProtectionPurpose))
	clear(protected)
	if err != nil {
		return checkpointFileState{}, fmt.Errorf("decrypt checkpoint file: %w", err)
	}
	defer clear(plaintext)

	decoder := json.NewDecoder(bytes.NewReader(plaintext))
	decoder.DisallowUnknownFields()
	var stored checkpointFileState
	if err := decoder.Decode(&stored); err != nil {
		return checkpointFileState{}, fmt.Errorf("decode checkpoint file: %w", err)
	}
	if err := ensureJSONEnd(decoder); err != nil {
		return checkpointFileState{}, fmt.Errorf("decode checkpoint file: %w", err)
	}
	if stored.Version != checkpointFileVersion {
		return checkpointFileState{}, fmt.Errorf("unsupported checkpoint file version %d", stored.Version)
	}
	if stored.Offsets == nil {
		stored.Offsets = make(map[string]int64)
	}

	normalized := make(map[string]int64, len(stored.Offsets))
	for key, offset := range stored.Offsets {
		if offset < 0 {
			return checkpointFileState{}, errors.New("checkpoint file contains a negative offset")
		}
		normalizedKey, err := normalizeCheckpointKey(key)
		if err != nil {
			return checkpointFileState{}, fmt.Errorf("invalid stored checkpoint key: %w", err)
		}
		if _, exists := normalized[normalizedKey]; exists {
			return checkpointFileState{}, errors.New("checkpoint file contains duplicate normalized keys")
		}
		normalized[normalizedKey] = offset
	}
	stored.Offsets = normalized
	return stored, nil
}

func ensureJSONEnd(decoder *json.Decoder) error {
	var trailing any
	err := decoder.Decode(&trailing)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err == nil {
		return errors.New("unexpected data after checkpoint object")
	}
	return err
}

func writeCheckpointFile(path string, state checkpointFileState) error {
	plaintext, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode checkpoint file: %w", err)
	}
	plaintext = append(plaintext, '\n')
	protected, err := machineprotect.Protect(plaintext, []byte(checkpointProtectionPurpose))
	clear(plaintext)
	if err != nil {
		return fmt.Errorf("encrypt checkpoint file: %w", err)
	}
	defer clear(protected)

	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create checkpoint directory: %w", err)
	}
	temporary, err := os.CreateTemp(directory, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create checkpoint temp file: %w", err)
	}
	temporaryPath := temporary.Name()
	removeTemporary := true
	defer func() {
		_ = temporary.Close()
		if removeTemporary {
			_ = os.Remove(temporaryPath)
		}
	}()
	if err := temporary.Chmod(0o600); err != nil {
		return fmt.Errorf("restrict checkpoint temp file: %w", err)
	}
	if _, err := temporary.Write(protected); err != nil {
		return fmt.Errorf("write checkpoint temp file: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		return fmt.Errorf("sync checkpoint temp file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close checkpoint temp file: %w", err)
	}
	if err := replaceCheckpointFile(temporaryPath, path); err != nil {
		return fmt.Errorf("replace checkpoint file: %w", err)
	}
	removeTemporary = false
	if err := syncCheckpointDirectory(directory); err != nil {
		return fmt.Errorf("sync checkpoint directory: %w", err)
	}
	return nil
}
