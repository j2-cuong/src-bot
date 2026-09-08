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
	directory     string
	maxFileBytes  int64
	maxTotalBytes int64
	queueLines    int
	runID         string
	shardIndex    int
	// roleNames mở khoá tên nhân vật/tài khoản trong log. MẶC ĐỊNH TẮT.
	//
	// [PK_TRACE_FULL 2026-09-07] Vận hành cần đọc log PK theo TÊN nhân vật
	// ("ShangTsung đánh chậm"), nhưng redactedLogValue che mọi khoá tên để một
	// gói log gửi đi không kéo theo danh sách tài khoản. Cờ này là lối mở có
	// chủ đích cho máy vận hành, không phải mặc định: bật bằng
	// BOT_LOG_ROLE_NAMES=true. char_id vẫn luôn có trên mọi dòng nên tắt cờ
	// thì log vẫn lần được một nhân vật từ đầu tới cuối phiên.
	roleNames       bool
	levels          map[logGroup]logLevel
	taskTransitions taskTransitionMode
	console         consoleMode
	sampleSize      int
	sampleStates    map[string]struct{}
	// taskBookkeepingSampled hạ ba sự kiện ghi sổ của bộ lập lịch xuống mức
	// detail, tức chỉ ghi cho các phiên được lấy mẫu. Chỉ bật bởi
	// clampLogVolumeToFleetSize; xem ghi chú ở đó để biết số đo.
	taskBookkeepingSampled bool
}

type taskTransitionMode uint8

const (
	taskTransitionsOff taskTransitionMode = iota
	taskTransitionsMinimal
	taskTransitionsAudit
	taskTransitionsDetail
)

type consoleMode uint8

const (
	consoleOff consoleMode = iota
	consoleSummary
	consoleAll
)

func (mode consoleMode) allows(level string) bool {
	switch mode {
	case consoleAll:
		return true
	case consoleSummary:
		return level != "detail"
	default:
		return false
	}
}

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
	maxFileBytes := envMegabytes("BOT_LOG_MAX_FILE_MB", 64, 1, 128)
	// A zero total cap keeps every rotated archive. This is the default while
	// diagnostic testing needs the complete log history.
	maxTotalBytes := envMegabytes("BOT_LOG_MAX_TOTAL_MB", 0, 0, 1024)
	// Keep several archives even when an operator configures a file size that
	// is too close to the fleet cap. The supervisor partitions both values per
	// shard before this process starts.
	if maxTotalBytes > 0 {
		if maximumFileBytes := maxTotalBytes / 4; maxFileBytes > maximumFileBytes {
			maxFileBytes = maximumFileBytes
		}
	}

	levels := make(map[logGroup]logLevel, len(allGroups))
	for _, group := range allGroups {
		levels[group] = envLogLevel("BOT_LOG_"+strings.ToUpper(string(group)), defaultLogLevel(group))
	}
	config := logConfig{
		directory: directory, maxFileBytes: maxFileBytes,
		maxTotalBytes:   maxTotalBytes,
		queueLines:      envInteger("BOT_LOG_QUEUE_LINES", 32768, 1024, 262144),
		runID:           envSafeToken("BOT_SOAK_RUN_ID", 80),
		shardIndex:      envInteger("BOT_SHARD_INDEX", -1, 0, 1023),
		levels:          levels,
		taskTransitions: envTaskTransitionMode("BOT_LOG_TASK_TRANSITIONS", taskTransitionsMinimal),
		console:         envConsoleMode("BOT_LOG_CONSOLE", consoleSummary),
		sampleSize:      envInteger("BOT_LOG_SAMPLE_SIZE", 2, 0, 32),
		sampleStates:    parseStringSet(envString("BOT_LOG_SAMPLE_STATES", logFleetSampleStates)),
		// [FIX_LOG_ROLE_PRIVACY 2026-09-09] Mặc định có tên role; account và
		// credential vẫn bị redactedLogValue che độc lập ở cả hai chế độ.
		roleNames: envString("BOT_LOG_ROLE_NAMES", "true") == "true",
	}
	return clampLogVolumeToFleetSize(config, envInteger("BOT_FLEET_MAX_ACTIVE_BOTS", 0, 0, 1<<20))
}

// logFleetDetailCeiling là số nhân vật lớn nhất mà một lượt chạy còn được phép
// giữ mức log chẩn đoán (detail cho cả nhóm, hoặc audit cho chuyển trạng thái).
//
// VÌ SAO CHỐT NÀY PHẢI NẰM TRONG GO, KHÔNG PHẢI TRONG SUPERVISOR.
//
// loginprobe-supervisor.ps1 đã có Assert-SoakProfile với đúng hai hồ sơ
// character-state-10 (audit + detail + mẫu 32 + SAMPLE_STATES=any) và
// character-state-300 (minimal + summary + mẫu 8). Nhưng nó chỉ chạy bên trong
// nhánh `if ($soakEnabled)`. Lượt 01/09/2026 chạy với BOT_SOAK_PROFILE và
// BOT_SOAK_EXPECTED_BOTS bị chú thích trong loginprobe.env, nên không dòng nào
// đối chiếu, và 300 nhân vật chạy nguyên hồ sơ log dành cho 10 nhân vật.
//
// Số đo của lượt đó: 3.190.000 dòng trong 47,5 phút, 1,5 GB, một tệp 64 MB mỗi
// ~85 giây. Riêng TASK_STATE_CHANGE 1.228.157 dòng (38,5%) — vì `audit` giữ MỌI
// lần đổi trạng thái, trong khi `minimal` bỏ đúng các nhịp thăm dò lặp lại.
// Cộng thêm TASK_SCHEDULER_LEASE_CHANGE (14,4%) và TASK_PENDING_OPERATION_CHANGE
// (12,6%) thành 65,5% khối lượng chỉ từ ba sự kiện ghi sổ của bộ lập lịch.
//
// Đo bằng SỐ NHÂN VẬT chứ không bằng cờ soak: khối lượng log tỉ lệ với số nhân
// vật, không tỉ lệ với việc người vận hành có nhớ bật cờ hay không. Bản thương
// mại của khách hàng chạy thẳng tệp thực thi, không qua supervisor, nên cũng
// phải được che bởi đúng chốt này.
const logFleetDetailCeiling = 32

// logFleetSampleCeiling và logFleetSampleStates là ngân sách lấy mẫu mà hồ sơ
// character-state-300 đã chốt cho tải lớn: 8 phiên, và chỉ những trạng thái
// đáng mổ xẻ chứ không phải "any".
const (
	logFleetSampleCeiling = 8
	logFleetSampleStates  = "TASK:FAILED_SAFE,TASK:FAILED_RETRYABLE,LIFECYCLE:DEAD,LIFECYCLE:REVIVING"
)

// clampLogVolumeToFleetSize hạ độ chi tiết xuống đúng thứ một hạm đội lớn chịu
// được, và nói ra mình đã hạ cái gì.
//
// Hạ chứ không tắt: nhóm org/item/movement vẫn giữ mức summary vì đó là dữ liệu
// vận hành cần cho bang hội và gia tộc. Chỉ phần detail — thứ chỉ ghi cho phiên
// được lấy mẫu, và cũng là thứ kéo cả nhóm từ off lên — bị cắt.
//
// fleetSize = 0 nghĩa là không ai khai báo trần, tức đang chạy tay một vài
// nhân vật để mổ xẻ. Không hạ gì trong trường hợp đó.
func clampLogVolumeToFleetSize(config logConfig, fleetSize int) logConfig {
	if fleetSize <= logFleetDetailCeiling {
		return config
	}
	clamped := make([]string, 0, len(allGroups)+3)
	for _, group := range allGroups {
		if config.levels[group] > levelSummary {
			config.levels[group] = levelSummary
			clamped = append(clamped, "BOT_LOG_"+strings.ToUpper(string(group)))
		}
	}
	if config.taskTransitions > taskTransitionsMinimal {
		config.taskTransitions = taskTransitionsMinimal
		clamped = append(clamped, "BOT_LOG_TASK_TRANSITIONS")
	}
	// SỔ GHI CỦA BỘ LẬP LỊCH CHUYỂN SANG LẤY MẪU KHI HẠM ĐỘI LỚN.
	//
	// taskTransitionsMinimal KHÔNG đủ, và đo được là không đủ. Nó giữ nguyên
	// `newStatus == WAITING_RECEIPT` vô điều kiện và giữ luôn chiều quay về
	// READY — mà đó đúng là khuôn nhịp thăm dò của mọi task đang chờ Mover:
	// step trả WAITING_RECEIPT kèm NextEligibleAt = +500 ms, reconcile tới hạn
	// trả READY, lặp lại. Ngoài ra filterTaskTransition chỉ được gọi cho
	// TASK_STATE_CHANGE, nên TASK_PENDING_OPERATION_CHANGE và
	// TASK_FSM_STATE_CHANGE không hề bị lọc.
	//
	// Đo trên log 02/09/2026 (300 nhân vật, 39 phút, clamp ĐÃ chạy): 1.780.677
	// TASK_STATE_CHANGE + 1.158.763 TASK_PENDING_OPERATION_CHANGE + 386.305
	// TASK_FSM_STATE_CHANGE = 91% của 3,6 triệu dòng và 1,6 GB. Riêng cặp
	// FUTURE_COMBAT_APPROACH READY↔WAITING_RECEIPT chiếm 162.000 dòng trong 12
	// phút, và cặp pending-operation tương ứng thêm 166.000 dòng nữa.
	//
	// KHÔNG sửa hình dạng FSM để chữa việc này: nhịp READY↔WAITING_RECEIPT là
	// đường DUY NHẤT để Mover được tick (step mới gọi Tick), nên ép task đứng
	// yên ở WAITING_RECEIPT là dựng lại đúng thế kẹt "reconcile phải có lối
	// thoát READY". Thứ sai không phải nhịp, mà là việc ghi mỗi nhịp ra đĩa.
	//
	// Lấy mẫu chứ không tắt: 8 phiên mẫu (logFleetSampleCeiling) vẫn giữ nguyên
	// dòng thời gian đầy đủ để mổ xẻ, còn TASK_PROGRESS_SUMMARY và
	// TASK_BUSINESS_STUCK vẫn ở mức summary cho TOÀN hạm đội nên một task đứng
	// im vẫn lộ ra ở mọi nhân vật.
	if !config.taskBookkeepingSampled {
		config.taskBookkeepingSampled = true
		clamped = append(clamped, "BOT_LOG_TASK_BOOKKEEPING_SAMPLED")
	}
	if _, unbounded := config.sampleStates["ANY"]; unbounded {
		config.sampleStates = parseStringSet(logFleetSampleStates)
		clamped = append(clamped, "BOT_LOG_SAMPLE_STATES")
	}
	if config.sampleSize > logFleetSampleCeiling {
		config.sampleSize = logFleetSampleCeiling
		clamped = append(clamped, "BOT_LOG_SAMPLE_SIZE")
	}
	if len(clamped) == 0 {
		return config
	}
	// Ra STDERR có chủ ý: installConsoleFilter lọc stdout, nên một cảnh báo đặt
	// ở stdout có thể bị nuốt. Xem announceFleetClamp trong bot_quota.go.
	fmt.Fprintf(os.Stderr,
		"BOT_LOG_VOLUME_CLAMPED fleet_size=%d ceiling=%d settings=%q reason=%q\n",
		fleetSize, logFleetDetailCeiling, strings.Join(clamped, ","),
		"muc log chan doan chi danh cho lo nho; xem logFleetDetailCeiling")
	return config
}

func defaultLogLevel(group logGroup) logLevel {
	switch group {
	case groupTask, groupCombat:
		return levelSummary
	default:
		return levelOff
	}
}

func envMegabytes(name string, fallback, minimum, maximum int64) int64 {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback * 1024 * 1024
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed < minimum || parsed > maximum {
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

func envString(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func parseStringSet(value string) map[string]struct{} {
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
	case "audit", "soak":
		return taskTransitionsAudit
	case "detail", "debug", "2", "true":
		return taskTransitionsDetail
	default:
		return fallback
	}
}

func envConsoleMode(name string, fallback consoleMode) consoleMode {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "off", "0", "false", "error", "errors":
		return consoleOff
	case "summary", "1":
		return consoleSummary
	case "all", "detail", "debug", "2", "true":
		return consoleAll
	default:
		return fallback
	}
}

func envSafeToken(name string, maximum int) string {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" || len(value) > maximum || strings.Contains(value, "..") {
		return ""
	}
	for _, character := range value {
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '.' || character == '-' || character == '_' {
			continue
		}
		return ""
	}
	return value
}

const (
	logBufferBytes   = 64 * 1024
	logFlushInterval = time.Second
	logStatsInterval = time.Minute
	logWriteBatch    = 256
)

type sinkRecord struct {
	now    time.Time
	line   string
	flush  bool
	sync   bool
	result chan error
}

type rotatingSink struct {
	directory     string
	path          string
	maxFileBytes  int64
	maxTotalBytes int64
	queue         chan sinkRecord
	contextFields string

	file       *os.File
	writer     *bufio.Writer
	size       int64
	day        string
	lastFlush  time.Time
	rotationID uint64

	enqueued     atomic.Uint64
	dropped      atomic.Uint64
	droppedError atomic.Uint64
	queuePeak    atomic.Uint64
	reportedDrop uint64
	reportedErr  uint64
	flushQueued  atomic.Bool
}

func openRotatingSink(config logConfig) (*rotatingSink, error) {
	if err := os.MkdirAll(config.directory, 0o750); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	sink := &rotatingSink{
		directory:    config.directory,
		path:         filepath.Join(config.directory, "bots.log"),
		maxFileBytes: config.maxFileBytes, maxTotalBytes: config.maxTotalBytes,
		queue:         make(chan sinkRecord, config.queueLines),
		contextFields: processLogContext(config),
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

func (sink *rotatingSink) write(now time.Time, line string, important bool) error {
	if sink == nil {
		return nil
	}
	record := sinkRecord{now: now, line: line}
	select {
	case sink.queue <- record:
		sink.enqueued.Add(1)
		sink.observeQueuePeak()
	default:
		sink.dropped.Add(1)
		if important {
			sink.droppedError.Add(1)
		}
	}
	return nil
}

func (sink *rotatingSink) writeDirect(now time.Time, line string) error {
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
	return sink.requestFlush(true)
}

// requestFlushAsync coalesces session-close flushes. Hundreds of bots can
// disconnect together; making each worker wait on the shared sink turns a disk
// stall into a reconnect convoy. The periodic flush remains the durability
// backstop when the queue is full.
func (sink *rotatingSink) requestFlushAsync() {
	if sink == nil || !sink.flushQueued.CompareAndSwap(false, true) {
		return
	}
	select {
	case sink.queue <- sinkRecord{now: time.Now(), flush: true}:
	default:
		sink.flushQueued.Store(false)
	}
}

func (sink *rotatingSink) requestFlush(syncFile bool) error {
	if sink == nil {
		return nil
	}
	result := make(chan error, 1)
	sink.queue <- sinkRecord{now: time.Now(), flush: true, sync: syncFile, result: result}
	return <-result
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
	flushTicker := time.NewTicker(logFlushInterval)
	statsTicker := time.NewTicker(logStatsInterval)
	defer flushTicker.Stop()
	defer statsTicker.Stop()

	var lastEnqueued uint64
	var lastDropped uint64
	var lastDroppedErrors uint64
	var windowWritten uint64
	var windowBytes uint64
	var windowErrors uint64
	for {
		select {
		case record := <-sink.queue:
			written, bytes, errors := sink.processRecord(record)
			windowWritten += written
			windowBytes += bytes
			windowErrors += errors
			for batch := 1; batch < logWriteBatch; batch++ {
				select {
				case record = <-sink.queue:
					written, bytes, errors = sink.processRecord(record)
					windowWritten += written
					windowBytes += bytes
					windowErrors += errors
				default:
					batch = logWriteBatch
				}
			}
		case now := <-flushTicker.C:
			if err := sink.flushLocked(now); err != nil {
				sink.closeCurrentLocked()
				windowErrors++
				reportSinkError(err)
			}
			sink.writeBackpressureSummary(now)
		case now := <-statsTicker.C:
			enqueuedTotal := sink.enqueued.Load()
			enqueuedWindow := enqueuedTotal - lastEnqueued
			droppedTotal := sink.dropped.Load()
			droppedWindow := droppedTotal - lastDropped
			droppedErrorsTotal := sink.droppedError.Load()
			droppedErrorsWindow := droppedErrorsTotal - lastDroppedErrors
			line := fmt.Sprintf(
				"ts=%s BOT_LOG_PIPELINE_SUMMARY bot_id=process group=task level=summary%s window_seconds=%d enqueued=%d written=%d bytes=%d dropped=%d dropped_errors=%d dropped_total=%d queue_depth=%d queue_capacity=%d queue_peak=%d write_errors=%d\n",
				formatLogTimestamp(now), sink.contextFields, int(logStatsInterval/time.Second), enqueuedWindow,
				windowWritten, windowBytes, droppedWindow, droppedErrorsWindow, droppedTotal,
				len(sink.queue), cap(sink.queue), sink.queuePeak.Swap(0), windowErrors,
			)
			if err := sink.writeDirect(now, line); err != nil {
				sink.closeCurrentLocked()
				reportSinkError(err)
			}
			lastEnqueued = enqueuedTotal
			lastDropped = droppedTotal
			lastDroppedErrors = droppedErrorsTotal
			windowWritten = 0
			windowBytes = 0
			windowErrors = 0
		}
	}
}

func (sink *rotatingSink) processRecord(record sinkRecord) (uint64, uint64, uint64) {
	if record.flush {
		err := sink.flushLocked(record.now)
		if err == nil && record.sync && sink.file != nil {
			if syncErr := sink.file.Sync(); syncErr != nil {
				err = fmt.Errorf("sync log file: %w", syncErr)
			}
		}
		if err != nil {
			sink.closeCurrentLocked()
			reportSinkError(err)
		}
		if record.result != nil {
			record.result <- err
		} else {
			sink.flushQueued.Store(false)
		}
		return 0, 0, boolCount(err != nil)
	}
	// Rotation follows disk-write time, while the line keeps its enqueue
	// timestamp. This prevents midnight backlog from rotating old/new days back
	// and forth when the queue drains after a temporary disk stall.
	if err := sink.writeDirect(time.Now(), record.line); err != nil {
		sink.closeCurrentLocked()
		reportSinkError(err)
		return 0, 0, 1
	}
	return 1, uint64(len(record.line)), 0
}

func (sink *rotatingSink) writeBackpressureSummary(now time.Time) {
	droppedTotal := sink.dropped.Load()
	dropped := droppedTotal - sink.reportedDrop
	if dropped == 0 {
		return
	}
	droppedErrorsTotal := sink.droppedError.Load()
	droppedErrors := droppedErrorsTotal - sink.reportedErr
	sink.reportedDrop = droppedTotal
	sink.reportedErr = droppedErrorsTotal
	line := fmt.Sprintf(
		"ts=%s BOT_LOG_BACKPRESSURE bot_id=process group=task level=error%s dropped=%d dropped_errors=%d dropped_total=%d queue_depth=%d queue_capacity=%d\n",
		formatLogTimestamp(now), sink.contextFields, dropped, droppedErrors, droppedTotal, len(sink.queue), cap(sink.queue),
	)
	if err := sink.writeDirect(now, line); err != nil {
		sink.closeCurrentLocked()
		reportSinkError(err)
	}
}

func (sink *rotatingSink) observeQueuePeak() {
	depth := uint64(len(sink.queue))
	for current := sink.queuePeak.Load(); depth > current; current = sink.queuePeak.Load() {
		if sink.queuePeak.CompareAndSwap(current, depth) {
			return
		}
	}
}

func boolCount(value bool) uint64 {
	if value {
		return 1
	}
	return 0
}

func processLogContext(config logConfig) string {
	var builder strings.Builder
	if config.runID != "" {
		builder.WriteString(" run_id=")
		builder.WriteString(config.runID)
	}
	if config.shardIndex >= 0 {
		fmt.Fprintf(&builder, " shard=%d", config.shardIndex)
	}
	return builder.String()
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
	if sink.maxTotalBytes <= 0 {
		return nil
	}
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
	// Reserve enough room for the active file to grow to its rotation limit;
	// otherwise archives at exactly maxTotalBytes could let disk usage exceed
	// the fleet cap by one whole file before the next rotation.
	allowedTotal := sink.maxTotalBytes
	if remainingCurrent := sink.maxFileBytes - sink.size; remainingCurrent > 0 {
		allowedTotal -= remainingCurrent
	}
	if allowedTotal < 0 {
		allowedTotal = 0
	}
	for _, file := range files {
		if total <= allowedTotal {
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
	case hasAnyPrefix(upper, "GS_GAMECODE_REPLY_OK", "GS_GAMECODE_SESSION_SUMMARY"):
		// GameCode success is a bounded UAT/reconnect health signal. Keep its
		// summary visible even when packet-detail logging is disabled.
		return groupTask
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

// alwaysSummaryEvent là danh sách sự kiện KHÔNG BAO GIỜ được hạ xuống detail.
//
// Vì sao phải có: groupCombat gom mọi tên bắt đầu bằng COMBAT_/CAST_/SKILL_...
// rồi coi tất cả là detail trừ vài hậu tố. Detail thì chỉ ghi cho những bot
// được LẤY MẪU, nên đếm trên cả hạm đội ra một con số nhỏ hơn sự thật — hoặc
// ra 0 mà không có nghĩa là "không xảy ra".
//
// Đúng cái bẫy đã mắc ngày 26/08/2026: báo cáo chốt "COMBAT_CAST_SENT = 0 trong
// khi BUFF_CAST_SENT = 109" và coi đó là bằng chứng mạnh nhất. Hai vế đó KHÔNG
// so sánh được: BUFF_CAST_SENT không có tiền tố COMBAT_ nên rơi vào groupTask
// và luôn được ghi, còn COMBAT_CAST_SENT thì bị lấy mẫu. Kết luận vẫn đúng nhờ
// các sự kiện summary khác, nhưng con số dùng để chứng minh thì sai.
//
// Năm sự kiện dưới đây là thứ quyết định "bot có đánh không" và "vì sao bỏ
// chạy". Chúng phải đếm được trên TOÀN hạm đội, không phải trên một mẫu.
func alwaysSummaryEvent(upper string) bool {
	switch upper {
	case "COMBAT_CAST_SENT", "COMBAT_CAST_TERMINAL",
		"COMBAT_SURVIVAL_RETREAT", "COMBAT_SURVIVAL_JUMP", "COMBAT_SURVIVAL_RETURNED",
		// Hai sự kiện trả lời "vì sao nhân vật đứng im": một cái sau khi chết,
		// một cái khi đang ngồi trên ngựa nhìn địch. Cả hai đều rơi vào
		// groupCombat theo tiền tố COMBAT_ nên mặc định bị lấy mẫu — đếm ra 0
		// mà không có nghĩa là không xảy ra. Chúng phải đếm được trên TOÀN hạm
		// đội vì đó chính là thước đo nghiệm thu.
		//
		// Cả hai đều thưa: xin ảnh chụp tối đa mỗi 2 giây cho một nhân vật đang
		// mắc chốt hồi sinh, còn xuống ngựa thì mỗi lần vào trận đúng một dòng.
		"COMBAT_REVIVE_SELF_SNAPSHOT", "COMBAT_DISMOUNT_FOR_CAST",
		// [FIX_PK_TRACE 2026-09-04] Lượt NIỆM PHÙ phải đếm được trên toàn hạm đội.
		//
		// TELEPORT_ITEM_USED rơi vào groupMovement, mà nhóm này chỉ giữ ở mức
		// summary các hậu tố _ARRIVED/_TIMEOUT/_STUCK/_UNAVAILABLE — nên nó bị
		// hạ xuống detail và chỉ ghi cho bot được lấy mẫu. Hậu quả đo được trên
		// log 04/09/2026: TELEPORT_ITEM_USED đếm ra 0 trong khi TELEPORT_TIMEOUT
		// của CÙNG máy trạng thái đếm ra 2.674. Không có vế "đã dùng phù" thì
		// không dựng được cặp trước/sau để biết chuyến dịch chuyển làm gì với
		// trạng thái chiến đấu.
		"TELEPORT_ITEM_USED":
		return true
	default:
		return false
	}
}

func detailedEvent(group logGroup, event string) bool {
	upper := strings.ToUpper(strings.TrimSpace(event))
	if alwaysSummaryEvent(upper) {
		return false
	}
	switch group {
	case groupTask:
		// Per-step outcomes and short-lived lease edges dominate fleet logs. Keep
		// them for sampled detail sessions; TASK_STATE_CHANGE plus the periodic
		// progress summary remains the authoritative fleet-wide timeline.
		if hasAnyPrefix(upper,
			"TASK_STEP_OUTCOME",
			"TASK_SCHEDULER_LEASE_CHANGE",
		) {
			return true
		}
		// Ba sổ ghi của bộ lập lịch: ở lô nhỏ chúng là dòng thời gian chính, ở
		// hạm đội lớn chúng là 91% khối lượng. Xem clampLogVolumeToFleetSize.
		return taskBookkeepingEvent(upper) && activeConfig().taskBookkeepingSampled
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

// taskBookkeepingEvent nhận ba sự kiện mà bộ lập lịch ghi ở MỖI nhịp thăm dò.
// Chúng không mang thông tin nghiệp vụ nào mà TASK_PROGRESS_SUMMARY và
// TASK_BUSINESS_STUCK không có; giá trị của chúng là dựng lại được dòng thời
// gian chi tiết, và một dòng thời gian chi tiết chỉ cần trên phiên được lấy mẫu.
func taskBookkeepingEvent(upper string) bool {
	switch upper {
	case "TASK_STATE_CHANGE", "TASK_PENDING_OPERATION_CHANGE", "TASK_FSM_STATE_CHANGE":
		return true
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
