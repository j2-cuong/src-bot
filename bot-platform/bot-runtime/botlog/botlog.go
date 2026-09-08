// Package botlog writes greppable key=value bot runtime logs.
package botlog

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

var vietnamLogLocation = time.FixedZone("UTC+7", 7*60*60)

const maxLogLineBytes = 8 * 1024

func formatLogTimestamp(value time.Time) string {
	return value.In(vietnamLogLocation).Format("2006-01-02T15:04:05.000Z07:00")
}

type taskScope struct {
	taskID     string
	generation uint64
}

type loggerIdentity struct {
	sessionID uint64
	botID     string
	// charID là danh tính BỀN của một nhân vật, không đổi khi bot chuyển sang
	// GameServer khác. bot_id đổi theo từng kết nối (mỗi lần đổi map sang GS
	// khác là một Logger mới), nên chỉ với bot_id thì không thể lần được một
	// nhân vật qua các lần chuyển GS — đúng chỗ mọi tiến độ dở dang biến mất
	// trong log.
	charID string
	// [FIX_LOG_ROLE_NAME 2026-09-08] roleName in kèm char_id trên MỌI dòng khi
	// BOT_LOG_ROLE_NAMES=true.
	//
	// Vận hành báo lỗi theo TÊN ("Atreus không đánh NPC", "HoắcĐô không PK
	// lại"), còn log chỉ có hash. Mỗi phiên chẩn đoán vì thế phải dựng lại
	// bảng tra char_id -> tên từ data_account trước khi đọc được một dòng nào
	// — đúng chi phí mà chốt này xoá bỏ.
	//
	// Vẫn nằm sau công tắc cũ: vận hành đặt cờ tắt
	// thì không một tên nào ra log, và `account` thì redactedLogValue che
	// trong mọi trường hợp vì nó không đi qua đường này.
	roleName      string
	scope         atomic.Pointer[taskScope]
	sampled       atomic.Bool
	closed        atomic.Bool
	sampleMu      sync.Mutex
	observerMu    sync.RWMutex
	stateObserver func([]string)
	progress      taskProgressTracker
}

// Logger attaches a stable, non-reversible bot ID to each line.
type Logger struct {
	identity *loggerIdentity
}

var consoleMutex sync.Mutex
var loggerSequence atomic.Uint64

type consoleLineFilter struct {
	allow func(string) bool
}

var activeConsoleFilter atomic.Pointer[consoleLineFilter]

// SetConsoleFilter lets the executable reject botlog lines before they take
// the stdout mutex and traverse the process-wide console pipe. File logging is
// unaffected. Sink failures always bypass the structured-console setting.
func SetConsoleFilter(filter func(string) bool) {
	if filter == nil {
		activeConsoleFilter.Store(nil)
		return
	}
	activeConsoleFilter.Store(&consoleLineFilter{allow: filter})
}

// New creates a logger for one live bot session. Sampling is claimed only when
// this session reaches a configured runtime state.
func New() *Logger {
	sessionID := loggerSequence.Add(1)
	return &Logger{
		identity: &loggerIdentity{
			sessionID: sessionID,
			botID:     fmt.Sprintf("p%d-s%06d", os.Getpid(), sessionID),
		},
	}
}

// BotID returns the runtime session identifier used for log/capture filtering.
func (l *Logger) BotID() string {
	if l == nil || l.identity == nil {
		return ""
	}
	return l.identity.botID
}

// SetCharacterID gắn danh tính bền của nhân vật vào logger. Gọi một lần lúc
// dựng phiên, với một giá trị GIỐNG NHAU qua mọi lần chuyển GameServer, để
// mọi dòng log của cùng một nhân vật lọc được bằng một khoá duy nhất.
func (l *Logger) SetCharacterID(id string) {
	if l == nil || l.identity == nil {
		return
	}
	l.identity.charID = id
}

// SetRoleName gắn TÊN nhân vật vào logger. Chỉ được in ra khi
// BOT_LOG_ROLE_NAMES=true; xem loggerIdentity.roleName.
func (l *Logger) SetRoleName(name string) {
	if l == nil || l.identity == nil {
		return
	}
	l.identity.roleName = name
}

// CharacterID trả về danh tính bền đã gắn, rỗng nếu chưa gắn.
func (l *Logger) CharacterID() string {
	if l == nil || l.identity == nil {
		return ""
	}
	return l.identity.charID
}

// SetStateObserver connects runtime state transitions to optional diagnostics
// such as packet capture. The observer receives state names, never account data.
func (l *Logger) SetStateObserver(observer func([]string)) {
	if l == nil || l.identity == nil {
		return
	}
	l.identity.observerMu.Lock()
	l.identity.stateObserver = observer
	l.identity.observerMu.Unlock()
}

// ObserveState publishes one authoritative task or lifecycle transition.
func (l *Logger) ObserveState(states ...string) {
	if l == nil || l.identity == nil || len(states) == 0 {
		return
	}
	normalized := make([]string, 0, len(states))
	for _, state := range states {
		state = strings.ToUpper(strings.TrimSpace(state))
		if state != "" {
			normalized = append(normalized, state)
		}
	}
	if len(normalized) == 0 {
		return
	}
	l.identity.observerMu.RLock()
	observer := l.identity.stateObserver
	l.identity.observerMu.RUnlock()
	if observer != nil {
		observer(normalized)
	}
	l.claimForStates(normalized...)
}

// Verbose reports whether this bot can emit any detailed group. Callers use it
// to avoid constructing expensive debug fields when detail is disabled.
func (l *Logger) Verbose() bool {
	if l == nil || l.identity == nil || !l.sampled() {
		return false
	}
	return activeConfig().hasDetailLevel()
}

// BeginTaskScope attaches task identity to all lines emitted until the returned
// function is called. A logger is scoped once around the scheduler's bounded step.
func (l *Logger) BeginTaskScope(taskID string, generation uint64) func() {
	if l == nil || l.identity == nil {
		return func() {}
	}
	current := &taskScope{taskID: taskID, generation: generation}
	previous := l.identity.scope.Swap(current)
	l.writeProgressReports(l.identity.progress.beginStep(time.Now(), taskID, generation))
	l.ObserveState(
		"TASK:"+taskID+":RUNNING",
		taskID+":RUNNING",
		"TASK:RUNNING",
		"RUNNING",
	)
	return func() {
		l.identity.scope.CompareAndSwap(current, previous)
	}
}

// Event writes a normal event when its group level permits it.
func (l *Logger) Event(event string, keyValues ...any) {
	if l == nil || l.identity == nil {
		return
	}
	if trackedTaskProgressEvent(event) {
		scopeTaskID := ""
		scopeGeneration := uint64(0)
		if scope := l.identity.scope.Load(); scope != nil {
			scopeTaskID = scope.taskID
			scopeGeneration = scope.generation
		}
		keep, reports := l.identity.progress.observeEvent(
			time.Now(), event, keyValues, scopeTaskID, scopeGeneration,
		)
		l.writeProgressReports(reports)
		if !keep {
			return
		}
	} else if event == "BOT_STATS" {
		// BOT_STATS is already once per minute and wakes quiet receipt/snapshot
		// waits without putting the tracker lock on ordinary runtime events.
		l.writeProgressReports(l.identity.progress.maybeReports(time.Now()))
	}
	l.observeSamplingState(event, keyValues)
	if event == "TASK_STATE_CHANGE" {
		keep, compact := filterTaskTransition(activeConfig().taskTransitions, keyValues)
		if !keep {
			return
		}
		keyValues = compact
	}
	group := groupForEvent(event)
	required := levelSummary
	level := "summary"
	if detailedEvent(group, event) {
		required = levelDetail
		level = "detail"
	}
	if !l.enabled(group, required) {
		return
	}
	l.write(os.Stdout, level, group, event, keyValues...)
}

func (l *Logger) writeProgressReports(reports []taskProgressReport) {
	if l == nil || l.identity == nil {
		return
	}
	for _, report := range reports {
		if report.error {
			l.write(os.Stderr, "error", groupTask, report.event, report.keyValues...)
			continue
		}
		if l.enabled(groupTask, levelSummary) {
			l.write(os.Stdout, "summary", groupTask, report.event, report.keyValues...)
		}
	}
}

// Debug writes a detailed event only for bots selected by sampling.
func (l *Logger) Debug(event string, keyValues ...any) {
	group := groupForEvent(event)
	if !l.enabled(group, levelDetail) {
		return
	}
	l.write(os.Stdout, "detail", group, event, keyValues...)
}

// Error always writes an error to the file sink, even when its group is disabled.
func (l *Logger) Error(event string, keyValues ...any) {
	l.write(os.Stderr, "error", groupForEvent(event), event, keyValues...)
}

// Flush asks the operating system to persist all log lines written so far.
func (l *Logger) Flush() {
	if sink := activeSink(); sink != nil {
		if err := sink.sync(); err != nil {
			reportSinkError(err)
		}
	}
}

// Close releases this session and requests one coalesced process-level flush.
// It must not block a reconnecting worker behind the shared disk queue.
func (l *Logger) Close() {
	if l == nil || l.identity == nil {
		return
	}
	l.identity.sampleMu.Lock()
	if !l.identity.closed.CompareAndSwap(false, true) {
		l.identity.sampleMu.Unlock()
		return
	}
	if l.identity.sampled.Load() {
		activeSampler().release(l.identity.sessionID)
	}
	l.identity.sampleMu.Unlock()
	if sink := activeSink(); sink != nil {
		sink.requestFlushAsync()
	}
}

func (l *Logger) enabled(group logGroup, required logLevel) bool {
	if l == nil || l.identity == nil {
		return false
	}
	configured := activeConfig().level(group)
	if configured < required {
		return false
	}
	return required != levelDetail || l.sampled()
}

func (l *Logger) sampled() bool {
	return l != nil && l.identity != nil && !l.identity.closed.Load() && l.identity.sampled.Load()
}

func (l *Logger) observeSamplingState(event string, keyValues []any) {
	if l == nil || l.identity == nil {
		return
	}
	if event == "TASK_STATE_CHANGE" {
		taskID := ""
		status := ""
		for index := 0; index+1 < len(keyValues); index += 2 {
			switch fmt.Sprint(keyValues[index]) {
			case "task_id":
				taskID = fmt.Sprint(keyValues[index+1])
			case "new_status":
				status = fmt.Sprint(keyValues[index+1])
			}
		}
		if status != "" {
			l.ObserveState(
				"TASK:"+taskID+":"+status,
				taskID+":"+status,
				"TASK:"+status,
				status,
			)
		}
		return
	}

	upper := strings.ToUpper(strings.TrimSpace(event))
	switch {
	case upper == "GS_SESSION_START":
		l.ObserveState("LIFECYCLE:LOGIN_SYNC", "LOGIN_SYNC")
	case upper == "GAME_ENTER_OK" || upper == "LOGIN_OK":
		l.ObserveState("LIFECYCLE:ONLINE", "ONLINE")
	}
}

func (l *Logger) claimForStates(states ...string) {
	if l == nil || l.identity == nil {
		return
	}
	l.identity.sampleMu.Lock()
	defer l.identity.sampleMu.Unlock()
	if l.identity.sampled.Load() || l.identity.closed.Load() {
		return
	}
	config := activeConfig()
	if _, any := config.sampleStates["ANY"]; !any {
		matched := false
		for _, state := range states {
			state = strings.ToUpper(strings.TrimSpace(state))
			if _, allowed := config.sampleStates[state]; allowed {
				matched = true
				break
			}
		}
		if !matched {
			return
		}
	}
	if activeSampler().claim(l.identity.sessionID) {
		l.identity.sampled.Store(true)
	}
}

func (l *Logger) write(target *os.File, level string, group logGroup, event string, keyValues ...any) {
	if l == nil || l.identity == nil {
		return
	}
	now := time.Now()
	var builder strings.Builder
	builder.Grow(160)
	builder.WriteString("ts=")
	builder.WriteString(formatLogTimestamp(now))
	builder.WriteByte(' ')
	builder.WriteString(event)
	builder.WriteString(" bot_id=")
	builder.WriteString(l.identity.botID)
	// char_id đi cùng mọi dòng: bot_id đổi mỗi lần chuyển GameServer, char_id
	// thì không, nên đây là khoá duy nhất lần được một nhân vật từ lúc đăng
	// nhập tới lúc thoát, qua mọi lần đổi map.
	if l.identity.charID != "" {
		builder.WriteString(" char_id=")
		builder.WriteString(l.identity.charID)
	}
	builder.WriteString(" group=")
	builder.WriteString(string(group))
	builder.WriteString(" level=")
	builder.WriteString(level)
	configuration := activeConfig()
	// [FIX_LOG_ROLE_NAME 2026-09-08] Tên nhân vật đi ngay sau char_id, sau
	// cùng một công tắc BOT_LOG_ROLE_NAMES đã có.
	if configuration.roleNames && l.identity.roleName != "" {
		builder.WriteString(" role_name=")
		appendLogValue(&builder, l.identity.roleName)
	}
	if configuration.runID != "" {
		builder.WriteString(" run_id=")
		builder.WriteString(configuration.runID)
	}
	if configuration.shardIndex >= 0 {
		fmt.Fprintf(&builder, " shard=%d", configuration.shardIndex)
	}

	if scope := l.identity.scope.Load(); scope != nil {
		if scope.taskID != "" && !hasLogKey(keyValues, "task_id") {
			builder.WriteString(" task_id=")
			builder.WriteString(scope.taskID)
		}
		if scope.generation != 0 && !hasLogKey(keyValues, "generation") {
			fmt.Fprintf(&builder, " generation=%d", scope.generation)
		}
		if !hasLogKey(keyValues, "task_state") {
			builder.WriteString(" task_state=RUNNING")
		}
	}
	for index := 0; index+1 < len(keyValues); index += 2 {
		key := fmt.Sprint(keyValues[index])
		builder.WriteByte(' ')
		builder.WriteString(key)
		builder.WriteByte('=')
		appendLogValue(&builder, redactedLogValue(key, keyValues[index+1], configuration.roleNames))
	}
	builder.WriteByte('\n')
	line := builder.String()
	if len(line) > maxLogLineBytes {
		const suffix = " log_truncated=true\n"
		limit := maxLogLineBytes - len(suffix)
		for limit > 0 && !utf8.RuneStart(line[limit]) {
			limit--
		}
		line = line[:limit] + suffix
	}

	if sink := activeSink(); sink != nil {
		if err := sink.write(now, line, level == "error"); err != nil {
			reportSinkError(err)
		}
	}
	if target == os.Stdout {
		if !configuration.console.allows(level) {
			return
		}
		if filter := activeConsoleFilter.Load(); filter != nil && !filter.allow(line) {
			return
		}
	} else if target == os.Stderr && configuration.console == consoleOff {
		return
	}

	consoleMutex.Lock()
	_, _ = fmt.Fprint(target, line)
	consoleMutex.Unlock()
}

func appendLogValue(builder *strings.Builder, value any) {
	text := fmt.Sprint(value)
	if strings.ContainsAny(text, " \t\r\n=\"\\") {
		builder.WriteString(strconv.Quote(text))
		return
	}
	builder.WriteString(text)
}

func filterTaskTransition(mode taskTransitionMode, keyValues []any) (bool, []any) {
	if mode == taskTransitionsOff {
		return false, nil
	}
	if mode == taskTransitionsDetail {
		return true, keyValues
	}
	oldStatus := strings.ToUpper(logValue(keyValues, "old_status"))
	newStatus := strings.ToUpper(logValue(keyValues, "new_status"))
	if mode == taskTransitionsAudit {
		// Audit mode must retain arbitration and lease-owner changes even while
		// the semantic receipt identity is unchanged.
		return true, keyValues
	}
	// Scheduler arbitration can alternate only block_reason/lease_owner while a
	// receipt is still the same immutable operation. With a full fleet that
	// produced tens of thousands of duplicate lines per minute and measurable
	// disk/CPU pressure. Keep entry/exit and real receipt identity changes; the
	// periodic progress summary still reports a long unchanged wait.
	if oldStatus == newStatus &&
		(newStatus == "WAITING_RECEIPT" || newStatus == "WAITING_SNAPSHOT") &&
		logValue(keyValues, "pending_operation") == logValue(keyValues, "old_pending_operation") &&
		logValue(keyValues, "receipt") == logValue(keyValues, "old_receipt") &&
		logValue(keyValues, "result") == logValue(keyValues, "old_result") {
		return false, nil
	}
	// Minimal mode reports lifecycle edges, not controller poll heartbeats.
	// WAITING_RECEIPT -> WAITING_RECEIPT was the main craft log amplifier:
	// only NextEligibleAt changed every 500 ms while the operation itself did not.
	keep := false
	switch newStatus {
	case "FAILED_SAFE", "FAILED_RETRYABLE":
		keep = true
	case "WAITING_RECEIPT", "WAITING_SNAPSHOT":
		keep = true
	case "DONE_FOR_PERIOD", "WAITING_DATA", "WAITING_EXTERNAL", "PARKED":
		keep = oldStatus != newStatus
	case "READY", "COOLDOWN", "NOT_APPLICABLE":
		keep = oldStatus == "FAILED_SAFE" || oldStatus == "FAILED_RETRYABLE" ||
			oldStatus == "WAITING_DATA" || oldStatus == "WAITING_EXTERNAL" ||
			oldStatus == "WAITING_RECEIPT" || oldStatus == "WAITING_SNAPSHOT"
	}
	if !keep {
		return false, nil
	}
	keys := [...]string{
		"task_id", "old_status", "new_status", "trigger_reason", "block_reason",
		"snapshot_revision", "generation", "lease_owner", "period_key", "waiting_since",
		"next_eligible_at", "pending_operation", "receipt", "result", "activity_type",
		"activity_run_id", "activity_epoch", "activity_participation_revision",
	}
	compact := make([]any, 0, len(keys)*2)
	for _, key := range keys {
		if value, exists := findLogValue(keyValues, key); exists && fmt.Sprint(value) != "" {
			compact = append(compact, key, value)
		}
	}
	return true, compact
}

func logValue(keyValues []any, key string) string {
	value, _ := findLogValue(keyValues, key)
	return fmt.Sprint(value)
}

func findLogValue(keyValues []any, key string) (any, bool) {
	for index := 0; index+1 < len(keyValues); index += 2 {
		if fmt.Sprint(keyValues[index]) == key {
			return keyValues[index+1], true
		}
	}
	return nil, false
}

func redactedLogValue(key string, value any, allowRoleNames bool) any {
	// [FIX_LOG_ROLE_PRIVACY 2026-09-09] Mở tên nhân vật để điều tra không
	// đồng nghĩa mở tài khoản/credential; các trường này luôn phải che.
	normalized := strings.ToLower(strings.TrimSpace(key))
	if strings.Contains(normalized, "password") || strings.Contains(normalized, "passwd") ||
		strings.Contains(normalized, "secret") || strings.Contains(normalized, "credential") {
		return "redacted"
	}
	switch normalized {
	case "account", "account_name", "admin_account", "token", "access_token",
		"refresh_token", "api_key", "authorization", "dsn", "db_dsn", "connection_string":
		return "redacted"
	}
	if allowRoleNames {
		return value
	}
	switch normalized {
	case "role", "role_name", "admin_role",
		"character", "character_name", "name",
		"leader", "leader_name", "member_name",
		"player", "player_name", "target_name", "from":
		return "redacted"
	default:
		return value
	}
}

func hasLogKey(keyValues []any, key string) bool {
	for index := 0; index+1 < len(keyValues); index += 2 {
		if fmt.Sprint(keyValues[index]) == key {
			return true
		}
	}
	return false
}
