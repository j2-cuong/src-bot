// Package gscapture records a bounded, redacted subset of Phase 6 packets.
package gscapture

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Direction string

const (
	DirectionC2S Direction = "c2s"
	DirectionS2C Direction = "s2c"
)

type config struct {
	enabled   bool
	directory string
	maxBytes  int64
	maxTotal  int64
	slots     int
	states    map[string]struct{}
}

var (
	configOnce   sync.Once
	loadedConfig config
	registry     = captureRegistry{owners: make(map[string]struct{})}
)

type captureRegistry struct {
	mu      sync.Mutex
	owners  map[string]struct{}
	claimed int
}

func (registry *captureRegistry) claim(botID string, limit int) bool {
	if botID == "" || limit <= 0 {
		return false
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if _, exists := registry.owners[botID]; exists {
		return true
	}
	if registry.claimed >= limit {
		return false
	}
	registry.owners[botID] = struct{}{}
	registry.claimed++
	return true
}

func (registry *captureRegistry) release(botID string) {
	registry.mu.Lock()
	delete(registry.owners, botID)
	registry.mu.Unlock()
}

type Recorder struct {
	mu sync.Mutex

	config       config
	botID        string
	records      [][]byte
	buffered     int64
	claimed      bool
	claimState   string
	currentState string
	openedAt     time.Time
	closed       bool
}

func New(botID string) *Recorder {
	configOnce.Do(func() { loadedConfig = configFromEnvironment() })
	if !loadedConfig.enabled {
		return nil
	}
	return &Recorder{config: loadedConfig, botID: botID}
}

// ObserveState claims capture only when an authoritative task/lifecycle state
// matches configuration. The first session reaching the state wins a slot.
func (recorder *Recorder) ObserveState(states []string) {
	if recorder == nil || len(states) == 0 {
		return
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.closed {
		return
	}
	primary := ""
	for _, state := range states {
		state = strings.ToUpper(strings.TrimSpace(state))
		if state == "" {
			continue
		}
		if primary == "" {
			primary = state
		}
		if recorder.claimed || !stateAllowed(recorder.config.states, state) {
			continue
		}
		if registry.claim(recorder.botID, recorder.config.slots) {
			recorder.claimed = true
			recorder.claimState = state
			recorder.currentState = state
			recorder.openedAt = time.Now()
		}
	}
	if primary != "" {
		recorder.currentState = primary
	}
}

func (recorder *Recorder) Record(direction Direction, packet []byte, observedAt time.Time) error {
	if recorder == nil || len(packet) == 0 || !captureProtocol(direction, packet[0]) {
		return nil
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.closed || !recorder.claimed {
		return nil
	}

	redaction := redact(direction, packet)
	line := fmt.Sprintf("format=phase6_capture_v1 ts=%s bot_id=%s state=%s claim_state=%s direction=%s protocol=%d bytes=%d captured=%d redacted=%d redaction=%s anti_bot_key_zero=%s payload_hex=%s\n",
		observedAt.UTC().Format("2006-01-02T15:04:05.000Z"), recorder.botID,
		recorder.currentState, recorder.claimState, direction,
		packet[0], len(packet), len(redaction.payload), redaction.count, redaction.reason,
		redaction.antiBotKeyZero, hex.EncodeToString(redaction.payload))
	lineBytes := []byte(line)
	if int64(len(lineBytes)) > recorder.config.maxBytes {
		return nil
	}
	for recorder.buffered+int64(len(lineBytes)) > recorder.config.maxBytes && len(recorder.records) > 0 {
		recorder.buffered -= int64(len(recorder.records[0]))
		recorder.records[0] = nil
		recorder.records = recorder.records[1:]
	}
	recorder.records = append(recorder.records, lineBytes)
	recorder.buffered += int64(len(lineBytes))
	return nil
}

func (recorder *Recorder) Close() error {
	if recorder == nil {
		return nil
	}
	recorder.mu.Lock()
	if recorder.closed {
		recorder.mu.Unlock()
		return nil
	}
	recorder.closed = true
	if recorder.claimed {
		registry.release(recorder.botID)
	}
	records := recorder.records
	openedAt := recorder.openedAt
	recorder.records = nil
	recorder.buffered = 0
	recorder.mu.Unlock()
	if len(records) == 0 {
		return nil
	}
	return recorder.writeRecords(records, openedAt)
}

func (recorder *Recorder) writeRecords(records [][]byte, openedAt time.Time) error {
	if err := os.MkdirAll(recorder.config.directory, 0o750); err != nil {
		return fmt.Errorf("create capture directory: %w", err)
	}
	if openedAt.IsZero() {
		openedAt = time.Now()
	}
	name := fmt.Sprintf("phase6-%s-%s.log", safeName(recorder.botID), openedAt.UTC().Format("20060102T150405.000000000Z"))
	path := filepath.Join(recorder.config.directory, name)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return fmt.Errorf("open phase6 capture: %w", err)
	}
	for _, record := range records {
		if _, err := file.Write(record); err != nil {
			_ = file.Close()
			return fmt.Errorf("write phase6 capture: %w", err)
		}
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync phase6 capture: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close phase6 capture: %w", err)
	}
	return enforceTotalCap(recorder.config.directory, recorder.config.maxTotal)
}

func configFromEnvironment() config {
	directory := strings.TrimSpace(os.Getenv("BOT_CAPTURE_DIR"))
	if directory == "" {
		if executable, err := os.Executable(); err == nil {
			directory = filepath.Join(filepath.Dir(executable), "captures")
		} else {
			directory = "captures"
		}
	}
	maxBytes := int64(envInt("BOT_CAPTURE_MAX_MB", 1, 1, 4)) * 1024 * 1024
	maxTotal := int64(envInt("BOT_CAPTURE_MAX_TOTAL_MB", 128, 1, 4096)) * 1024 * 1024
	if maxTotal < maxBytes {
		maxTotal = maxBytes
	}
	return config{
		enabled:   envBool("BOT_CAPTURE_PHASE6", false),
		directory: directory,
		maxBytes:  maxBytes,
		maxTotal:  maxTotal,
		slots:     envInt("BOT_CAPTURE_SLOTS", 1, 0, 8),
		states:    envStringSet("BOT_CAPTURE_STATES", "LIFECYCLE:LOGIN_SYNC"),
	}
}

func captureProtocol(direction Direction, protocol uint8) bool {
	if direction == DirectionC2S {
		return protocol == 77 || protocol == 107 || protocol == 182
	}
	switch protocol {
	case 78, 79, 80, 89, 90, 93, 97, 133, 135, 137, 217:
		return true
	default:
		return false
	}
}

func stateAllowed(states map[string]struct{}, state string) bool {
	if state == "" {
		return false
	}
	if _, any := states["ANY"]; any {
		return true
	}
	_, allowed := states[state]
	return allowed
}

type redactedPacket struct {
	payload        []byte
	count          int
	reason         string
	antiBotKeyZero string
}

func redact(direction Direction, packet []byte) redactedPacket {
	if direction == DirectionC2S && packet[0] == 77 && len(packet) >= 5 {
		payload := append([]byte(nil), packet...)
		originalZero := true
		for index := 1; index < 5; index++ {
			originalZero = originalZero && payload[index] == 0
			payload[index] = 0
		}
		return redactedPacket{
			payload: payload, count: 4, reason: "anti_bot_key_zeroed",
			antiBotKeyZero: strconv.FormatBool(originalZero),
		}
	}
	limit := len(packet)
	// S2C 78 carries variable names after its fixed native prefix. Capture only
	// the combat/identity prefix so no account or character name reaches disk.
	if direction == DirectionS2C && packet[0] == 78 && limit > 54 {
		limit = 54
		payload := append([]byte(nil), packet[:limit]...)
		payload[1] = byte(limit - 1)
		payload[2] = byte((limit - 1) >> 8)
		return redactedPacket{
			payload: payload, count: len(packet) - limit, reason: "name_tail_removed",
			antiBotKeyZero: "na",
		}
	}
	return redactedPacket{payload: packet[:limit], reason: "none", antiBotKeyZero: "na"}
}

func enforceTotalCap(directory string, maximum int64) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("scan capture directory: %w", err)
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
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "phase6-") || !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("inspect capture file: %w", err)
		}
		total += info.Size()
		files = append(files, candidate{
			path: filepath.Join(directory, entry.Name()), name: entry.Name(),
			size: info.Size(), modified: info.ModTime(),
		})
	}
	sort.Slice(files, func(left, right int) bool {
		if !files[left].modified.Equal(files[right].modified) {
			return files[left].modified.Before(files[right].modified)
		}
		return files[left].name < files[right].name
	})
	for _, file := range files {
		if total <= maximum {
			break
		}
		if err := os.Remove(file.path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove expired capture: %w", err)
		}
		total -= file.size
	}
	return nil
}

func safeName(value string) string {
	var builder strings.Builder
	for _, char := range value {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_' {
			builder.WriteRune(char)
		}
	}
	if builder.Len() == 0 {
		return "session"
	}
	return builder.String()
}

func envBool(name string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func envInt(name string, fallback, minimum, maximum int) int {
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
