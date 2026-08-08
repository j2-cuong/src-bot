package botlog

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type logLevel uint8

const (
	levelOff logLevel = iota
	levelSummary
	levelDetail
)

type logGroup string

const (
	groupTask     logGroup = "task"
	groupPacket   logGroup = "packet"
	groupCombat   logGroup = "combat"
	groupOrg      logGroup = "org"
	groupItem     logGroup = "item"
	groupMovement logGroup = "movement"
)

var allGroups = []logGroup{
	groupTask, groupPacket, groupCombat, groupOrg, groupItem, groupMovement,
}

type logConfig struct {
	directory       string
	maxFileBytes    int64
	maxTotalBytes   int64
	levels          map[logGroup]logLevel
	taskTransitions taskTransitionMode
	sampleSize      int
	sampleStates    map[string]struct{}
}

type taskTransitionMode uint8

const (
	taskTransitionsOff taskTransitionMode = iota
	taskTransitionsMinimal
	taskTransitionsDetail
)

func (config logConfig) level(group logGroup) logLevel {
	if level, exists := config.levels[group]; exists {
		return level
	}
	return levelSummary
}

func (config logConfig) hasDetailLevel() bool {
	for _, group := range allGroups {
		if config.level(group) == levelDetail {
			return true
		}
	}
	return false
}

var (
	configOnce sync.Once
	config     logConfig

	sinkOnce sync.Once
	sink     *rotatingSink

	sinkErrorReported atomic.Bool
	samplerOnce       sync.Once
	sampler           *sessionSampler
)

func activeConfig() logConfig {
	configOnce.Do(func() {
		config = configFromEnvironment()
	})
	return config
}

func activeSink() *rotatingSink {
	sinkOnce.Do(func() {
		loaded := activeConfig()
		created, err := openRotatingSink(loaded)
		if err != nil {
			reportSinkError(err)
			return
		}
		sink = created
		go sink.flushLoop()
	})
	return sink
}

func activeSampler() *sessionSampler {
	samplerOnce.Do(func() {
		sampler = &sessionSampler{
			limit: activeConfig().sampleSize,
			owned: make(map[uint64]struct{}),
		}
	})
	return sampler
}

func configFromEnvironment() logConfig {
	directory := strings.TrimSpace(os.Getenv("BOT_LOG_DIR"))
	if directory == "" {
		if executable, err := os.Executable(); err == nil {
			directory = filepath.Join(filepath.Dir(executable), "logs")
		} else {
			directory = "logs"
		}
	}
	maxFileBytes := envMegabytes("BOT_LOG_MAX_FILE_MB", 64)
	maxTotalBytes := envMegabytes("BOT_LOG_MAX_TOTAL_MB", 2048)
	if maxTotalBytes < maxFileBytes {
		maxTotalBytes = maxFileBytes
	}

	levels := make(map[logGroup]logLevel, len(allGroups))
	for _, group := range allGroups {
		levels[group] = envLogLevel("BOT_LOG_"+strings.ToUpper(string(group)), defaultLogLevel(group))
	}
	return logConfig{
		directory: directory, maxFileBytes: maxFileBytes,
		maxTotalBytes: maxTotalBytes, levels: levels,
		taskTransitions: envTaskTransitionMode("BOT_LOG_TASK_TRANSITIONS", taskTransitionsMinimal),
		sampleSize:      envInteger("BOT_LOG_SAMPLE_SIZE", 2, 0, 32),
		sampleStates:    envStringSet("BOT_LOG_SAMPLE_STATES", "TASK:RUNNING,TASK:FAILED_SAFE"),
	}
}

func defaultLogLevel(group logGroup) logLevel {
	switch group {
	case groupTask, groupCombat:
		return levelSummary
	default:
		return levelOff
	}
}

func envMegabytes(name string, fallback int64) int64 {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback * 1024 * 1024
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed < 1 || parsed > 1024*1024 {
		return fallback * 1024 * 1024
	}
	return parsed * 1024 * 1024
}

func envInteger(name string, fallback, minimum, maximum int) int {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < minimum || parsed > maximum {
		return fallback
	}
	return parsed
}

func envStringSet(name, fallback string) map[string]struct{} {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		value = fallback
	}
	result := make(map[string]struct{})
	for _, part := range strings.Split(value, ",") {
		part = strings.ToUpper(strings.TrimSpace(part))
		if part != "" {
			result[part] = struct{}{}
		}
	}
	return result
}

func envLogLevel(name string, fallback logLevel) logLevel {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "off", "0", "false":
		return levelOff
	case "summary", "1":
		return levelSummary
	case "detail", "debug", "2", "true":
		return levelDetail
	default:
		return fallback
	}
}

func envTaskTransitionMode(name string, fallback taskTransitionMode) taskTransitionMode {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "off", "0", "false":
		return taskTransitionsOff
	case "minimal", "summary", "1":
		return taskTransitionsMinimal
	case "detail", "debug", "2", "true":
		return taskTransitionsDetail
	default:
		return fallback
	}
}

const (
	logBufferBytes   = 64 * 1024
	logFlushInterval = time.Second
)

type rotatingSink struct {
	mu sync.Mutex

	directory     string
	path          string
	maxFileBytes  int64
	maxTotalBytes int64

	file       *os.File
	writer     *bufio.Writer
	size       int64
	day        string
	lastFlush  time.Time
	rotationID uint64
}

func openRotatingSink(config logConfig) (*rotatingSink, error) {
	if err := os.MkdirAll(config.directory, 0o750); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	sink := &rotatingSink{
		directory:    config.directory,
		path:         filepath.Join(config.directory, "bots.log"),
		maxFileBytes: config.maxFileBytes, maxTotalBytes: config.maxTotalBytes,
	}
	now := time.Now()
	if info, err := os.Stat(sink.path); err == nil {
		if localDay(info.ModTime()) != localDay(now) || info.Size() >= sink.maxFileBytes {
			if err := sink.rotateExistingLocked(now); err != nil {
				return nil, err
			}
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("inspect current log: %w", err)
	}
	if err := sink.openCurrentLocked(now); err != nil {
		return nil, err
	}
	if err := sink.enforceTotalCapLocked(); err != nil {
		_ = sink.file.Close()
		return nil, err
	}
	return sink, nil
}

func (sink *rotatingSink) write(now time.Time, line string) error {
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if sink.file == nil {
		if err := sink.openCurrentLocked(now); err != nil {
			return err
		}
	}
	if sink.day != localDay(now) || sink.size+int64(len(line)) > sink.maxFileBytes {
		if err := sink.rotateLocked(now); err != nil {
			return err
		}
	}
	written, err := sink.writer.WriteString(line)
	sink.size += int64(written)
	if err != nil {
		sink.closeCurrentLocked()
		return fmt.Errorf("write log file: %w", err)
	}
	if now.Sub(sink.lastFlush) >= logFlushInterval || sink.writer.Buffered() >= logBufferBytes/2 {
		if err := sink.flushLocked(now); err != nil {
			sink.closeCurrentLocked()
			return err
		}
	}
	return nil
}

func (sink *rotatingSink) sync() error {
	if sink == nil {
		return nil
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if sink.file == nil {
		return nil
	}
	if err := sink.flushLocked(time.Now()); err != nil {
		return err
	}
	if err := sink.file.Sync(); err != nil {
		return fmt.Errorf("sync log file: %w", err)
	}
	return nil
}

func (sink *rotatingSink) flush() error {
	if sink == nil {
		return nil
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if sink.file == nil {
		return nil
	}
	return sink.flushLocked(time.Now())
}

func (sink *rotatingSink) openCurrentLocked(now time.Time) error {
	file, err := os.OpenFile(sink.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("stat log file: %w", err)
	}
	sink.file = file
	sink.writer = bufio.NewWriterSize(file, logBufferBytes)
	sink.size = info.Size()
	sink.day = localDay(now)
	sink.lastFlush = now
	return nil
}

func (sink *rotatingSink) rotateLocked(now time.Time) error {
	if sink.file != nil {
		if err := sink.flushLocked(now); err != nil {
			return err
		}
		if err := sink.file.Sync(); err != nil {
			return fmt.Errorf("sync before rotation: %w", err)
		}
		if err := sink.file.Close(); err != nil {
			return fmt.Errorf("close before rotation: %w", err)
		}
		sink.file = nil
		sink.writer = nil
	}
	if err := sink.rotateExistingLocked(now); err != nil {
		return err
	}
	if err := sink.openCurrentLocked(now); err != nil {
		return err
	}
	return sink.enforceTotalCapLocked()
}

func (sink *rotatingSink) flushLocked(now time.Time) error {
	if sink == nil || sink.writer == nil || sink.writer.Buffered() == 0 {
		return nil
	}
	if err := sink.writer.Flush(); err != nil {
		return fmt.Errorf("flush log file: %w", err)
	}
	sink.lastFlush = now
	return nil
}

func (sink *rotatingSink) flushLoop() {
	ticker := time.NewTicker(logFlushInterval)
	defer ticker.Stop()
	for now := range ticker.C {
		sink.mu.Lock()
		err := sink.flushLocked(now)
		if err != nil {
			sink.closeCurrentLocked()
		}
		sink.mu.Unlock()
		if err != nil {
			reportSinkError(err)
		}
	}
}

func (sink *rotatingSink) closeCurrentLocked() {
	if sink == nil {
		return
	}
	if sink.file != nil {
		_ = sink.file.Close()
	}
	sink.file = nil
	sink.writer = nil
}

func (sink *rotatingSink) rotateExistingLocked(now time.Time) error {
	if _, err := os.Stat(sink.path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("inspect log before rotation: %w", err)
	}
	for {
		sink.rotationID++
		name := fmt.Sprintf("bots-%s-%03d.log",
			now.In(vietnamLogLocation).Format("20060102-150405.000"), sink.rotationID)
		destination := filepath.Join(sink.directory, name)
		if _, err := os.Stat(destination); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("inspect rotated log: %w", err)
		}
		if err := os.Rename(sink.path, destination); err != nil {
			return fmt.Errorf("rotate log file: %w", err)
		}
		return nil
	}
}

func (sink *rotatingSink) enforceTotalCapLocked() error {
	entries, err := os.ReadDir(sink.directory)
	if err != nil {
		return fmt.Errorf("scan log directory: %w", err)
	}
	type candidate struct {
		path     string
		name     string
		size     int64
		modified time.Time
	}
	files := make([]candidate, 0, len(entries))
	var total int64
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "bots") || !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("inspect log archive: %w", err)
		}
		total += info.Size()
		if entry.Name() != filepath.Base(sink.path) {
			files = append(files, candidate{
				path: filepath.Join(sink.directory, entry.Name()), name: entry.Name(),
				size: info.Size(), modified: info.ModTime(),
			})
		}
	}
	sort.Slice(files, func(left, right int) bool {
		if !files[left].modified.Equal(files[right].modified) {
			return files[left].modified.Before(files[right].modified)
		}
		return files[left].name < files[right].name
	})
	for _, file := range files {
		if total <= sink.maxTotalBytes {
			break
		}
		if err := os.Remove(file.path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove expired log archive: %w", err)
		}
		total -= file.size
	}
	return nil
}

func localDay(now time.Time) string {
	return now.In(vietnamLogLocation).Format("2006-01-02")
}

func reportSinkError(err error) {
	if err == nil || !sinkErrorReported.CompareAndSwap(false, true) {
		return
	}
	consoleMutex.Lock()
	defer consoleMutex.Unlock()
	fmt.Fprintf(os.Stderr, "ts=%s BOT_LOG_FILE_ERROR group=task level=error error=%q\n",
		formatLogTimestamp(time.Now()), err)
}

type sessionSampler struct {
	mu    sync.Mutex
	limit int
	owned map[uint64]struct{}
}

func (sampler *sessionSampler) claim(sessionID uint64) bool {
	if sampler == nil || sampler.limit <= 0 || sessionID == 0 {
		return false
	}
	sampler.mu.Lock()
	defer sampler.mu.Unlock()
	if _, exists := sampler.owned[sessionID]; exists {
		return true
	}
	if len(sampler.owned) >= sampler.limit {
		return false
	}
	sampler.owned[sessionID] = struct{}{}
	return true
}

func (sampler *sessionSampler) release(sessionID uint64) {
	if sampler == nil || sessionID == 0 {
		return
	}
	sampler.mu.Lock()
	delete(sampler.owned, sessionID)
	sampler.mu.Unlock()
}

func groupForEvent(event string) logGroup {
	upper := strings.ToUpper(strings.TrimSpace(event))
	switch {
	case hasAnyPrefix(upper, "COMBAT_", "CAST_", "AURA_", "SKILL_", "TARGET_", "PARTY_BRAIN_"):
		return groupCombat
	case hasAnyPrefix(upper, "MOVE_", "FOLLOW_", "SPREAD_", "MOUNT_", "TELEPORT_", "WANDER_", "ORG_TRAVEL_"):
		return groupMovement
	case hasAnyPrefix(upper, "ORG_", "ORGANIZATION_", "TEAM_", "BOT_TEAM_"):
		return groupOrg
	case hasAnyPrefix(upper, "ITEM_", "CRAFT_", "DAILY_RESOURCE_", "SHELL_TRADE_", "FORGE_", "REPAIR_", "EQUIP_", "GRANT_", "USE_ITEM_"):
		return groupItem
	case hasAnyPrefix(upper, "GS_", "DIALOG_", "NPC_", "PROTOCOL_", "PACKET_"):
		return groupPacket
	default:
		return groupTask
	}
}

func detailedEvent(group logGroup, event string) bool {
	upper := strings.ToUpper(strings.TrimSpace(event))
	switch group {
	case groupMovement:
		return !hasAnySuffix(upper, "_ARRIVED", "_TIMEOUT", "_STUCK", "_UNAVAILABLE")
	case groupOrg:
		return hasAnyPrefix(upper, "ORG_CALLBACK", "ORG_KIN_SYNC", "ORG_KIN_ROSTER",
			"ORG_TONG_SYNC", "ORG_TONG_KINS", "TEAM_MEMBER_UPDATED", "TEAM_MEMBER_STATE_CACHED")
	case groupCombat:
		return !hasAnySuffix(upper, "_SUMMARY", "_RESULT", "_TIMEOUT", "_FAILED", "_STATE_CHANGE")
	default:
		return false
	}
}

func hasAnyPrefix(value string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

func hasAnySuffix(value string, suffixes ...string) bool {
	for _, suffix := range suffixes {
		if strings.HasSuffix(value, suffix) {
			return true
		}
	}
	return false
}
