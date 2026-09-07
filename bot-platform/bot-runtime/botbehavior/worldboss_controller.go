package botbehavior

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gschat"
	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gspk"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	worldBossSearchRadius = 5 * mapdata.CellSize
	worldBossScanRadius   = 8 * mapdata.CellSize
	worldBossArriveRadius = 2 * mapdata.CellSize
	worldBossNoticeTTL    = 25 * time.Minute
	worldBossPoll         = 500 * time.Millisecond
	worldBossQueryTimeout = 8 * time.Second
	worldBossMissingGrace = 5 * time.Second
)

type worldBossSpawn struct {
	Name       string
	Level      uint8
	TemplateID uint16
	MapID      int32
	MapName    string
	X          int32
	Y          int32
}

// worldmap.txt stores boss points in map-cell units, while every live world
// packet and Mover destination uses MPS. Normalize the generated catalog once
// at startup so catalog, ledger, and NPC observations share one coordinate
// system. The magnitude guard keeps a future regenerated MPS catalog from
// being scaled twice.
func init() {
	for index := range worldBossCatalog {
		if worldBossCatalog[index].X > 0 && worldBossCatalog[index].X < 10000 &&
			worldBossCatalog[index].Y > 0 && worldBossCatalog[index].Y < 10000 {
			worldBossCatalog[index].X *= mapdata.CellSize
			worldBossCatalog[index].Y *= mapdata.CellSize
		}
	}
}

type worldBossNotice struct {
	Name, MapName string
	Element       string
	Occurrence    string
	Status        string
	Level         uint8
	TemplateID    uint16
	MapID         int32
	X, Y          int32
	ObservedAt    time.Time
}

const (
	worldBossLedgerFile   = "world-boss.tsv"
	worldBossScheduleFile = "world-boss-schedule.json"
	worldBossAnnounced    = "ANNOUNCED"
	worldBossDiscovered   = "DISCOVERED"
	worldBossExhausted    = "EXHAUSTED"
	worldBossDefeated     = "DEFEATED"
)

type worldBossTimeConfig struct {
	Level    uint8    `json:"level"`
	Times    []string `json:"times"`
	Duration string   `json:"duration"`
}

type worldBossScheduleConfig struct {
	Timezone string                `json:"timezone"`
	Bosses   []worldBossTimeConfig `json:"bosses"`
}

var processWorldBossSchedule = struct {
	sync.Once
	config   worldBossScheduleConfig
	location *time.Location
	err      error
}{}

var processWorldBossLedger = struct {
	sync.Mutex
	written map[string]struct{}
}{written: make(map[string]struct{})}

type worldBossTierKey struct {
	Occurrence       string
	ScheduleRevision uint64
}

type worldBossTierState struct {
	Levels     []uint8
	Revision   uint64
	QueriedAt  time.Time
	ObservedAt time.Time
}

var processWorldBossTiers = struct {
	sync.Mutex
	items map[worldBossTierKey]worldBossTierState
}{items: make(map[worldBossTierKey]worldBossTierState)}

// [FIX_TONGKIM_BOSS_DOOR 2026-09-07] Đệm câu trả lời "lượt boss đã xong chưa"
// cho cả tiến trình. Xem worldBossOccurrenceSettled.
const worldBossSettledCacheTTL = 5 * time.Second

var processWorldBossSettled = struct {
	sync.Mutex
	occurrence string
	day        string
	settled    bool
	known      bool
	readAt     time.Time
}{}

func worldBossLedgerPath() string {
	if executable, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(executable), worldBossLedgerFile)
	}
	return worldBossLedgerFile
}

func loadWorldBossSchedule() (worldBossScheduleConfig, *time.Location) {
	processWorldBossSchedule.Do(func() {
		executable, err := os.Executable()
		if err != nil {
			processWorldBossSchedule.err = fmt.Errorf("world boss schedule: resolve executable: %w", err)
			return
		}
		path := filepath.Join(filepath.Dir(executable), worldBossScheduleFile)
		data, err := os.ReadFile(path)
		if err != nil {
			processWorldBossSchedule.err = fmt.Errorf("world boss schedule: read %q: %w", path, err)
			return
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		var config worldBossScheduleConfig
		if err := decoder.Decode(&config); err != nil {
			processWorldBossSchedule.err = fmt.Errorf("world boss schedule: parse %q: %w", path, err)
			return
		}
		if err := ensureJSONEOF(decoder); err != nil {
			processWorldBossSchedule.err = fmt.Errorf("world boss schedule: parse %q: %w", path, err)
			return
		}
		if err := validateWorldBossScheduleConfig(config); err != nil {
			processWorldBossSchedule.err = fmt.Errorf("world boss schedule %q: %w", path, err)
			return
		}
		location, err := time.LoadLocation(config.Timezone)
		if err != nil {
			processWorldBossSchedule.err = fmt.Errorf("world boss schedule %q timezone %q: %w",
				path, config.Timezone, err)
			return
		}
		processWorldBossSchedule.config = config
		processWorldBossSchedule.location = location
	})
	return processWorldBossSchedule.config, processWorldBossSchedule.location
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values are not allowed")
		}
		return err
	}
	return nil
}

func validateWorldBossScheduleConfig(config worldBossScheduleConfig) error {
	if strings.TrimSpace(config.Timezone) == "" || config.Timezone != strings.TrimSpace(config.Timezone) {
		return errors.New("timezone is required and must not contain surrounding whitespace")
	}
	if len(config.Bosses) != 3 {
		return fmt.Errorf("exactly three boss tiers are required, got %d", len(config.Bosses))
	}
	required := map[uint8]bool{55: false, 75: false, 95: false}
	clocks := make(map[string]uint8)
	for _, boss := range config.Bosses {
		if _, ok := required[boss.Level]; !ok {
			return fmt.Errorf("unsupported boss tier %d; required tiers are 55, 75, 95", boss.Level)
		}
		if required[boss.Level] {
			return fmt.Errorf("duplicate boss tier %d", boss.Level)
		}
		required[boss.Level] = true
		if len(boss.Times) == 0 {
			return fmt.Errorf("boss tier %d has no spawn times", boss.Level)
		}
		duration, err := time.ParseDuration(boss.Duration)
		if err != nil || duration <= 0 {
			return fmt.Errorf("boss tier %d has invalid duration %q", boss.Level, boss.Duration)
		}
		for _, clock := range boss.Times {
			parsed, err := time.Parse("15:04", clock)
			if err != nil || parsed.Format("15:04") != clock {
				return fmt.Errorf("boss tier %d has invalid clock %q", boss.Level, clock)
			}
			if previous, exists := clocks[clock]; exists {
				return fmt.Errorf("spawn clock %q is duplicated by tiers %d and %d",
					clock, previous, boss.Level)
			}
			clocks[clock] = boss.Level
		}
	}
	return nil
}

// ValidateWorldBossSchedule is a startup guard. The world-boss calendar is a
// required deployment artifact beside loginprobe.exe and must use the same
// authoritative timezone as the Phase 7 activity schedule.
func ValidateWorldBossSchedule(authoritativeTimezone string) error {
	config, location := loadWorldBossSchedule()
	if processWorldBossSchedule.err != nil {
		return processWorldBossSchedule.err
	}
	authoritativeTimezone = strings.TrimSpace(authoritativeTimezone)
	if authoritativeTimezone == "" {
		return errors.New("world boss schedule: authoritative timezone is required")
	}
	if config.Timezone != authoritativeTimezone {
		return fmt.Errorf("world boss schedule timezone %q does not match authoritative timezone %q",
			config.Timezone, authoritativeTimezone)
	}
	if location == nil || location.String() != authoritativeTimezone {
		return fmt.Errorf("world boss schedule timezone %q did not load authoritatively", authoritativeTimezone)
	}
	return nil
}

func worldBossOccurrence(now time.Time, level uint8) (string, bool) {
	config, location := loadWorldBossSchedule()
	if now.IsZero() || location == nil {
		return "", false
	}
	local := now.In(location)
	var levelStart time.Time
	for _, boss := range config.Bosses {
		if boss.Level != level {
			continue
		}
		duration, err := time.ParseDuration(boss.Duration)
		if err != nil || duration <= 0 {
			continue
		}
		for _, clock := range boss.Times {
			start, err := time.ParseInLocation("2006-01-02 15:04", local.Format("2006-01-02")+" "+clock, location)
			if err == nil && !local.Before(start) && local.Before(start.Add(duration)) {
				levelStart = start
				break
			}
		}
		if !levelStart.IsZero() {
			break
		}
	}
	if levelStart.IsZero() {
		return "", false
	}
	// Tiers in one event spawn a few minutes apart (55/75/95), while the
	// activity director owns one occurrence keyed by the first spawn time.
	occurrenceStart := levelStart
	for _, boss := range config.Bosses {
		for _, clock := range boss.Times {
			start, err := time.ParseInLocation("2006-01-02 15:04",
				local.Format("2006-01-02")+" "+clock, location)
			if err == nil && !start.After(levelStart) && levelStart.Sub(start) <= 10*time.Minute &&
				start.Before(occurrenceStart) {
				occurrenceStart = start
			}
		}
	}
	return string(gsactivity.ActivityWorldBoss) + ":" + occurrenceStart.Format("20060102:15-04"), true
}

func worldBossTierKeyForWindow(window gsactivity.Window) (worldBossTierKey, bool) {
	key := worldBossTierKey{Occurrence: window.OccurrenceID,
		ScheduleRevision: window.ScheduleRevision}
	return key, key.Occurrence != "" && key.ScheduleRevision != 0
}

func processWorldBossOpenLevels(window gsactivity.Window) ([]uint8, bool) {
	key, valid := worldBossTierKeyForWindow(window)
	if !valid {
		return nil, false
	}
	processWorldBossTiers.Lock()
	state, found := processWorldBossTiers.items[key]
	processWorldBossTiers.Unlock()
	if !found || state.ObservedAt.IsZero() {
		return nil, false
	}
	return append([]uint8(nil), state.Levels...), true
}

func claimProcessWorldBossTierQuery(window gsactivity.Window, now time.Time) (time.Time, bool) {
	key, valid := worldBossTierKeyForWindow(window)
	if !valid || now.IsZero() {
		return time.Time{}, false
	}
	processWorldBossTiers.Lock()
	defer processWorldBossTiers.Unlock()
	state := processWorldBossTiers.items[key]
	if !state.ObservedAt.IsZero() || !state.QueriedAt.IsZero() &&
		now.Sub(state.QueriedAt) < worldBossQueryTimeout {
		return time.Time{}, false
	}
	state.QueriedAt = now
	processWorldBossTiers.items[key] = state
	return now, true
}

func processWorldBossTierQueryDue(window gsactivity.Window, now time.Time) bool {
	key, valid := worldBossTierKeyForWindow(window)
	if !valid || now.IsZero() {
		return false
	}
	processWorldBossTiers.Lock()
	state := processWorldBossTiers.items[key]
	processWorldBossTiers.Unlock()
	return state.ObservedAt.IsZero() && (state.QueriedAt.IsZero() ||
		now.Sub(state.QueriedAt) >= worldBossQueryTimeout)
}

func releaseProcessWorldBossTierQuery(window gsactivity.Window, claimedAt time.Time) {
	key, valid := worldBossTierKeyForWindow(window)
	if !valid || claimedAt.IsZero() {
		return
	}
	processWorldBossTiers.Lock()
	state := processWorldBossTiers.items[key]
	if state.ObservedAt.IsZero() && state.QueriedAt.Equal(claimedAt) {
		state.QueriedAt = time.Time{}
		processWorldBossTiers.items[key] = state
	}
	processWorldBossTiers.Unlock()
}

func observeProcessWorldBossTiers(callback gsscript.WorldBossCallback, now time.Time) {
	key := worldBossTierKey{Occurrence: callback.Occurrence,
		ScheduleRevision: callback.ScheduleRevision}
	if key.Occurrence == "" || key.ScheduleRevision == 0 || now.IsZero() {
		return
	}
	levels := make([]uint8, 0, 3)
	if callback.Open55 {
		levels = append(levels, 55)
	}
	if callback.Open75 {
		levels = append(levels, 75)
	}
	if callback.Open95 {
		levels = append(levels, 95)
	}
	processWorldBossTiers.Lock()
	state := processWorldBossTiers.items[key]
	if state.ObservedAt.IsZero() || callback.Revision >= state.Revision {
		state.Levels = levels
		state.Revision = callback.Revision
		state.ObservedAt = now
		state.QueriedAt = time.Time{}
		processWorldBossTiers.items[key] = state
	}
	processWorldBossTiers.Unlock()
}

func worldBossLevelsForWindow(window gsactivity.Window, openLevels []uint8) []uint8 {
	config, location := loadWorldBossSchedule()
	parts := strings.Split(window.OccurrenceID, ":")
	if location == nil || len(parts) != 3 || parts[0] != string(gsactivity.ActivityWorldBoss) {
		return nil
	}
	activityStart, err := time.ParseInLocation("20060102 15-04",
		parts[1]+" "+parts[2], location)
	if err != nil {
		return nil
	}
	activityEnd := window.EndAt
	if activityEnd.IsZero() {
		return nil
	}
	open := make(map[uint8]bool, len(openLevels))
	for _, level := range openLevels {
		open[level] = true
	}
	seen := make(map[uint8]bool, len(openLevels))
	levels := make([]uint8, 0, len(openLevels))
	for _, boss := range config.Bosses {
		if !open[boss.Level] || seen[boss.Level] {
			continue
		}
		for _, clock := range boss.Times {
			spawnAt, parseErr := time.ParseInLocation("20060102 15:04",
				parts[1]+" "+clock, location)
			if parseErr == nil && !spawnAt.Before(activityStart) && spawnAt.Before(activityEnd) {
				seen[boss.Level] = true
				levels = append(levels, boss.Level)
				break
			}
		}
	}
	sort.Slice(levels, func(i, j int) bool { return levels[i] < levels[j] })
	return levels
}

func writeWorldBossLedger(notice worldBossNotice) {
	if notice.ObservedAt.IsZero() || notice.Occurrence == "" || notice.Status == "" ||
		notice.Level == 0 || notice.TemplateID == 0 || notice.MapID == 0 ||
		notice.Status != worldBossAnnounced && (notice.X == 0 || notice.Y == 0) {
		return
	}
	day := worldBossLedgerDay(notice.ObservedAt)
	key := strings.Join([]string{notice.Occurrence, notice.Status, strconv.Itoa(int(notice.Level)),
		normalizeWorldBossText(notice.Name), strconv.Itoa(int(notice.MapID)),
		strconv.FormatInt(int64(notice.X), 10), strconv.FormatInt(int64(notice.Y), 10)}, "|")
	processWorldBossLedger.Lock()
	defer processWorldBossLedger.Unlock()
	if _, exists := processWorldBossLedger.written[key]; exists {
		return
	}
	var row bytes.Buffer
	w := csv.NewWriter(&row)
	w.Comma = '\t'
	if err := w.Write([]string{day, notice.Occurrence, notice.Status, notice.ObservedAt.Format(time.RFC3339),
		strconv.Itoa(int(notice.Level)), notice.Element, notice.Name,
		strconv.Itoa(int(notice.TemplateID)), notice.MapName,
		strconv.FormatInt(int64(notice.MapID), 10), strconv.FormatInt(int64(notice.X), 10),
		strconv.FormatInt(int64(notice.Y), 10)}); err != nil {
		return
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return
	}
	f, err := os.OpenFile(worldBossLedgerPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	// One Write call keeps concurrent bot processes from interleaving partial
	// TSV fields. Cross-process duplicate rows remain harmless and are filtered
	// by the occurrence/status key on read.
	data := row.Bytes()
	if written, err := f.Write(data); err == nil && written == len(data) {
		processWorldBossLedger.written[key] = struct{}{}
	}
}

func readWorldBossLedger(now time.Time, occurrence, name, mapName string, level uint8) (worldBossNotice, bool) {
	f, err := os.Open(worldBossLedgerPath())
	if err != nil {
		return worldBossNotice{}, false
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.Comma = '\t'
	r.FieldsPerRecord = -1
	var latest worldBossNotice
	for {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || len(row) != 12 || row[0] != worldBossLedgerDay(now) || row[1] != occurrence {
			continue
		}
		at, e1 := time.Parse(time.RFC3339, row[3])
		storedLevel, e2 := strconv.ParseUint(row[4], 10, 8)
		templateID, e3 := strconv.ParseUint(row[7], 10, 16)
		mapID, e4 := strconv.ParseInt(row[9], 10, 32)
		x, e5 := strconv.ParseInt(row[10], 10, 32)
		y, e6 := strconv.ParseInt(row[11], 10, 32)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || e6 != nil ||
			uint8(storedLevel) != level || normalizeWorldBossText(row[6]) != normalizeWorldBossText(name) ||
			mapName != "" && normalizeWorldBossText(row[8]) != normalizeWorldBossText(mapName) {
			continue
		}
		status := row[2]
		statusRank := worldBossStatusRank(status)
		latestRank := worldBossStatusRank(latest.Status)
		if statusRank == 0 {
			continue
		}
		// DEFEATED is terminal. EXHAUSTED is only a provisional negative scan:
		// a later authoritative DISCOVERED row must be allowed to reopen it.
		newer := latest.ObservedAt.IsZero() ||
			status == worldBossDefeated && latest.Status != worldBossDefeated ||
			latest.Status != worldBossDefeated && status != worldBossAnnounced &&
				(at.After(latest.ObservedAt) || at.Equal(latest.ObservedAt) && statusRank > latestRank) ||
			status == worldBossAnnounced && latest.Status == worldBossAnnounced &&
				at.After(latest.ObservedAt) ||
			status == worldBossDefeated && latest.Status == worldBossDefeated &&
				at.After(latest.ObservedAt)
		if newer {
			latest = worldBossNotice{Name: row[6], MapName: row[8], Element: row[5],
				Occurrence: row[1], Status: status,
				Level: uint8(storedLevel), TemplateID: uint16(templateID), MapID: int32(mapID),
				X: int32(x), Y: int32(y), ObservedAt: at}
		}
	}
	return latest, !latest.ObservedAt.IsZero()
}

// [FIX_TONGKIM_BOSS_DOOR 2026-09-07] worldBossOccurrenceSettled trả lời một câu
// DUY NHẤT: "lượt boss này còn việc để làm không".
//
// Vì sao phải có: cổng bàn giao boss → Tống Kim
// (activityReadinessWaitsForWorldBoss) hỏi retainedActivityWindow, mà hàm đó chỉ
// xét ĐỒNG HỒ — cửa sổ boss giữ tới EndAt kể cả khi cả sáu con boss đã chết từ
// lâu. Hạm đội vì thế đứng không cho hết cửa sổ rồi mới về báo danh Tống Kim.
// Yêu cầu vận hành: hết boss là gom quân đi báo danh ngay, không đợi.
//
// Sổ boss (world-boss.tsv) ĐÃ có sẵn tín hiệu ấy và mọi bot đều đọc chung —
// readWorldBossLedger dùng nó để không cử người tới một con boss đã bị hạ. Chỗ
// này chỉ tổng hợp lên mức CẢ LƯỢT thay vì từng con.
//
// EXHAUSTED cũng tính là xong, khác với readWorldBossLedger. Ở đó EXHAUSTED là
// phủ định TẠM (quét không thấy, một dòng DISCOVERED sau có quyền mở lại), nên
// không được coi là chung cuộc khi đang chọn mục tiêu. Ở đây câu hỏi khác:
// "còn lý do nào để GIỮ hạm đội lại không". Một con boss quét mãi không ra thì
// giữ người lại cũng không đánh được nó, mà cái mất là cả lượt Tống Kim. Cổng
// này được xét lại mỗi nhịp chứ không chốt, nên một dòng DISCOVERED tới sau vẫn
// đóng cổng lại được.
//
// known=false nghĩa là "chưa biết" (không có dòng nào của lượt này) — nơi gọi
// phải giữ nguyên hành vi cũ, không được coi là đã xong.
func worldBossOccurrenceSettled(now time.Time, occurrence string) (settled, known bool) {
	if occurrence == "" || now.IsZero() {
		return false, false
	}
	day := worldBossLedgerDay(now)
	if day == "" {
		return false, false
	}
	// Nhịp readiness chạy dày và có tới vài trăm bot trong một tiến trình; đọc
	// thẳng tệp mỗi lần là vài trăm lượt mở/parse mỗi giây cho cùng một câu trả
	// lời. Đệm theo ĐỒNG HỒ MÁY (không phải đồng hồ server) để một cú nhảy đồng
	// hồ server không làm đệm dính.
	readAt := time.Now()
	processWorldBossSettled.Lock()
	defer processWorldBossSettled.Unlock()
	if processWorldBossSettled.occurrence == occurrence && processWorldBossSettled.day == day &&
		!processWorldBossSettled.readAt.IsZero() &&
		readAt.Sub(processWorldBossSettled.readAt) < worldBossSettledCacheTTL {
		return processWorldBossSettled.settled, processWorldBossSettled.known
	}
	settled, known = scanWorldBossOccurrenceLedger(day, occurrence)
	processWorldBossSettled.occurrence, processWorldBossSettled.day = occurrence, day
	processWorldBossSettled.settled, processWorldBossSettled.known = settled, known
	processWorldBossSettled.readAt = readAt
	return settled, known
}

// scanWorldBossOccurrenceLedger gom sổ boss theo TỪNG CON, lấy trạng thái mới
// nhất của mỗi con, rồi kết luận cho cả lượt.
func scanWorldBossOccurrenceLedger(day, occurrence string) (settled, known bool) {
	file, err := os.Open(worldBossLedgerPath())
	if err != nil {
		return false, false
	}
	defer file.Close()
	reader := csv.NewReader(file)
	reader.Comma = '	'
	reader.FieldsPerRecord = -1
	terminalRank := worldBossStatusRank(worldBossDefeated)
	settledRank := worldBossStatusRank(worldBossExhausted)
	bestRank := make(map[string]int)
	bestAt := make(map[string]time.Time)
	for {
		row, readErr := reader.Read()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil || len(row) != 12 || row[0] != day || row[1] != occurrence {
			continue
		}
		rank := worldBossStatusRank(row[2])
		if rank == 0 {
			continue
		}
		at, parseErr := time.Parse(time.RFC3339, row[3])
		if parseErr != nil {
			continue
		}
		key := normalizeWorldBossText(row[6])
		if key == "" {
			continue
		}
		current, seen := bestRank[key]
		switch {
		case !seen, rank == terminalRank:
			// Chưa thấy con này, hoặc dòng này là chung cuộc: nhận.
		case current == terminalRank:
			// Đã chung cuộc rồi thì không hạ xuống nữa.
			continue
		case at.After(bestAt[key]), at.Equal(bestAt[key]) && rank > current:
			// Dòng mới hơn, hoặc cùng mốc nhưng trạng thái tiến xa hơn.
		default:
			continue
		}
		bestRank[key], bestAt[key] = rank, at
	}
	if len(bestRank) == 0 {
		return false, false
	}
	for _, rank := range bestRank {
		if rank < settledRank {
			return false, true
		}
	}
	return true, true
}

func worldBossLedgerDay(at time.Time) string {
	_, location := loadWorldBossSchedule()
	if location == nil {
		return ""
	}
	return at.In(location).Format("2006-01-02")
}

func worldBossStatusRank(status string) int {
	switch status {
	case worldBossAnnounced:
		return 1
	case worldBossDiscovered:
		return 2
	case worldBossExhausted:
		return 3
	case worldBossDefeated:
		return 4
	default:
		return 0
	}
}

func worldBossElement(name string) string {
	switch normalizeWorldBossText(name) {
	case normalizeWorldBossText("NHU TIỂU THÚY"), normalizeWorldBossText("THẦN THƯƠNG PHƯƠNG VÃN"), normalizeWorldBossText("THÁC BẠC SƠN UYÊN"):
		return "KIM"
	case normalizeWorldBossText("TRƯƠNG THIỆN ĐỨC"), normalizeWorldBossText("TRIỆU ỨNG TIÊN"), normalizeWorldBossText("VÂN TUYẾT SƠN"):
		return "MỘC"
	case normalizeWorldBossText("GIẢ DẬT SƠN"), normalizeWorldBossText("HƯƠNG NGỌC TIÊN"), normalizeWorldBossText("DƯƠNG LIỄU"):
		return "THỦY"
	case normalizeWorldBossText("Ô SƠN THÀNH"), normalizeWorldBossText("MAN TĂNG BẤT GIỚI HÒA THƯỢNG"), normalizeWorldBossText("VẠN LÃO ĐIÊN"):
		return "HỎA"
	case normalizeWorldBossText("TRẦN VÔ MỆNH"), normalizeWorldBossText("NAM QUÁCH NHO"), normalizeWorldBossText("CAO SĨ HIỀN"), normalizeWorldBossText("HINH BỘ ĐẦU"):
		return "THỔ"
	default:
		return ""
	}
}

var processWorldBossNotices = struct {
	sync.RWMutex
	items map[string]worldBossNotice
}{items: make(map[string]worldBossNotice)}

var processWorldBossTest = struct {
	sync.RWMutex
	active     bool
	spawn      worldBossSpawn
	generation uint64
	startedAt  time.Time
}{}

func StartWorldBossTestTruongThienDuc() {
	for _, spawn := range worldBossCatalog {
		if spawn.Name == "TRƯƠNG THIỆN ĐỨC" && spawn.MapID == 114 {
			processWorldBossTest.Lock()
			processWorldBossTest.generation++
			processWorldBossTest.active, processWorldBossTest.spawn = true, spawn
			processWorldBossTest.startedAt = time.Now()
			processWorldBossTest.Unlock()
			return
		}
	}
}

func worldBossTestSpawn(now time.Time) (worldBossSpawn, uint64, bool) {
	processWorldBossTest.Lock()
	defer processWorldBossTest.Unlock()
	if processWorldBossTest.active && !processWorldBossTest.startedAt.IsZero() &&
		now.Sub(processWorldBossTest.startedAt) >= 15*time.Minute {
		processWorldBossTest.active = false
	}
	return processWorldBossTest.spawn, processWorldBossTest.generation, processWorldBossTest.active
}

type WorldBossController struct {
	bot *Bot

	spawn          worldBossSpawn
	candidates     []worldBossSpawn
	candidate      int
	probe          int
	observedAt     time.Time
	occurrence     string
	foundNpcID     uint32
	travelling     bool
	testDone       uint64
	retainedWindow gsactivity.Window
	queryWindow    gsactivity.Window
	querySentAt    time.Time
	queryWaiting   bool
	queryDeadline  time.Time
	exhaustedAt    time.Time
	exactKnown     bool
	missingSince   time.Time
	// bossPKModeSentAt là mốc gửi lệnh đổi chế độ PK gần nhất trên bãi boss.
	// Xem ensureBossPKMode.
	bossPKModeSentAt time.Time
	// bossPKModeAttempts đếm số lần đã xin đổi chế độ trên BẢN ĐỒ hiện tại, và
	// bossPKModeMapID là bản đồ mà bộ đếm ấy thuộc về. Xem ensureBossPKMode.
	bossPKModeAttempts int
	bossPKModeMapID    int32
	// [FIX_BOSS_FIGHT_MODE 2026-09-04] Cùng bộ máy, cho việc BẬT CỜ CHIẾN ĐẤU.
	// Đặt lại theo bossPKModeMapID (đổi bản đồ), không theo đồng hồ.
	// Xem ensureBossFightMode.
	bossFightModeAttempts int
	bossFightModeSentAt   time.Time

	// [FIX_TONGKIM_BOSS_DOOR 2026-09-07] Lượt boss đã ghi log "thả sớm để đi báo
	// danh Tống Kim". Ghi ĐÚNG MỘT LẦN cho mỗi lượt: cổng bàn giao được hỏi ở
	// mọi nhịp readiness, ghi vô điều kiện là vài trăm dòng mỗi giây.
	handoffReleasedFor string

	// provisional đánh dấu rằng chỗ đứng hiện tại đến từ CATALOG chứ không từ
	// thông báo spawn của server. Nó chỉ đủ để ĐI TRƯỚC, không đủ để kết luận
	// đã tới nơi hay để mở nhánh đánh. Một thông báo thật luôn ghi đè nó, nên
	// observedAt cố ý để rỗng: selectNotice không được đi vào nhánh trả lời
	// sớm khi lựa chọn mới chỉ là tạm.
	provisional bool
}

func NewWorldBossController(bot *Bot) *WorldBossController { return &WorldBossController{bot: bot} }

func (c *WorldBossController) HandleScriptCallback(event gsscript.CallbackEvent,
	now time.Time) bool {
	if c == nil {
		return false
	}
	callback, matched, err := gsscript.ParseWorldBossCallback(event)
	if !matched {
		return false
	}
	if err != nil {
		c.event("WORLD_BOSS_CALLBACK_REJECTED", "error", err.Error())
		return true
	}
	window, selected := c.botWorldBossWindow()
	if !selected || callback.Occurrence != window.OccurrenceID ||
		callback.ScheduleRevision != window.ScheduleRevision {
		c.event("WORLD_BOSS_CALLBACK_IGNORED", "reason", "occurrence_mismatch",
			"occurrence_id", callback.Occurrence)
		return true
	}
	observeProcessWorldBossTiers(callback, now)
	c.queryWaiting = false
	c.queryDeadline = time.Time{}
	c.queryWindow = window
	c.event("WORLD_BOSS_TIERS", "occurrence_id", callback.Occurrence,
		"schedule_revision", callback.ScheduleRevision, "open55", callback.Open55,
		"open75", callback.Open75, "open95", callback.Open95,
		"revision", callback.Revision, "reason", callback.Reason)
	return true
}

func (c *WorldBossController) event(name string, fields ...any) {
	if c != nil && c.bot != nil && c.bot.log != nil {
		c.bot.log.Event(name, fields...)
	}
}

func (c *WorldBossController) botWorldBossWindow() (gsactivity.Window, bool) {
	if c == nil || c.bot == nil {
		return gsactivity.Window{}, false
	}
	if window, ok := c.bot.selectedActivityWindow(gsactivity.ActivityWorldBoss); ok {
		return window, true
	}
	if c.retainedWindow.Activity == gsactivity.ActivityWorldBoss &&
		c.retainedWindow.Validate() == nil {
		return c.retainedWindow, true
	}
	if !c.queryWindow.EndAt.IsZero() && c.queryWindow.Activity == gsactivity.ActivityWorldBoss {
		return c.queryWindow, true
	}
	return gsactivity.Window{}, false
}

func sameWorldBossWindow(left, right gsactivity.Window) bool {
	return left.Activity == gsactivity.ActivityWorldBoss &&
		right.Activity == gsactivity.ActivityWorldBoss &&
		left.OccurrenceID == right.OccurrenceID &&
		left.ScheduleRevision == right.ScheduleRevision
}

// A READY World Boss occurrence has no native per-role run binding. Retain its
// exact configured window locally so a higher-priority overlapping drain may
// be evaluated without taking movement/combat ownership before EndAt.
func (c *WorldBossController) retainAcceptedWindow(window gsactivity.Window) {
	if c == nil || window.Activity != gsactivity.ActivityWorldBoss || window.Validate() != nil {
		return
	}
	c.retainedWindow = window
}

func (c *WorldBossController) retainedActivityWindow(serverNow time.Time) (gsactivity.Window, bool) {
	if c == nil || c.retainedWindow.Activity != gsactivity.ActivityWorldBoss ||
		c.retainedWindow.Validate() != nil {
		return gsactivity.Window{}, false
	}
	// Clock uncertainty must not release an already accepted occurrence. The
	// authoritative clock will prove expiry on a later tick.
	if serverNow.IsZero() {
		return c.retainedWindow, true
	}
	if serverNow.Before(c.retainedWindow.ReserveAt) ||
		!serverNow.Before(c.retainedWindow.EndAt) {
		return gsactivity.Window{}, false
	}
	return c.retainedWindow, true
}

func (c *WorldBossController) retainedActivityWindowAt(localNow time.Time) (gsactivity.Window, bool) {
	if c == nil || c.bot == nil {
		return gsactivity.Window{}, false
	}
	serverNow, reason := c.bot.authoritativeActivityServerNow(localNow)
	if reason != "" {
		serverNow = time.Time{}
	}
	return c.retainedActivityWindow(serverNow)
}

// noteHandoffReleased ghi lại việc cổng bàn giao boss → Tống Kim đã mở SỚM vì
// hết boss, chứ không phải vì hết cửa sổ. Đây là bằng chứng để đo: không có dòng
// này thì không phân biệt được "thả sớm" với "chờ tới hết giờ như cũ".
func (c *WorldBossController) noteHandoffReleased(bossOccurrence, tongKimOccurrence string,
	serverNow time.Time) {
	if c == nil || c.bot == nil || c.bot.log == nil || bossOccurrence == "" ||
		c.handoffReleasedFor == bossOccurrence {
		return
	}
	c.handoffReleasedFor = bossOccurrence
	remaining := int64(0)
	if window, retained := c.retainedActivityWindow(serverNow); retained {
		remaining = int64(window.EndAt.Sub(serverNow).Seconds())
	}
	c.bot.log.Event("WORLD_BOSS_HANDOFF_RELEASED",
		"boss_occurrence", bossOccurrence, "tong_kim_occurrence", tongKimOccurrence,
		"reason", "world_boss_occurrence_settled",
		"window_remaining_seconds", remaining, "outbound", false)
}

func (c *WorldBossController) releaseRetainedWindow(window gsactivity.Window) {
	if c != nil && sameWorldBossWindow(c.retainedWindow, window) {
		c.retainedWindow = gsactivity.Window{}
	}
}

func normalizeWorldBossText(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var out strings.Builder
	space := false
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out.WriteRune(r)
			space = false
		} else if !space {
			out.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(out.String())
}

func worldBossAnnouncement(message gschat.Message, now time.Time) (worldBossNotice, bool) {
	// MsgToGlobal is relayed through GC, then the legacy GS repackages it as the
	// server-only GM channel. nSrcPlayerId is uninitialized on that old packet,
	// so authenticate it with the channel and the localized system sender.
	if message.Channel != gschat.ChannelGM || gschat.Normalize(message.Sender) != "thong bao" {
		return worldBossNotice{}, false
	}
	text := normalizeWorldBossText(message.Text)
	if !strings.Contains(text, "xuat hien") && !strings.Contains(text, "xuất hiện") {
		return worldBossNotice{}, false
	}
	for _, spawn := range worldBossCatalog {
		if !worldBossNameMentioned(text, spawn.Name) {
			continue
		}
		mapName := ""
		for _, candidate := range worldBossCatalog {
			if candidate.Name == spawn.Name && strings.Contains(text, normalizeWorldBossText(candidate.MapName)) {
				mapName = candidate.MapName
				break
			}
		}
		for _, candidate := range worldBossCatalog {
			if candidate.Name == spawn.Name && candidate.MapName == mapName {
				occurrence, active := worldBossOccurrence(now, candidate.Level)
				if !active {
					return worldBossNotice{}, false
				}
				return worldBossNotice{Name: spawn.Name, MapName: mapName,
					Element: worldBossElement(spawn.Name), Occurrence: occurrence,
					Level: candidate.Level, TemplateID: candidate.TemplateID,
					MapID: candidate.MapID, ObservedAt: now}, true
			}
		}
		occurrence, active := worldBossOccurrence(now, spawn.Level)
		if !active {
			return worldBossNotice{}, false
		}
		return worldBossNotice{Name: spawn.Name, MapName: mapName,
			Element: worldBossElement(spawn.Name), Occurrence: occurrence,
			Level: spawn.Level, TemplateID: spawn.TemplateID, ObservedAt: now}, true
	}
	return worldBossNotice{}, false
}

func worldBossNameMentioned(text, catalogName string) bool {
	aliases := []string{catalogName}
	switch catalogName {
	case "THÁC BẠC SƠN UYÊN":
		aliases = append(aliases, "THÁC BẠT SƠN UYÊN")
	case "HINH BỘ ĐẦU":
		aliases = append(aliases, "HÌNH BỔ ĐẦU", "HÌNH BỘ ĐẦU")
	case "Ô SƠN THÀNH":
		aliases = append(aliases, "Ô SƠN THANH")
	}
	for _, alias := range aliases {
		if strings.Contains(text, normalizeWorldBossText(alias)) {
			return true
		}
	}
	return false
}

func observeProcessWorldBossNotice(notice worldBossNotice) {
	processWorldBossNotices.Lock()
	processWorldBossNotices.items[normalizeWorldBossText(notice.Name)] = notice
	processWorldBossNotices.Unlock()
}

func (c *WorldBossController) HandleChat(packetMessage gschat.Message, now time.Time) bool {
	notice, ok := worldBossAnnouncement(packetMessage, now)
	if !ok {
		return false
	}
	if c != nil {
		if window, selected := c.botWorldBossWindow(); selected {
			if notice.Occurrence == "" || notice.Occurrence != window.OccurrenceID {
				c.event("WORLD_BOSS_ANNOUNCEMENT_IGNORED", "reason", "occurrence_mismatch",
					"notice_occurrence", notice.Occurrence, "window_occurrence", window.OccurrenceID)
				return true
			}
		}
	}
	observeProcessWorldBossNotice(notice)
	notice.Status = worldBossAnnounced
	writeWorldBossLedger(notice)
	if c != nil && c.bot != nil && c.bot.log != nil {
		c.bot.log.Event("WORLD_BOSS_ANNOUNCED", "boss", notice.Name, "map", notice.MapName, "outbound", false)
	}
	return true
}

func (c *WorldBossController) register() error {
	if c == nil || c.bot == nil || c.bot.scheduler == nil || !c.bot.config.Phase7WorldBossEnabled {
		return nil
	}
	for _, id := range []TaskID{TaskIDFutureBossCreateTeam, TaskIDFutureBossGather, TaskIDFutureBossFight} {
		def, ok := FutureTaskDefinition(id)
		if !ok {
			continue
		}
		def.Dependencies = nil
		def.Priority += 180
		def.EventConflictPolicy = EventConflictAllow
		def.RequiredActivityType = ActivityNone
		def.RecheckInterval = time.Second
		def.RecheckSnapshots = []SnapshotKind{SnapshotEvent}
		id := id
		if err := c.bot.scheduler.Register(TaskRegistration{Definition: def,
			Reconcile: func(ctx TaskContext) TaskEvaluation { return c.reconcile(id, ctx) },
			Step:      func(ctx TaskStepContext) TaskStepResult { return c.step(id, ctx) }}); err != nil {
			return err
		}
	}
	return nil
}

// selectCatalogTravelTarget chọn TẠM một chỗ đứng từ catalog để đi trước, khi
// cửa sổ hoạt động đã tới mốc giữ chỗ mà thông báo spawn thì chưa có.
//
// Vì sao phải có: activity-schedule.json khai `travel: 5m` cho mốc 19:30, tức
// ReserveAt = 19:25 và năm phút đó SINH RA để đi tới boss. Nhưng nhánh
// FUTURE_BOSS_GATHER cũ đòi selectNotice() — mà thông báo spawn chỉ tới lúc
// boss thật sự xuất hiện. Hệ quả đo được trên log 30/08/2026: đúng 19:25:00,
// 291 nhân vật vào PARKED với block_reason=world_boss_spawn_announcement_pending,
// trong khi cổng luyện cấp đã đóng bằng activity_gate_EVENT_RESERVED (615–772
// dòng mỗi phút liên tục tới hết lượt). Từ 19:25 tới 19:30 không một nhân vật
// nào di chuyển: không được luyện cấp, cũng không được đi săn boss. Ngân sách
// travel năm phút bị vứt trắng, và tới 19:30 boss ra thì cả hạm đội mới bắt
// đầu chạy.
//
// Dữ liệu để đi trước LUÔN CÓ SẴN: WORLD_BOSS_TIERS lúc 19:25:00.317 đã ghi
// open55=true open75=true open95=true, và worldBossCatalog có toạ độ spawn của
// từng boss theo cấp. assigned() vốn đã chia cấp boss cho từng bang, nên chỗ
// cần đi là suy ra được mà không cần thông báo nào.
//
// Đây CHỈ là lựa chọn tạm: exactKnown để false, observedAt để rỗng, và
// provisional bật lên. Thông báo thật tới thì selectNotice ghi đè bình thường.
func (c *WorldBossController) selectCatalogTravelTarget(levels []uint8, occurrence string) bool {
	if c == nil || c.bot == nil || occurrence == "" || len(levels) == 0 {
		return false
	}
	// Đã có lựa chọn tạm cho đúng cửa sổ này thì giữ nguyên: đổi đích giữa
	// đường chỉ làm nhân vật chạy vòng.
	if c.provisional && c.occurrence == occurrence && c.spawn.MapID != 0 {
		return true
	}
	level, ok := c.assignedLevel(levels)
	if !ok {
		return false
	}
	var candidates []worldBossSpawn
	for _, spawn := range worldBossCatalog {
		if spawn.Level == level {
			candidates = append(candidates, spawn)
		}
	}
	if len(candidates) == 0 {
		return false
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].MapID != candidates[j].MapID {
			return candidates[i].MapID < candidates[j].MapID
		}
		if candidates[i].X != candidates[j].X {
			return candidates[i].X < candidates[j].X
		}
		return candidates[i].Y < candidates[j].Y
	})
	candidates = c.scoutOrder(candidates)
	c.candidates, c.candidate, c.probe, c.foundNpcID = candidates, 0, 0, 0
	c.spawn, c.occurrence, c.exhaustedAt = candidates[0], occurrence, time.Time{}
	c.observedAt, c.exactKnown, c.missingSince = time.Time{}, false, time.Time{}
	c.provisional = true
	if c.bot.log != nil {
		c.bot.log.Event("WORLD_BOSS_PRETRAVEL_SELECTED", "occurrence_id", occurrence,
			"level", level, "boss", c.spawn.Name, "map", c.spawn.MapName,
			"map_id", c.spawn.MapID, "candidates", len(candidates), "outbound", false)
	}
	return true
}

// assignedLevel trả về cấp boss mà BANG của nhân vật này được giao, dùng đúng
// phép chia của assigned() nhưng không cần một thông báo cụ thể.
func (c *WorldBossController) assignedLevel(openLevels []uint8) (uint8, bool) {
	if c == nil || c.bot == nil || len(openLevels) == 0 {
		return 0, false
	}
	tongName, _, _ := c.roleOrganization()
	if tongName == "" {
		return 0, false
	}
	for index, candidate := range worldBossTongOrder {
		if strings.EqualFold(candidate, tongName) {
			return openLevels[index%len(openLevels)], true
		}
	}
	return 0, false
}

func (c *WorldBossController) selectNotice(now time.Time, levels []uint8, occurrence string) bool {
	if spawn, generation, active := worldBossTestSpawn(now); active && generation != c.testDone {
		c.candidates, c.candidate, c.probe, c.foundNpcID = []worldBossSpawn{spawn}, 0, 0, 0
		c.spawn, c.observedAt, c.occurrence, c.exhaustedAt = spawn, now, "", time.Time{}
		c.exactKnown, c.missingSince = false, time.Time{}
		return true
	}
	if occurrence == "" {
		return false
	}
	if !c.observedAt.IsZero() && c.occurrence != occurrence {
		c.finishSelection(now, "world_boss_occurrence_changed")
	}
	if !c.observedAt.IsZero() && (!c.exhaustedAt.IsZero() ||
		now.Sub(c.observedAt) < worldBossNoticeTTL) {
		if latest, found := readWorldBossLedger(now, c.occurrence, c.spawn.Name,
			"", c.spawn.Level); found {
			switch latest.Status {
			case worldBossDefeated:
				forgetProcessWorldBossNotice(c.spawn.Name)
				c.finishSelection(now, "world_boss_shared_terminal")
				return false
			case worldBossExhausted:
				c.markSelectionExhausted(now, latest.ObservedAt,
					"world_boss_shared_exhausted")
			case worldBossDiscovered:
				if !c.exhaustedAt.IsZero() && !latest.ObservedAt.After(c.exhaustedAt) {
					return true
				}
				exact := worldBossSpawn{Name: latest.Name, Level: latest.Level,
					TemplateID: latest.TemplateID, MapID: latest.MapID, MapName: latest.MapName,
					X: latest.X, Y: latest.Y}
				c.candidates, c.candidate, c.probe = []worldBossSpawn{exact}, 0, 0
				c.spawn, c.observedAt, c.exhaustedAt = exact, latest.ObservedAt, time.Time{}
				c.exactKnown, c.missingSince = true, time.Time{}
			}
		}
		return true
	}
	if !c.observedAt.IsZero() {
		c.clearSelection()
	}
	processWorldBossNotices.RLock()
	notices := make([]worldBossNotice, 0, len(processWorldBossNotices.items))
	for _, notice := range processWorldBossNotices.items {
		notices = append(notices, notice)
	}
	processWorldBossNotices.RUnlock()
	var selected worldBossNotice
	var selectedCandidates []worldBossSpawn
	var sharedExhaustedAt time.Time
	for _, notice := range notices {
		if now.Sub(notice.ObservedAt) > worldBossNoticeTTL ||
			notice.Occurrence != occurrence || !worldBossLevelOpen(levels, notice.Level) {
			continue
		}
		var candidates []worldBossSpawn
		for _, spawn := range worldBossCatalog {
			if spawn.Name == notice.Name &&
				(notice.MapName == "" || spawn.MapName == notice.MapName) {
				candidates = append(candidates, spawn)
			}
		}
		if len(candidates) != 0 && c.assigned(notice, levels) {
			if notice.ObservedAt.After(selected.ObservedAt) {
				sort.SliceStable(candidates, func(i, j int) bool {
					if candidates[i].MapID != candidates[j].MapID {
						return candidates[i].MapID < candidates[j].MapID
					}
					if candidates[i].X != candidates[j].X {
						return candidates[i].X < candidates[j].X
					}
					return candidates[i].Y < candidates[j].Y
				})
				selected = notice
				selectedCandidates = c.scoutOrder(candidates)
			}
		}
	}
	if selected.Name != "" && selected.Occurrence != "" {
		if shared, found := readWorldBossLedger(now, selected.Occurrence, selected.Name,
			"", selected.Level); found {
			if shared.Status == worldBossDefeated {
				forgetProcessWorldBossNotice(selected.Name)
				c.finishSelection(now, "world_boss_shared_terminal")
				return false
			}
			if shared.Status == worldBossExhausted {
				sharedExhaustedAt = shared.ObservedAt
			} else if shared.Status == worldBossDiscovered {
				selected = shared
				exact := worldBossSpawn{Name: shared.Name, Level: shared.Level,
					TemplateID: shared.TemplateID, MapID: shared.MapID, MapName: shared.MapName,
					X: shared.X, Y: shared.Y}
				selectedCandidates = []worldBossSpawn{exact}
				c.exactKnown = true
			}
		}
	}
	if selected.ObservedAt.IsZero() || selected.Occurrence == "" || len(selectedCandidates) == 0 {
		return false
	}
	c.candidates, c.candidate, c.probe, c.foundNpcID = selectedCandidates, 0, 0, 0
	c.spawn, c.observedAt, c.occurrence, c.exhaustedAt = selectedCandidates[0],
		selected.ObservedAt, selected.Occurrence, time.Time{}
	// Bằng chứng thật đã tới: lựa chọn tạm từ catalog hết vai trò.
	c.provisional = false
	if !sharedExhaustedAt.IsZero() {
		c.markSelectionExhausted(now, sharedExhaustedAt, "world_boss_shared_exhausted")
	}
	if !c.exactKnown {
		c.missingSince = time.Time{}
	}
	return true
}

var worldBossTongOrder = [...]string{
	"ThiênMinh",
	"HắcMinh",
	"TrườngVân",
	"XíchDiễm",
	"VânMộng",
	"BắcMạc",
}

func forgetProcessWorldBossNotice(name string) {
	if name == "" {
		return
	}
	processWorldBossNotices.Lock()
	delete(processWorldBossNotices.items, normalizeWorldBossText(name))
	processWorldBossNotices.Unlock()
}

func worldBossLevelOpen(levels []uint8, bossLevel uint8) bool {
	for _, level := range levels {
		if level == bossLevel {
			return true
		}
	}
	return false
}

func (c *WorldBossController) roleOrganization() (tongName, kinName string, teamNumber uint16) {
	if c == nil || c.bot == nil {
		return "", "", 0
	}
	teamNumber = c.bot.config.TeamNumber
	if c.bot.organizer == nil || c.bot.organizer.coordinator == nil ||
		c.bot.organizer.coordinator.Catalog() == nil {
		return "", "", teamNumber
	}
	if role, ok := c.bot.organizer.coordinator.Catalog().Role(c.bot.role); ok {
		return role.TongName, role.KinName, role.TeamNumber
	}
	return "", "", teamNumber
}

func (c *WorldBossController) assigned(notice worldBossNotice, openLevels []uint8) bool {
	if c == nil || c.bot == nil {
		return false
	}
	if len(openLevels) == 0 {
		return false
	}
	tongName, kinName, _ := c.roleOrganization()
	if tongName == "" || c.bot.organizer == nil || c.bot.organizer.coordinator == nil ||
		c.bot.organizer.coordinator.Catalog() == nil {
		return false
	}
	catalog := c.bot.organizer.coordinator.Catalog()
	guildIndex := -1
	for index, candidate := range worldBossTongOrder {
		if strings.EqualFold(candidate, tongName) {
			guildIndex = index
			break
		}
	}
	if guildIndex < 0 {
		return false
	}
	if !worldBossLevelOpen(openLevels, notice.Level) ||
		notice.Level != openLevels[guildIndex%len(openLevels)] {
		return false
	}
	levelGuildRank := 0
	for index := 0; index < guildIndex; index++ {
		if openLevels[index%len(openLevels)] == notice.Level {
			levelGuildRank++
		}
	}
	tong, foundTong := catalog.Tong(tongName)
	if !foundTong || tong == nil || kinName == "" {
		return false
	}
	kinIndex := -1
	for index, name := range tong.KinNames {
		if strings.EqualFold(name, kinName) {
			kinIndex = index
			break
		}
	}
	if kinIndex < 0 {
		return false
	}
	var names []string
	seen := make(map[string]bool)
	for _, row := range worldBossCatalog {
		if row.Level != notice.Level || seen[row.Name] {
			continue
		}
		seen[row.Name] = true
		names = append(names, row.Name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return false
	}
	offset := worldBossOccurrenceOffset(notice.Occurrence, len(names))
	index := (levelGuildRank*len(tong.KinNames) + kinIndex + offset) % len(names)
	return strings.EqualFold(names[index], notice.Name)
}

func worldBossOccurrenceOffset(occurrence string, modulo int) int {
	if modulo <= 0 {
		return 0
	}
	value := uint32(2166136261)
	for index := 0; index < len(occurrence); index++ {
		value ^= uint32(occurrence[index])
		value *= 16777619
	}
	return int(value % uint32(modulo))
}

func (c *WorldBossController) scoutOrder(candidates []worldBossSpawn) []worldBossSpawn {
	if len(candidates) < 2 || c == nil || c.bot == nil || c.bot.organizer == nil ||
		c.bot.organizer.coordinator == nil || c.bot.organizer.coordinator.Catalog() == nil {
		return candidates
	}
	tongName, kinName, teamNumber := c.roleOrganization()
	catalog := c.bot.organizer.coordinator.Catalog()
	var kinTeams []uint16
	for _, number := range catalog.TeamNumbers() {
		team, ok := catalog.Team(number)
		if !ok {
			continue
		}
		leader, ok := catalog.Role(team.LeaderName)
		if ok && strings.EqualFold(leader.TongName, tongName) &&
			strings.EqualFold(leader.KinName, kinName) {
			kinTeams = append(kinTeams, number)
		}
	}
	teamIndex := 0
	for index, number := range kinTeams {
		if number == teamNumber {
			teamIndex = index
			break
		}
	}
	ordered := make([]worldBossSpawn, len(candidates))
	for index := range candidates {
		ordered[index] = candidates[(teamIndex+index)%len(candidates)]
	}
	return ordered
}

func (c *WorldBossController) clearSelection() {
	if c == nil {
		return
	}
	c.spawn = worldBossSpawn{}
	c.candidates = nil
	c.candidate, c.probe, c.foundNpcID = 0, 0, 0
	c.observedAt = time.Time{}
	c.occurrence = ""
	c.exhaustedAt = time.Time{}
	c.exactKnown = false
	c.missingSince = time.Time{}
	c.provisional = false
}

func (c *WorldBossController) markSelectionExhausted(now, observedAt time.Time, reason string) {
	if c == nil || observedAt.IsZero() ||
		(!c.exhaustedAt.IsZero() && !observedAt.After(c.exhaustedAt)) {
		return
	}
	c.exhaustedAt = observedAt
	c.missingSince = time.Time{}
	if c.bot == nil {
		return
	}
	if c.bot.mover != nil {
		c.bot.mover.Stop(now, reason)
	}
	if c.bot.traveler != nil {
		c.bot.traveler.Reset(now, reason)
	}
	c.travelling = false
	targetID := c.foundNpcID
	if targetID == 0 && c.bot.phase6RotationHoldNpcID != 0 && c.bot.world != nil {
		if target, known := c.bot.world.Entity(c.bot.phase6RotationHoldNpcID); known &&
			target.TemplateID == c.spawn.TemplateID {
			targetID = target.ID
		}
	}
	if targetID != 0 && c.bot.phase6PartyMember.PlayerID != 0 {
		gscombat.ProcessPartyCombatRegistry.InvalidateTarget(c.bot.config.TeamNumber,
			c.bot.phase6PartyMember, targetID, now)
	}
	if targetID != 0 && c.bot.phase6RotationHoldNpcID == targetID {
		c.bot.phase6RotationHoldNpcID = 0
		c.bot.phase6RotationHoldSince = time.Time{}
	}
	c.bot.phase6CombatPlanCache = phase6CombatPlanCache{}
	c.foundNpcID = 0
}

func (c *WorldBossController) finishSelection(now time.Time, reason string) {
	if c == nil || c.bot == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	targetID := c.foundNpcID
	if targetID == 0 && c.bot.phase6RotationHoldNpcID != 0 && c.bot.world != nil {
		if target, known := c.bot.world.Entity(c.bot.phase6RotationHoldNpcID); known &&
			target.TemplateID == c.spawn.TemplateID {
			targetID = target.ID
		}
	}
	if targetID != 0 && c.bot.phase6PartyMember.PlayerID != 0 {
		gscombat.ProcessPartyCombatRegistry.InvalidateTarget(c.bot.config.TeamNumber,
			c.bot.phase6PartyMember, targetID, now)
	}
	if c.bot.mover != nil {
		c.bot.mover.Stop(now, reason)
	}
	if c.bot.traveler != nil {
		c.bot.traveler.Reset(now, reason)
	}
	c.travelling = false
	if targetID != 0 && c.bot.phase6RotationHoldNpcID == targetID {
		c.bot.phase6RotationHoldNpcID = 0
		c.bot.phase6RotationHoldSince = time.Time{}
	}
	c.bot.phase6CombatPlanCache = phase6CombatPlanCache{}
	c.foundNpcID = 0
	c.clearSelection()
}

func (c *WorldBossController) reconcile(id TaskID, ctx TaskContext) TaskEvaluation {
	if c == nil || c.bot == nil || !c.bot.config.Phase7WorldBossEnabled {
		return taskNotApplicable("world_boss_disabled")
	}
	snapshot, ok := taskServerSnapshot(ctx.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	_, testGeneration, adminTest := worldBossTestSpawn(ctx.Now)
	adminTest = adminTest && testGeneration != c.testDone
	window, windowKnown := c.botWorldBossWindow()
	activity := snapshot.ActivityState()
	worldBossWindow := snapshot.Event.ActivityType == ActivityWorldBoss &&
		activity.Known && !activity.Normal()
	if !adminTest && !worldBossWindow && windowKnown &&
		sameWorldBossWindow(c.retainedWindow, window) {
		serverNow, reason := c.bot.authoritativeActivityServerNow(ctx.Now)
		if reason != "" {
			serverNow = time.Time{}
		}
		if _, retained := c.retainedActivityWindow(serverNow); retained {
			worldBossWindow = true
		} else if !serverNow.IsZero() {
			c.releaseRetainedWindow(window)
		}
	}
	if !adminTest && !worldBossWindow {
		if !c.observedAt.IsZero() || c.travelling {
			c.finishSelection(ctx.Now, "world_boss_window_inactive")
		}
		if c.queryWaiting {
			releaseProcessWorldBossTierQuery(c.queryWindow, c.querySentAt)
			c.queryWaiting = false
			c.queryDeadline = time.Time{}
		}
		return taskNotApplicable("world_boss_window_inactive")
	}
	if !adminTest && !windowKnown {
		return taskWaitingData("world_boss_window_identity_unknown")
	}
	if !adminTest {
		readiness := c.bot.refreshActivityReadiness(window, time.Time{}, ctx.Now)
		if readiness.Decision == activityReadinessPending {
			// Team formation may continue during drain, but no tier query,
			// movement, or combat starts before the immutable ReserveAt decision.
			if id != TaskIDFutureBossCreateTeam {
				return taskWaitingData("world_boss_readiness_pending:" + readiness.Reason)
			}
		} else if readiness.Decision != activityReadinessReady {
			return taskNotApplicable("world_boss_occurrence_skipped:" + readiness.Reason)
		}
		c.retainAcceptedWindow(window)
		if c.queryWaiting && !c.queryDeadline.IsZero() && !ctx.Now.Before(c.queryDeadline) {
			c.queryWaiting = false
			c.queryDeadline = time.Time{}
			releaseProcessWorldBossTierQuery(window, c.querySentAt)
		}
		openLevels, known := processWorldBossOpenLevels(window)
		if !known {
			if id == TaskIDFutureBossCreateTeam {
				if !c.bot.activityOccurrenceAccepted(window) {
					if snapshot.Organization.Team.InTeam {
						return taskDone(window.OccurrenceID, "world_boss_team_ready_during_drain")
					}
					return taskReadyWithLeases("world_boss_team_pending_during_drain",
						[]LeaseKind{LeaseAction})
				}
				if c.queryWaiting {
					return TaskEvaluation{Status: TaskStatusWaitingReceipt,
						TriggerReason:  "world_boss_tier_query_pending",
						NextEligibleAt: minTime(ctx.Now.Add(worldBossPoll), c.queryDeadline),
						PeriodKey:      window.OccurrenceID, PendingOperation: "world_boss:QUERY",
						Receipt: "QUERY"}
				}
				if processWorldBossTierQueryDue(window, ctx.Now) {
					return TaskEvaluation{Status: TaskStatusReady,
						TriggerReason: "world_boss_tier_query_required",
						PeriodKey:     window.OccurrenceID, Result: "QUERY"}
				}
				return TaskEvaluation{Status: TaskStatusCooldown,
					TriggerReason:  "world_boss_tier_query_in_flight",
					NextEligibleAt: ctx.Now.Add(worldBossPoll), PeriodKey: window.OccurrenceID}
			}
			return taskParked("world_boss_tier_query_pending")
		}
		if len(worldBossLevelsForWindow(window, openLevels)) == 0 {
			return taskNotApplicable("world_boss_no_open_tier_for_occurrence")
		}
	}
	switch id {
	case TaskIDFutureBossCreateTeam:
		// Team formation starts at the calendar drain/reserve gate. It must not
		// wait for the spawn announcement, which only arrives when combat opens.
		if adminTest {
			return taskDone("admin-test", "world_boss_test_no_team_required")
		}
		if snapshot.Organization.Team.InTeam {
			period := snapshot.Event.Window.ID
			if period == "" {
				period = snapshot.Event.PeriodKey + ":world-boss"
			}
			return taskDone(period, "world_boss_team_ready")
		}
		return taskReadyWithLeases("world_boss_team_pending", []LeaseKind{LeaseAction})
	case TaskIDFutureBossGather:
		if adminTest {
			return taskReadyWithLeases("world_boss_test_move_due", []LeaseKind{LeaseMovement})
		}
		levels, _ := processWorldBossOpenLevels(window)
		levels = worldBossLevelsForWindow(window, levels)
		if !c.selectNotice(ctx.Now, levels, window.OccurrenceID) &&
			!c.selectCatalogTravelTarget(levels, window.OccurrenceID) {
			return taskParked("world_boss_spawn_announcement_pending")
		}
		if !c.exhaustedAt.IsZero() {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason:  "world_boss_candidates_exhausted_wait_shared",
				NextEligibleAt: ctx.Now.Add(worldBossPoll), PeriodKey: c.occurrence}
		}
		if entity, visible := c.visibleBoss(); visible && c.teamGathered(snapshot, entity) {
			return taskDone(c.observedAt.Format(time.RFC3339), "world_boss_gathered")
		}
		// CHUYẾN ĐI ĐANG BAY THÌ ĐỪNG ĐÒI ĐI LẠI TỪ ĐẦU.
		//
		// step trả WAITING_RECEIPT kèm PendingOperation "world_boss_travel" và
		// giữ lease MOVEMENT trong suốt hành trình vượt map. Bản cũ ở đây trả
		// READY vô điều kiện, nên mỗi nhịp reconcile lại lật task về READY —
		// hai thước đo cùng một sự việc mà kết luận ngược nhau, đúng công thức
		// livelock.
		//
		// Đo trên log 30/08/2026, sau khi boss ra lúc 19:30: FUTURE_BOSS_GATHER
		// đổi trạng thái 10.400 lần mỗi phút (READY 10.400 / WAITING_RECEIPT
		// 10.406 trong phút 19:30, và 16.415 / 16.721 trong phút 19:32) trên
		// 300 nhân vật — khoảng 35 lần lật mỗi nhân vật mỗi phút — trong khi
		// TASK_STEP_OUTCOME chỉ ghi 4.006 lượt world_boss_travel thật sự chạy.
		// Phần còn lại là reconcile tự lật với chính mình, và mỗi lần lật là
		// một dòng TASK_STATE_CHANGE ghi ra đĩa.
		//
		// [FIX_BOSS_TRAVEL_WAKEUP 2026-09-07] NHƯNG CHỜ DI CHUYỂN PHẢI CÓ NHỊP
		// ĐÁNH THỨC, nếu không chính nó khoá chết cả hạm đội.
		//
		// Bản trên chữa đúng chuyện lật trạng thái, rồi rơi thẳng vào cái bẫy
		// đối xứng: HẠN CHỜ TỰ NẠP LẠI TRƯỚC KHI CÓ AI KỊP ĐỌC NÓ.
		//
		// Cơ chế chính xác, đọc theo thứ tự thật trong một nhịp Tick:
		//
		//	bot.go:2018  scheduler.Reconcile(...)      <- nhánh này chạy ở đây
		//	bot.go:2090  scheduler.RunCombatLane(...)  <- readyTasks(now)
		//	bot.go:2104  scheduler.RunOnePrepared(...) <- readyTasks(now)
		//
		// readyTasks (task_scheduler.go:1373) NHẬN cả WAITING_RECEIPT, nên
		// "không trả READY" tự nó không khoá được gì. Cái khoá là dòng lọc kế
		// bên: `!state.NextEligibleAt.IsZero() && now.Before(state.NextEligibleAt)`.
		//
		// preserveTaskWaitUntilWake (task_scheduler.go:1995) giữ hạn cũ để
		// reconcile chạy mỗi 150 ms không biến hạn cố định thành hạn trượt —
		// nhưng nó CHO PHÉP nạp lại một lần khi hạn đã tới:
		//
		//	if !now.Before(oldState.NextEligibleAt) && evaluation.NextEligibleAt.After(now) {
		//		state.NextEligibleAt = evaluation.NextEligibleAt
		//	}
		//
		// Nhánh cũ luôn trả NextEligibleAt = now + worldBossPoll. Nên đúng cái
		// nhịp mà hạn tới, reconcile — chạy TRƯỚC readyTasks với cùng một `now`
		// — đẩy hạn thêm 500 ms nữa. readyTasks ở cuối nhịp đó không bao giờ
		// nhìn thấy một hạn đã hết. Task bị loại vĩnh viễn khỏi danh sách chạy
		// trong khi vẫn ôm lease MOVEMENT, nên làn đánh cũng câm theo.
		//
		// Dấu vân tay của đúng thế này trong log là steps_since_progress=0 (KHÁC
		// hẳn một task chạy hoài mà không tiến: USE_QIANKUN_TALISMAN cùng phiên
		// ghi steps_since_progress=179).
		//
		// Trả READY với NextEligibleAt RỖNG phá được vòng đó: sameStatus sai nên
		// preserveTaskWaitUntilWake không ghim, hạn về zero, và readyTasks ở cuối
		// CHÍNH nhịp ấy chọn được task. Đây đúng khuôn taskMovementPollingWithLeases
		// mà reconcileMoveRoute của tuyến luyện cấp đang dùng — và đó là lý do
		// tuyến luyện cấp đi được còn chuyến đi boss thì không.
		//
		// Đo trên log 07/09/2026, cả 36 nhân vật:
		//	15:25:05.831  FUTURE_BOSS_GATHER -> WAITING_RECEIPT
		//	              pending_operation=world_boss_travel receipt=TRAVEL
		//	              progress_revision=4
		//	15:38:47      TASK_PROGRESS_SUMMARY status=WAITING_RECEIPT
		//	              task_wake_reason=world_boss_travel_in_flight
		//	              progress_revision=4 last_progress_at=15:25:05.831
		//	              progress_age_ms=821.582 steps_since_progress=0
		//	              lease_hold_duration=13m41.8s active_tasks=1 tracked_tasks=77
		// Tức KHÔNG một bước nào chạy trong 13 phút 41 giây, và cả đồ thị 77 task
		// chỉ còn đúng MỘT task "active" — chính nó, đang ôm lease. Cùng quãng đó:
		// 6.024 dòng PK_IDLE_NO_TARGET mang
		// block_reason=movement_transaction:FUTURE_BOSS_GATHER:world_boss_travel,
		// BOT_STATS giữ nguyên map_id=1 (Vân Trung Trấn — vẫn đứng trong thành,
		// chưa rời đi mét nào) trong khi boss ở map 66, và 0 dòng
		// WORLD_MAP_CHANGED tới map 66 trong cả hai tệp log. Đó là "không thấy
		// bot nào đi săn boss" của người vận hành, và nó cũng nuốt luôn nhịp
		// đánh của các PT đang train.
		//
		// Nhịp đánh thức giữ NGUYÊN tính chống lật: chỉ đúng MỘT lần READI mỗi
		// worldBossPoll (500 ms), thay vì mỗi nhịp Tick.
		if c.travelling && c.bot != nil && c.bot.world != nil &&
			c.bot.world.MapTemplateID() != c.spawn.MapID {
			if ctx.State.Status == TaskStatusWaitingReceipt &&
				!ctx.State.NextEligibleAt.IsZero() && !ctx.Now.Before(ctx.State.NextEligibleAt) {
				return TaskEvaluation{Status: TaskStatusReady,
					TriggerReason: "world_boss_travel_poll_due", PeriodKey: c.occurrence,
					PendingOperation: "world_boss_travel",
					RequiredLeases:   []LeaseKind{LeaseMovement}}
			}
			return TaskEvaluation{Status: TaskStatusWaitingReceipt,
				TriggerReason:  "world_boss_travel_in_flight",
				NextEligibleAt: ctx.Now.Add(worldBossPoll), PeriodKey: c.occurrence,
				PendingOperation: "world_boss_travel", Receipt: "TRAVEL",
				RequiredLeases: []LeaseKind{LeaseMovement}}
		}
		return taskReadyWithLeases("world_boss_gather_due", []LeaseKind{LeaseMovement})
	case TaskIDFutureBossFight:
		if adminTest {
			return taskNotApplicable("world_boss_test_combat_disabled")
		}
		levels, _ := processWorldBossOpenLevels(window)
		levels = worldBossLevelsForWindow(window, levels)
		if !c.selectNotice(ctx.Now, levels, window.OccurrenceID) {
			return taskParked("world_boss_spawn_announcement_pending")
		}
		if !c.exhaustedAt.IsZero() {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason:  "world_boss_candidates_exhausted_wait_shared",
				NextEligibleAt: ctx.Now.Add(worldBossPoll), PeriodKey: c.occurrence}
		}
		if !c.bossVisible() {
			return taskParked("world_boss_not_visible")
		}
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "world_boss_combat_active", NextEligibleAt: ctx.Now.Add(worldBossPoll)}
	}
	return taskNotApplicable("world_boss_unknown_task")
}

func (c *WorldBossController) step(id TaskID, ctx TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(ctx.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "world_boss_snapshot_pending"}
	}
	if result, handled := c.ensureBossPKMode(ctx.Now); handled {
		return result
	}
	window, knownWindow := c.botWorldBossWindow()
	if knownWindow {
		if decision, decided := c.bot.decidedActivityReadiness(window); decided &&
			decision.Decision == activityReadinessSkipped {
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "world_boss_occurrence_skipped:" + decision.Reason}
		}
	}
	if id == TaskIDFutureBossCreateTeam {
		if knownWindow && c.bot.activityOccurrenceAccepted(window) {
			if _, known := processWorldBossOpenLevels(window); !known {
				if c.bot.send == nil {
					return TaskStepResult{Status: TaskStatusParked,
						TriggerReason: "world_boss_tier_query_sender_unavailable"}
				}
				claimedAt, claimed := claimProcessWorldBossTierQuery(window, ctx.Now)
				if !claimed {
					return TaskStepResult{Status: TaskStatusCooldown,
						TriggerReason:  "world_boss_tier_query_in_flight",
						NextEligibleAt: ctx.Now.Add(worldBossPoll)}
				}
				packet, err := gsscript.BuildWorldBossQuery(window.OccurrenceID,
					window.ScheduleRevision)
				if err != nil {
					releaseProcessWorldBossTierQuery(window, claimedAt)
					return TaskStepResult{Status: TaskStatusFailedSafe,
						TriggerReason: "world_boss_tier_query_invalid", BlockReason: err.Error()}
				}
				if err := c.bot.send.Send(packet); err != nil {
					releaseProcessWorldBossTierQuery(window, claimedAt)
					if SendThrottled(err) {
						return TaskStepResult{Status: TaskStatusCooldown,
							TriggerReason:  "world_boss_tier_query_throttled",
							NextEligibleAt: ctx.Now.Add(worldBossPoll)}
					}
					return TaskStepResult{Status: TaskStatusFailedRetryable,
						TriggerReason: "world_boss_tier_query_failed", BlockReason: err.Error(),
						NextEligibleAt: ctx.Now.Add(worldBossPoll)}
				}
				c.queryWindow, c.querySentAt, c.queryWaiting = window, claimedAt, true
				c.queryDeadline = ctx.Now.Add(worldBossQueryTimeout)
				c.event("WORLD_BOSS_QUERY_SENT", "occurrence_id", window.OccurrenceID,
					"schedule_revision", window.ScheduleRevision, "outbound", true)
				return TaskStepResult{Status: TaskStatusWaitingReceipt,
					TriggerReason:  "world_boss_tier_query_sent",
					NextEligibleAt: ctx.Now.Add(worldBossPoll), PeriodKey: window.OccurrenceID,
					PendingOperation: "world_boss:QUERY", Receipt: "QUERY"}
			}
		}
		if c.bot.organizer != nil {
			c.bot.organizer.RequestRallyPriority(true, ctx.Now)
		}
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "world_boss_team_requested",
			NextEligibleAt: ctx.Now.Add(2 * time.Second)}
	}
	if id != TaskIDFutureBossGather {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "world_boss_phase6_combat", NextEligibleAt: ctx.Now.Add(worldBossPoll)}
	}
	if _, generation, test := worldBossTestSpawn(ctx.Now); test && generation != c.testDone {
		if c.bot.world.MapTemplateID() != c.spawn.MapID {
			c.bot.traveler.TickTo(ctx.Now, c.spawn.MapID)
			return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "world_boss_test_travel", NextEligibleAt: ctx.Now.Add(worldBossPoll), PendingOperation: "world_boss_test_travel", RetainLeases: []LeaseKind{LeaseMovement}}
		}
		if snapshot.Character.PositionKnown &&
			phase6DistanceSquared(snapshot.Character.Position, gsworld.Position{X: c.spawn.X, Y: c.spawn.Y}) <= uint64(worldBossArriveRadius*worldBossArriveRadius) {
			if c.bot.mover != nil && c.bot.mover.Busy() {
				c.bot.mover.Stop(ctx.Now, "world_boss_test_parked")
			}
			c.testDone = generation
			c.bot.traveler.Reset(ctx.Now, "world_boss_test_complete")
			return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "world_boss_test_parked",
				Result: "admin_test_complete"}
		}
		return c.moveTo(ctx.Now, mapdata.Point{X: c.spawn.X, Y: c.spawn.Y}, "world_boss_test_move")
	}
	if !knownWindow || !c.bot.activityOccurrenceAccepted(window) {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "world_boss_readiness_not_accepted"}
	}
	if !c.exhaustedAt.IsZero() {
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason:  "world_boss_candidates_exhausted",
			NextEligibleAt: ctx.Now.Add(worldBossPoll)}
	}
	if c.bot.world.MapTemplateID() != c.spawn.MapID {
		c.travelling = true
		c.bot.traveler.TickTo(ctx.Now, c.spawn.MapID)
		return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "world_boss_travel", NextEligibleAt: ctx.Now.Add(worldBossPoll), PendingOperation: "world_boss_travel", RetainLeases: []LeaseKind{LeaseMovement}}
	}
	if c.travelling {
		c.bot.traveler.Reset(ctx.Now, "world_boss_map_reached")
		c.travelling = false
	}
	if entity, found := c.visibleBossState(); found && entity.Dead {
		writeWorldBossLedger(worldBossNotice{Name: c.spawn.Name, MapName: c.spawn.MapName,
			Element: worldBossElement(c.spawn.Name), Occurrence: c.occurrence, Status: worldBossDefeated,
			Level: c.spawn.Level, TemplateID: c.spawn.TemplateID, MapID: c.spawn.MapID,
			X: entity.Position.X, Y: entity.Position.Y, ObservedAt: ctx.Now})
		processWorldBossNotices.Lock()
		delete(processWorldBossNotices.items, normalizeWorldBossText(c.spawn.Name))
		processWorldBossNotices.Unlock()
		c.finishSelection(ctx.Now, "world_boss_defeated")
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "world_boss_defeated"}
	}
	if entity, found := c.visibleBoss(); found {
		c.missingSince = time.Time{}
		c.foundNpcID = entity.ID
		writeWorldBossLedger(worldBossNotice{Name: c.spawn.Name, MapName: c.spawn.MapName,
			Element: worldBossElement(c.spawn.Name), Occurrence: c.occurrence, Status: worldBossDiscovered,
			Level: c.spawn.Level, TemplateID: c.spawn.TemplateID, MapID: c.spawn.MapID,
			X: entity.Position.X, Y: entity.Position.Y, ObservedAt: ctx.Now})
		c.spawn.X, c.spawn.Y = entity.Position.X, entity.Position.Y
		// Feed the authoritative boss identity into the existing Phase 6 target
		// lock so nearby trash mobs cannot steal the first cast after gathering.
		c.bot.phase6RotationHoldNpcID = entity.ID
		c.bot.phase6RotationHoldSince = ctx.Now
		target := c.formationTarget(snapshot, mapdata.Point{X: entity.Position.X, Y: entity.Position.Y})
		return c.moveTo(ctx.Now, target, "world_boss_formation")
	}
	if !c.missingSince.IsZero() {
		deadline := c.missingSince.Add(worldBossMissingGrace)
		if ctx.Now.Before(deadline) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "world_boss_missing_grace", NextEligibleAt: deadline}
		}
		writeWorldBossLedger(worldBossNotice{Name: c.spawn.Name, MapName: c.spawn.MapName,
			Element: worldBossElement(c.spawn.Name), Occurrence: c.occurrence,
			Status: worldBossExhausted, Level: c.spawn.Level, TemplateID: c.spawn.TemplateID,
			MapID: c.spawn.MapID, X: c.spawn.X, Y: c.spawn.Y, ObservedAt: ctx.Now})
		c.markSelectionExhausted(ctx.Now, ctx.Now, "world_boss_candidates_exhausted")
		c.event("WORLD_BOSS_EXHAUSTED", "boss", c.spawn.Name, "occurrence_id", c.occurrence,
			"map_id", c.spawn.MapID, "outbound", false)
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "world_boss_candidates_exhausted"}
	}
	self := snapshot.Character.Position
	target := c.probePoint()
	if phase6DistanceSquared(self, gsworld.Position{X: target.X, Y: target.Y}) <= uint64(worldBossArriveRadius*worldBossArriveRadius) {
		c.probe++
		if c.probe >= len(worldBossProbeOffsets) {
			c.probe = 0
			c.candidate++
			if c.candidate >= len(c.candidates) {
				c.missingSince = ctx.Now
				if c.bot.mover != nil {
					c.bot.mover.Stop(ctx.Now, "world_boss_missing_grace")
				}
				return TaskStepResult{Status: TaskStatusCooldown,
					TriggerReason:  "world_boss_missing_grace",
					NextEligibleAt: ctx.Now.Add(worldBossMissingGrace)}
			}
			c.spawn = c.candidates[c.candidate]
		}
		target = c.probePoint()
	}
	return c.moveTo(ctx.Now, target, "world_boss_search")
}

var worldBossProbeOffsets = []mapdata.Point{
	{X: 0, Y: 0}, {X: 5, Y: 0}, {X: 0, Y: 5}, {X: -5, Y: 0},
	{X: 0, Y: -5}, {X: 5, Y: 5}, {X: -5, Y: 5}, {X: -5, Y: -5}, {X: 5, Y: -5},
}

func (c *WorldBossController) probePoint() mapdata.Point {
	o := worldBossProbeOffsets[c.probe%len(worldBossProbeOffsets)]
	return mapdata.Point{X: c.spawn.X + o.X*mapdata.CellSize, Y: c.spawn.Y + o.Y*mapdata.CellSize}
}

func (c *WorldBossController) visibleBoss() (gsworld.Entity, bool) {
	entity, found := c.visibleBossState()
	return entity, found && !entity.Dead
}

func (c *WorldBossController) visibleBossState() (gsworld.Entity, bool) {
	if c == nil || c.bot == nil || c.bot.world == nil || c.bot.world.MapTemplateID() != c.spawn.MapID {
		return gsworld.Entity{}, false
	}
	self, ok := c.bot.world.Self()
	if !ok {
		return gsworld.Entity{}, false
	}
	for _, entity := range c.bot.world.NearbyEntities(gsworld.NearbyEntityQuery{Anchor: self.Position, Radius: worldBossScanRadius, Limit: gsworld.MaximumNearbyEntityLimit, RequireFullSync: true}) {
		if entity.TemplateID == c.spawn.TemplateID {
			return entity, true
		}
	}
	return gsworld.Entity{}, false
}

func (c *WorldBossController) bossVisible() bool { _, ok := c.visibleBoss(); return ok }

// [FIX_BOSS_TARGET_PRIORITY 2026-09-04] HuntTemplateID trả template id của boss
// đang được săn (bản chọn hiện tại), để bảng xếp hạng mục tiêu ở
// phase6_targeting.go đặt boss đứng ngay sau người chơi khác phe. Chưa có lựa
// chọn nào thì trả 0 (bảng xếp hạng sẽ không phân biệt boss/quái).
func (c *WorldBossController) HuntTemplateID() uint16 {
	if c == nil {
		return 0
	}
	return c.spawn.TemplateID
}

// TravellingToBoss cho biết nhân vật đang TRÊN ĐƯỜNG tới boss và CHƯA tới nơi.
//
// Đây là vế "đi săn boss thì chạy lên toạ độ xong mới đánh nhau". Không có nó,
// hạm đội dừng lại đánh nhau ngay tại cổng bản đồ và không con nào tới chỗ boss.
//
// Đã xảy ra thật, trên Hoàng Lăng Tây Hạ (map 108). Chuỗi nhân quả nằm ở luật
// server, không phải ở bot: map 108 thuộc dải MapChoPhep 100–108 của
// script/map/map.lua nên trong giờ boss server ép nPkModel = BUTCHER và đặt
// nForbidChangePK = 1; 108 lại KHÔNG có trong khối kéo về PK bang nên nó kẹt Đồ
// Sát suốt cả khung giờ; và mọi cửa ra từ hầm (map 219) gọi SetFightState(1).
// Ba điều kiện của fnEnemy — FightMode 1, PK Đồ Sát, khác bang — hội đủ ngay tại
// cổng. Bot đánh nhau ở đó là hành vi ĐÚNG theo luật; thứ phải sửa là cái này.
//
// Vì sao travelling một mình không đủ: cờ đó chỉ nói chuyện ĐỔI MAP. Vừa đặt
// chân lên map boss là nó tắt, trong khi quãng đi trong map — từ cổng tới chỗ
// boss — mới đúng là quãng xảy ra sự cố.
//
// Thấy boss là kết thúc chuyến đi: từ đó formationTarget cầm lái, và dây xích
// đội hình mới là thứ giới hạn chân, không phải một lệnh cấm đánh.
func (c *WorldBossController) TravellingToBoss(snapshot ServerSnapshot) bool {
	if c == nil || c.bot == nil || c.bot.world == nil {
		return false
	}
	if c.spawn.MapID == 0 || c.occurrence == "" {
		return false
	}
	// Đã bỏ cuộc thì không còn chuyến đi nào để bảo vệ. Trạng thái tận cùng
	// không được tiếp tục cấm đánh — xem trang-thai-bo-cuoc-khong-duoc-khoa-tien-do.
	if !c.exhaustedAt.IsZero() {
		return false
	}
	if c.travelling {
		return true
	}
	if c.bot.world.MapTemplateID() != c.spawn.MapID {
		return false
	}
	if c.bossVisible() {
		return false
	}
	if !snapshot.Character.PositionKnown {
		return false
	}
	target := c.probePoint()
	return phase6DistanceSquared(snapshot.Character.Position,
		gsworld.Position{X: target.X, Y: target.Y}) >
		uint64(worldBossArriveRadius*worldBossArriveRadius)
}

func (c *WorldBossController) teamGathered(snapshot ServerSnapshot, boss gsworld.Entity) bool {
	if !snapshot.Organization.Team.InTeam {
		return true
	}
	if !c.bot.phase6TeamGathered(snapshot) || !snapshot.Character.PositionKnown {
		return false
	}
	target := c.formationTarget(snapshot, mapdata.Point{X: boss.Position.X, Y: boss.Position.Y})
	return phase6DistanceSquared(snapshot.Character.Position,
		gsworld.Position{X: target.X, Y: target.Y}) <= uint64(worldBossArriveRadius*worldBossArriveRadius)
}

func (c *WorldBossController) formationTarget(snapshot ServerSnapshot, boss mapdata.Point) mapdata.Point {
	self, _ := c.bot.world.Self()
	leader, known := c.bot.world.EntityByPlayerID(snapshot.Organization.Team.LeaderID)
	if !known || leader.Dead || leader.Reviving || leader.HasVitals && leader.CurrentLife == 0 {
		return boss
	}
	if self.PlayerID == snapshot.Organization.Team.LeaderID {
		return boss
	}
	point := partyFormationPoint(
		mapdata.Point{X: leader.Position.X, Y: leader.Position.Y},
		float64(boss.X-leader.Position.X), float64(boss.Y-leader.Position.Y),
		c.bot.config.TeamPosition, c.bot.config.FollowDistance, c.bot.config.FollowSpacing,
		snapshot.Character.Faction == formationTankerFaction)
	if c.bot.follower != nil {
		point = c.bot.follower.formationPointAtDistance(
			mapdata.Point{X: self.Position.X, Y: self.Position.Y},
			mapdata.Point{X: leader.Position.X, Y: leader.Position.Y},
			mapdata.Point{X: int32(leader.DeltaX), Y: int32(leader.DeltaY)},
			mapdata.Point{X: boss.X - leader.Position.X, Y: boss.Y - leader.Position.Y},
			leader.Moving(), c.bot.config.FollowDistance, snapshot.Character.Faction)
	}
	return point
}

func (c *WorldBossController) moveTo(now time.Time, target mapdata.Point, reason string) TaskStepResult {
	if c.bot.mover.Busy() {
		c.bot.mover.Tick(now)
	} else {
		c.bot.mover.GoTo(now, target, true)
	}
	return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: reason, NextEligibleAt: now.Add(worldBossPoll), PendingOperation: reason, RetainLeases: []LeaseKind{LeaseMovement}}
}

func (c *WorldBossController) OwnsMovement(now time.Time) bool {
	if c == nil {
		return false
	}
	if _, retained := c.retainedActivityWindowAt(now); retained {
		return true
	}
	return !c.observedAt.IsZero() && now.Sub(c.observedAt) < worldBossNoticeTTL
}

// worldBossPKModeRetry giới hạn nhịp gửi lại lệnh đổi chế độ PK trên bãi boss,
// còn worldBossPKModeAttempts giới hạn TỔNG số lần thử trên một bản đồ.
const (
	worldBossPKModeRetry    = 5 * time.Second
	worldBossPKModeAttempts = 3
)

// ensureBossPKMode đưa chế độ PK của bot về PK BANG (StateTong) trên bãi săn
// boss — yêu cầu nghiệp vụ chốt 04/09/2026: 100% bot PK Bang khi săn boss,
// bất kể server giờ boss ép chế độ gì.
//
// Vì sao phải đổi: bãi boss có thể bị script ép sang Đồ Sát, mà Đồ Sát là chế
// độ TỐN THỂ LỰC NHẤT khi chạy. Bảng thuộc tính của server nói thẳng con số —
// $GS\setting\player\ttrib_jx1.txt:
//
//	ExerciseRunSub = 1   (luyện công)
//	FightRunSub    = 1   (PK phe / PK bang)
//	KillRunSub     = 9   (Đồ Sát)
//
// và KNpc::OnRun (gameworld/coregroup/framework/knpc.cpp) chọn đúng ba hằng số
// đó theo GetNormalPKState(): emKPK_STATE_BUTCHER dùng m_nStaminaKillRunSub,
// còn emKPK_STATE_TONG dùng m_nStaminaFightRunSub. Chạy ở Đồ Sát vì thế tốn
// GẤP CHÍN LẦN thể lực mỗi bước, và khi thể lực cạn thì cùng hàm đó rẽ sang
// DoWalk() — nhân vật chuyển từ chạy sang đi bộ giữa lúc đang tranh boss.
//
// PK bang hội vẫn đánh được mọi người khác bang (fnEnemy: nhánh
// emKPK_STATE_TONG trả TRUE cho mọi đối thủ không ở chế độ luyện công), nên
// không mất gì về khả năng giao tranh — chỉ bớt đi cái giá di chuyển.
//
// Dùng lại đúng bộ máy của rallyEnsurePKMode: cùng gói gspk.BuildFlag, cùng
// cách đọc xác nhận qua selfDefense.PKModeConfirmed, cùng nhịp thử lại. Không
// dựng đường gửi gói thứ hai cho cùng một việc.
func (c *WorldBossController) ensureBossPKMode(now time.Time) (TaskStepResult, bool) {
	if c == nil || c.bot == nil || c.bot.send == nil || c.bot.selfDefense == nil {
		return TaskStepResult{}, false
	}
	// [FIX_BOSS_PK_TONG 2026-09-04] Mục tiêu là PK BANG, không phụ thuộc server
	// ép chế độ nào. Điều kiện cũ đòi server ĐÃ ép Đồ Sát
	// (PKModeConfirmed(StateButcher)) mới gửi — sau khi script map luyện bỏ ép
	// Đồ Sát (map/map.lua giờ boss ép TONG, [FIX PK_LUYEN_CONG 2026-09-03]) điều
	// kiện đó KHÔNG BAO GIỜ đúng nữa: bot đứng trên map từ TRƯỚC giờ boss
	// (OnEnter đã chạy ngoài khung) vẫn nằm ở Luyện Công và không bao giờ tự
	// chuyển sang Bang — cả đội đứng nhìn nhau trong giờ boss. Giờ: đã confirmed
	// TONG thì thôi; chưa thì gửi StateTong, dù hiện tại là Đồ Sát hay Luyện
	// Công. Nhánh nào của script mà bật lại nForbidChangePK=1 thì gói bị server
	// nuốt (kplayerpk.cpp:469-470) — trần thử bên dưới tự dừng, và lúc đó phải
	// sửa lua chứ không phải gửi thêm gói.
	// Bộ đếm của CẢ HAI việc (đổi PK, bật cờ chiến đấu) thuộc về BẢN ĐỒ hiện
	// tại. Đặt lại ở đây, TRƯỚC mọi nhánh, để nhánh "đã có TONG" cũng được reset
	// khi bot vừa đổi map.
	mapID := c.bot.world.MapTemplateID()
	if mapID != c.bossPKModeMapID {
		c.bossPKModeMapID = mapID
		c.bossPKModeAttempts = 0
		c.bossPKModeSentAt = time.Time{}
		c.bossFightModeAttempts = 0
		c.bossFightModeSentAt = time.Time{}
	}
	if c.bot.selfDefense.PKModeConfirmed(gspk.StateTong) {
		c.bossPKModeAttempts = 0
		// [FIX_BOSS_FIGHT_MODE 2026-09-04] MẮT XÍCH CÒN THIẾU: có PK Bang mà
		// không có m_FightMode thì bot vẫn KHÔNG đánh được ai và cũng không ai
		// đánh được nó — đúng hiện tượng "cả team đứng nhìn nhau" ở bãi boss.
		return c.ensureBossFightMode(now, mapID)
	}
	// TRẦN THỬ LẠI, ĐẶT LẠI THEO BẢN ĐỒ CHỨ KHÔNG THEO ĐỒNG HỒ.
	//
	// Script bản đồ có quyền CẤM đổi chế độ PK: me.nForbidChangePK = 1 (xem
	// map/lua dòng 713 cho Hoàng Lăng Tây Hạ trong khung 19:15–20:50). Khi cờ
	// đó bật, KProtocolMgr::c2sPKApplyChangeNormalFlag vẫn gọi SetNormalPKState
	// nhưng với bForce = FALSE, và KPlayerPk::SetNormalPKState ép nFlag = -1 nên
	// không nhánh nào khớp — chế độ giữ nguyên, còn gói hồi báo vẫn được gửi với
	// đúng giá trị cũ.
	//
	// Bot không có gói nào đọc được cờ cấm, nên bằng chứng duy nhất là "gửi rồi
	// mà chế độ không đổi". Bản cũ không đếm gì cả: nó chỉ giãn nhịp 5 giây rồi
	// gửi lại, mãi mãi, suốt cả khung giờ bản đồ ép Đồ Sát. Đó là một dòng gói
	// đều đặn không bao giờ đạt được gì, cộng thẳng vào tải khung hình của
	// GameServer.
	//
	// Đặt lại bộ đếm khi ĐỔI BẢN ĐỒ hoặc khi server báo một chế độ khác — hai
	// sự kiện thật, không phải một hạn chờ. Hạn chờ ở đây sẽ chỉ biến thành
	// chính cái vòng gửi lại vừa bỏ đi.
	if c.bossPKModeAttempts >= worldBossPKModeAttempts {
		return TaskStepResult{}, false
	}
	// Đang có lượt đánh trả tại chỗ thì nhường: nó đã chốt chế độ PK cho lượt
	// của nó, và hai bên cùng gửi gói đổi chế độ là đá nhau.
	if c.bot.selfDefense.retaliationFresh(now) {
		return TaskStepResult{}, false
	}
	if !c.bossPKModeSentAt.IsZero() && now.Sub(c.bossPKModeSentAt) < worldBossPKModeRetry {
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason:  "world_boss_pk_mode_pending",
			NextEligibleAt: c.bossPKModeSentAt.Add(worldBossPKModeRetry)}, true
	}
	packet := gspk.BuildFlag(gspk.StateTong)
	if packet == nil {
		return TaskStepResult{}, false
	}
	if err := c.bot.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason:  "world_boss_pk_mode_throttled",
				NextEligibleAt: now.Add(worldBossPKModeRetry)}, true
		}
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "world_boss_pk_mode_failed", BlockReason: err.Error(),
			NextEligibleAt: now.Add(worldBossPKModeRetry)}, true
	}
	c.bossPKModeSentAt = now
	c.bossPKModeAttempts++
	c.bot.log.Event("WORLD_BOSS_PK_MODE_SENT", "want", gspk.StateTong,
		"reason", "boss_run_stamina_cost_9x_vs_practise",
		"attempt", c.bossPKModeAttempts, "attempt_limit", worldBossPKModeAttempts,
		"map_id", mapID, "outbound", true)
	return TaskStepResult{Status: TaskStatusCooldown,
		TriggerReason: "world_boss_pk_mode_sent", NextEligibleAt: now.Add(worldBossPKModeRetry)}, true
}

// [FIX_BOSS_FIGHT_MODE 2026-09-04] ensureBossFightMode bật m_FightMode cho bot
// ở bãi săn boss, sau khi chế độ PK đã là PK Bang.
//
// VÌ SAO ĐÂY LÀ MẮT XÍCH CÒN THIẾU. Quan hệ địch giữa hai người chơi đòi CẢ HAI
// BÊN đang ở trạng thái chiến đấu — knpcrelation.cpp:275-278 chốt m_FightMode
// của cả hai npc trước khi xét tới doanh trại hay chế độ PK. Và chính việc THI
// TRIỂN cũng bị chặn: knpc.cpp:2666-2667 đòi `m_FightMode || PeaceCanUse`. Nên
// một bot đã có PK Bang mà cờ chiến đấu bằng 0 thì vừa không đánh được ai, vừa
// không ai đánh được nó — bảng xếp bậc mục tiêu của FIX_BOSS_TARGET_PRIORITY
// không có ứng viên nào để mà xếp.
//
// KHÔNG có protocol C2S nào bật cờ này: census toàn old_src cho KNpc::SetFightMode
// ra đúng 5 đường phía server (Lua me.SetFightState — kluaplayer.cpp:11530; hồi
// sinh — kplayer.cpp:3487; Hồi Thành — kplayer.cpp:3463; nạp DB —
// kplayerdbfuns.cpp:1328; khôi phục bàn giao GS — kplayer.cpp:4288), còn
// kprotocolmgr.cpp:2447 và :2510 là handler PHÍA CLIENT đọc cờ 0x08 của gói
// PLAYER_SYNC. Vì thế đường duy nhất là cầu Lua bot_selfdefense.lua.
//
// PHẠM VI HẸP — chỉ một nhóm bot thật sự thiếu cờ. server/Gameserver/script/map/
// map.lua:707-731 (Map:OnEnter) gọi me.SetFightState(1) cho mọi người VÀO map
// trong khung 0145-0230 / 0915-0950 / 1515-1550 / 1915-1950 / 2215-2250. Ai đáp
// xuống map trong khung đó — kể cả người chết rồi được Càn Khôn Phù kéo lên —
// đều được server bật hộ. Nhóm thiếu là bot ĐÃ ĐỨNG SẴN trên map từ TRƯỚC khung
// giờ: OnEnter của nó chạy ngoài khung nên không bật, và nó không rời map nên
// OnEnter không chạy lại. Hàm này chỉ phục vụ nhóm đó, và vì hỏi
// `HasFightMode && !FightMode` nên với mọi nhóm khác nó không gửi gói nào.
//
// AN TOÀN — GỬI SAU KHI ĐÃ CÓ TONG THÌ KHÔNG MẤT TONG. KNpc::SetFightMode
// (knpc.cpp:9997-10009) gọi Player[..].m_cPlayerPk.CloseAll() khi cờ ĐỔI, và
// KPlayerPk::CloseAll (logic/kplayerpk.cpp:946-950) chỉ có đúng hai dòng:
// ExercisePKClose + EnmityPKClose — hai trạng thái đấu riêng, KHÔNG đụng cờ PK
// thường. Vì thế thứ tự TONG trước, FIGHT_ON sau là thứ tự đúng.
func (c *WorldBossController) ensureBossFightMode(now time.Time, mapID int32) (TaskStepResult, bool) {
	if c == nil || c.bot == nil || c.bot.send == nil || c.bot.world == nil {
		return TaskStepResult{}, false
	}
	self, known := c.bot.world.Self()
	if !known || !self.HasFightMode {
		// Chưa đọc được cờ của chính mình thì KHÔNG đoán. Khác với cổng niệm phù
		// (fail-closed vì ở đó "chưa biết" mà đi luôn là hỏng chuyến), ở đây gửi
		// thừa một gói scriptcall cho 300 bot mới là cái đắt — và gói PLAYER_SYNC
		// tiếp theo tự trả lời hộ.
		return TaskStepResult{}, false
	}
	if self.FightMode {
		c.bossFightModeAttempts = 0
		return TaskStepResult{}, false
	}
	if c.bossFightModeAttempts >= worldBossPKModeAttempts {
		return TaskStepResult{}, false
	}
	// Đang có lượt đánh trả tại chỗ thì nhường: nó cũng gửi FIGHT_ON qua đúng
	// cầu này, và hai bên cùng gửi là hai thước đo cho một sự thật.
	if c.bot.selfDefense != nil && c.bot.selfDefense.retaliationFresh(now) {
		return TaskStepResult{}, false
	}
	if !c.bossFightModeSentAt.IsZero() && now.Sub(c.bossFightModeSentAt) < worldBossPKModeRetry {
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason:  "world_boss_fight_mode_pending",
			NextEligibleAt: c.bossFightModeSentAt.Add(worldBossPKModeRetry)}, true
	}
	// Cổng 200 ms của TOÀN TIẾN TRÌNH: 300 bot cùng vào giờ boss là 300 lượt
	// scriptcall, và Lua chạy trong luồng chính 18 FPS của GameServer.
	if !fightStateSendSlotAvailable(now) {
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason:  "world_boss_fight_mode_gated",
			NextEligibleAt: now.Add(worldBossPKModeRetry)}, true
	}
	packet, err := gsscript.BuildSelfDefenseFightState(true, "world_boss")
	if err != nil {
		return TaskStepResult{}, false
	}
	if err := c.bot.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason:  "world_boss_fight_mode_throttled",
				NextEligibleAt: now.Add(worldBossPKModeRetry)}, true
		}
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "world_boss_fight_mode_failed", BlockReason: err.Error(),
			NextEligibleAt: now.Add(worldBossPKModeRetry)}, true
	}
	c.bossFightModeSentAt = now
	c.bossFightModeAttempts++
	c.bot.log.Event("WORLD_BOSS_FIGHT_MODE_SENT",
		"reason", "pk_tong_confirmed_but_fight_mode_off",
		"attempt", c.bossFightModeAttempts, "attempt_limit", worldBossPKModeAttempts,
		"map_id", mapID, "outbound", true)
	return TaskStepResult{Status: TaskStatusCooldown,
		TriggerReason:  "world_boss_fight_mode_sent",
		NextEligibleAt: now.Add(worldBossPKModeRetry)}, true
}
