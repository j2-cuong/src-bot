package gamestate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// PermanentState là các state "một lần rồi thôi" của một nhân vật. Ghi theo
// nguyên tắc started/pending trước khi gửi hành động, completed sau khi nhận
// ACK của game server.
type PermanentState struct {
	Signet     bool // nhận Ngũ Hành Ấn
	Faction    bool // gia nhập môn phái
	NewbieGear bool // mặc đồ tân thủ
	Horse      bool // đổi ngựa
	ExtBags    bool // gắn túi mở rộng
	SkillAlloc bool // cộng điểm kỹ năng
	Aura       bool // bật aura
	KinCreated bool // đã lập tộc
	TongJoined bool // đã vào bang
}

// permanentColumns map tên cột ↔ trường trong PermanentState. Danh sách trắng
// này là ranh giới injection: mọi MarkPermanent đều phải đi qua đây.
var permanentColumns = []string{
	"signet_done", "faction_done", "newbie_gear_done", "horse_done",
	"ext_bags_done", "skill_alloc_done", "aura_done", "kin_created_done", "tong_joined_done",
}

// PermanentColumnNames trả về tên các cột state vĩnh viễn hợp lệ.
func PermanentColumnNames() []string {
	return append([]string(nil), permanentColumns...)
}

// MonthlyRecord là dấu vết mua/vật phẩm có thời hạn theo tháng.
type MonthlyRecord struct {
	LastActionAt time.Time
	ExpiresAt    time.Time
}

// DailyState là tiến độ trong NGÀY của một nhân vật. Bắt buộc chỉ được ghi
// SAU khi hành động tương ứng hoàn thành (server đã ACK).
type DailyState struct {
	CraftDone        bool // chế đồ xong
	ShellSwapped     bool // đổi ngũ hành hồn thạch sau khi chế đồ
	BlessingDone     bool // ăn điểm chúc phúc
	BuybackDone      bool // mua lại hoạt động
	MilestoneClaimed bool // nhận mốc nạp
	MilestoneValue   int32
	YoulongDone      int32 // số lượt du long đã hoàn thành hôm nay (cộng dồn)
	YoulongCarry     int32 // lượt chưa dùng còn tích từ các ngày trước
	Extra            map[string]int32
}

// HourlyState là dấu vết theo GIỜ (chu kỳ 3 tiếng, không chạy trong sự kiện).
type HourlyState struct {
	LastEnhance        time.Time // cường hóa đồ (đổi phi phong sau cường hóa)
	LastLevelCheck     time.Time // check lên cấp
	LastLevelSeen      int32
	LastRepair         time.Time // sửa đồ
	LastPKReset        time.Time // tẩy pk
	LastInventoryCheck time.Time // check hành trang
}

// hourlyColumns map tên cột thời gian hợp lệ trong state_hourly.
var hourlyColumns = []string{
	"last_enhance_at", "last_level_check_at", "last_repair_at",
	"last_pkreset_at", "last_inventory_check_at",
}

// KinInfo là tộc đã lập/dã tham gia — state ngủ vĩnh viễn.
type KinInfo struct {
	Name    string
	Leader  string
	Members map[string]string              // role -> office
	Friends map[string]map[string]struct{} // role -> friend roles
}

// TongInfo là bang đã lập — state ngủ vĩnh viễn.
type TongInfo struct {
	Name   string
	Leader string
	Kins   map[string]string // kin -> office
}

// Store là API state lâu dài của bot: mọi ĐỌC đi qua RAM cache (nạp lúc
// khởi động / khi nhân vật login), mọi GHI cập nhật cache NGAY LẬP TỨC rồi
// đẩy vào persistence queue. Nhờ đó state không bao giờ được kích hoạt lại
// trong session hiện tại dù bản ghi DB còn đang chờ commit.
type Store struct {
	cfg    Config
	db     *sql.DB
	queue  *writeQueue
	closed atomic.Bool

	mu         sync.RWMutex
	permanent  map[string]PermanentState
	monthly    map[string]map[string]MonthlyRecord
	daily      map[string]map[string]DailyState
	hourly     map[string]HourlyState
	kin        map[string]KinInfo
	tong       map[string]TongInfo
	activities []ActivityRuleRow
	configKV   map[string]string
	pendingOps []pendingOpRecord
	// recoveredPending chỉ chứa fence PENDING đã được nạp từ DB lúc khởi động.
	// Các fence này phải chờ đối soát bằng chứng server, không được
	// gọi BeginOp để chạy lại hành động sau crash.
	recoveredPending map[string]struct{}
	hydrated         map[string]string // role -> day đã hydrate
	partyActivities  map[partyActivityCacheKey]PartyActivityState

	// lastPurge là kết quả lượt đối soát nameserver gần nhất, để tiến trình
	// ghi ĐÚNG MỘT dòng log trả lời được "lần chạy này bắt đầu lại từ đầu hay
	// chạy tiếp, và đã dọn mấy nhân vật". Xem PurgeDeletedRoles / LastPurge.
	lastPurge PurgeSummary
}

// PurgeSummary là kết quả một lượt đối soát state bot với wsjx_nameserver.
//
// [FIX_PURGE_VISIBILITY 2026-09-06] Đây là cơ chế vận hành dựa vào mỗi lần khởi
// động ("chạy lại từ đầu hay chạy tiếp"), nên nó phải NÓI RA con số, không chỉ
// trả về mỗi số role đã xóa: Tracked=0 nghĩa là DB state trắng (bắt đầu từ số
// 0), Tracked>0 và Purged=0 nghĩa là chạy tiếp và không ai bị xóa.
type PurgeSummary struct {
	Tracked int  // số role đang có dấu vết trong DB state của bot
	Known   int  // số role nameserver đang quản lý (đọc byte thô)
	Purged  int  // số role đã dọn trong lượt này
	Trusted bool // đã đọc đúng cặp bảng/cột chuẩn của Goddess
	Checked bool // lượt đối soát có kết luận được hay không
	// PurgedRoles là MẪU tên đã dọn (tối đa 12). [FIX_PURGE_ORPHAN_GROUPS
	// 2026-09-07] Vận hành hỏi "nó xóa mất nhân vật nào" chứ không hỏi "nó xóa
	// mấy dòng"; một con số không trả lời được câu đó, và đúng chỗ này đã làm
	// hai phiên điều tra phải đi query tay.
	PurgedRoles []string
}

// LastPurge trả về kết quả lượt đối soát gần nhất (zero value nếu chưa chạy).
func (store *Store) LastPurge() PurgeSummary {
	if store == nil {
		return PurgeSummary{}
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	return store.lastPurge
}

// Open kết nối MySQL server đọc từ config, tạo DB + bảng nếu thiếu, nạp cache
// từ DB và khôi phục các op PENDING của lần chạy trước.
func Open(ctx context.Context, config Config) (*Store, error) {
	config = config.normalize()

	serverDB, err := openServerDB(config.Source, config.Timeout)
	if err != nil {
		return nil, err
	}
	// Bước này chỉ để tạo DB khi thiếu; sau đó đóng connection chưa chọn schema.
	if err := createSchema(serverDB, config.Schema, config.Timeout); err != nil {
		_ = serverDB.Close()
		return nil, err
	}
	_ = serverDB.Close()

	driverConfig := mysqlConfigFor(config)
	db, err := sql.Open("mysql", driverConfig)
	if err != nil {
		return nil, fmt.Errorf("open state database %s: %w", config.Schema, err)
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(5 * time.Minute)
	pingCtx, pingCancel := context.WithTimeout(ctx, config.Timeout)
	err = db.PingContext(pingCtx)
	pingCancel()
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect state database %s: %w", config.Schema, err)
	}
	if err := migrate(db, config, config.Timeout); err != nil {
		_ = db.Close()
		return nil, err
	}

	store := &Store{
		cfg:              config,
		db:               db,
		queue:            newWriteQueue(config.QueueCapacity),
		permanent:        make(map[string]PermanentState),
		monthly:          make(map[string]map[string]MonthlyRecord),
		daily:            make(map[string]map[string]DailyState),
		hourly:           make(map[string]HourlyState),
		kin:              make(map[string]KinInfo),
		tong:             make(map[string]TongInfo),
		configKV:         make(map[string]string),
		recoveredPending: make(map[string]struct{}),
		hydrated:         make(map[string]string),
		partyActivities:  make(map[partyActivityCacheKey]PartyActivityState),
	}
	setGlobalDB(db)

	if err := store.loadCacheAll(ctx); err != nil {
		setGlobalDB(nil)
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func mysqlConfigFor(config Config) string {
	cfg := mysqlConfig{
		user: config.Source.UserName, passwd: config.Source.Password,
		addr: fmt.Sprintf("%s:%d", config.Source.Server, config.Source.Port),
		name: config.Schema, timeout: config.Timeout,
	}
	return cfg.dsn()
}

func migrate(db *sql.DB, config Config, timeout time.Duration) error {
	for _, statement := range schemaDDL {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		_, err := db.ExecContext(ctx, statement)
		cancel()
		if err != nil {
			return fmt.Errorf("migrate state schema: %w", err)
		}
	}
	// CREATE TABLE IF NOT EXISTS không sửa bảng đã tồn tại, nên mọi thay đổi
	// KIỂU CỘT phải đi qua đây. Các câu lệnh dưới đây idempotent (MODIFY về
	// đúng kiểu đích), chạy lại bao nhiêu lần cũng không đổi dữ liệu.
	for _, statement := range schemaAlterDDL {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		_, err := db.ExecContext(ctx, statement)
		cancel()
		if err != nil {
			return fmt.Errorf("migrate state schema (alter): %w", err)
		}
	}
	for _, column := range schemaColumns {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		var present int
		err := db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM `information_schema`.`COLUMNS` WHERE `TABLE_SCHEMA` = DATABASE() "+
				"AND `TABLE_NAME` = ? AND `COLUMN_NAME` = ?", column.Table, column.Column).Scan(&present)
		if err == nil && present == 0 {
			_, err = db.ExecContext(ctx, column.DDL)
		}
		cancel()
		if err != nil {
			return fmt.Errorf("migrate state schema (column %s.%s): %w", column.Table, column.Column, err)
		}
	}
	return nil
}

// loadCacheAll nạp TOÀN BỘ dữ liệu cần đọc nhanh vào RAM lúc khởi động. Đây là
// lý do bot không phải đợi MySQL ở đường nóng: sau Open, mọi quyết định trong
// Tick chỉ chạm RAM.
func (store *Store) loadCacheAll(ctx context.Context) error {
	if err := store.ReloadPartyActivities(ctx, time.Now()); err != nil {
		return err
	}
	if err := store.loadPermanent(ctx); err != nil {
		return err
	}
	if err := store.loadMonthly(ctx); err != nil {
		return err
	}
	if err := store.loadHourly(ctx); err != nil {
		return err
	}
	if err := store.loadKinTong(ctx); err != nil {
		return err
	}
	if err := store.loadConfig(ctx); err != nil {
		return err
	}
	if err := store.loadActivities(ctx); err != nil {
		return err
	}
	pending, err := loadPendingOps(ctx, store.db)
	if err != nil {
		return err
	}
	store.mu.Lock()
	store.pendingOps = pending
	for _, record := range pending {
		store.recoveredPending[record.DedupKey] = struct{}{}
	}
	store.mu.Unlock()
	return nil
}

func (store *Store) loadPermanent(ctx context.Context) error {
	rows, err := store.db.QueryContext(ctx,
		"SELECT `role_name`, `signet_done`, `faction_done`, `newbie_gear_done`, `horse_done`, "+
			"`ext_bags_done`, `skill_alloc_done`, `aura_done`, `kin_created_done`, `tong_joined_done` "+
			"FROM `state_permanent`")
	if err != nil {
		return fmt.Errorf("cache permanent states: %w", err)
	}
	defer rows.Close()
	store.mu.Lock()
	defer store.mu.Unlock()
	for rows.Next() {
		var role string
		var state PermanentState
		var signet, faction, gear, horse, bags, alloc, aura, kinCreated, tongJoined bool
		if err := rows.Scan(&role, &signet, &faction, &gear, &horse, &bags, &alloc, &aura, &kinCreated, &tongJoined); err != nil {
			return fmt.Errorf("scan permanent state: %w", err)
		}
		state = PermanentState{Signet: signet, Faction: faction, NewbieGear: gear, Horse: horse,
			ExtBags: bags, SkillAlloc: alloc, Aura: aura, KinCreated: kinCreated, TongJoined: tongJoined}
		store.permanent[strings.ToLower(role)] = state
	}
	return rows.Err()
}

func (store *Store) loadMonthly(ctx context.Context) error {
	rows, err := store.db.QueryContext(ctx,
		"SELECT `role_name`, `item`, `last_action_at`, `expires_at` FROM `state_monthly`")
	if err != nil {
		return fmt.Errorf("cache monthly states: %w", err)
	}
	defer rows.Close()
	store.mu.Lock()
	defer store.mu.Unlock()
	for rows.Next() {
		var role, item string
		var last, expires time.Time
		if err := rows.Scan(&role, &item, &last, &expires); err != nil {
			return fmt.Errorf("scan monthly state: %w", err)
		}
		key := strings.ToLower(role)
		if store.monthly[key] == nil {
			store.monthly[key] = make(map[string]MonthlyRecord)
		}
		store.monthly[key][item] = MonthlyRecord{LastActionAt: last, ExpiresAt: expires}
	}
	return rows.Err()
}

func (store *Store) loadHourly(ctx context.Context) error {
	// [FIX_MYSQL55_SCAN 2026-09-06] LỖI ĐÃ SỬA: bản cũ dùng
	// COALESCE(`cột`, '1970-01-01'). MySQL gộp TIMESTAMP với chuỗi thành kiểu
	// CHUỖI, driver trả []byte, Scan vào time.Time nổ
	// "unsupported Scan, storing driver.Value type []uint8 into type *time.Time"
	// → loadCacheAll fail → Open fail → cả tiến trình fleet chết lúc khởi động.
	// Đọc thẳng cột NULL và quy đổi trong Go: đúng ở mọi phiên bản MySQL.
	rows, err := store.db.QueryContext(ctx,
		"SELECT `role_name`, `last_enhance_at`, `last_level_check_at`, "+
			"`last_level_seen`, `last_repair_at`, `last_pkreset_at`, "+
			"`last_inventory_check_at` FROM `state_hourly`")
	if err != nil {
		return fmt.Errorf("cache hourly states: %w", err)
	}
	defer rows.Close()
	store.mu.Lock()
	defer store.mu.Unlock()
	for rows.Next() {
		var role string
		var state HourlyState
		var enhance, levelCheck, repair, pkReset, inventory sql.NullTime
		if err := rows.Scan(&role, &enhance, &levelCheck, &state.LastLevelSeen,
			&repair, &pkReset, &inventory); err != nil {
			return fmt.Errorf("scan hourly state: %w", err)
		}
		state.LastEnhance = nullTimeValue(enhance)
		state.LastLevelCheck = nullTimeValue(levelCheck)
		state.LastRepair = nullTimeValue(repair)
		state.LastPKReset = nullTimeValue(pkReset)
		state.LastInventoryCheck = nullTimeValue(inventory)
		store.hourly[strings.ToLower(role)] = state
	}
	return rows.Err()
}

// nullTimeValue quy đổi cột NULL thành time.Time zero — mọi chỗ so sánh
// "đã làm chưa" trong botbehavior đều dùng IsZero()/Before() nên zero là
// đúng ngữ nghĩa "chưa từng làm".
func nullTimeValue(value sql.NullTime) time.Time {
	if !value.Valid {
		return time.Time{}
	}
	return value.Time
}

// sqlSecond cắt phần lẻ giây trước khi ghi thời gian xuống MySQL.
//
// [FIX_MYSQL55_FRACTIONAL 2026-09-06] LỖI ĐÃ SỬA: driver serialize time.Time
// kèm nanosecond ("2026-09-06 03:21:31.7278502"), còn MySQL 5.5 chỉ hỗ trợ
// giây nguyên (fractional seconds vào từ 5.6.4). Kết quả trên DB thật là
// Error 1292 "Incorrect datetime value" cho MỌI lượt ghi state_hourly và
// state_monthly — queue retry 8 lần rồi park op lại, tức cường hóa / sửa đồ /
// tẩy pk / check hành trang / trận pháp / phi phong KHÔNG BAO GIỜ được lưu, và
// chu kỳ 3 tiếng đếm lại từ đầu sau mỗi lần restart tiến trình.
//
// Cắt luôn ở cả cache RAM để so sánh trong phiên khớp đúng giá trị đã ghi.
func sqlSecond(value time.Time) time.Time {
	return value.Truncate(time.Second)
}

func (store *Store) loadKinTong(ctx context.Context) error {
	kinRows, err := store.db.QueryContext(ctx, "SELECT `kin_name`, `leader_role` FROM `kin`")
	if err != nil {
		return fmt.Errorf("cache kin: %w", err)
	}
	members := map[string]map[string]string{}
	friends := map[string]map[string]map[string]struct{}{}
	memberRows, err := store.db.QueryContext(ctx, "SELECT `kin_name`, `role_name`, `office` FROM `kin_member`")
	if err != nil {
		kinRows.Close()
		return fmt.Errorf("cache kin members: %w", err)
	}
	friendRows, err := store.db.QueryContext(ctx, "SELECT `kin_name`, `role_name`, `friend_role` FROM `kin_friend`")
	if err != nil {
		kinRows.Close()
		memberRows.Close()
		return fmt.Errorf("cache kin friends: %w", err)
	}
	tongRows, err := store.db.QueryContext(ctx, "SELECT `tong_name`, `leader_role` FROM `tong`")
	if err != nil {
		kinRows.Close()
		memberRows.Close()
		friendRows.Close()
		return fmt.Errorf("cache tong: %w", err)
	}
	tongKins := map[string]map[string]string{}
	tongKinRows, err := store.db.QueryContext(ctx, "SELECT `tong_name`, `kin_name`, `office` FROM `tong_kin`")
	if err != nil {
		kinRows.Close()
		memberRows.Close()
		friendRows.Close()
		tongRows.Close()
		return fmt.Errorf("cache tong kins: %w", err)
	}
	defer func() {
		kinRows.Close()
		memberRows.Close()
		friendRows.Close()
		tongRows.Close()
		tongKinRows.Close()
	}()

	for memberRows.Next() {
		var kin, role, office string
		if err := memberRows.Scan(&kin, &role, &office); err != nil {
			return fmt.Errorf("scan kin member: %w", err)
		}
		key := strings.ToLower(kin)
		if members[key] == nil {
			members[key] = map[string]string{}
		}
		members[key][strings.ToLower(role)] = office
	}
	if err := memberRows.Err(); err != nil {
		return err
	}
	for friendRows.Next() {
		var kin, role, friend string
		if err := friendRows.Scan(&kin, &role, &friend); err != nil {
			return fmt.Errorf("scan kin friend: %w", err)
		}
		kinKey := strings.ToLower(kin)
		roleKey := strings.ToLower(role)
		if friends[kinKey] == nil {
			friends[kinKey] = map[string]map[string]struct{}{}
		}
		if friends[kinKey][roleKey] == nil {
			friends[kinKey][roleKey] = map[string]struct{}{}
		}
		friends[kinKey][roleKey][strings.ToLower(friend)] = struct{}{}
	}
	if err := friendRows.Err(); err != nil {
		return err
	}
	for tongKinRows.Next() {
		var tong, kin, office string
		if err := tongKinRows.Scan(&tong, &kin, &office); err != nil {
			return fmt.Errorf("scan tong kin: %w", err)
		}
		key := strings.ToLower(tong)
		if tongKins[key] == nil {
			tongKins[key] = map[string]string{}
		}
		tongKins[key][strings.ToLower(kin)] = office
	}
	if err := tongKinRows.Err(); err != nil {
		return err
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	for kinRows.Next() {
		var name, leader string
		if err := kinRows.Scan(&name, &leader); err != nil {
			return fmt.Errorf("scan kin: %w", err)
		}
		key := strings.ToLower(name)
		kinInfo := KinInfo{Name: name, Leader: leader, Members: members[key], Friends: friends[key]}
		if kinInfo.Members == nil {
			kinInfo.Members = map[string]string{}
		}
		if kinInfo.Friends == nil {
			kinInfo.Friends = map[string]map[string]struct{}{}
		}
		store.kin[key] = kinInfo
	}
	if err := kinRows.Err(); err != nil {
		return err
	}
	for tongRows.Next() {
		var name, leader string
		if err := tongRows.Scan(&name, &leader); err != nil {
			return fmt.Errorf("scan tong: %w", err)
		}
		key := strings.ToLower(name)
		tongInfo := TongInfo{Name: name, Leader: leader, Kins: tongKins[key]}
		if tongInfo.Kins == nil {
			tongInfo.Kins = map[string]string{}
		}
		store.tong[key] = tongInfo
	}
	return tongRows.Err()
}

func (store *Store) loadConfig(ctx context.Context) error {
	rows, err := store.db.QueryContext(ctx, "SELECT `config_key`, `config_value` FROM `bot_config`")
	if err != nil {
		return fmt.Errorf("cache config: %w", err)
	}
	defer rows.Close()
	store.mu.Lock()
	defer store.mu.Unlock()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return fmt.Errorf("scan config: %w", err)
		}
		store.configKV[key] = value
	}
	return rows.Err()
}

// HydrateRole nạp đồng bộ dữ liệu NGÀY của một nhân vật (gọi đúng lúc login,
// trước khi các task cần state). Permanent/monthly/hourly đã nạp toàn cục lúc
// Open nên chỉ daily là cần theo role.
func (store *Store) HydrateRole(ctx context.Context, role, day string) error {
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" || day == "" {
		return errors.New("gamestate: hydrate needs role and day")
	}
	store.mu.RLock()
	if store.hydrated[role] == day {
		store.mu.RUnlock()
		return nil
	}
	store.mu.RUnlock()

	state, err := store.readDailyRow(ctx, role, day)
	if err != nil {
		return err
	}
	store.mu.Lock()
	if store.daily[role] == nil {
		store.daily[role] = make(map[string]DailyState)
	}
	store.daily[role][day] = state
	store.hydrated[role] = day
	store.mu.Unlock()
	return nil
}

func (store *Store) readDailyRow(ctx context.Context, role, day string) (DailyState, error) {
	row := store.db.QueryRowContext(ctx,
		"SELECT `craft_done`, `shell_swapped`, `blessing_done`, `buyback_done`, `milestone_claimed`, "+
			"`milestone_value`, `youlong_done`, `youlong_carry`, COALESCE(`extra`, '{}') "+
			"FROM `state_daily` WHERE `role_name` = ? AND `day` = ?", role, day)
	var state DailyState
	var craft, shell, blessing, buyback, milestone bool
	var extraJSON string
	err := row.Scan(&craft, &shell, &blessing, &buyback, &milestone, &state.MilestoneValue,
		&state.YoulongDone, &state.YoulongCarry, &extraJSON)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return DailyState{Extra: map[string]int32{}}, nil
	case err != nil:
		return DailyState{}, fmt.Errorf("read daily state %s/%s: %w", role, day, err)
	}
	state.CraftDone, state.ShellSwapped = craft, shell
	state.BlessingDone, state.BuybackDone = blessing, buyback
	state.MilestoneClaimed = milestone
	state.Extra = decodeExtraJSON(extraJSON)
	return state, nil
}

// ---------- READ API (cache-first, không bao giờ chạm DB ở đường nóng) ----------

// Permanent trả về state vĩnh viễn hiện tại của nhân vật (zero nếu chưa có).
func (store *Store) Permanent(role string) PermanentState {
	if store == nil {
		return PermanentState{}
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	return store.permanent[strings.ToLower(strings.TrimSpace(role))]
}

// DailyState trả về tiến độ ngày của nhân vật (zero nếu chưa hydrate).
func (store *Store) DailyState(role, day string) DailyState {
	if store == nil {
		return DailyState{}
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	if perRole, ok := store.daily[strings.ToLower(strings.TrimSpace(role))]; ok {
		if state, ok := perRole[day]; ok {
			if state.Extra == nil {
				state.Extra = map[string]int32{}
			}
			return state
		}
	}
	return DailyState{Extra: map[string]int32{}}
}

// MonthlyRecord trả về dấu vết mua theo tháng của một vật phẩm.
func (store *Store) MonthlyRecord(role, item string) (MonthlyRecord, bool) {
	if store == nil {
		return MonthlyRecord{}, false
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	if perRole, ok := store.monthly[strings.ToLower(strings.TrimSpace(role))]; ok {
		record, ok := perRole[item]
		return record, ok
	}
	return MonthlyRecord{}, false
}

// MonthlyValid báo vật phẩm theo tháng còn hiệu lực hay không.
func (store *Store) MonthlyValid(role, item string, now time.Time) bool {
	record, ok := store.MonthlyRecord(role, item)
	if !ok {
		return false
	}
	return now.Before(record.ExpiresAt)
}

// HourlyState trả về dấu vết theo giờ của nhân vật.
func (store *Store) HourlyState(role string) HourlyState {
	if store == nil {
		return HourlyState{}
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	return store.hourly[strings.ToLower(strings.TrimSpace(role))]
}

// Kin trả về thông tin tộc đã lưu (false nếu chưa lập/chưa ghi).
func (store *Store) Kin(name string) (KinInfo, bool) {
	if store == nil {
		return KinInfo{}, false
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	info, ok := store.kin[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return KinInfo{}, false
	}
	info.Members = cloneStringMap(info.Members)
	info.Friends = cloneNestedStringSet(info.Friends)
	return info, ok
}

// Tong trả về thông tin bang đã lưu (false nếu chưa có).
func (store *Store) Tong(name string) (TongInfo, bool) {
	if store == nil {
		return TongInfo{}, false
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	info, ok := store.tong[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return TongInfo{}, false
	}
	info.Kins = cloneStringMap(info.Kins)
	return info, ok
}

func cloneStringMap(input map[string]string) map[string]string {
	if input == nil {
		return map[string]string{}
	}
	output := make(map[string]string, len(input))
	for key, value := range input {
		output[key] = value
	}
	return output
}

func cloneNestedStringSet(input map[string]map[string]struct{}) map[string]map[string]struct{} {
	if input == nil {
		return map[string]map[string]struct{}{}
	}
	output := make(map[string]map[string]struct{}, len(input))
	for key, values := range input {
		copied := make(map[string]struct{}, len(values))
		for value := range values {
			copied[value] = struct{}{}
		}
		output[key] = copied
	}
	return output
}

// ConfigValue đọc config đã lưu một lần.
func (store *Store) ConfigValue(key string) string {
	if store == nil {
		return ""
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	return store.configKV[key]
}

// PendingOps trả về các op PENDING của lần chạy trước (đối soát lúc khởi động).
func (store *Store) PendingOps() []pendingOpRecord {
	if store == nil {
		return nil
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	return append([]pendingOpRecord(nil), store.pendingOps...)
}

// ---------- WRITE API (cập nhật cache ngay + queue vào DB) ----------

// MarkPermanent đặt một cột state vĩnh viễn = 1. Cache cập nhật tức thì, DB
// ghi nền idempotent.
func (store *Store) MarkPermanent(role, column string) {
	if store == nil || store.closed.Load() {
		return
	}
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" || !permanentColumnValid(column) {
		return
	}
	store.mu.Lock()
	state := store.permanent[role]
	applyPermanentColumn(&state, column, true)
	store.permanent[role] = state
	store.mu.Unlock()

	store.queue.enqueue(writeOp{
		desc: "permanent:" + role + ":" + column,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"INSERT INTO `state_permanent` (`role_name`, `"+column+"`) VALUES (?, 1) "+
					"ON DUPLICATE KEY UPDATE `"+column+"` = 1", role)
			if err != nil {
				return fmt.Errorf("mark permanent %s/%s: %w", role, column, err)
			}
			return nil
		},
	})
}

func permanentColumnValid(column string) bool {
	for _, candidate := range permanentColumns {
		if candidate == column {
			return true
		}
	}
	return false
}

func applyPermanentColumn(state *PermanentState, column string, value bool) {
	switch column {
	case "signet_done":
		state.Signet = value
	case "faction_done":
		state.Faction = value
	case "newbie_gear_done":
		state.NewbieGear = value
	case "horse_done":
		state.Horse = value
	case "ext_bags_done":
		state.ExtBags = value
	case "skill_alloc_done":
		state.SkillAlloc = value
	case "aura_done":
		state.Aura = value
	case "kin_created_done":
		state.KinCreated = value
	case "tong_joined_done":
		state.TongJoined = value
	}
}

// dailyBoolColumns map tên cột boolean trong state_daily.
var dailyBoolColumns = []string{"craft_done", "shell_swapped", "blessing_done", "buyback_done", "milestone_claimed"}
var dailyIntColumns = []string{"milestone_value", "youlong_done", "youlong_carry"}

// MarkDailyDone đặt một cột boolean trong state_daily = 1.
func (store *Store) MarkDailyDone(role, day, column string) {
	if store == nil || store.closed.Load() || !dailyBoolValid(column) {
		return
	}
	role = strings.ToLower(strings.TrimSpace(role))
	store.mu.Lock()
	if store.daily[role] == nil {
		store.daily[role] = make(map[string]DailyState)
	}
	state := store.daily[role][day]
	if state.Extra == nil {
		state.Extra = map[string]int32{}
	}
	switch column {
	case "craft_done":
		state.CraftDone = true
	case "shell_swapped":
		state.ShellSwapped = true
	case "blessing_done":
		state.BlessingDone = true
	case "buyback_done":
		state.BuybackDone = true
	case "milestone_claimed":
		state.MilestoneClaimed = true
	}
	store.daily[role][day] = state
	store.mu.Unlock()

	store.queue.enqueue(writeOp{
		desc: "daily:" + role + ":" + day + ":" + column,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"INSERT INTO `state_daily` (`role_name`, `day`, `"+column+"`) VALUES (?, ?, 1) "+
					"ON DUPLICATE KEY UPDATE `"+column+"` = 1", role, day)
			if err != nil {
				return fmt.Errorf("mark daily %s/%s/%s: %w", role, day, column, err)
			}
			return nil
		},
	})
}

func dailyBoolValid(column string) bool {
	for _, candidate := range dailyBoolColumns {
		if candidate == column {
			return true
		}
	}
	return false
}

// SetDailyCounter đặt GIÁ TRỊ TUYỆT ĐỐI một cột số trong state_daily (du
// long, mốc nạp). Dùng absolute set chứ không cộng dồn để retry/out-of-order
// không bao giờ làm counter nhảy sai: bộ đếm trong tiến trình chỉ tăng trong
// ngày, ghi lại tổng mới nhất là đúng. Trả về giá trị đã ghi.
func (store *Store) SetDailyCounter(role, day, column string, value int32) int32 {
	if store == nil || store.closed.Load() || !dailyIntValid(column) {
		return 0
	}
	role = strings.ToLower(strings.TrimSpace(role))
	store.mu.Lock()
	if store.daily[role] == nil {
		store.daily[role] = make(map[string]DailyState)
	}
	state := store.daily[role][day]
	if state.Extra == nil {
		state.Extra = map[string]int32{}
	}
	switch column {
	case "youlong_done":
		state.YoulongDone = value
	case "youlong_carry":
		state.YoulongCarry = value
	case "milestone_value":
		state.MilestoneValue = value
	}
	store.daily[role][day] = state
	store.mu.Unlock()

	store.queue.enqueue(writeOp{
		desc: "daily:" + role + ":" + day + ":" + column,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"INSERT INTO `state_daily` (`role_name`, `day`, `"+column+"`) VALUES (?, ?, ?) "+
					"ON DUPLICATE KEY UPDATE `"+column+"` = VALUES(`"+column+"`)",
				role, day, value)
			if err != nil {
				return fmt.Errorf("set daily counter %s/%s/%s: %w", role, day, column, err)
			}
			return nil
		},
	})
	return value
}

func dailyIntValid(column string) bool {
	for _, candidate := range dailyIntColumns {
		if candidate == column {
			return true
		}
	}
	return false
}

// SetDailyExtra lưu một giá trị daily ngoài các cột đặt tên (JSON), giữ được
// mọi key mà bộ nhớ daily cũ đang dùng. Idempotent theo (role, day, key).
func (store *Store) SetDailyExtra(role, day, key string, value int32) {
	if store == nil || store.closed.Load() || key == "" {
		return
	}
	role = strings.ToLower(strings.TrimSpace(role))
	store.mu.Lock()
	if store.daily[role] == nil {
		store.daily[role] = make(map[string]DailyState)
	}
	state := store.daily[role][day]
	if state.Extra == nil {
		state.Extra = map[string]int32{}
	}
	state.Extra[key] = value
	store.daily[role][day] = state
	// [FIX_MYSQL55_JSON 2026-09-06] LỖI ĐÃ SỬA: bản cũ merge bằng JSON_SET() —
	// hàm này chỉ có từ MySQL 5.7, còn DB của server là 5.5 nên mọi lượt ghi
	// daily extra đều lỗi và bị queue retry vô hạn. Nay merge NGAY TRONG Go
	// rồi ghi trọn cột: cache đã là nguồn đầy đủ của (role, day) trong tiến
	// trình này, và mỗi role chỉ do một shard sở hữu nên không có ghi đè chéo.
	// Vẫn idempotent: retry ghi lại đúng cùng một snapshot.
	snapshot := encodeExtraJSON(state.Extra)
	store.mu.Unlock()

	store.queue.enqueue(writeOp{
		desc: "daily_extra:" + role + ":" + day + ":" + key,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"INSERT INTO `state_daily` (`role_name`, `day`, `extra`) VALUES (?, ?, ?) "+
					"ON DUPLICATE KEY UPDATE `extra` = VALUES(`extra`)",
				role, day, snapshot)
			if err != nil {
				return fmt.Errorf("set daily extra %s/%s/%s: %w", role, day, key, err)
			}
			return nil
		},
	})
}

// MarkMonthly ghi dấu mua/vật phẩm theo tháng với thời hạn.
func (store *Store) MarkMonthly(role, item string, at time.Time, validity time.Duration) {
	if store == nil || store.closed.Load() || item == "" {
		return
	}
	role = strings.ToLower(strings.TrimSpace(role))
	at = sqlSecond(at)
	expires := sqlSecond(at.Add(validity))
	store.mu.Lock()
	if store.monthly[role] == nil {
		store.monthly[role] = make(map[string]MonthlyRecord)
	}
	store.monthly[role][item] = MonthlyRecord{LastActionAt: at, ExpiresAt: expires}
	store.mu.Unlock()

	store.queue.enqueue(writeOp{
		desc: "monthly:" + role + ":" + item,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"INSERT INTO `state_monthly` (`role_name`, `item`, `last_action_at`, `expires_at`) "+
					"VALUES (?, ?, ?, ?) "+
					"ON DUPLICATE KEY UPDATE `last_action_at` = VALUES(`last_action_at`), "+
					"`expires_at` = VALUES(`expires_at`)", role, item, at, expires)
			if err != nil {
				return fmt.Errorf("mark monthly %s/%s: %w", role, item, err)
			}
			return nil
		},
	})
}

// MarkHourly cập nhật một cột thời gian theo giờ.
func (store *Store) MarkHourly(role, column string, at time.Time) {
	if store == nil || store.closed.Load() || !hourlyColumnValid(column) {
		return
	}
	role = strings.ToLower(strings.TrimSpace(role))
	at = sqlSecond(at)
	store.mu.Lock()
	state := store.hourly[role]
	switch column {
	case "last_enhance_at":
		state.LastEnhance = at
	case "last_level_check_at":
		state.LastLevelCheck = at
	case "last_repair_at":
		state.LastRepair = at
	case "last_pkreset_at":
		state.LastPKReset = at
	case "last_inventory_check_at":
		state.LastInventoryCheck = at
	}
	store.hourly[role] = state
	store.mu.Unlock()

	store.queue.enqueue(writeOp{
		desc: "hourly:" + role + ":" + column,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"INSERT INTO `state_hourly` (`role_name`, `"+column+"`) VALUES (?, ?) "+
					"ON DUPLICATE KEY UPDATE `"+column+"` = VALUES(`"+column+"`)", role, at)
			if err != nil {
				return fmt.Errorf("mark hourly %s/%s: %w", role, column, err)
			}
			return nil
		},
	})
}

func hourlyColumnValid(column string) bool {
	for _, candidate := range hourlyColumns {
		if candidate == column {
			return true
		}
	}
	return false
}

// SetHourlyLevel cập nhật level nhìn thấy gần nhất (check lên cấp).
func (store *Store) SetHourlyLevel(role string, level int32, at time.Time) {
	if store == nil || store.closed.Load() {
		return
	}
	role = strings.ToLower(strings.TrimSpace(role))
	at = sqlSecond(at)
	store.mu.Lock()
	state := store.hourly[role]
	state.LastLevelSeen = level
	store.hourly[role] = state
	store.mu.Unlock()

	store.queue.enqueue(writeOp{
		desc: "hourly_level:" + role,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"INSERT INTO `state_hourly` (`role_name`, `last_level_seen`, `last_level_check_at`) "+
					"VALUES (?, ?, ?) ON DUPLICATE KEY UPDATE `last_level_seen` = VALUES(`last_level_seen`), "+
					"`last_level_check_at` = VALUES(`last_level_check_at`)", role, level, at)
			if err != nil {
				return fmt.Errorf("set hourly level %s: %w", role, err)
			}
			return nil
		},
	})
}

// UpsertKin ghi tộc (lập mới hoặc cập nhật tộc trưởng). Idempotent.
func (store *Store) UpsertKin(name, leader string) {
	if store == nil || store.closed.Load() || strings.TrimSpace(name) == "" {
		return
	}
	store.mu.Lock()
	key := strings.ToLower(name)
	info := store.kin[key]
	info.Name, info.Leader = name, leader
	if info.Members == nil {
		info.Members = map[string]string{}
	}
	if info.Friends == nil {
		info.Friends = map[string]map[string]struct{}{}
	}
	store.kin[key] = info
	store.mu.Unlock()

	store.queue.enqueue(writeOp{
		desc: "kin:" + name,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				// [FIX_MYSQL55_SCHEMA 2026-09-06] created_at là DATETIME (MySQL 5.5 chỉ
				// cho MỘT cột TIMESTAMP tự động mỗi bảng) nên phải tự ghi NOW() lúc
				// INSERT; ON DUPLICATE KEY UPDATE không đụng vào nên giá trị lập tộc
				// lần đầu được giữ nguyên và câu lệnh vẫn idempotent.
				"INSERT INTO `kin` (`kin_name`, `leader_role`, `created_at`) VALUES (?, ?, NOW()) "+
					"ON DUPLICATE KEY UPDATE `leader_role` = VALUES(`leader_role`)", name, leader)
			if err != nil {
				return fmt.Errorf("upsert kin %s: %w", name, err)
			}
			return nil
		},
	})
}

// UpsertKinMember ghi thành viên tộc + chức vụ (bổ nhiệm). Idempotent.
func (store *Store) UpsertKinMember(kin, role, office string) {
	if store == nil || store.closed.Load() || strings.TrimSpace(kin) == "" || strings.TrimSpace(role) == "" {
		return
	}
	if office == "" {
		office = "member"
	}
	store.mu.Lock()
	key := strings.ToLower(kin)
	info := store.kin[key]
	info.Name = kin
	if info.Members == nil {
		info.Members = map[string]string{}
	}
	if info.Friends == nil {
		info.Friends = map[string]map[string]struct{}{}
	}
	info.Members[strings.ToLower(role)] = office
	store.kin[key] = info
	store.mu.Unlock()

	store.queue.enqueue(writeOp{
		desc: "kin_member:" + kin + ":" + role,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"INSERT INTO `kin_member` (`kin_name`, `role_name`, `office`, `joined_at`) VALUES (?, ?, ?, NOW()) "+
					"ON DUPLICATE KEY UPDATE `office` = VALUES(`office`)", kin, role, office)
			if err != nil {
				return fmt.Errorf("upsert kin member %s/%s: %w", kin, role, err)
			}
			return nil
		},
	})
}

// UpsertKinFriend ghi quan hệ hảo hữu trong tộc. Idempotent.
func (store *Store) UpsertKinFriend(kin, role, friend string) {
	if store == nil || store.closed.Load() || strings.TrimSpace(kin) == "" ||
		strings.TrimSpace(role) == "" || strings.TrimSpace(friend) == "" {
		return
	}
	store.mu.Lock()
	kinKey := strings.ToLower(kin)
	info := store.kin[kinKey]
	info.Name = kin
	if info.Members == nil {
		info.Members = map[string]string{}
	}
	if info.Friends == nil {
		info.Friends = map[string]map[string]struct{}{}
	}
	roleKey := strings.ToLower(role)
	if info.Friends[roleKey] == nil {
		info.Friends[roleKey] = map[string]struct{}{}
	}
	info.Friends[roleKey][strings.ToLower(friend)] = struct{}{}
	store.kin[kinKey] = info
	store.mu.Unlock()
	store.queue.enqueue(writeOp{
		desc: "kin_friend:" + kin + ":" + role + ":" + friend,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"INSERT IGNORE INTO `kin_friend` (`kin_name`, `role_name`, `friend_role`) VALUES (?, ?, ?)",
				kin, role, friend)
			if err != nil {
				return fmt.Errorf("upsert kin friend %s/%s/%s: %w", kin, role, friend, err)
			}
			return nil
		},
	})
}

// UpsertTong ghi bang. Idempotent.
func (store *Store) UpsertTong(name, leader string) {
	if store == nil || store.closed.Load() || strings.TrimSpace(name) == "" {
		return
	}
	store.mu.Lock()
	key := strings.ToLower(name)
	info := store.tong[key]
	info.Name, info.Leader = name, leader
	if info.Kins == nil {
		info.Kins = map[string]string{}
	}
	store.tong[key] = info
	store.mu.Unlock()

	store.queue.enqueue(writeOp{
		desc: "tong:" + name,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"INSERT INTO `tong` (`tong_name`, `leader_role`, `created_at`) VALUES (?, ?, NOW()) "+
					"ON DUPLICATE KEY UPDATE `leader_role` = VALUES(`leader_role`)", name, leader)
			if err != nil {
				return fmt.Errorf("upsert tong %s: %w", name, err)
			}
			return nil
		},
	})
}

// UpsertTongKin ghi một tộc đã vào bang (kèm chức vụ nếu bổ nhiệm). Idempotent.
func (store *Store) UpsertTongKin(tong, kin, office string) {
	if store == nil || store.closed.Load() || strings.TrimSpace(tong) == "" || strings.TrimSpace(kin) == "" {
		return
	}
	if office == "" {
		office = "kin"
	}
	store.mu.Lock()
	key := strings.ToLower(tong)
	info := store.tong[key]
	info.Name = tong
	if info.Kins == nil {
		info.Kins = map[string]string{}
	}
	info.Kins[strings.ToLower(kin)] = office
	store.tong[key] = info
	store.mu.Unlock()

	store.queue.enqueue(writeOp{
		desc: "tong_kin:" + tong + ":" + kin,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"INSERT INTO `tong_kin` (`tong_name`, `kin_name`, `office`, `joined_at`) VALUES (?, ?, ?, NOW()) "+
					"ON DUPLICATE KEY UPDATE `office` = VALUES(`office`)", tong, kin, office)
			if err != nil {
				return fmt.Errorf("upsert tong kin %s/%s: %w", tong, kin, err)
			}
			return nil
		},
	})
}

// SetConfig ghi một cặp config một lần (idempotent).
func (store *Store) SetConfig(key, value string) {
	if store == nil || store.closed.Load() || key == "" {
		return
	}
	store.mu.Lock()
	store.configKV[key] = value
	store.mu.Unlock()

	store.queue.enqueue(writeOp{
		desc: "config:" + key,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"INSERT INTO `bot_config` (`config_key`, `config_value`) VALUES (?, ?) "+
					"ON DUPLICATE KEY UPDATE `config_value` = VALUES(`config_value`)", key, value)
			if err != nil {
				return fmt.Errorf("set config %s: %w", key, err)
			}
			return nil
		},
	})
}

// ---------- Persistence fence (started/pending -> completed) ----------

// BeginOp ghi PENDING ĐỒNG BỘ trước khi gửi hành động vào game. Trả về dedup
// key để CompleteOp sau này. Nếu lỗi DB thì trả error — người gọi phải bỏ qua
// hành động lần này (không gửi lệnh game khi chưa có hàng rào).
func (store *Store) BeginOp(ctx context.Context, role, kind, payload string) (string, error) {
	if store == nil || store.closed.Load() {
		return "", errors.New("gamestate: store closed")
	}
	dedupKey := buildDedupKey(role, kind, payload)
	opCtx, cancel := context.WithTimeout(ctx, store.cfg.Timeout)
	defer cancel()
	// [FIX_PENDING_COMPLETED_GUARD 2026-09-05] Một fence đã COMPLETED là
	// bằng chứng hành động một-lần đã ACK. Không được gửi lại chỉ vì state
	// nghiệp vụ chưa kịp mirror sau crash; caller phải chờ snapshot reconcile.
	var status string
	statusErr := store.db.QueryRowContext(opCtx,
		"SELECT `status` FROM `pending_op` WHERE `dedup_key` = ?", dedupKey).Scan(&status)
	if statusErr == nil && status == pendingStatusCompleted {
		return "", errOpAlreadyCompleted
	}
	if statusErr == nil && status == pendingStatusPending {
		store.mu.RLock()
		_, recovered := store.recoveredPending[dedupKey]
		store.mu.RUnlock()
		if recovered {
			return "", errOpPendingRecovery
		}
	}
	if statusErr != nil && !errors.Is(statusErr, sql.ErrNoRows) {
		return "", fmt.Errorf("check pending op %s: %w", dedupKey, statusErr)
	}
	if err := insertPendingOpSync(opCtx, store.db, dedupKey, strings.ToLower(strings.TrimSpace(role)), kind, payload); err != nil {
		return "", err
	}
	// [FIX_PENDING_CACHE 2026-09-05] pendingOps trong RAM phải thấy cả op MỚI
	// của phiên này, không chỉ op sót của lần chạy trước: gameStateFencePending
	// và log đối soát lúc login đọc đúng trạng thái hiện hành.
	role = strings.ToLower(strings.TrimSpace(role))
	store.mu.Lock()
	found := false
	for index, record := range store.pendingOps {
		if record.DedupKey == dedupKey {
			found = true
			store.pendingOps[index].RoleName = role
			store.pendingOps[index].Kind = kind
			store.pendingOps[index].Payload = payload
			break
		}
	}
	if !found {
		store.pendingOps = append(store.pendingOps, pendingOpRecord{
			DedupKey: dedupKey, RoleName: role, Kind: kind, Payload: payload,
		})
	}
	store.mu.Unlock()
	return dedupKey, nil
}

// CompleteOp đánh dấu op đã được game server ACK (ghi nền, idempotent). Cache
// RAM gỡ op khỏi danh sách chờ ngay lập tức để gate fence nhìn thấy "xong".
func (store *Store) CompleteOp(dedupKey string) {
	if store == nil || store.closed.Load() || dedupKey == "" {
		return
	}
	store.mu.Lock()
	for index, record := range store.pendingOps {
		if record.DedupKey == dedupKey {
			store.pendingOps = append(store.pendingOps[:index], store.pendingOps[index+1:]...)
			break
		}
	}
	delete(store.recoveredPending, dedupKey)
	store.mu.Unlock()
	store.queue.enqueue(upsertPendingOpStatus(dedupKey, pendingStatusCompleted))
}

// buildDedupKey sinh khóa chống trùng cho một op. Payload tham gia key nên
// cùng loại hành động nhưng giá trị khác nhau vẫn là op khác nhau.
func buildDedupKey(role, kind, payload string) string {
	role = strings.ToLower(strings.TrimSpace(role))
	if payload == "" {
		return role + ":" + kind
	}
	return role + ":" + kind + ":" + payload
}

// ---------- Vòng đời ----------

// Flush ép ghi hết hàng đợi xuống DB trước khi đóng. Gọi khi tắt app bình
// thường, TRƯỚC khi đóng connection.
func (store *Store) Flush(ctx context.Context) bool {
	if store == nil {
		return true
	}
	return store.queue.Flush(ctx)
}

// Close flush (nếu chưa) rồi đóng connection.
func (store *Store) Close() error {
	if store == nil {
		return nil
	}
	if store.closed.CompareAndSwap(false, true) {
		store.queue.Flush(context.Background())
	}
	setGlobalDB(nil)
	return store.db.Close()
}

// QueueStats trả về số retry, số op đang park (lỗi cố định chờ retry xoay
// vòng) và lỗi gần nhất của persistence queue.
func (store *Store) QueueStats() (int64, int, error) {
	if store == nil {
		return 0, 0, nil
	}
	retried, parked, lastErr := store.queue.Stats()
	return retried, parked, lastErr
}
