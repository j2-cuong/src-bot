package botbehavior

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsequip"
	"kiemthe/bot-platform/bot-runtime/gsfaction"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsskill"
)

// NewbieBag là Túi Tân Thủ {18,1,351,1} — vật phẩm nhân vật mới được cấp sẵn
// lúc đăng nhập lần đầu ($GS\script\player\playerevent.lua:173).
//
// Đây là cửa vào của cả ba việc: nhập môn, nhận đồ hỗ trợ và (gián tiếp) mặc
// đồ. Túi Quà Hỗ Trợ {18,1,2082,1} là vật phẩm KHÁC, dòng cấp nó đã bị comment
// trên server nên bot không trông vào.
var NewbieBag = gsitem.Template{Genre: 18, Detail: 1, Particular: 351, Level: 1}

// MysticReins là Dây Cương Thần Bí — vật phẩm đổi lấy một con ngựa trong bốn
// con cho sẵn.
//
// Server đang chạy có HAI bản mang cùng tên, khác nhau ở hạn dùng của ngựa và ở
// chuỗi dòng xác nhận ($GS\setting\item\001\other\scriptitem.txt:375 và :1075).
// Cả hai dùng chung class `shenmijiangsheng`, cùng một cây hộp thoại, nên bot
// nhận cả hai và không cần biết mình đang cầm bản nào.
var MysticReins = []gsitem.Template{
	{Genre: 18, Detail: 1, Particular: 237, Level: 1},
	{Genre: 18, Detail: 1, Particular: 638, Level: 1},
}

// Các chuỗi phải khớp trong hộp thoại. Nguồn: $GS\script\event\minievent\
// newplayergift.lua, $GS\script\npc\faction\menpainpc.lua và
// $GS\script\item\class\shenmijiangsheng{,2}.lua.
//
// Khớp theo tiền tố sau khi bóc tag màu, vì server CẮT mỗi lựa chọn còn 100
// byte (KLuaPlayer::LuaSelect) và chuỗi tiếng Việt tốn 2-3 byte mỗi ký tự có dấu.
const (
	optionJoinFaction = "Gia nhập môn phái"
	optionJoinConfirm = "Sư phụ, xin nhận của đệ tử một lạy."
	optionJoinAck     = "Đệ tử xin tuân lệnh"
	optionSupportMenu = "Hỗ Trợ Tân Thủ"
	optionSupportGear = "Trang Bị 7x"
	// optionHorseCancel là TIỀN TỐ chung của dòng huỷ trong cả hai bản dây cương:
	// "Để ta suy nghĩ đã" và "Để ta suy nghĩ lại.". Bot dùng nó để loại dòng huỷ
	// rồi lấy dòng còn lại, thay vì tin vào chỉ số cố định.
	optionHorseCancel = "Để ta suy nghĩ"
)

// horseConfirmOptions là dòng xác nhận đổi ngựa. Hai bản script viết khác nhau
// nên phải thử cả hai: "Chắc chắn sử dụng" (bản 237) và "Được ta chọn con này"
// (bản 638).
var horseConfirmOptions = []string{"Chắc chắn sử dụng", "Được ta chọn con này"}

// onboardState là bước hiện tại của quá trình khởi tạo nhân vật.
type onboardState int

const (
	onboardIdle                 onboardState = iota // chưa bắt đầu hoặc đã dừng hẳn
	onboardWaitReady                                // chờ biết trạng thái nhân vật và tìm ra túi
	onboardExtBags                                  // gắn 3 túi mở rộng lên thanh gắn túi
	onboardJoinOpen                                 // chờ task nhập môn mở túi tân thủ
	onboardJoinRoot                                 // đã dùng túi, chờ menu gốc
	onboardJoinPick                                 // chờ menu 12 môn phái
	onboardJoinConfirm                              // chờ hộp thoại bái sư
	onboardJoinAck                                  // chờ hộp thoại xác nhận đã nhập môn
	onboardJoinVerify                               // chờ gói 124 báo nFaction đã đổi
	onboardRouteVerify                              // đã gửi cộng điểm, chờ nRouteId đổi
	onboardGearOpen                                 // chờ task cấp đồ mở lại túi tân thủ
	onboardGearRoot                                 // đã dùng túi lần hai, chờ menu gốc
	onboardGearSupport                              // chờ menu "Hỗ Trợ Tân Thủ"
	onboardGearFaction                              // chờ menu chọn phái của bộ đồ
	onboardGearRoute                                // chờ menu chọn hệ phái của bộ đồ
	onboardGearWait                                 // chờ trang bị vào túi
	onboardSignet                                   // xin Ngũ Hành Ấn rồi chờ nó vào túi
	onboardHorseStart                               // chờ task ngựa bắt đầu đổi dây cương
	onboardHorsePick                                // đã dùng dây cương, chờ menu 4 con ngựa
	onboardHorseConfirm                             // chờ hộp thoại xác nhận đổi ngựa
	onboardHorseWait                                // chờ ngựa vào túi
	onboardEquip                                    // đang lần lượt mặc
	onboardProfileRepairPending                     // nhường item lane cho equip/craft/forge hoàn thiện 10 món +8
	onboardDone                                     // xong
	onboardFailed                                   // dừng vì lỗi, không tự thử lại
)

// name trả về tên bước để in ra log.
func (s onboardState) name() string {
	switch s {
	case onboardWaitReady:
		return "wait_ready"
	case onboardExtBags:
		return "ext_bags"
	case onboardJoinOpen:
		return "join_open"
	case onboardJoinRoot:
		return "join_root"
	case onboardJoinPick:
		return "join_pick"
	case onboardJoinConfirm:
		return "join_confirm"
	case onboardJoinAck:
		return "join_ack"
	case onboardJoinVerify:
		return "join_verify"
	case onboardRouteVerify:
		return "route_verify"
	case onboardGearOpen:
		return "gear_open"
	case onboardGearRoot:
		return "gear_root"
	case onboardGearSupport:
		return "gear_support"
	case onboardGearFaction:
		return "gear_faction"
	case onboardGearRoute:
		return "gear_route"
	case onboardGearWait:
		return "gear_wait"
	case onboardSignet:
		return "signet"
	case onboardHorseStart:
		return "horse_start"
	case onboardHorsePick:
		return "horse_pick"
	case onboardHorseConfirm:
		return "horse_confirm"
	case onboardHorseWait:
		return "horse_wait"
	case onboardEquip:
		return "equip"
	case onboardProfileRepairPending:
		return "profile_repair_pending"
	case onboardDone:
		return "done"
	case onboardFailed:
		return "failed"
	}
	return "idle"
}

// active cho biết bước này còn đang chạy dở, tức là bot phải đứng yên.
func (s onboardState) active() bool {
	return s != onboardIdle && s != onboardProfileRepairPending && s != onboardDone && s != onboardFailed
}

func (s onboardState) waitsForDialog() bool {
	switch s {
	case onboardJoinRoot, onboardJoinPick, onboardJoinConfirm, onboardJoinAck,
		onboardGearRoot, onboardGearSupport, onboardGearFaction, onboardGearRoute,
		onboardHorsePick, onboardHorseConfirm:
		return true
	default:
		return false
	}
}

type pendingUIKind uint8

const (
	pendingUINone pendingUIKind = iota
	pendingUISelect
	pendingUIHorseSelect
	pendingUIHorseConfirm
	pendingUIClose
)

func (k pendingUIKind) name() string {
	switch k {
	case pendingUISelect:
		return "select"
	case pendingUIHorseSelect:
		return "horse_select"
	case pendingUIHorseConfirm:
		return "horse_confirm"
	case pendingUIClose:
		return "close"
	default:
		return "none"
	}
}

type pendingUICloseAction uint8

const (
	pendingUICloseNone pendingUICloseAction = iota
	pendingUICloseJoinVerify
	pendingUICloseJoinOptionAbsent
	pendingUICloseFail
	pendingUICloseSkipHorse
	pendingUICloseRetryBag
	pendingUICloseProfileRepair
)

func (a pendingUICloseAction) name() string {
	switch a {
	case pendingUICloseJoinVerify:
		return "join_verify"
	case pendingUICloseJoinOptionAbsent:
		return "join_option_absent"
	case pendingUICloseFail:
		return "fail"
	case pendingUICloseSkipHorse:
		return "skip_horse"
	case pendingUICloseRetryBag:
		return "retry_bag"
	case pendingUICloseProfileRepair:
		return "profile_repair"
	default:
		return "none"
	}
}

type pendingUIOperation struct {
	kind        pendingUIKind
	packet      []byte
	sourceState onboardState
	nextState   onboardState
	deadline    time.Time

	stage  string
	option int
	want   string
	text   string

	closeAction pendingUICloseAction
	reason      string
	keyValues   []any
}

func (p pendingUIOperation) active() bool {
	return p.kind != pendingUINone
}

// OnboardRecoveryDetail identifies an item switch whose final server state can
// no longer be inferred safely from the current session.
type OnboardRecoveryDetail struct {
	Reason           string
	Operation        string
	ItemID           uint32
	ReplacedItemID   uint32
	PickRoom         uint8
	PickX            uint8
	PickY            uint8
	DropRoom         uint8
	DropX            uint8
	DropY            uint8
	SendRevision     uint64
	ConflictRevision uint64
	BlockedRevision  uint64
	ReceiptSeen      bool
	ReceiptSuccess   bool
}

// Onboarder lo phần khởi tạo nhân vật, chạy MỘT LẦN ở lần đăng nhập đầu tiên,
// đúng thứ tự thao tác của người chơi:
//
//  1. Gắn 3 túi mở rộng 15 ô có sẵn lên thanh gắn túi — làm TRƯỚC, vì bước nhận
//     đồ đòi 20 ô trống và bộ đồ có tới 11 món.
//  2. Gia nhập môn phái.
//  3. Chốt hệ phái bằng một điểm kỹ năng.
//  4. Mở Túi Tân Thủ nhận bộ đồ hỗ trợ.
//  5. Đổi Dây Cương Thần Bí lấy một con ngựa, nếu trong túi có.
//  6. Mặc tất cả lên người, mỗi ô trang bị một món.
//
// Ba bước giữa đều là CỬA MỘT CHIỀU phía server:
//
//   - Nhập môn: đổi phái phải qua Tẩy Tuỷ Đảo.
//   - Chốt hệ phái: khoá tới cấp 60.
//   - Nhận đồ: chốt bằng task (3022,1), một nhân vật một lần.
//
// Vì vậy nguyên tắc ở đây ngược với phần bám theo đội trưởng: THÀ DỪNG CÒN HƠN
// ĐOÁN. Mỗi bước chỉ đi tiếp khi tìm đúng dòng cần bấm; sai một chỗ là dừng hẳn
// và ghi log để người vận hành xem, không tự thử lại.
//
// Ngoại lệ là bước đổi ngựa: nó không phải cửa một chiều và không phải điều kiện
// của bước nào khác, nên hỏng ở đó thì bỏ qua chứ không bỏ dở cả bộ đồ.
//
// Mọi hàng rào của server đều trượt trong im lặng (không có gói báo lỗi), nên
// hai mốc quan trọng — đã nhập môn và đã chốt hệ — đều xác nhận bằng gói
// s2c_playerfactiondata chứ không suy từ "đã bấm nút".
type Onboarder struct {
	config       Config
	log          *botlog.Logger
	send         Sender
	character    *gschar.Tracker
	skills       *gsskill.Tracker
	inventory    *gsitem.Inventory
	team         *TeamState
	craftCatalog *CraftCatalog
	// granter / role là kênh xin đồ dùng cho Ngũ Hành Ấn. Xem tickSignet.
	granter      ItemGranter
	role         string
	fenceBlocked bool
	// fenceBlockedSince là lúc hàng rào bắt đầu bị chặn vì LỖI HẠ TẦNG (MySQL
	// sập). Có mốc này thì onboarding không đứng im vô hạn khi DB hỏng lâu:
	// quá fenceBlockTimeout là đi tiếp kèm log lớn. Xem waitFence.
	fenceBlockedSince time.Time
	// signetRequested / signetRequestedAt nhớ một lần xin duy nhất cho mỗi phiên.
	signetRequested   bool
	signetRequestedAt time.Time
	signetRequestID   string

	faction gsfaction.Faction
	route   gsfaction.Route
	// roleCreated là true khi chính phiên này vừa tạo nhân vật. Chỉ dùng để cho
	// phép chạy tiếp trên nhân vật ĐÃ CÓ PHÁI — trường hợp chuỗi khởi tạo bị đứt
	// giữa chừng ở ngay lần chạy trước.
	roleCreated bool
	// profileRecovery marks a reconnect where faction/route are complete but one
	// or more combat slots are empty. The one-time gift is attempted when it is
	// still available; every already-claimed/missing-gift branch then delegates
	// safely to the continuous equip/craft/forge controllers.
	profileRecovery bool

	state      onboardState
	stateSince time.Time
	// stateDeadline advances only while the FSM can actually attempt work.
	// Time spent waiting behind the outbound circuit breaker is paused below.
	stateDeadline time.Time
	throttleAt    time.Time
	// lastAction là lúc gửi gói gần nhất, dùng để giãn nhịp cho giống người thật.
	lastAction time.Time
	// pendingUI retains a one-shot reply only for the FSM state that observed it.
	pendingUI pendingUIOperation
	// bagRetries đếm số lần mở lại túi khi hộp thoại không tới. Mở túi là thao
	// tác vô hại (chỉ sinh hộp thoại) nên thử lại được, khác với bấm chọn.
	bagRetries          int
	retryBagTarget      onboardState
	profileRecoveryNext onboardState

	// equipQueue là danh sách món còn phải mặc, dựng một lần khi vào bước mặc.
	equipQueue []gsitem.Item
	equipIndex int
	// equipSent là lúc gửi lệnh mặc gần nhất; chờ s2c_switchitem rồi mới gửi tiếp.
	equipSent             time.Time
	equipWait             bool
	equipWaitingID        uint32
	equipWaitingRoom      uint8
	equipWaitingX         uint8
	equipWaitingY         uint8
	equipWaitingSlot      uint8
	equipWaitingDropID    uint32
	equipWaitingRevision  uint64
	equipReceiptSeen      bool
	equipReceiptAt        time.Time
	equipTerminalUntil    time.Time
	equipReceiptConflict  bool
	equipResult           gsitem.SwitchResult
	equipConfirmed        bool
	equipConfirmation     string
	equipConflictRevision uint64
	equipConflictLogged   bool
	equipOK               int
	equipFailed           int

	// switchWait đánh dấu đang chờ kết quả một lệnh gắn túi mở rộng.
	switchWait bool
	switchSent time.Time
	// switchItemID là id túi vừa gửi lệnh gắn. Nhớ id chứ không tra ngược theo
	// toạ độ trong gói trả về: hai ô túi có thể đã đổi chỗ trong lúc chờ.
	switchItemID           uint32
	switchWaitingRoom      uint8
	switchWaitingX         uint8
	switchWaitingY         uint8
	switchWaitingSlot      uint8
	switchWaitingDropID    uint32
	switchWaitingRevision  uint64
	switchReceiptSeen      bool
	switchReceiptAt        time.Time
	switchTerminalUntil    time.Time
	switchReceiptConflict  bool
	switchResult           gsitem.SwitchResult
	switchConfirmed        bool
	switchConfirmation     string
	switchConflictRevision uint64
	switchConflictLogged   bool
	// extBagsOn đếm số túi đã gắn được, chỉ để ghi log.
	extBagsOn int
	// extBagFails nhớ id những túi server đã từ chối, để không thử lại mãi.
	extBagFails map[uint32]bool
	// barClaimed đánh dấu ô đã gửi lệnh gắn. Không dựa hẳn vào túi đồ được: thứ
	// tự s2c_syncitem so với s2c_switchitem không có gì bảo đảm, mà chọn trúng
	// ô vừa gắn thì lệnh sau sẽ HOÁN ĐỔI hai túi thay vì gắn thêm.
	barClaimed [gsitem.ExtBagBarSlots]bool

	// routeTries đếm số lần đã gửi lệnh cộng điểm kỹ năng. Mỗi lần server chấp
	// nhận là tiêu một điểm thật, nên con số này bị chặn cứng.
	routeTries   int
	routeRetryAt time.Time

	// horsesBefore là số ngựa trong túi lúc bấm dùng dây cương. Script đổi ngựa
	// xoá dây cương rồi mới AddItem, và cả hai việc đó về bằng gói riêng — đếm
	// ngựa tăng lên là dấu hiệu duy nhất chắc chắn rằng đổi đã xong.
	horsesBefore int

	// Horse recovery is keyed by the exact bag item and inventory revision. A
	// rejected unchanged candidate is retried with bounded backoff instead of
	// reopening the onboarding equip state on every scheduler tick.
	horseRecoveryItemID           uint32
	horseRecoveryRevision         uint64
	horseRecoveryFailures         int
	horseRecoveryRetryAt          time.Time
	horseRecoveryBlocked          bool
	horseReinsRecoveryItemID      uint32
	horseReinsRecoveryRevision    uint64
	lastInventorySnapshotRevision uint64

	recoveryRequired bool
	recoveryDetail   OnboardRecoveryDetail

	profileUpgradeLogKey string
	profileHorseLogKey   string
}

// maxRouteTries là số lần tối đa gửi lệnh chốt hệ phái.
//
// Server báo kết quả bằng s2c_playerfactiondata ngay trong cùng lượt xử lý; gói
// đó không tới nghĩa là lệnh đã trượt, gửi thêm chỉ đốt điểm kỹ năng vô ích.
const (
	maxRouteTries            = 1
	maxHorseRecoveryFailures = 3
	routeSkillRequiredLevel  = 10
)

// NewOnboarder tạo bộ khởi tạo nhân vật.
//
// Ở đây chỉ kiểm phần CẤU HÌNH. Điều kiện thật sự — nhân vật đã có môn phái hay
// chưa — nằm trong gói s2c_synccurplayer, mà lúc dựng Onboarder thì chưa đăng
// nhập xong nên chưa có nó; quyết định đó do tickWaitReady đưa ra.
//
// roleCreated chỉ để mở đường cho một trường hợp: nhân vật ĐÃ CÓ PHÁI nhưng
// chính phiên này vừa tạo ra nó, tức chuỗi khởi tạo đứt giữa chừng ngay trong
// lần chạy trước.
func NewOnboarder(config Config, log *botlog.Logger, send Sender, character *gschar.Tracker,
	skills *gsskill.Tracker, inventory *gsitem.Inventory, team *TeamState, roleCreated bool) *Onboarder {

	return NewOnboarderWithGranter(config, log, send, character, skills, inventory, team,
		roleCreated, nil, "")
}

// NewOnboarderWithGranter thêm kênh xin đồ để bước Ngũ Hành Ấn chạy được.
// Không có granter thì bước đó tự bỏ qua, phần còn lại không đổi.
func NewOnboarderWithGranter(config Config, log *botlog.Logger, send Sender, character *gschar.Tracker,
	skills *gsskill.Tracker, inventory *gsitem.Inventory, team *TeamState, roleCreated bool,
	granter ItemGranter, role string) *Onboarder {

	onboarder := &Onboarder{
		config:      config,
		log:         log,
		send:        send,
		character:   character,
		skills:      skills,
		inventory:   inventory,
		team:        team,
		granter:     granter,
		role:        role,
		roleCreated: roleCreated,
		state:       onboardIdle,
		extBagFails: make(map[uint32]bool),
	}
	faction, ok := gsfaction.Get(config.OnboardFaction)
	if !ok {
		log.Event("ONBOARD_SKIPPED", "reason", "no_faction_configured")
		return onboarder
	}
	route, ok := faction.Route(config.OnboardRoute)
	if !ok {
		log.Error("ONBOARD_CONFIG_INVALID",
			"faction", faction.Name, "route_id", config.OnboardRoute)
		return onboarder
	}
	onboarder.faction = faction
	onboarder.route = route
	onboarder.state = onboardWaitReady
	log.Event("ONBOARD_ARMED",
		"faction_id", faction.ID, "faction", faction.Name,
		"route_id", route.ID, "route", route.Name,
		"skill_id", route.FirstSkillID,
		"role_created", roleCreated)
	return onboarder
}

func (o *Onboarder) SetCraftCatalog(catalog *CraftCatalog) {
	if o != nil {
		o.craftCatalog = catalog
	}
}

// Active cho biết quá trình còn đang chạy. Khi true, bot không đi lang thang:
// hộp thoại script khoá thao tác nhân vật, và đi lại giữa chừng chỉ làm rối.
func (o *Onboarder) Active() bool {
	return o != nil && o.state.active()
}

// BlocksProgression remains true until the authoritative equipment snapshot
// confirms the complete minimum profile. profile_repair_pending deliberately
// does not count as Active because repair controllers must run in that phase.
//
// onboardFailed KHÔNG chặn. Đây là trạng thái MỘT CHIỀU: fail() cố ý không thử
// lại vì một chuỗi hộp thoại đã lệch thì chạy lại chỉ hỏng thêm. Nhưng "khởi
// tạo đã bỏ cuộc" và "khởi tạo còn đang chạy" là hai câu trả lời khác hẳn nhau.
// Gộp chúng làm một biến việc bỏ cuộc thành bản án chung thân: nhân vật bị park
// mọi task tới hết phiên mà không còn đường nào hạ cờ xuống.
//
// Hồ sơ trang bị có thiếu thật hay không thì đã có cổng riêng trả lời —
// loginStateGaps / minimum_combat_profile_pending — và cổng đó đọc ảnh chụp
// nên tự sửa được khi trang bị về. Đứng im vĩnh viễn thì không sửa được gì.
func (o *Onboarder) BlocksProgression() bool {
	if o == nil {
		return false
	}
	return o.state != onboardIdle && o.state != onboardDone && o.state != onboardFailed
}

func (o *Onboarder) ProfileRepairPending() bool {
	return o != nil && o.state == onboardProfileRepairPending
}

// WaitingForSnapshot cho biết khởi tạo mới chỉ ĐANG CHỜ NHÌN, chưa quyết định
// gì và chưa gửi gói nào.
//
// onboardWaitReady là bước đọc ảnh chụp nhân vật để biết đã nhập môn chưa. Nó
// tính là "đang khởi tạo" theo active()/BlocksProgression(), nên trong lúc nó
// chạy thì mọi task ngoài onboarding đều bị park. Với một nhân vật MỚI thì đúng.
// Với một nhân vật đã chơi xong từ lượt trước và vừa đăng nhập lại, hoặc vừa
// bàn giao GameServer, thì đây chỉ là một quãng vài giây chờ gói — và trong
// quãng đó nó KHÔNG được phép lật đổ những việc đang chạy dở.
//
// Đo trên log 30/08/2026 (lượt 2, 300 nhân vật đã hoàn tất info từ lượt 1):
// 2.833 dòng block_reason=onboarding_progression_blocked:wait_ready, phủ ĐỦ CẢ
// 300 char_id, và 874 lần ONBOARD_ARMED cho 300 nhân vật — tức trung bình mỗi
// nhân vật vào lại bước này gần ba lần vì bàn giao GameServer.
func (o *Onboarder) WaitingForSnapshot() bool {
	return o != nil && o.state == onboardWaitReady
}

// ReceiptOverdue cho biết lượt chờ biên nhận hiện tại đã quá hạn của chính bước
// đó, tức đã tới lúc cho bước chạy lại để nó tự kết luận.
//
// Vì sao cần một hàm riêng thay vì để nơi gọi tự đo: InFlight() trả true cho
// một chuỗi trạng thái, và nơi gọi (reconcileOnboarding) biến true đó thành
// WAITING_RECEIPT. Nhưng WAITING_RECEIPT KHÔNG CHẠY BƯỚC — mà chính bước mới là
// chỗ gọi Tick(), và Tick() mới là chỗ failAfter() đo giờ. Nói cách khác: cái
// hạn giờ duy nhất có thể gỡ bế tắc lại nằm sau đúng cái cổng đang gây bế tắc.
//
// Hậu quả đo được trên log 30/08/2026: Heimdall (7a331bd878ce) đứng ở
// join_verify từ 13:24:10 tới hết phiên, mọi task khác đều mang
// block_reason=onboarding_progression_blocked:join_verify. Nhân vật này giữ cả
// ba lease Action/Item/Dialog suốt quãng đó, nên không trận pháp, không chế đồ,
// không cộng điểm kỹ năng, không du long, không cường hoá — đúng mục 9 của báo
// cáo vận hành. Đây là đúng cái bẫy "reconcile phải có lối thoát READY".
//
// Hạn dùng ở đây là hạn của chính bước (OnboardStepTimeout) đo từ stateSince,
// cùng một thước mà failAfter dùng, nên mở cổng ra là bước chạy và tự quyết
// ngay trong lượt đó — không thêm một đồng hồ thứ hai lệch pha.
func (o *Onboarder) ReceiptOverdue(now time.Time) bool {
	if o == nil || !o.InFlight() || o.stateSince.IsZero() || now.IsZero() {
		return false
	}
	limit := o.config.OnboardStepTimeout
	if limit <= 0 {
		return false
	}
	return now.Sub(o.stateSince) >= limit
}

// RecoveryRequired reports a fail-closed onboarding switch that needs a fresh
// authoritative login snapshot before any item workflow may continue.
func (o *Onboarder) RecoveryRequired() bool {
	return o != nil && o.recoveryRequired
}

func (o *Onboarder) RecoveryDetail() (OnboardRecoveryDetail, bool) {
	if o == nil || !o.recoveryRequired {
		return OnboardRecoveryDetail{}, false
	}
	return o.recoveryDetail, true
}

// InFlight reports only requests that have already left the client and still
// need an authoritative reply. An active onboarding phase may otherwise be a
// local delay, a throttled send, or a dialog/snapshot wait.
func (o *Onboarder) InFlight() bool {
	if o == nil {
		return false
	}
	if o.equipWait || o.switchWait {
		return true
	}
	switch o.state {
	case onboardJoinRoot, onboardJoinPick, onboardJoinConfirm, onboardJoinAck,
		onboardJoinVerify, onboardGearRoot, onboardGearSupport,
		onboardGearFaction, onboardGearRoute, onboardGearWait, onboardHorsePick,
		onboardHorseConfirm, onboardHorseWait:
		return !o.pendingUI.active()
	case onboardRouteVerify:
		// Recovery enters route_verify locally when faction/route data is already
		// present. Only a sent skill-point request owns an outbound receipt.
		return o.routeTries > 0
	default:
		return false
	}
}

// Nhịp của quá trình khởi tạo nhân vật phải bám theo SỰ KIỆN, không theo đồng hồ.
//
// Đo trên log 26/08/2026 (36 nhân vật, 56 lượt khởi tạo trọn vẹn): tổng thời
// gian khởi tạo có trung vị 25,1 giây, bách phân vị 90 là 27,2 và lớn nhất 28,4
// — một cụm rất chặt, tức đây là chi phí CỐ ĐỊNH chứ không phải lỗi hay server
// chậm. Tách nhỏ ra thì thấy ngay: server trả lời mỗi bước với trung vị 221 ms
// (540 mẫu, bách phân vị 90 là 225 ms), nhưng khoảng cách từ lúc bước trước
// xong (`ONBOARD_*_OK`) tới lúc gửi bước kế tiếp có trung vị 669 ms. Tức mỗi
// bước là 221 ms việc thật cộng khoảng 450 ms CHỜ SUÔNG.
//
// Chỗ chờ suông đó là `onboardingStepResult`: nó trả Cooldown với
// NextEligibleAt = now + taskPollInterval sau MỌI bước, kể cả bước mà server đã
// xác nhận xong. Với 15 cặp gửi/nhận đo được cho mỗi nhân vật, cộng các bước mở
// túi, chọn ngựa và cộng điểm kỹ năng, khoảng 12 giây trong 25 giây là đồng hồ
// 500 ms. Nó cũng là thứ sinh ra vẻ "vấp": ONBOARD_GRANT_ITEMS đổi trạng thái
// 118 lần mỗi phiên (11.325 dòng / 96 phiên) trong 25 giây, quay vòng
// READY -> WAITING_RECEIPT -> READY -> COOLDOWN, trong khi số dòng _SENT/_ACK/_OK
// khớp nhau tuyệt đối (432/432/432 và 108/108/108) — không lệnh nào phải gửi lại.
//
// Bỏ đồng hồ đó KHÔNG làm tăng một gói nào: vẫn đúng chừng ấy lệnh, chỉ bớt
// thời gian chết giữa chúng.
const (
	// onboardExternalPoll là nhịp hỏi lại khi bước hiện tại chờ một điều kiện
	// NGOÀI bot: vật phẩm rơi vào túi, ảnh chụp nhân vật về, hộp thoại tới.
	// Giữ nguyên taskPollInterval vì ở những bước đó bot thật sự không làm gì
	// khác được.
	onboardExternalPoll = taskPollInterval

	// fenceBlockTimeout là hạn chịu đựng khi hàng rào PENDING không ghi được vì
	// LỖI HẠ TẦNG (MySQL sập). Quá hạn thì onboarding đi tiếp không hàng rào:
	// mất một lớp đối soát crash còn hơn cả dàn nhân vật đứng im vô thời hạn.
	fenceBlockTimeout = 5 * time.Minute

	// onboardThrottleJitter giãn các lần thử lại sau khi bị trần gói chặn.
	//
	// Cần jitter vì ở quy mô vài trăm nhân vật, một mốc lùi CỐ ĐỊNH khiến mọi
	// bot bị chặn cùng thức dậy đúng một thời điểm và lại cùng bị chặn. Suy từ
	// tên vai nên không cần nguồn ngẫu nhiên và ổn định qua các lần chạy.
	onboardThrottleJitter = 400 * time.Millisecond
)

// NextStepAt cho biết bước KẾ TIẾP của quá trình khởi tạo đến hạn lúc nào.
//
// Trả về due = true nghĩa là bot có thể hành động ngay ở nhịp sau: bước trước
// đã có xác nhận của server và bước này chỉ chờ chính bot gửi lệnh. Trả về một
// mốc thời gian nghĩa là đang chờ thứ gì đó không nằm trong tay bot.
//
// Cùng khuôn với Follower.NextDecisionAt: bộ lập lịch không được đánh thức một
// tác vụ sớm hơn lúc nó thật sự làm được việc, mà cũng không được bắt nó ngủ
// khi việc đã sẵn sàng.
func (o *Onboarder) NextStepAt(now time.Time) (time.Time, bool) {
	if o == nil || !o.state.active() {
		return time.Time{}, true
	}
	// Vừa bị trần gói chặn ngay trong nhịp này. Quay lại ngay chỉ để bị chặn
	// tiếp là cách nhanh nhất biến một lane chật thành một vòng lặp nóng.
	if !o.throttleAt.IsZero() {
		return now.Add(onboardExternalPoll + o.throttleJitter()), false
	}
	// Hai hàng đợi này được Tick xử lý ngay ở đầu, không chờ gì cả.
	if o.retryBagTarget != onboardIdle || o.profileRecoveryNext != onboardIdle {
		return time.Time{}, true
	}
	// Hộp thoại đã gửi đi thì hạn của nó là hạn của pendingUI.
	if o.pendingUI.active() {
		return now.Add(onboardExternalPoll), false
	}
	if o.fenceBlocked {
		switch {
		case o.beginPermanentFence(o.state):
			o.fenceBlocked = false
			o.fenceBlockedSince = time.Time{}
		case !o.fenceBlockedSince.IsZero() && now.Sub(o.fenceBlockedSince) >= fenceBlockTimeout:
			// [FIX_FENCE_LIVENESS 2026-09-06] MySQL sập lâu thì cả dàn nhân vật
			// đứng im ở bước onboarding — tệ hơn nhiều so với việc mất một lớp
			// đối soát crash. Quá hạn thì đi tiếp và ghi log LỚN để vận hành
			// biết chính xác nhân vật nào chạy mà chưa có hàng rào.
			o.log.Event("ONBOARD_FENCE_BLOCK_TIMEOUT", "state", o.state.name(),
				"blocked_for", now.Sub(o.fenceBlockedSince).Round(time.Second).String(),
				"policy", "proceed_without_fence_db_unavailable")
			o.fenceBlocked = false
			o.fenceBlockedSince = time.Time{}
		default:
			return now.Add(onboardExternalPoll), false
		}
	}
	switch o.state {
	case onboardExtBags:
		// Chờ s2c_switchitem thì là việc của server; còn lại là gửi túi kế tiếp.
		if o.switchWait {
			return now.Add(onboardExternalPoll), false
		}
		return time.Time{}, true
	case onboardEquip:
		// Bước nặng nhất: 12 món mỗi nhân vật (432 dòng ONBOARD_EQUIP_SENT / 36).
		if o.equipWait {
			return now.Add(onboardExternalPoll), false
		}
		return time.Time{}, true
	case onboardJoinOpen, onboardGearOpen, onboardHorseStart:
		// Ba bước này chỉ gửi một gói rồi đổi trạng thái.
		return time.Time{}, true
	case onboardRouteVerify:
		// Chưa gửi lần cộng điểm nào thì gửi được ngay; đã gửi rồi thì chờ
		// nRouteId đổi trong ảnh chụp.
		if o.routeTries == 0 {
			return time.Time{}, true
		}
		return now.Add(onboardExternalPoll), false
	default:
		// wait_ready, gear_wait, signet, horse_wait và các bước chờ hộp thoại:
		// tất cả đều chờ một điều kiện ngoài bot.
		return now.Add(onboardExternalPoll), false
	}
}

// throttleJitter là độ lệch cố định theo tên vai, trong khoảng
// [0, onboardThrottleJitter).
func (o *Onboarder) throttleJitter() time.Duration {
	hash := uint64(14695981039346656037)
	for index := 0; index < len(o.role); index++ {
		hash ^= uint64(o.role[index])
		hash *= 1099511628211
	}
	return time.Duration(hash % uint64(onboardThrottleJitter))
}

// Phase trả về tên bước hiện tại để ghi vào log định kỳ.
func (o *Onboarder) Phase() string {
	if o == nil {
		return "idle"
	}
	return o.state.name()
}

// Handle nhận các gói mà Onboarder quan tâm ngoài hộp thoại: kết quả đổi chỗ
// vật phẩm khi đang mặc đồ. Trả về true nếu gói đã được xử lý ở đây.
func (o *Onboarder) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if o == nil {
		return false
	}
	switch packet.Protocol {
	case gsitem.ProtocolSwitchResult:
		if !o.switchWait && !o.equipWait {
			return false
		}
		return o.onSwitchResult(packet.Payload, now)
	case gsitem.ProtocolSwitchEnd:
		if !o.switchWait && !o.equipWait {
			return false
		}
		// "Đã xử lý xong", không phải "đã thành công". Server luôn gửi gói này,
		// còn s2c_switchitem thì KHÔNG: hai nhánh đầu của c2sSwitchItem
		// (m_bForbidMoveAndThrowItem, IsDupedItem) thoát trước khi gọi
		// SwitchItem ($OLDSRC kplayeritem.cpp:3307-3336).
		//
		// ⇒ nhận 141 mà chưa thấy 126 = đã trượt. Xử lý luôn thay vì ngồi chờ
		// hết thời gian chờ.
		o.onSwitchEnd(now)
		return true
	case gsskill.ProtocolS2C:
		if points, ok := gsskill.ParseSkillPoint(packet.Payload); ok {
			o.log.Debug("ONBOARD_SKILL_POINTS_LEFT", "points", points)
		}
		return false
	}
	return false
}

// Tick chạy các bước không do hộp thoại thúc đẩy: mở túi, cộng điểm kỹ năng,
// chờ vật phẩm, mặc đồ, và canh thời gian chờ.
//
// Trả về true khi quá trình còn đang chạy, để nơi gọi giữ bot đứng yên.
func (o *Onboarder) Tick(now time.Time) bool {
	if o == nil || !o.state.active() {
		return false
	}
	o.resumeThrottleClock(now)
	if o.stateSince.IsZero() {
		o.resetStateClock(now)
	}
	if o.pendingUI.active() {
		o.retryPendingUI(now)
		return o.state.active()
	}
	if o.retryBagTarget != onboardIdle {
		target := o.retryBagTarget
		o.retryBagTarget = onboardIdle
		o.openBag(now, target)
		return o.state.active()
	}
	if o.profileRecoveryNext != onboardIdle {
		next := o.profileRecoveryNext
		o.profileRecoveryNext = onboardIdle
		o.advance(now, next)
		return o.state.active()
	}

	character := o.character.State()
	switch o.state {
	case onboardWaitReady:
		o.tickWaitReady(character, now)
	case onboardExtBags:
		o.tickExtBags(character, now)
	case onboardJoinOpen:
		o.openBag(now, onboardJoinRoot)
	case onboardJoinVerify:
		o.tickJoinVerify(character, now)
	case onboardRouteVerify:
		o.tickRouteVerify(character, now)
	case onboardGearOpen:
		o.openBag(now, onboardGearRoot)
	case onboardGearWait:
		o.tickGearWait(now)
	case onboardSignet:
		o.tickSignet(now)
	case onboardHorseStart:
		o.startHorse(now)
	case onboardHorseWait:
		o.tickHorseWait(now)
	case onboardEquip:
		o.tickEquip(now)
	default:
		// Các bước còn lại chờ hộp thoại. Quá hạn thì mở lại túi nếu còn lượt,
		// vì hộp thoại có thể đã bị một script khác chen ngang.
		o.tickDialogTimeout(now)
	}
	return o.state.active()
}

// tickWaitReady chờ đủ điều kiện để bắt đầu: đã biết trạng thái nhân vật, chưa
// vào tổ đội, và Túi Tân Thủ đã nằm trong túi đồ.
func (o *Onboarder) tickWaitReady(character gschar.State, now time.Time) {
	if !character.HasCurPlayer {
		o.failAfter(now, o.config.OnboardReadyTimeout, "no_curplayer_sync")
		return
	}
	// Điều kiện chạy đọc từ SERVER, không từ cấu hình: CHƯA CÓ MÔN PHÁI nghĩa là
	// nhân vật vẫn đang ở lần đăng nhập đầu tiên và chưa nhập môn — đúng tình
	// huống cần khởi tạo, bất kể phiên này có tạo nhân vật hay không. Lấy mốc này
	// thay cho "phiên vừa tạo nhân vật" để một lần rớt mạng giữa chừng không bỏ
	// lại một nhân vật không phái vĩnh viễn.
	//
	// Đã có phái nhưng chưa có hệ là một trạng thái khởi tạo dở dang có thể tồn
	// tại qua lần đăng nhập sau. Phải tiếp tục chốt hệ dù roleCreated của phiên
	// mới là false; nếu không bot sẽ mắc kẹt vĩnh viễn ở đúng trạng thái này.
	//
	// Tự phục hồi khi phái hiện tại khớp cấu hình và hệ vẫn bằng 0. Nếu cả phái
	// lẫn hệ đã chốt nhưng một trong 10 ô chiến đấu còn trống, thử lại nhánh nhận
	// và mặc đồ. Nhánh này an toàn khi quà đã nhận: hộp thoại sẽ bàn giao sang
	// auto-equip/craft/forge thay vì biến thành lỗi onboarding vĩnh viễn.
	if character.Faction != 0 && !o.roleCreated {
		if character.Faction == o.faction.ID && character.Route == 0 {
			o.log.Event("ONBOARD_RECOVERING",
				"reason", "route_missing_after_join",
				"faction", character.Faction)
		} else if character.Faction == o.faction.ID && character.Route == o.route.ID {
			_, missing, unknown, under := o.combatProfileStatus()
			if len(missing) == 0 {
				o.log.Event("ONBOARD_PROFILE_REPAIR_PENDING",
					"reason", "combat_equipment_validation_pending_after_join",
					"unknown_slots", equipmentSlotNames(unknown),
					"below_minimum_slots", equipmentSlotNames(under),
					"minimum_enhance", minimumCombatEnhanceTarget,
					"outbound", false)
				o.advance(now, onboardProfileRepairPending)
				return
			}
			o.profileRecovery = true
			o.log.Event("ONBOARD_RECOVERING",
				"reason", "combat_equipment_missing_after_join",
				"faction", character.Faction,
				"route", character.Route,
				"missing_slots", equipmentSlotNames(missing))
		} else {
			o.fail(now, "existing_profile_mismatch",
				"expected_faction", o.faction.ID,
				"expected_route", o.route.ID,
				"observed_faction", character.Faction,
				"observed_route", character.Route)
			return
		}
	}
	// Join2 gọi me.LeaveTeam() (menpainpc.lua:339), nên nhân vật chưa có phái phải
	// chờ rời đội. Recovery đã có đúng phái/hệ chỉ nhận/mặc lại đồ; không để một
	// đội train cũ giữ profile repair đứng vô ích tới hết timeout.
	if o.team != nil && o.team.InTeam() && character.Faction == 0 {
		o.failAfter(now, o.config.OnboardReadyTimeout, "in_team")
		return
	}
	if err := gsfaction.Validate(o.faction.ID, o.route.ID, character.Sex); err != nil {
		o.fail(now, "sex_limit", "error", err.Error(), "sex", character.Sex)
		return
	}

	// Túi mở rộng trước tiên: bước nhận đồ đòi 20 ô trống và bộ đồ có 11 món,
	// nên phải nới túi xong mới đi tiếp.
	o.advance(now, onboardExtBags)
	o.tickExtBags(character, now)
}

// tickExtBags gắn lần lượt các túi mở rộng có sẵn trong hành trang lên thanh
// gắn túi.
//
// Nhân vật mới được cấp 3 túi 15 ô ($GS\script\player\playerevent.lua:182)
// nhưng chúng nằm rời trong hành trang, chưa dùng được. Gắn lên thanh mới nới
// được chỗ chứa: server gọi ResizeRoom cho phòng túi mở rộng tương ứng ngay
// trong KSwitchItem::DropExtBagBar.
//
// Không có túi nào để gắn cũng KHÔNG phải lỗi — nhân vật cũ có thể đã gắn sẵn.
func (o *Onboarder) tickExtBags(character gschar.State, now time.Time) {
	if o.switchWait {
		deadline := o.switchSent.Add(o.config.OnboardStepTimeout)
		if o.switchReceiptSeen {
			deadline = o.switchTerminalUntil
		}
		if now.Before(deadline) {
			return
		}
		reason := "switch_result_and_end_timeout"
		if o.switchReceiptSeen {
			reason = "switch_end_timeout"
			if o.switchReceiptConflict {
				reason = "conflicting_switch_results_end_timeout"
			}
		}
		o.log.Error("ONBOARD_EXTBAG_TERMINAL_TIMEOUT",
			"item_id", o.switchItemID,
			"slot", o.switchWaitingSlot,
			"attached", o.extBagsOn,
			"receipt_seen", o.switchReceiptSeen,
			"receipt_at", o.switchReceiptAt,
			"terminal_deadline", deadline,
			"postcondition_confirmed", o.switchConfirmed,
			"action", "request_authoritative_reconnect")
		o.requireExtBagRecovery(now, reason)
		return
	}
	if now.Sub(o.lastAction) < o.config.OnboardEquipDelay {
		return
	}

	item, slot, ok := o.nextExtBag()
	if !ok {
		o.log.Event("ONBOARD_EXTBAGS_DONE", "attached", o.extBagsOn)
		o.startJoin(character, now)
		return
	}
	if o.stateExpired(now) {
		o.fail(now, "extbag_workflow_timeout", "attached", o.extBagsOn)
		return
	}
	pick, drop, dropOccupied, sendRevision, prepared := o.inventory.SwitchEndpoints(
		item.ID, gsitem.RoomExtBagBar, slot, 0)
	if !prepared {
		o.log.Error("ONBOARD_EXTBAG_PREPARE_CONFLICT",
			"item_id", item.ID, "slot", slot, "inventory_revision", o.inventory.Revision())
		o.lastAction = now
		return
	}
	if dropOccupied {
		// The bar changed after nextExtBag took its snapshot. Do not turn an attach
		// into an accidental swap; the next tick will choose another empty slot.
		o.barClaimed[slot] = true
		o.log.Event("ONBOARD_EXTBAG_SLOT_ALREADY_OCCUPIED",
			"slot", slot, "occupant_item_id", drop.ID, "inventory_revision", sendRevision)
		o.lastAction = now
		return
	}
	if !gsitem.IsExtBag(pick.Template.Genre) || !gsitem.IsBagRoom(pick.Room) {
		o.log.Error("ONBOARD_EXTBAG_PREPARE_CONFLICT",
			"item_id", item.ID, "slot", slot, "reason", "source_changed")
		o.lastAction = now
		return
	}
	if err := o.send.Send(gsitem.BuildAttachExtBag(pick.Room, pick.X, pick.Y, slot)); err != nil {
		if SendThrottled(err) {
			o.pauseThrottleClock(now)
			return
		}
		o.fail(now, "extbag_send_failed", "error", err.Error())
		return
	}
	o.log.Event("ONBOARD_EXTBAG_SENT",
		"item_id", pick.ID,
		"slot", slot, "room", pick.Room, "x", pick.X, "y", pick.Y,
		"replaces_item_id", uint32(0),
		"send_revision", sendRevision,
		"detail", pick.Template.Detail)
	o.barClaimed[slot] = true
	o.switchItemID = pick.ID
	o.switchWaitingRoom = pick.Room
	o.switchWaitingX = pick.X
	o.switchWaitingY = pick.Y
	o.switchWaitingSlot = slot
	o.switchWaitingDropID = 0
	o.switchWaitingRevision = sendRevision
	o.lastAction = now
	o.switchSent = now
	o.switchWait = true
}

// nextExtBag chọn túi mở rộng kế tiếp cần gắn và ô trống trên thanh cho nó.
//
// Kết quả thứ ba là false khi không còn gì để làm: hết túi trong hành trang,
// hoặc thanh đã đầy cả 3 ô.
func (o *Onboarder) nextExtBag() (gsitem.Item, uint8, bool) {
	used := o.barSlotsInUse()
	slot := uint8(0)
	for ; slot < gsitem.ExtBagBarSlots; slot++ {
		if !used[slot] {
			break
		}
	}
	if slot >= gsitem.ExtBagBarSlots {
		return gsitem.Item{}, 0, false
	}
	for _, item := range o.inventory.Snapshot() {
		if !gsitem.IsExtBag(item.Template.Genre) || !gsitem.IsBagRoom(item.Room) {
			continue
		}
		if o.extBagFails[item.ID] {
			continue
		}
		return item, slot, true
	}
	return gsitem.Item{}, 0, false
}

// barSlotsInUse đánh dấu những ô trên thanh gắn túi đã có túi, gộp cả những ô
// bot vừa gửi lệnh gắn nhưng chưa thấy túi đồ cập nhật.
func (o *Onboarder) barSlotsInUse() [gsitem.ExtBagBarSlots]bool {
	used := o.barClaimed
	for _, item := range o.inventory.Snapshot() {
		if item.Room == gsitem.RoomExtBagBar && item.X < gsitem.ExtBagBarSlots {
			used[item.X] = true
		}
	}
	return used
}

// startJoin vào bước nhập môn, hoặc bỏ qua nếu nhân vật đã có phái.
//
// Trạng thái đọc từ server chứ không từ cấu hình, nên chạy lại vẫn an toàn.
func (o *Onboarder) startJoin(character gschar.State, now time.Time) {
	if character.Faction != 0 {
		if character.Faction != o.faction.ID {
			o.fail(now, "faction_mismatch",
				"want", o.faction.ID, "have", character.Faction)
			return
		}
		o.log.Event("ONBOARD_JOIN_SKIP", "reason", "already_joined", "faction", o.faction.Name)
		o.advance(now, onboardRouteVerify)
		return
	}
	o.advance(now, onboardJoinOpen)
}

// tickJoinVerify chờ server xác nhận đã nhập môn.
func (o *Onboarder) tickJoinVerify(character gschar.State, now time.Time) {
	if character.Faction == o.faction.ID {
		o.log.Event("ONBOARD_JOINED", "faction_id", o.faction.ID, "faction", o.faction.Name)
		o.advance(now, onboardRouteVerify)
		return
	}
	if character.Faction != 0 {
		o.fail(now, "joined_wrong_faction", "want", o.faction.ID, "have", character.Faction)
		return
	}
	o.failAfter(now, o.config.OnboardStepTimeout, "join_not_confirmed")
}

// tickRouteVerify chờ server xác nhận đã chốt hệ phái.
//
// MỖI LẦN GỬI LẠI LÀ TIÊU THÊM MỘT ĐIỂM KỸ NĂNG thật, nên không gửi theo chu
// kỳ. Server báo đổi hệ phái bằng s2c_playerfactiondata ngay trong cùng lượt xử
// lý, nên nếu gói đó không tới thì lệnh đã trượt chứ không phải đang chậm — gửi
// thêm cũng vô ích. Chỉ cho đúng một lần thử lại, phòng gói đầu rơi trên đường.
func (o *Onboarder) tickRouteVerify(character gschar.State, now time.Time) {
	if character.Route == o.route.ID {
		o.log.Event("ONBOARD_ROUTE_SET", "route_id", o.route.ID, "route", o.route.Name)
		o.advance(now, onboardGearOpen)
		return
	}
	if character.Route != 0 {
		o.fail(now, "route_mismatch", "want", o.route.ID, "have", character.Route)
		return
	}
	if !character.HasLevel || character.Level < routeSkillRequiredLevel {
		o.failAfter(now, o.config.OnboardStepTimeout, "route_level_not_synced")
		return
	}
	if o.routeTries == 0 {
		points, known, source := o.routeSkillPoints(character)
		if !known {
			o.failAfter(now, o.config.OnboardStepTimeout, "skill_points_not_synced")
			return
		}
		if points <= 0 {
			o.fail(now, "no_skill_points", "level", character.Level, "source", source)
			return
		}
	}
	if o.stateExpired(now) {
		reason := "route_not_confirmed"
		if o.routeTries == 0 {
			reason = "skill_point_send_timeout"
		}
		o.fail(now, reason)
		return
	}
	if o.routeTries < maxRouteTries &&
		!now.Before(o.routeRetryAt) &&
		now.Sub(o.lastAction) >= o.config.OnboardRetryDelay {
		points, known, source := o.routeSkillPoints(character)
		if known && points > 0 {
			o.sendAddSkillPoint(now, points, source)
		}
	}
	if o.routeTries == 0 {
		return
	}
	o.failAfter(now, o.config.OnboardStepTimeout, "route_not_confirmed")
}

// routeSkillPoints prefers the incremental fight-skill stream. A zero from the
// earlier CURPLAYER snapshot is not final while the same-session level grant
// may still be publishing its updated remaining-point count.
func (o *Onboarder) routeSkillPoints(character gschar.State) (int32, bool, string) {
	if o.skills != nil {
		snapshot := o.skills.Snapshot()
		if snapshot.PointsKnown && snapshot.RemainingPoints > 0 {
			return snapshot.RemainingPoints, true, "fight_skill"
		}
	}
	if character.HasSkillPoints && character.SkillPoints > 0 {
		return int32(character.SkillPoints), true, "character"
	}
	if o.skills != nil {
		snapshot := o.skills.Snapshot()
		if snapshot.PointsKnown {
			return snapshot.RemainingPoints, true, "fight_skill"
		}
	}
	if character.HasSkillPoints {
		return int32(character.SkillPoints), true, "character"
	}
	return 0, false, ""
}

// tickGearWait chờ trang bị vào túi sau khi chọn xong hệ phái trong menu.
//
// Không đếm đủ 11 món mới đi tiếp: chỉ cần thấy ít nhất một món trang bị mới là
// đủ để chuyển sang bước mặc, còn lại sẽ được nhặt trong chính vòng mặc.
func (o *Onboarder) tickGearWait(now time.Time) {
	queue := o.pendingEquipment()
	if len(queue) == 0 {
		if o.profileRecovery && o.stateExpired(now) {
			o.delegateProfileRecovery(now, "no_equipment_received")
			return
		}
		o.failAfter(now, o.config.OnboardStepTimeout, "no_equipment_received")
		return
	}
	// Chờ thêm một nhịp cho đủ 11 gói s2c_syncitem rồi mới mặc, để không phải
	// quét lại túi nhiều lần.
	if now.Sub(o.stateSince) < o.config.OnboardGearSettle {
		return
	}
	o.log.Event("ONBOARD_GEAR_RECEIVED", "items", len(queue))
	o.advance(now, onboardSignet)
}

// signetTemplate là Ngũ Hành Ấn của đúng môn phái nhân vật đang theo.
//
// {Genre 1, Detail 16, Particular = nFaction, Level 1}, doc tu bang vat pham
// signet.txt cua server (setting/item/001/equip/general/signet.txt): moi phai
// mot dong, cot particular chay 1..12 theo dung thu tu nFaction. Day cung chinh
// la mon ma Npc.tbMenPaiNpc:OnAskSignet cap bang me.AddItem(1, 16, nFaction, 1, 0)
// khi nhan vat dat cap 60 (script/npc/faction/menpainpc.lua:270).
func (o *Onboarder) signetTemplate() (gsitem.Template, bool) {
	if o == nil || o.faction.ID == 0 {
		return gsitem.Template{}, false
	}
	return gsitem.Template{Genre: 1, Detail: 16, Particular: uint16(o.faction.ID), Level: 1}, true
}

// hasSignet cho biết Ngũ Hành Ấn đã có sẵn — trong túi hoặc đang đeo.
//
// Chỉ soi theo Genre/Detail chứ không theo Particular: một cái ấn của phái khác
// vẫn chiếm ô trang bị signet, nên xin thêm cái nữa cũng không mặc được.
func (o *Onboarder) hasSignet() bool {
	if o == nil || o.inventory == nil {
		return false
	}
	for _, item := range o.inventory.Snapshot() {
		if item.Template.Genre == 1 && item.Template.Detail == 16 {
			return true
		}
	}
	return false
}

// tickSignet xin Ngũ Hành Ấn rồi chờ nó vào túi, ngay trước bước mặc đồ.
//
// Đặt ở đây chứ không thành một tác vụ riêng là có chủ ý: yêu cầu là "cùng
// luồng với mặc đồ lúc ban đầu", và hàng đợi mặc đồ được dựng MỘT LẦN ở
// startEquip. Ấn phải nằm trong túi trước lúc đó thì slotOrder (đã có
// gsitem.SlotSignet) mới đeo nó cùng lượt với cả bộ, không cần thêm vòng nào.
//
// Không có ấn KHÔNG phải lỗi: kênh cấp đồ có thể đang bận, hoặc nhân vật chưa
// đủ điều kiện. Hết hạn chờ thì đi tiếp — bước mặc đồ định kỳ (AUTO_EQUIP /
// EQUIP_NEW_EQUIPMENT) vẫn đeo được khi ấn tới muộn.
func (o *Onboarder) tickSignet(now time.Time) {
	if o.hasSignet() {
		if o.signetRequested {
			o.log.Event("ONBOARD_SIGNET_RECEIVED",
				"faction_id", o.faction.ID, "request_id", o.signetRequestID)
		}
		o.advance(now, onboardHorseStart)
		return
	}
	template, ok := o.signetTemplate()
	if !ok || o.granter == nil || strings.TrimSpace(o.role) == "" {
		o.log.Event("ONBOARD_SIGNET_SKIP", "reason", "granter_or_faction_unavailable")
		o.advance(now, onboardHorseStart)
		return
	}
	if !o.signetRequested {
		requestID, err := o.granter.RequestItem(o.role,
			grantQueueTemplate(template), 1, now)
		if err != nil {
			o.log.Error("ONBOARD_SIGNET_REQUEST_FAILED",
				"faction_id", o.faction.ID, "error", err.Error())
			o.advance(now, onboardHorseStart)
			return
		}
		o.signetRequested = true
		o.signetRequestedAt = now
		o.signetRequestID = requestID
		o.log.Event("ONBOARD_SIGNET_REQUESTED",
			"faction_id", o.faction.ID, "faction", o.faction.Name,
			"genre", template.Genre, "detail", template.Detail,
			"particular", template.Particular, "request_id", requestID)
		return
	}
	if now.Sub(o.signetRequestedAt) < o.config.GrantWait {
		return
	}
	o.log.Event("ONBOARD_SIGNET_SKIP", "reason", "grant_timeout",
		"request_id", o.signetRequestID,
		"waited_seconds", int(now.Sub(o.signetRequestedAt).Seconds()))
	o.advance(now, onboardHorseStart)
}

// startHorse dùng Dây Cương Thần Bí để đổi lấy một con ngựa.
//
// Làm TRƯỚC bước mặc chứ không sau: con ngựa đổi được cũng đi vào cùng ô trang
// bị như mọi món khác, nên để nó có mặt trong túi từ lúc dựng hàng đợi thì cả
// bộ chỉ cần một lượt mặc.
//
// Không có dây cương KHÔNG phải lỗi: nó không nằm trong bộ quà tân thủ mặc định
// mà tới từ nguồn khác, và nhân vật mới đã có sẵn một con ngựa cấp 50.
func (o *Onboarder) startHorse(now time.Time) {
	if o.bestHorseAlreadyAvailable() {
		o.log.Event("ONBOARD_HORSE_SKIP", "reason", "better_horse_already_available")
		o.closeHorseStage("better_horse_already_available")
		o.startEquip(now)
		return
	}
	reins, ok := o.inventory.Find(MysticReins...)
	if !ok || !gsitem.IsBagRoom(reins.Room) {
		o.log.Event("ONBOARD_HORSE_SKIP", "reason", "no_reins")
		o.closeHorseStage("no_reins")
		o.startEquip(now)
		return
	}
	if o.stateExpired(now) {
		o.abandonHorse(now, false, "reins_send_timeout")
		return
	}
	if err := o.send.Send(gsitem.BuildUseItem(reins.Room, reins.X, reins.Y)); err != nil {
		if SendThrottled(err) {
			o.pauseThrottleClock(now)
			return
		}
		o.abandonHorse(now, false, "reins_use_failed", "error", err.Error())
		return
	}
	o.horsesBefore = o.bagHorseCount()
	o.log.Event("ONBOARD_REINS_USED",
		"room", reins.Room, "x", reins.X, "y", reins.Y,
		"particular", reins.Template.Particular, "horses_in_bag", o.horsesBefore)
	o.lastAction = now
	o.advance(now, onboardHorsePick)
}

// chooseHorse bấm một con ngựa trong menu bốn con của dây cương.
//
// Bốn con trong menu (xem reinsHorses) đều là Level=3, ItemValue=480.000 trong
// horse.txt, nên không con nào hơn con nào: lấy dòng đầu không phải dòng huỷ là
// đủ. Đặt OnboardHorseName nếu muốn một tạo hình cụ thể.
func (o *Onboarder) chooseHorse(script gsitem.UIScript, now time.Time) bool {
	index, ok := o.pickHorseOption(script.Options)
	if !ok {
		o.abandonHorse(now, true, "horse_option_missing",
			"options", strings.Join(script.Options, " | "))
		return true
	}
	op := pendingUIOperation{
		kind:      pendingUIHorseSelect,
		packet:    gsitem.BuildSelectUI(int32(index), 0, 0, 0),
		nextState: onboardHorseConfirm,
		option:    index,
		text:      script.Options[index],
	}
	if err := o.sendUI(now, &op); err != nil {
		if SendThrottled(err) {
			return true
		}
		o.handleUIError(now, op, err)
		return true
	}
	o.completeUI(now, op)
	return true
}

// pickHorseOption chọn dòng ngựa cần bấm.
func (o *Onboarder) pickHorseOption(options []string) (int, bool) {
	if want := strings.TrimSpace(o.config.OnboardHorseName); want != "" {
		if index, ok := matchDialogOption(options, want); ok {
			return index, true
		}
		// Tên cấu hình không có trong danh sách thì vẫn đổi ngựa, chỉ là lấy con
		// khác: bốn con tương đương nhau, bỏ cả bước vì gõ sai một cái tên thì
		// thiệt hơn.
		o.log.Event("ONBOARD_HORSE_NAME_ABSENT", "want", want)
	}
	return firstActionableOption(options)
}

// confirmHorse bấm dòng xác nhận của hộp thoại "ngựa sẽ tự động khóa".
func (o *Onboarder) confirmHorse(script gsitem.UIScript, now time.Time) bool {
	index, ok := 0, false
	for _, want := range horseConfirmOptions {
		if index, ok = matchDialogOption(script.Options, want); ok {
			break
		}
	}
	if !ok {
		// Hai bản script viết dòng xác nhận khác nhau, và bản thứ ba nếu có cũng
		// sẽ khác nữa. Cây hộp thoại thì cố định: đúng một dòng đồng ý, một dòng
		// huỷ — loại dòng huỷ ra là còn lại dòng cần bấm.
		index, ok = firstActionableOption(script.Options)
	}
	if !ok {
		o.abandonHorse(now, true, "horse_confirm_missing",
			"options", strings.Join(script.Options, " | "))
		return true
	}
	op := pendingUIOperation{
		kind:      pendingUIHorseConfirm,
		packet:    gsitem.BuildSelectUI(int32(index), 0, 0, 0),
		nextState: onboardHorseWait,
		option:    index,
		text:      script.Options[index],
	}
	if err := o.sendUI(now, &op); err != nil {
		if SendThrottled(err) {
			return true
		}
		o.handleUIError(now, op, err)
		return true
	}
	o.completeUI(now, op)
	return true
}

// tickHorseWait chờ con ngựa vào túi sau khi đã xác nhận.
//
// Script xoá dây cương rồi mới AddItem (shenmijiangsheng.lua:41-44), nên số ngựa
// trong túi tăng lên là mốc chắc chắn nhất — chắc hơn "dây cương đã biến mất",
// vì hai gói đó tới rời nhau.
func (o *Onboarder) tickHorseWait(now time.Time) {
	if o.bagHorseCount() > o.horsesBefore {
		o.log.Event("ONBOARD_HORSE_RECEIVED")
		o.startEquip(now)
		return
	}
	if now.Sub(o.stateSince) >= o.config.OnboardStepTimeout {
		o.abandonHorse(now, false, "horse_not_received")
	}
}

// abandonHorse bỏ bước đổi ngựa và đi thẳng tới bước mặc đồ.
//
// Đây KHÔNG phải fail: đổi ngựa không phải cửa một chiều và không phải điều kiện
// của bước nào khác. Bỏ dở bộ trang bị vì một con ngựa là đánh đổi sai.
func (o *Onboarder) abandonHorse(now time.Time, closeDialog bool, reason string, keyValues ...any) {
	if closeDialog {
		o.closeDialog(now, pendingUICloseSkipHorse, reason, keyValues...)
		return
	}
	o.finishAbandonHorse(now, reason, keyValues...)
}

func (o *Onboarder) finishAbandonHorse(now time.Time, reason string, keyValues ...any) {
	fields := append([]any{"state", o.state.name(), "reason", reason}, keyValues...)
	o.log.Event("ONBOARD_HORSE_SKIPPED", fields...)
	o.closeHorseStage(reason)
	o.startEquip(now)
}

// [FIX_HORSE_COMPLETION_EVIDENCE 2026-09-09] Các lối tắt phải đối soát ngựa
// đã có với inventory; timeout/không có dây cương không tự đóng bước một lần.
func (o *Onboarder) closeHorseStage(reason string) {
	if o == nil || o.role == "" || o.inventory == nil {
		return
	}
	// [FIX_HORSE_COMPLETION_EVIDENCE 2026-09-09] Timeout/không có dây
	// cương không phải ACK nhận ngựa. Chỉ đóng fence khi túi/trang bị chứng minh.
	items := o.inventory.Snapshot()
	proven := wornHorseAvailability(items).state == horseAvailabilityEquipped
	if !proven && o.character != nil {
		_, proven, _ = bestEligibleBagHorse(items, characterFor(o.character.State()), o.craftCatalog)
	}
	if !proven {
		return
	}
	gameStateMarkPermanent(o.role, "horse_done")
	gameStateCompleteFenceRole(o.role, gameStateFenceHorse)
	o.log.Event("ONBOARD_HORSE_STAGE_CLOSED", "reason", reason,
		"fence", gameStateFenceHorse)
}

// bagHorseCount đếm số ngựa đang nằm trong túi.
func (o *Onboarder) bagHorseCount() int {
	total := 0
	for _, item := range o.inventory.Snapshot() {
		if !gsitem.IsEquipGenre(item.Template.Genre) || !gsitem.IsBagRoom(item.Room) {
			continue
		}
		if slot, ok := gsitem.EquipSlot(item.Template.Detail); ok && slot == gsitem.SlotHorse {
			total++
		}
	}
	return total
}

type horseAvailability uint8

const (
	horseAvailabilityUnknown horseAvailability = iota
	horseAvailabilityNone
	horseAvailabilityEquipped
	horseAvailabilityBagCandidate
	horseAvailabilityReins
)

type horseAvailabilityProof struct {
	state  horseAvailability
	item   gsitem.Item
	reason string
}

func wornHorseAvailability(items []gsitem.Item) horseAvailabilityProof {
	var horse gsitem.Item
	count := 0
	for _, item := range items {
		templateSlot, templateKnown := gsitem.EquipSlot(item.Template.Detail)
		if item.Room != gsitem.RoomEquip ||
			(item.X != gsitem.SlotHorse && (!templateKnown || templateSlot != gsitem.SlotHorse)) {
			continue
		}
		count++
		slot, exact := exactWornEquipmentSlot(item)
		if !exact || slot != gsitem.SlotHorse {
			return horseAvailabilityProof{state: horseAvailabilityUnknown, reason: "horse_slot_sync_incomplete"}
		}
		horse = item
	}
	switch count {
	case 0:
		return horseAvailabilityProof{state: horseAvailabilityNone}
	case 1:
		return horseAvailabilityProof{state: horseAvailabilityEquipped, item: horse}
	default:
		return horseAvailabilityProof{state: horseAvailabilityUnknown, reason: "ambiguous_horse_slot"}
	}
}

func bestEligibleBagHorse(items []gsitem.Item, who gsequip.Character,
	catalog *CraftCatalog) (candidate, bool, bool) {

	best := candidate{}
	found := false
	incomplete := false
	for _, item := range items {
		if !gsitem.IsBagRoom(item.Room) || !gsitem.IsEquipGenre(item.Template.Genre) {
			continue
		}
		slot, known := gsitem.EquipSlot(item.Template.Detail)
		if !known || slot != gsitem.SlotHorse {
			continue
		}
		entry, candidateSlot, reason, eligible := classifyBagEquipmentCandidate(item, who, catalog)
		if !eligible {
			if reason == "equipment_sync_incomplete" {
				incomplete = true
			}
			continue
		}
		if candidateSlot != gsitem.SlotHorse {
			continue
		}
		if !found || entry.better(best) {
			best = entry
			found = true
		}
	}
	return best, found, incomplete
}

func characterForSnapshot(snapshot CharacterSnapshot) gsequip.Character {
	who := gsequip.Character{
		Level: snapshot.Level, Sex: snapshot.Sex,
		Faction: snapshot.Faction, Route: snapshot.Route,
	}
	if faction, ok := gsfaction.Get(snapshot.Faction); ok {
		who.Series = faction.Series
		if route, found := faction.Route(snapshot.Route); found {
			who.WeaponCategory = route.WeaponCategory
		}
	}
	return who
}

func snapshotHorseAvailability(snapshot ServerSnapshot, catalog *CraftCatalog) horseAvailabilityProof {
	if !snapshot.Equipment.Meta.Known {
		return horseAvailabilityProof{state: horseAvailabilityUnknown, reason: "equipment_snapshot_unknown"}
	}
	wornItems := make([]gsitem.Item, 0, len(snapshot.Equipment.Worn))
	for _, entry := range snapshot.Equipment.Worn {
		wornItems = append(wornItems, entry.Item)
	}
	worn := wornHorseAvailability(wornItems)
	if worn.state == horseAvailabilityEquipped || worn.state == horseAvailabilityUnknown {
		return worn
	}
	if !snapshot.Inventory.Meta.Known || !snapshot.Character.IdentityKnown ||
		!snapshot.Character.LevelKnown {
		return horseAvailabilityProof{state: horseAvailabilityUnknown, reason: "horse_inventory_snapshot_unknown"}
	}
	best, found, incomplete := bestEligibleBagHorse(snapshot.Inventory.HorseItems,
		characterForSnapshot(snapshot.Character), catalog)
	if found {
		return horseAvailabilityProof{state: horseAvailabilityBagCandidate, item: best.item}
	}
	if incomplete {
		return horseAvailabilityProof{state: horseAvailabilityUnknown, reason: "horse_candidate_sync_incomplete"}
	}
	if len(snapshot.Inventory.Reins) != 0 {
		return horseAvailabilityProof{state: horseAvailabilityReins,
			item: snapshot.Inventory.Reins[0], reason: "mystic_reins_available"}
	}
	return horseAvailabilityProof{state: horseAvailabilityNone, reason: "no_eligible_horse"}
}

func (o *Onboarder) bestHorseAlreadyAvailable() bool {
	who := characterFor(o.character.State())
	best := candidate{}
	found := false
	items := o.inventory.Snapshot()
	if worn := wornHorseAvailability(items); worn.state == horseAvailabilityEquipped {
		entry := scoreCandidate(worn.item, who)
		if entry.usable() {
			best = entry
			found = true
		}
	}
	if bag, available, _ := bestEligibleBagHorse(items, who, o.craftCatalog); available &&
		(!found || bag.better(best)) {
		best = bag
		found = true
	}
	if !found || !best.known {
		return false
	}
	reinsBest, reinsKnown := bestReinsHorseValue()
	if !reinsKnown {
		return false
	}
	return best.itemValue >= reinsBest
}

// reinsHorses là đúng bốn con ngựa mà dây cương có thể tạo ra. Nguồn:
// $GS\script\item\class\shenmijiangsheng.lua và shenmijiangsheng2.lua, cả hai
// đều khai báo tbHorse = {1,12,17,3}, {1,12,19,3}, {1,12,20,3}, {1,12,21,3}
// (Ô Vân Đạp Tuyết, Tuyệt Ảnh, Chiếu Dạ Ngọc Sư Tử, Hãn Huyết Bảo Mã).
var reinsHorses = []gsitem.Template{
	{Genre: 1, Detail: 12, Particular: 17, Level: 3},
	{Genre: 1, Detail: 12, Particular: 19, Level: 3},
	{Genre: 1, Detail: 12, Particular: 20, Level: 3},
	{Genre: 1, Detail: 12, Particular: 21, Level: 3},
}

// bestReinsHorseValue trả về ItemValue cao nhất mà dây cương có thể tạo ra.
//
// Đây là ngưỡng để quyết định có nên tiêu dây cương hay không, và nó phải đọc từ
// horse.txt chứ không được viết cứng: nhân vật mới đã được server cấp sẵn Bôn
// Tiêu ({1,12,11,4}, ItemValue 7.200.000 — $GS\script\player\playerevent.lua:216)
// trong khi cả bốn con của dây cương chỉ 480.000. Tiêu dây cương lúc đó là đổi
// xuống, và Equipper sẽ phải mặc lại con cũ ở vòng sau.
func bestReinsHorseValue() (uint32, bool) {
	best, known := uint32(0), false
	for _, template := range reinsHorses {
		requirement, ok := gsequip.Lookup(template.Genre, template.Detail,
			template.Particular, template.Level)
		if !ok {
			continue
		}
		known = true
		if requirement.ItemValue > best {
			best = requirement.ItemValue
		}
	}
	return best, known
}

// startEquip chỉ dựng hàng đợi. Task AutoEquip gửi món đầu tiên ở bước scheduler
// kế tiếp để không phát action dưới lease của task ngựa hoặc task cấp đồ.
func (o *Onboarder) startEquip(now time.Time) {
	o.equipQueue = o.pendingEquipment()
	o.equipIndex = 0
	o.clearEquipWait()
	o.log.Event("ONBOARD_EQUIP_QUEUED", "items", len(o.equipQueue))
	if o.state == onboardEquip {
		o.resetStateClock(now)
		return
	}
	o.advance(now, onboardEquip)
}

// firstActionableOption trả về dòng đầu tiên không phải dòng huỷ.
//
// Hộp thoại của dây cương luôn kết thúc bằng một dòng "Để ta suy nghĩ...", và
// đó là dòng DUY NHẤT không đưa quá trình đi tiếp. Loại nó ra rồi lấy dòng đầu
// tiên còn lại là cách chọn không phụ thuộc chỉ số cố định lẫn tên vật phẩm.
func firstActionableOption(options []string) (int, bool) {
	cancel := normalizeDialogText(optionHorseCancel)
	for index, option := range options {
		text := normalizeDialogText(option)
		if text == "" || strings.HasPrefix(text, cancel) {
			continue
		}
		return index, true
	}
	return 0, false
}

// tickEquip gửi lần lượt lệnh mặc từng món, mỗi lần một gói và chờ kết quả.
func (o *Onboarder) tickEquip(now time.Time) {
	if o.equipWait {
		deadline := o.equipSent.Add(o.config.OnboardStepTimeout)
		if o.equipReceiptSeen {
			deadline = o.equipTerminalUntil
		}
		if now.Before(deadline) {
			return
		}
		reason := "switch_result_and_end_timeout"
		if o.equipReceiptSeen {
			reason = "switch_end_timeout"
			if o.equipReceiptConflict {
				reason = "conflicting_switch_results_end_timeout"
			}
		}
		o.log.Error("ONBOARD_EQUIP_TERMINAL_TIMEOUT",
			"index", o.equipIndex,
			"item_id", o.equipWaitingID,
			"slot", gsitem.SlotName(o.equipWaitingSlot),
			"receipt_seen", o.equipReceiptSeen,
			"receipt_at", o.equipReceiptAt,
			"terminal_deadline", deadline,
			"postcondition_confirmed", o.equipConfirmed,
			"action", "request_authoritative_reconnect")
		o.requireEquipRecovery(now, reason)
		return
	}
	if o.stateExpired(now) {
		remaining := len(o.equipQueue) - o.equipIndex
		if remaining < 0 {
			remaining = 0
		}
		o.log.Error("ONBOARD_EQUIP_WORKFLOW_TIMEOUT",
			"index", o.equipIndex, "remaining", remaining)
		o.equipFailed += remaining
		if o.profileRecovery {
			o.log.Event("ONBOARD_PROFILE_REPAIR_DELEGATED",
				"reason", "equip_workflow_timeout",
				"remaining", remaining,
				"missing_slots", equipmentSlotNames(o.missingCombatEquipmentSlots()))
		}
		o.equipIndex = len(o.equipQueue)
		o.finishOrDeferProfile(now, "onboarding_equip_workflow_timeout")
		return
	}
	if o.equipIndex >= len(o.equipQueue) {
		o.finishOrDeferProfile(now, "onboarding_equip_complete")
		return
	}
	if now.Sub(o.lastAction) < o.config.OnboardEquipDelay {
		return
	}

	item := o.equipQueue[o.equipIndex]
	// Túi đã đổi từ lúc dựng hàng đợi: món có thể đã được mặc hoặc đã dịch ô.
	current, ok := o.inventory.FindID(item.ID)
	if !ok || !gsitem.IsBagRoom(current.Room) {
		if o.profileRecovery {
			// A successful switch or another item workflow may have changed both
			// source and destination slots. Rebuild only after observable inventory
			// movement; send failures/timeouts below stay bounded.
			o.startEquip(now)
		} else {
			o.equipIndex++
		}
		return
	}
	slot, ok := gsitem.EquipSlot(current.Template.Detail)
	if !ok {
		o.equipIndex++
		return
	}
	pick, drop, dropOccupied, sendRevision, prepared := o.inventory.EquipEndpoints(current.ID, slot)
	if !prepared {
		o.log.Error("ONBOARD_EQUIP_PREPARE_CONFLICT",
			"item_id", current.ID,
			"slot", gsitem.SlotName(slot),
			"inventory_revision", o.inventory.Revision())
		if o.profileRecovery {
			o.startEquip(now)
		} else {
			o.equipIndex++
		}
		return
	}
	actualSlot, slotOK := gsitem.EquipSlot(pick.Template.Detail)
	if !slotOK || actualSlot != slot {
		o.log.Error("ONBOARD_EQUIP_PREPARE_CONFLICT",
			"item_id", pick.ID,
			"slot", gsitem.SlotName(slot),
			"reason", "candidate_slot_changed")
		o.equipIndex++
		return
	}
	expectedDropID := uint32(0)
	if dropOccupied {
		expectedDropID = drop.ID
	}
	packet := gsitem.BuildEquip(pick.Room, pick.X, pick.Y, slot)
	if err := o.send.Send(packet); err != nil {
		if SendThrottled(err) {
			o.pauseThrottleClock(now)
			return
		}
		if o.profileRecovery {
			o.log.Error("ONBOARD_RECOVERY_EQUIP_SEND_FAILED",
				"item_id", pick.ID, "slot", gsitem.SlotName(slot), "error", err.Error())
			if slot == gsitem.SlotHorse {
				o.recordHorseRecoveryFailure(now, pick.ID, "equip_send_failed")
			}
			o.equipFailed++
			o.equipIndex++
			o.lastAction = now
			return
		}
		o.fail(now, "equip_send_failed", "error", err.Error())
		return
	}
	o.log.Event("ONBOARD_EQUIP_SENT",
		"index", o.equipIndex, "item_id", pick.ID,
		"room", pick.Room, "x", pick.X, "y", pick.Y,
		"slot", gsitem.SlotName(slot),
		"replaces_item_id", expectedDropID,
		"send_revision", sendRevision,
		"genre", pick.Template.Genre, "detail", pick.Template.Detail,
		"particular", pick.Template.Particular, "level", pick.Template.Level)
	o.lastAction = now
	o.equipSent = now
	o.equipWait = true
	o.equipWaitingID = pick.ID
	o.equipWaitingDropID = expectedDropID
	o.equipWaitingRoom = pick.Room
	o.equipWaitingX = pick.X
	o.equipWaitingY = pick.Y
	o.equipWaitingSlot = slot
	o.equipWaitingRevision = sendRevision
}

// onSwitchResult retains packet 126 as the authoritative switch outcome, but
// does not release the item lane until packet 141 closes the server operation.
func (o *Onboarder) onSwitchResult(payload []byte, now time.Time) bool {
	result, ok := gsitem.ParseSwitchResult(payload)
	if !ok {
		o.log.Error("ONBOARD_SWITCH_PARSE_FAIL", "bytes", len(payload))
		switch {
		case o.state == onboardExtBags && o.switchWait:
			o.requireExtBagRecovery(now, "malformed_switch_result")
		case o.state == onboardEquip && o.equipWait:
			o.requireEquipRecovery(now, "malformed_switch_result")
		}
		return true
	}
	if o.state == onboardExtBags && o.switchWait {
		if !o.matchesExtBagResult(result) {
			o.logExtBagResultMismatch(result)
			o.requireExtBagRecovery(now, "switch_result_endpoint_mismatch")
			return true
		}
		o.onExtBagResult(result, now)
		return true
	}
	if o.state != onboardEquip || !o.equipWait {
		return false
	}
	if !o.matchesEquipResult(result) {
		o.logEquipResultMismatch(result)
		o.requireEquipRecovery(now, "switch_result_endpoint_mismatch")
		return true
	}
	if o.equipReceiptSeen {
		if result.Success != o.equipResult.Success {
			o.equipReceiptConflict = true
			o.log.Error("ONBOARD_EQUIP_RECEIPT_CONFLICT",
				"item_id", o.equipWaitingID,
				"slot", gsitem.SlotName(o.equipWaitingSlot),
				"first_success", o.equipResult.Success,
				"duplicate_success", result.Success,
				"action", "wait_switch_end_then_reconnect")
		} else if result.Success && !o.equipConfirmed {
			o.confirmEquipResult()
		}
		return true
	}
	o.equipReceiptSeen = true
	o.equipReceiptAt = now
	o.equipTerminalUntil = now.Add(o.config.OnboardStepTimeout)
	o.equipResult = result
	if !result.Success {
		o.log.Event("ONBOARD_EQUIP_RECEIPT_REJECTED",
			"item_id", o.equipWaitingID,
			"slot", gsitem.SlotName(o.equipWaitingSlot),
			"terminal_pending", true)
		return true
	}
	o.log.Event("ONBOARD_EQUIP_ACK",
		"item_id", o.equipWaitingID,
		"slot", gsitem.SlotName(o.equipWaitingSlot),
		"replaces_item_id", o.equipWaitingDropID,
		"terminal_pending", true,
		"outbound", false)
	o.confirmEquipResult()
	return true
}

// onSwitchEnd is the only place that finalizes a sent onboarding switch.
func (o *Onboarder) onSwitchEnd(now time.Time) {
	switch {
	case o.state == onboardExtBags && o.switchWait:
		o.finishExtBagSwitch(now)
	case o.state == onboardEquip && o.equipWait:
		o.finishEquipSwitch(now)
	}
}

func (o *Onboarder) clearEquipWait() {
	o.equipWait = false
	o.equipSent = time.Time{}
	o.equipWaitingID = 0
	o.equipWaitingDropID = 0
	o.equipWaitingRoom = 0
	o.equipWaitingX = 0
	o.equipWaitingY = 0
	o.equipWaitingSlot = 0
	o.equipWaitingRevision = 0
	o.equipReceiptSeen = false
	o.equipReceiptAt = time.Time{}
	o.equipTerminalUntil = time.Time{}
	o.equipReceiptConflict = false
	o.equipResult = gsitem.SwitchResult{}
	o.equipConfirmed = false
	o.equipConfirmation = ""
	o.equipConflictRevision = 0
	o.equipConflictLogged = false
}

func (o *Onboarder) recordHorseRecoveryFailure(now time.Time, itemID uint32, reason string) {
	if o == nil || itemID == 0 || o.inventory == nil {
		return
	}
	revision := o.lastInventorySnapshotRevision
	if revision == 0 {
		revision = o.inventory.Revision()
	}
	if o.horseRecoveryItemID != itemID || o.horseRecoveryRevision != revision {
		o.horseRecoveryItemID = itemID
		o.horseRecoveryRevision = revision
		o.horseRecoveryFailures = 0
		o.horseRecoveryBlocked = false
	}
	o.horseRecoveryFailures++
	if o.horseRecoveryFailures >= maxHorseRecoveryFailures {
		o.horseRecoveryBlocked = true
		o.horseRecoveryRetryAt = time.Time{}
		o.log.Error("ONBOARD_HORSE_RECOVERY_BLOCKED",
			"item_id", itemID,
			"inventory_revision", revision,
			"failures", o.horseRecoveryFailures,
			"reason", reason,
			"action", "wait_inventory_revision_change")
		return
	}
	delay := o.config.AutoEquipDelay
	if delay <= 0 {
		delay = time.Second
	}
	for attempt := 1; attempt < o.horseRecoveryFailures; attempt++ {
		delay *= 2
	}
	ceiling := o.config.AutoEquipInterval
	if ceiling <= 0 {
		ceiling = time.Minute
	}
	if delay > ceiling {
		delay = ceiling
	}
	o.horseRecoveryRetryAt = now.Add(delay)
	o.log.Event("ONBOARD_HORSE_RECOVERY_DEFERRED",
		"item_id", itemID,
		"inventory_revision", revision,
		"failures", o.horseRecoveryFailures,
		"reason", reason,
		"retry_at", o.horseRecoveryRetryAt.Format(time.RFC3339Nano))
}

func (o *Onboarder) horseRecoveryReady(itemID uint32, revision uint64,
	now time.Time) (bool, string, time.Time) {

	if o == nil || itemID == 0 || o.horseRecoveryItemID != itemID ||
		o.horseRecoveryRevision != revision {
		o.clearHorseRecoveryFailure()
		return true, "", time.Time{}
	}
	if o.horseRecoveryBlocked {
		return false, "horse_candidate_blocked_until_inventory_changes", time.Time{}
	}
	if now.Before(o.horseRecoveryRetryAt) {
		return false, "horse_candidate_backoff", o.horseRecoveryRetryAt
	}
	return true, "", time.Time{}
}

func (o *Onboarder) clearHorseRecoveryFailure() {
	if o == nil {
		return
	}
	o.horseRecoveryItemID = 0
	o.horseRecoveryRevision = 0
	o.horseRecoveryFailures = 0
	o.horseRecoveryRetryAt = time.Time{}
	o.horseRecoveryBlocked = false
}

func (o *Onboarder) matchesEquipResult(result gsitem.SwitchResult) bool {
	return result.PickRoom == o.equipWaitingRoom && result.PickX == o.equipWaitingX &&
		result.PickY == o.equipWaitingY && result.DropRoom == gsitem.RoomEquip &&
		result.DropX == o.equipWaitingSlot && result.DropY == 0
}

func (o *Onboarder) logEquipResultMismatch(result gsitem.SwitchResult) {
	o.log.Error("ONBOARD_EQUIP_RESULT_MISMATCH",
		"item_id", o.equipWaitingID,
		"expected_pick_room", o.equipWaitingRoom,
		"expected_pick_x", o.equipWaitingX,
		"expected_pick_y", o.equipWaitingY,
		"expected_drop_room", gsitem.RoomEquip,
		"expected_drop_x", o.equipWaitingSlot,
		"expected_drop_y", uint8(0),
		"pick_room", result.PickRoom,
		"pick_x", result.PickX,
		"pick_y", result.PickY,
		"drop_room", result.DropRoom,
		"drop_x", result.DropX,
		"drop_y", result.DropY)
}

func (o *Onboarder) confirmEquipResult() bool {
	if !o.equipWait || !o.equipReceiptSeen || !o.equipResult.Success {
		return false
	}
	if o.equipConfirmed {
		return true
	}
	reconciled := o.inventory.ReconcileEquipResult(
		o.equipResult, o.equipWaitingID, o.equipWaitingDropID)
	if reconciled == gsitem.SwitchConflict || !o.inventory.EquipTransactionConfirmed(
		o.equipWaitingID, o.equipWaitingDropID,
		o.equipWaitingRoom, o.equipWaitingX, o.equipWaitingY, o.equipWaitingSlot) {

		o.equipConflictRevision = o.inventory.Revision()
		if !o.equipConflictLogged {
			o.equipConflictLogged = true
			atPick, pickFound := o.inventory.FindAt(
				o.equipWaitingRoom, o.equipWaitingX, o.equipWaitingY)
			atDrop, dropFound := o.inventory.FindAt(
				gsitem.RoomEquip, o.equipWaitingSlot, 0)
			o.log.Error("ONBOARD_EQUIP_RECONCILE_CONFLICT",
				"item_id", o.equipWaitingID,
				"slot", gsitem.SlotName(o.equipWaitingSlot),
				"replaces_item_id", o.equipWaitingDropID,
				"pick_found", pickFound,
				"pick_item_id", atPick.ID,
				"drop_found", dropFound,
				"drop_item_id", atDrop.ID,
				"send_revision", o.equipWaitingRevision,
				"conflict_revision", o.equipConflictRevision,
				"terminal_pending", true)
		}
		return false
	}
	reason := "already_confirmed"
	if reconciled == gsitem.SwitchApplied {
		reason = "receipt_reconciled"
	}
	o.equipConfirmed = true
	o.equipConfirmation = reason
	o.log.Event("ONBOARD_EQUIP_POSTCONDITION_READY",
		"item_id", o.equipWaitingID,
		"slot", gsitem.SlotName(o.equipWaitingSlot),
		"replaces_item_id", o.equipWaitingDropID,
		"confirmation", reason,
		"terminal_pending", true)
	return true
}

func (o *Onboarder) finishEquipSwitch(now time.Time) {
	itemID := o.equipWaitingID
	slot := o.equipWaitingSlot
	dropID := o.equipWaitingDropID
	if !o.equipReceiptSeen {
		o.log.Error("ONBOARD_EQUIP_NO_RESULT",
			"index", o.equipIndex,
			"item_id", itemID,
			"slot", gsitem.SlotName(slot),
			"reason", "terminal_without_result")
		if slot == gsitem.SlotHorse {
			o.recordHorseRecoveryFailure(now, itemID, "terminal_without_result")
		}
		o.equipFailed++
		o.clearEquipWait()
		o.equipIndex++
		o.lastAction = now
		return
	}
	o.log.Event("ONBOARD_EQUIP_SWITCH_END",
		"item_id", itemID,
		"slot", gsitem.SlotName(slot),
		"receipt_success", o.equipResult.Success,
		"postcondition_confirmed", o.equipConfirmed)
	if o.equipReceiptConflict {
		o.requireEquipRecovery(now, "conflicting_switch_results")
		return
	}
	if !o.equipResult.Success {
		o.equipFailed++
		o.log.Error("ONBOARD_EQUIP_REJECTED",
			"item_id", itemID,
			"slot", gsitem.SlotName(slot),
			"hint", "thường là thiếu cấp hoặc sai giới tính (TestInvalid)")
		if slot == gsitem.SlotHorse {
			o.recordHorseRecoveryFailure(now, itemID, "server_result_rejected")
		}
		o.clearEquipWait()
		o.equipIndex++
		o.lastAction = now
		return
	}
	if !o.equipConfirmed {
		o.confirmEquipResult()
	}
	if !o.equipConfirmed {
		o.requireEquipRecovery(now, "postcondition_unresolved_after_switch_end")
		return
	}
	confirmation := o.equipConfirmation
	o.equipOK++
	o.log.Event("ONBOARD_EQUIP_OK",
		"item_id", itemID,
		"slot", gsitem.SlotName(slot),
		"replaces_item_id", dropID,
		"confirmation", confirmation,
		"terminal_received", true)
	if slot == gsitem.SlotHorse {
		o.clearHorseRecoveryFailure()
		o.horseReinsRecoveryItemID = 0
		o.horseReinsRecoveryRevision = 0
		o.profileHorseLogKey = ""
		o.log.Event("HORSE_EQUIP_CONFIRMED",
			"item_id", itemID,
			"slot", gsitem.SlotName(slot),
			"inventory_revision", o.inventory.Revision(),
			"confirmation", confirmation,
			"terminal_received", true)
	}
	o.clearEquipWait()
	o.lastAction = now
	if o.profileRecovery {
		o.startEquip(now)
		return
	}
	o.equipIndex++
}

// onExtBagResult records packet 126 and reconciles the exact source/destination
// identities captured before send. Completion still waits for packet 141.
func (o *Onboarder) onExtBagResult(result gsitem.SwitchResult, now time.Time) {
	if !o.matchesExtBagResult(result) {
		o.logExtBagResultMismatch(result)
		return
	}
	if o.switchReceiptSeen {
		if result.Success != o.switchResult.Success {
			o.switchReceiptConflict = true
			o.log.Error("ONBOARD_EXTBAG_RECEIPT_CONFLICT",
				"item_id", o.switchItemID,
				"slot", o.switchWaitingSlot,
				"first_success", o.switchResult.Success,
				"duplicate_success", result.Success,
				"action", "wait_switch_end_then_reconnect")
		} else if result.Success && !o.switchConfirmed {
			o.confirmExtBagResult()
		}
		return
	}
	o.switchReceiptSeen = true
	o.switchReceiptAt = now
	o.switchTerminalUntil = now.Add(o.config.OnboardStepTimeout)
	o.switchResult = result
	if !result.Success {
		o.log.Event("ONBOARD_EXTBAG_RECEIPT_REJECTED",
			"item_id", o.switchItemID,
			"slot", o.switchWaitingSlot,
			"terminal_pending", true)
		return
	}
	o.log.Event("ONBOARD_EXTBAG_ACK",
		"item_id", o.switchItemID,
		"slot", o.switchWaitingSlot,
		"replaces_item_id", o.switchWaitingDropID,
		"terminal_pending", true,
		"outbound", false)
	o.confirmExtBagResult()
}

func (o *Onboarder) matchesExtBagResult(result gsitem.SwitchResult) bool {
	return result.PickRoom == o.switchWaitingRoom && result.PickX == o.switchWaitingX &&
		result.PickY == o.switchWaitingY && result.DropRoom == gsitem.RoomExtBagBar &&
		result.DropX == o.switchWaitingSlot && result.DropY == 0
}

func (o *Onboarder) logExtBagResultMismatch(result gsitem.SwitchResult) {
	o.log.Error("ONBOARD_EXTBAG_RESULT_MISMATCH",
		"item_id", o.switchItemID,
		"expected_pick_room", o.switchWaitingRoom,
		"expected_pick_x", o.switchWaitingX,
		"expected_pick_y", o.switchWaitingY,
		"expected_drop_room", gsitem.RoomExtBagBar,
		"expected_drop_x", o.switchWaitingSlot,
		"expected_drop_y", uint8(0),
		"pick_room", result.PickRoom,
		"pick_x", result.PickX,
		"pick_y", result.PickY,
		"drop_room", result.DropRoom,
		"drop_x", result.DropX,
		"drop_y", result.DropY)
}

func (o *Onboarder) confirmExtBagResult() bool {
	if !o.switchWait || !o.switchReceiptSeen || !o.switchResult.Success {
		return false
	}
	if o.switchConfirmed {
		return true
	}
	reconciled := o.inventory.ReconcileSwitch(
		o.switchResult, o.switchItemID, o.switchWaitingDropID)
	if reconciled == gsitem.SwitchConflict || !o.switchTransactionConfirmed(
		o.switchItemID, o.switchWaitingDropID,
		o.switchWaitingRoom, o.switchWaitingX, o.switchWaitingY,
		gsitem.RoomExtBagBar, o.switchWaitingSlot, 0) {

		o.switchConflictRevision = o.inventory.Revision()
		if !o.switchConflictLogged {
			o.switchConflictLogged = true
			atPick, pickFound := o.inventory.FindAt(
				o.switchWaitingRoom, o.switchWaitingX, o.switchWaitingY)
			atDrop, dropFound := o.inventory.FindAt(
				gsitem.RoomExtBagBar, o.switchWaitingSlot, 0)
			o.log.Error("ONBOARD_EXTBAG_RECONCILE_CONFLICT",
				"item_id", o.switchItemID,
				"slot", o.switchWaitingSlot,
				"replaces_item_id", o.switchWaitingDropID,
				"pick_found", pickFound,
				"pick_item_id", atPick.ID,
				"drop_found", dropFound,
				"drop_item_id", atDrop.ID,
				"send_revision", o.switchWaitingRevision,
				"conflict_revision", o.switchConflictRevision,
				"terminal_pending", true)
		}
		return false
	}
	reason := "already_confirmed"
	if reconciled == gsitem.SwitchApplied {
		reason = "receipt_reconciled"
	}
	o.switchConfirmed = true
	o.switchConfirmation = reason
	o.log.Event("ONBOARD_EXTBAG_POSTCONDITION_READY",
		"item_id", o.switchItemID,
		"slot", o.switchWaitingSlot,
		"confirmation", reason,
		"terminal_pending", true)
	return true
}

func (o *Onboarder) finishExtBagSwitch(now time.Time) {
	itemID := o.switchItemID
	slot := o.switchWaitingSlot
	if !o.switchReceiptSeen {
		o.log.Error("ONBOARD_EXTBAG_NO_RESULT",
			"item_id", itemID,
			"slot", slot,
			"reason", "terminal_without_result")
		o.rejectExtBagSwitch(now, itemID, slot)
		return
	}
	o.log.Event("ONBOARD_EXTBAG_SWITCH_END",
		"item_id", itemID,
		"slot", slot,
		"receipt_success", o.switchResult.Success,
		"postcondition_confirmed", o.switchConfirmed)
	if o.switchReceiptConflict {
		o.requireExtBagRecovery(now, "conflicting_switch_results")
		return
	}
	if !o.switchResult.Success {
		o.log.Error("ONBOARD_EXTBAG_REJECTED", "item_id", itemID, "slot", slot)
		o.rejectExtBagSwitch(now, itemID, slot)
		return
	}
	if !o.switchConfirmed {
		o.confirmExtBagResult()
	}
	if !o.switchConfirmed {
		o.requireExtBagRecovery(now, "postcondition_unresolved_after_switch_end")
		return
	}
	o.extBagsOn++
	o.log.Event("ONBOARD_EXTBAG_OK",
		"item_id", itemID,
		"slot", slot,
		"attached", o.extBagsOn,
		"confirmation", o.switchConfirmation,
		"terminal_received", true)
	o.clearExtBagWait()
	o.lastAction = now
}

func (o *Onboarder) rejectExtBagSwitch(now time.Time, itemID uint32, slot uint8) {
	if slot < gsitem.ExtBagBarSlots {
		o.barClaimed[slot] = false
	}
	if itemID != 0 {
		o.extBagFails[itemID] = true
	}
	o.clearExtBagWait()
	o.lastAction = now
}

func (o *Onboarder) clearExtBagWait() {
	o.switchWait = false
	o.switchSent = time.Time{}
	o.switchItemID = 0
	o.switchWaitingRoom = 0
	o.switchWaitingX = 0
	o.switchWaitingY = 0
	o.switchWaitingSlot = 0
	o.switchWaitingDropID = 0
	o.switchWaitingRevision = 0
	o.switchReceiptSeen = false
	o.switchReceiptAt = time.Time{}
	o.switchTerminalUntil = time.Time{}
	o.switchReceiptConflict = false
	o.switchResult = gsitem.SwitchResult{}
	o.switchConfirmed = false
	o.switchConfirmation = ""
	o.switchConflictRevision = 0
	o.switchConflictLogged = false
}

func (o *Onboarder) switchTransactionConfirmed(itemID, replacedID uint32,
	pickRoom, pickX, pickY, dropRoom, dropX, dropY uint8) bool {

	if itemID == 0 {
		return false
	}
	items := o.inventory.Snapshot()
	if !uniqueItemAt(items, dropRoom, dropX, dropY, itemID) {
		return false
	}
	return replacedID == 0 || uniqueItemAt(items, pickRoom, pickX, pickY, replacedID)
}

func uniqueItemAt(items []gsitem.Item, room, x, y uint8, itemID uint32) bool {
	found := uint32(0)
	count := 0
	for _, item := range items {
		if item.Room != room || item.X != x || item.Y != y {
			continue
		}
		found = item.ID
		count++
	}
	return count == 1 && found == itemID
}

func (o *Onboarder) requireEquipRecovery(now time.Time, reason string) {
	detail := OnboardRecoveryDetail{
		Reason:           reason,
		Operation:        "equip",
		ItemID:           o.equipWaitingID,
		ReplacedItemID:   o.equipWaitingDropID,
		PickRoom:         o.equipWaitingRoom,
		PickX:            o.equipWaitingX,
		PickY:            o.equipWaitingY,
		DropRoom:         gsitem.RoomEquip,
		DropX:            o.equipWaitingSlot,
		SendRevision:     o.equipWaitingRevision,
		ConflictRevision: o.equipConflictRevision,
		ReceiptSeen:      o.equipReceiptSeen,
		ReceiptSuccess:   o.equipReceiptSeen && o.equipResult.Success,
	}
	o.requireItemRecovery(now, detail)
}

func (o *Onboarder) requireExtBagRecovery(now time.Time, reason string) {
	detail := OnboardRecoveryDetail{
		Reason:           reason,
		Operation:        "ext_bag",
		ItemID:           o.switchItemID,
		ReplacedItemID:   o.switchWaitingDropID,
		PickRoom:         o.switchWaitingRoom,
		PickX:            o.switchWaitingX,
		PickY:            o.switchWaitingY,
		DropRoom:         gsitem.RoomExtBagBar,
		DropX:            o.switchWaitingSlot,
		SendRevision:     o.switchWaitingRevision,
		ConflictRevision: o.switchConflictRevision,
		ReceiptSeen:      o.switchReceiptSeen,
		ReceiptSuccess:   o.switchReceiptSeen && o.switchResult.Success,
	}
	o.requireItemRecovery(now, detail)
}

func (o *Onboarder) requireItemRecovery(now time.Time, detail OnboardRecoveryDetail) {
	detail.BlockedRevision = o.inventory.Revision()
	if !o.recoveryRequired {
		o.recoveryRequired = true
		o.recoveryDetail = detail
		o.log.Error("ONBOARD_ITEM_RECOVERY_REQUIRED",
			"reason", detail.Reason,
			"operation", detail.Operation,
			"item_id", detail.ItemID,
			"replaces_item_id", detail.ReplacedItemID,
			"pick_room", detail.PickRoom,
			"pick_x", detail.PickX,
			"pick_y", detail.PickY,
			"drop_room", detail.DropRoom,
			"drop_x", detail.DropX,
			"drop_y", detail.DropY,
			"send_revision", detail.SendRevision,
			"conflict_revision", detail.ConflictRevision,
			"blocked_revision", detail.BlockedRevision,
			"receipt_seen", detail.ReceiptSeen,
			"receipt_success", detail.ReceiptSuccess,
			"action", "request_authoritative_reconnect")
	}
	o.clearEquipWait()
	o.clearExtBagWait()
	o.advance(now, onboardFailed)
}

// HandleDialog trả lời hộp thoại script. Trả về true khi hộp thoại này thuộc về
// quá trình khởi tạo — nơi gọi không được đưa nó cho thành phần khác nữa.
func (o *Onboarder) HandleDialog(script gsitem.UIScript, now time.Time) bool {
	if o == nil || !o.state.active() {
		return false
	}
	if script.UIID != gsitem.UISelectDialog {
		return false
	}
	if o.pendingUI.active() {
		// Tick owns the retained reply until this FSM state resolves it.
		return true
	}
	if o.state.waitsForDialog() && o.stateExpired(now) {
		o.tickDialogTimeout(now)
		return true
	}

	switch o.state {
	case onboardJoinRoot:
		return o.chooseRootMenu(script, now, optionJoinFaction, onboardJoinPick, "join")
	case onboardJoinPick:
		return o.choose(script, now, o.faction.Name, onboardJoinConfirm, "join_faction")
	case onboardJoinConfirm:
		return o.choose(script, now, optionJoinConfirm, onboardJoinAck, "join_confirm")
	case onboardJoinAck:
		// Hộp thoại cuối chỉ có một dòng. Bấm để đóng rồi chờ gói 124 xác nhận.
		if !o.choose(script, now, optionJoinAck, onboardJoinVerify, "join_ack") {
			// Một số nhánh không hiện dòng này; đóng hộp thoại và đi tiếp.
			o.closeDialog(now, pendingUICloseJoinVerify, "")
		}
		return true
	case onboardGearRoot:
		return o.chooseRootMenu(script, now, optionSupportMenu, onboardGearSupport, "gear")
	case onboardGearSupport:
		if o.choose(script, now, optionSupportGear, onboardGearFaction, "gear_support") {
			return true
		}
		if o.profileRecovery {
			o.closeDialog(now, pendingUICloseProfileRepair, "gear_support_option_missing")
			return true
		}
		return false
	case onboardGearFaction:
		// Menu chọn phái có 12 dòng. Ít hơn nghĩa là script đã chặn: túi không đủ
		// 20 ô trống, hoặc nhân vật đã nhận trang bị rồi (task 3022).
		if len(script.Options) < int(gsfaction.Count) {
			if o.profileRecovery {
				o.closeDialog(now, pendingUICloseProfileRepair, "gear_menu_rejected",
					"options", len(script.Options), "text", dialogText(script))
				return true
			}
			o.fail(now, "gear_menu_rejected",
				"options", len(script.Options),
				"text", dialogText(script))
			return true
		}
		return o.choose(script, now, o.faction.MenuName, onboardGearRoute, "gear_faction")
	case onboardGearRoute:
		if o.choose(script, now, o.route.MenuName, onboardGearWait, "gear_route") {
			return true
		}
		if o.profileRecovery {
			o.closeDialog(now, pendingUICloseProfileRepair, "gear_route_option_missing")
		}
		return true
	case onboardHorsePick:
		return o.chooseHorse(script, now)
	case onboardHorseConfirm:
		return o.confirmHorse(script, now)
	}
	return false
}

// chooseRootMenu bấm một dòng trong menu gốc của Túi Tân Thủ.
//
// Menu gốc thay đổi theo trạng thái nhân vật: dòng "Gia nhập môn phái" chỉ xuất
// hiện khi chưa có phái, hai dòng nhập code biến mất khi đã nhận. Vì vậy tuyệt
// đối không dùng chỉ số cố định.
func (o *Onboarder) chooseRootMenu(script gsitem.UIScript, now time.Time,
	want string, next onboardState, stage string) bool {

	if o.choose(script, now, want, next, stage) {
		return true
	}
	// Không thấy dòng cần bấm. Với bước nhập môn, khả năng cao là nhân vật đã
	// có phái từ trước — để bước xác nhận đọc gói 124 quyết định.
	if o.state == onboardJoinRoot {
		o.closeDialog(now, pendingUICloseJoinOptionAbsent, "")
		return true
	}
	// Thiếu dòng "Hỗ Trợ Tân Thủ" KHÔNG phải lỗi. Đúng như ghi chú ở đầu hàm,
	// menu gốc co lại theo trạng thái nhân vật: nhận rồi thì dòng đó biến mất.
	// Một nhân vật đã được cấp đồ từ phiên trước — hoặc đơn giản là đã lên cấp
	// cao — luôn rơi vào đây.
	//
	// Trước đây nhánh này gọi fail(), mà onboardFailed là trạng thái MỘT CHIỀU:
	// BlocksProgression giữ nguyên true nên MỌI task bị park với
	// "onboarding_progression_blocked:failed" tới hết phiên. Đo trên log
	// 24/08/2026: TâyĐộc (cấp 80, bang chủ HắcMinh) dính đúng nhánh này lúc
	// 12:35:14, sau đó packets_sent = 1/phút suốt 14 phút. Vì FSM tộc của bang
	// chủ ngừng nhịp, kinFoundationReady mãi false, bang HắcMinh nằm ở wait_kins
	// và 4 tộc — HuyếtẢnh, MaDiễm (ShaoKahn), UMinh, VôThường — không bao giờ
	// vào được bang. Một nhân vật hỏng khoá chết 24 nhân vật khác.
	//
	// Đường đúng là đường mà nhánh profileRecovery đã đi sẵn: giao lại cho
	// onboardProfileRepairPending. Ở đó ProfileRepairPending() bật, nên
	// AutoEquip và CLAN_*/GUILD_* vẫn được chạy, và ảnh chụp trang bị mới là
	// thứ quyết định hồ sơ đã đủ hay chưa — không phải một dòng menu vắng mặt.
	o.closeDialog(now, pendingUICloseProfileRepair, "root_option_missing",
		"want", want, "options", strings.Join(script.Options, " | "))
	return true
}

// choose tìm dòng khớp want rồi gửi c2s_playerselui.
//
// Trả về false khi không tìm thấy dòng nào — nơi gọi tự quyết định coi đó là
// lỗi hay là tình huống hợp lệ.
func (o *Onboarder) choose(script gsitem.UIScript, now time.Time,
	want string, next onboardState, stage string) bool {

	index, ok := matchDialogOption(script.Options, want)
	if !ok {
		return false
	}
	op := pendingUIOperation{
		kind:      pendingUISelect,
		packet:    gsitem.BuildSelectUI(int32(index), 0, 0, 0),
		nextState: next,
		stage:     stage,
		option:    index,
		want:      want,
		text:      script.Options[index],
	}
	if err := o.sendUI(now, &op); err != nil {
		if SendThrottled(err) {
			return true
		}
		o.handleUIError(now, op, err)
		return true
	}
	o.completeUI(now, op)
	return true
}

// closeDialog đóng hộp thoại đang mở bằng chỉ số âm.
//
// ProcessPlayerSelectFromUI đặt m_nAvailableAnswerNum = 0 khi nSelectIndex < 0
// ($OLDSRC kplayer.cpp:3697), tức là huỷ sạch chứ không chọn bừa một dòng.
func (o *Onboarder) closeDialog(now time.Time, action pendingUICloseAction,
	reason string, keyValues ...any) {

	op := pendingUIOperation{
		kind:        pendingUIClose,
		packet:      gsitem.BuildSelectUI(-1, 0, 0, 0),
		closeAction: action,
		reason:      reason,
		keyValues:   append([]any(nil), keyValues...),
	}
	if err := o.sendUI(now, &op); err != nil {
		if SendThrottled(err) {
			return
		}
		o.handleUIError(now, op, err)
		return
	}
	o.completeUI(now, op)
}

func (o *Onboarder) sendUI(now time.Time, op *pendingUIOperation) error {
	op.sourceState = o.state
	err := o.send.Send(op.packet)
	if !SendThrottled(err) {
		return err
	}
	o.pauseThrottleClock(now)

	pending := *op
	pending.packet = append([]byte(nil), op.packet...)
	pending.keyValues = append([]any(nil), op.keyValues...)
	pending.deadline = now.Add(o.config.OnboardStepTimeout)
	if pending.kind != pendingUIClose && !o.stateDeadline.IsZero() &&
		o.stateDeadline.Before(pending.deadline) {
		pending.deadline = o.stateDeadline
	}
	o.pendingUI = pending

	fields := []any{
		"state", pending.sourceState.name(),
		"action", pending.kind.name(),
		"deadline", pending.deadline.Format(time.RFC3339Nano),
	}
	if pending.kind == pendingUIClose {
		fields = append(fields, "close_action", pending.closeAction.name())
	}
	o.log.Debug("ONBOARD_UI_DEFERRED", fields...)
	return err
}

func (o *Onboarder) retryPendingUI(now time.Time) {
	op := o.pendingUI
	if op.sourceState != o.state {
		o.pendingUI = pendingUIOperation{}
		o.log.Debug("ONBOARD_UI_DROPPED",
			"state", o.state.name(),
			"pending_state", op.sourceState.name(),
			"action", op.kind.name())
		return
	}
	if !op.deadline.IsZero() && !now.Before(op.deadline) {
		o.pendingUI = pendingUIOperation{}
		o.expirePendingUI(now, op)
		return
	}

	err := o.send.Send(op.packet)
	if SendThrottled(err) {
		o.pauseThrottleClock(now)
		return
	}
	o.pendingUI = pendingUIOperation{}
	if err != nil {
		o.handleUIError(now, op, err)
		return
	}
	o.completeUI(now, op)
}

func (o *Onboarder) expirePendingUI(now time.Time, op pendingUIOperation) {
	switch op.kind {
	case pendingUISelect:
		o.fail(now, "select_send_timeout", "stage", op.stage)
	case pendingUIHorseSelect:
		o.abandonHorse(now, false, "horse_select_timeout")
	case pendingUIHorseConfirm:
		o.abandonHorse(now, false, "horse_confirm_timeout")
	case pendingUIClose:
		o.log.Error("ONBOARD_DIALOG_CLOSE_TIMEOUT",
			"state", op.sourceState.name(), "action", op.closeAction.name())
		o.completeUI(now, op)
	default:
		o.fail(now, "ui_send_timeout", "action", op.kind.name())
	}
}

func (o *Onboarder) handleUIError(now time.Time, op pendingUIOperation, err error) {
	switch op.kind {
	case pendingUISelect:
		o.fail(now, "select_send_failed", "stage", op.stage, "error", err.Error())
	case pendingUIHorseSelect:
		o.abandonHorse(now, false, "horse_select_failed", "error", err.Error())
	case pendingUIHorseConfirm:
		o.abandonHorse(now, false, "horse_confirm_failed", "error", err.Error())
	case pendingUIClose:
		o.log.Error("ONBOARD_DIALOG_CLOSE_FAIL",
			"state", op.sourceState.name(),
			"action", op.closeAction.name(),
			"error", err.Error())
		// A real send error keeps the old best-effort close behavior. Throttling
		// is handled separately and never completes the follow-up transition.
		o.completeUI(now, op)
	default:
		o.fail(now, "ui_send_failed", "action", op.kind.name(), "error", err.Error())
	}
}

func (o *Onboarder) completeUI(now time.Time, op pendingUIOperation) {
	switch op.kind {
	case pendingUISelect:
		o.log.Event("ONBOARD_SELECT",
			"state", op.sourceState.name(),
			"stage", op.stage, "option", op.option, "want", op.want, "text", op.text)
		o.lastAction = now
		o.advance(now, op.nextState)
	case pendingUIHorseSelect:
		o.log.Event("ONBOARD_HORSE_PICKED",
			"state", op.sourceState.name(), "option", op.option, "name", op.text)
		o.lastAction = now
		o.advance(now, op.nextState)
	case pendingUIHorseConfirm:
		o.log.Event("ONBOARD_HORSE_CONFIRMED",
			"state", op.sourceState.name(), "option", op.option, "text", op.text)
		o.lastAction = now
		o.advance(now, op.nextState)
	case pendingUIClose:
		o.completeDialogClose(now, op)
	}
}

func (o *Onboarder) completeDialogClose(now time.Time, op pendingUIOperation) {
	switch op.closeAction {
	case pendingUICloseJoinVerify:
		o.advance(now, onboardJoinVerify)
	case pendingUICloseJoinOptionAbsent:
		o.log.Event("ONBOARD_JOIN_OPTION_ABSENT",
			"state", op.sourceState.name(),
			"reason", "có thể đã nhập môn từ trước")
		o.advance(now, onboardJoinVerify)
	case pendingUICloseFail:
		o.fail(now, op.reason, op.keyValues...)
	case pendingUICloseSkipHorse:
		o.finishAbandonHorse(now, op.reason, op.keyValues...)
	case pendingUICloseRetryBag:
		o.bagRetries++
		o.log.Event("ONBOARD_BAG_RETRY",
			"state", op.sourceState.name(), "attempt", o.bagRetries)
		o.retryBagTarget = op.sourceState
		o.resetStateClock(now)
	case pendingUICloseProfileRepair:
		o.delegateProfileRecovery(now, op.reason, op.keyValues...)
	default:
		o.fail(now, "dialog_close_action_missing")
	}
}

// openBag dùng Túi Tân Thủ để mở menu gốc.
func (o *Onboarder) openBag(now time.Time, next onboardState) {
	bag, ok := o.inventory.Find(NewbieBag)
	if !ok {
		if o.profileRecovery && o.state == onboardGearOpen {
			o.delegateProfileRecovery(now, "newbie_bag_not_found")
			return
		}
		o.failAfter(now, o.config.OnboardReadyTimeout, "newbie_bag_not_found")
		return
	}
	if !gsitem.IsBagRoom(bag.Room) {
		o.fail(now, "newbie_bag_not_in_bag_room", "room", bag.Room)
		return
	}
	if o.stateExpired(now) {
		o.fail(now, "use_item_send_timeout", "next", next.name())
		return
	}
	if err := o.send.Send(gsitem.BuildUseItem(bag.Room, bag.X, bag.Y)); err != nil {
		if SendThrottled(err) {
			o.pauseThrottleClock(now)
			return
		}
		o.fail(now, "use_item_failed", "error", err.Error())
		return
	}
	o.log.Event("ONBOARD_BAG_USED",
		"room", bag.Room, "x", bag.X, "y", bag.Y, "next", next.name())
	o.lastAction = now
	o.advance(now, next)
}

// sendAddSkillPoint gửi lệnh cộng một điểm kỹ năng để chốt hệ phái.
//
// Mỗi lần gọi tiêu một điểm kỹ năng thật khi server chấp nhận, nên số lần gọi
// bị chặn cứng bởi maxRouteTries.
func (o *Onboarder) sendAddSkillPoint(now time.Time, points int32, source string) {
	packet := gsskill.BuildAddSkillPoint(int32(o.route.ID), o.route.FirstSkillID)
	if err := o.send.Send(packet); err != nil {
		if SendThrottled(err) {
			firstDeferred := o.routeRetryAt.IsZero()
			retryDelay := o.config.OnboardRetryDelay
			o.routeRetryAt = now.Add(retryDelay)
			if firstDeferred {
				o.log.Debug("ONBOARD_ROUTE_SEND_DEFERRED",
					"state", o.state.name(),
					"action", "add_skill_point",
					"retry_at", o.routeRetryAt.Format(time.RFC3339Nano))
			}
			return
		}
		o.fail(now, "skill_point_send_failed", "error", err.Error())
		return
	}
	firstSend := o.routeTries == 0
	o.routeTries++
	if firstSend {
		// Confirmation timeout starts only after the first packet was actually sent.
		o.resetStateClock(now)
	}
	o.routeRetryAt = now.Add(o.config.OnboardRetryDelay)
	o.log.Event("ONBOARD_ROUTE_REQUESTED",
		"state", o.state.name(), "action", "add_skill_point",
		"route_id", o.route.ID, "route", o.route.Name,
		"skill_id", o.route.FirstSkillID, "try", o.routeTries,
		"points_before", points, "points_source", source)
	o.lastAction = now
}

// pendingEquipment chọn cho MỖI ô trang bị đúng một món trong túi, xếp theo
// slotOrder — ngựa trước, vũ khí cuối.
//
// Một món mỗi ô là bắt buộc chứ không phải gọn gàng cho vui: sau bước dây cương,
// túi có HAI con ngựa (con cấp 50 nhân vật mới được cấp sẵn và con cấp 90 vừa
// đổi). Mặc lần lượt cả hai thì lệnh thứ hai HOÁN ĐỔI con vừa mặc trở lại túi,
// và con nào nằm trên người là do thứ tự duyệt túi quyết định.
//
// Thang điểm dùng chung với Equipper (scoreCandidate) để hai bên không kéo qua
// kéo lại: Equipper chạy suốt phiên, nếu nó chấm khác thì ngay nhịp rà đầu tiên
// nó sẽ đổi lại món Onboarder vừa mặc.
//
// Vũ khí để CUỐI vì nó có mốc cấp cao nhất trong bộ (LEVEL = 50 với bộ Túi Tân
// Thủ): nếu món nào phải trượt thì để nó trượt sau cùng, đừng chặn 10 món kia.
func (o *Onboarder) pendingEquipment() []gsitem.Item {
	who := characterFor(o.character.State())

	best := make(map[uint8]candidate)
	complete := make(map[uint8]bool, len(primaryEquipmentSlots))
	worn := make(map[uint8]candidate, len(primaryEquipmentSlots))
	items := o.inventory.Snapshot()
	wornHorse := wornHorseAvailability(items)
	equipped := make(map[uint8][]gsitem.Item, len(primaryEquipmentSlots))
	for _, item := range items {
		if item.Room != gsitem.RoomEquip || !isPrimaryEquipmentSlot(item.X) {
			continue
		}
		equipped[item.X] = append(equipped[item.X], item)
	}
	for slot, equippedItems := range equipped {
		if len(equippedItems) != 1 {
			continue
		}
		item := equippedItems[0]
		templateSlot, slotKnown := gsitem.EquipSlot(item.Template.Detail)
		if item.Y != 0 || !gsitem.IsEquipGenre(item.Template.Genre) ||
			!slotKnown || templateSlot != slot {
			continue
		}
		worn[slot] = scoreCandidate(item, who)
		if item.HasSyncFields(gsitem.SyncEquipmentFields) && item.Enhance >= minimumCombatEnhanceTarget {
			complete[slot] = true
		}
	}
	for _, item := range items {
		if !gsitem.IsEquipGenre(item.Template.Genre) {
			continue
		}
		if item.Room == gsitem.RoomEquip && isPrimaryEquipmentSlot(item.X) {
			continue
		}
		entry, slot, _, eligible := classifyBagEquipmentCandidate(item, who, o.craftCatalog)
		if !eligible {
			continue
		}
		if isPrimaryEquipmentSlot(slot) && entry.item.Enhance < minimumCombatEnhanceTarget &&
			matrixEnhanceLimit(entry.item) < minimumCombatEnhanceTarget {
			continue
		}
		if o.profileRecovery && isPrimaryEquipmentSlot(slot) && complete[slot] {
			continue
		}
		if o.profileRecovery {
			if current, occupied := worn[slot]; occupied {
				if !current.item.HasSyncFields(gsitem.SyncEquipmentFields) ||
					entry.item.Enhance < current.item.Enhance ||
					!entry.known || !entry.better(current) {
					continue
				}
			}
		}
		if current, exists := best[slot]; exists && !entry.better(current) {
			continue
		}
		best[slot] = entry
	}

	queue := make([]gsitem.Item, 0, len(best))
	if o.profileRecovery {
		// Keep the ten mandatory combat slots first. Horse recovery is appended
		// only when the authoritative worn slot is empty and an eligible bag horse
		// exists; it never inherits the +8 combat requirement.
		for _, slot := range primaryEquipmentSlots {
			if complete[slot] {
				continue
			}
			if entry, ok := best[slot]; ok {
				queue = append(queue, entry.item)
			}
		}
		if wornHorse.state == horseAvailabilityNone {
			if entry, ok := best[gsitem.SlotHorse]; ok {
				queue = append(queue, entry.item)
			}
		}
		return queue
	}
	for _, slot := range slotOrder {
		if entry, ok := best[slot]; ok {
			queue = append(queue, entry.item)
		}
	}
	return queue
}

func (o *Onboarder) combatProfileStatus() (ready bool, missing, unknown, under []uint8) {
	if o == nil || o.inventory == nil {
		return false, append([]uint8(nil), primaryEquipmentSlots...), nil, nil
	}
	if o.character == nil {
		return false, append([]uint8(nil), primaryEquipmentSlots...), nil, nil
	}
	character := o.character.State()
	if !character.HasCurPlayer || character.Faction == 0 || character.Route == 0 {
		return false, nil, nil, nil
	}
	worn := make(map[uint8][]gsitem.Item, len(primaryEquipmentSlots))
	for _, item := range o.inventory.Snapshot() {
		if item.Room == gsitem.RoomEquip && isPrimaryEquipmentSlot(item.X) {
			worn[item.X] = append(worn[item.X], item)
		}
	}
	for _, slot := range primaryEquipmentSlots {
		items := worn[slot]
		switch {
		case len(items) == 0:
			missing = append(missing, slot)
		case len(items) != 1:
			unknown = append(unknown, slot)
		default:
			item := items[0]
			templateSlot, slotKnown := gsitem.EquipSlot(item.Template.Detail)
			switch {
			case item.Y != 0 || !gsitem.IsEquipGenre(item.Template.Genre) ||
				!slotKnown || templateSlot != slot ||
				!item.HasSyncFields(gsitem.SyncEquipmentFields):
				unknown = append(unknown, slot)
			case item.Enhance < minimumCombatEnhanceTarget:
				under = append(under, slot)
			}
		}
	}
	return len(missing) == 0 && len(unknown) == 0 && len(under) == 0, missing, unknown, under
}

func (o *Onboarder) ReconcileProfileSnapshot(snapshot ServerSnapshot, now time.Time,
	itemTransactionsSettled bool) {
	if o == nil {
		return
	}
	o.lastInventorySnapshotRevision = snapshot.Inventory.Meta.Revision
	if !itemTransactionsSettled || o.recoveryRequired || o.equipWait || o.switchWait {
		return
	}
	if !snapshot.Character.LoginCompleted || !snapshot.Character.IdentityKnown ||
		o.faction.ID == 0 || o.route.ID == 0 ||
		snapshot.Character.Faction != o.faction.ID || snapshot.Character.Route != o.route.ID {
		return
	}
	ready, missing, unknown, under := profileSnapshotStatus(snapshot)
	if !ready {
		o.profileUpgradeLogKey = ""
		if o.state != onboardDone && o.state != onboardIdle {
			return
		}
		previous := o.state.name()
		o.profileRecovery = true
		o.log.Event("ONBOARD_PROFILE_REPAIR_REOPENED",
			"reason", "equipment_profile_incomplete",
			"previous_phase", previous,
			"missing_slots", equipmentSlotNames(missing),
			"unknown_slots", equipmentSlotNames(unknown),
			"below_minimum_slots", equipmentSlotNames(under),
			"minimum_enhance", minimumCombatEnhanceTarget,
			"snapshot_known", snapshot.Equipment.Meta.Known,
			"snapshot_revision", snapshot.Equipment.Meta.Revision,
			"outbound", false)
		o.advance(now, onboardProfileRepairPending)
		return
	}
	direct, transfer, unavailable := profileUpgradeStatus(snapshot)
	if len(direct) != 0 || len(transfer) != 0 || len(unavailable) != 0 {
		if o.state != onboardProfileRepairPending && o.state != onboardDone && o.state != onboardIdle {
			return
		}
		if o.state == onboardDone || o.state == onboardIdle {
			previous := o.state.name()
			o.profileRecovery = true
			o.log.Event("ONBOARD_PROFILE_REPAIR_REOPENED",
				"reason", "better_equipment_pending",
				"previous_phase", previous,
				"direct_upgrades", equipmentUpgradeSummary(direct),
				"transfer_upgrades", equipmentUpgradeSummary(transfer),
				"transfer_unavailable", equipmentUpgradeSummary(unavailable),
				"snapshot_revision", snapshot.Equipment.Meta.Revision,
				"outbound", false)
			o.advance(now, onboardProfileRepairPending)
		}
		key := equipmentUpgradeSummary(direct) + "|" +
			equipmentUpgradeSummary(transfer) + "|" + equipmentUpgradeSummary(unavailable)
		if key != o.profileUpgradeLogKey {
			o.profileUpgradeLogKey = key
			o.log.Event("ONBOARD_PROFILE_UPGRADE_PENDING",
				"direct_upgrades", equipmentUpgradeSummary(direct),
				"transfer_upgrades", equipmentUpgradeSummary(transfer),
				"transfer_unavailable", equipmentUpgradeSummary(unavailable),
				"snapshot_revision", snapshot.Equipment.Meta.Revision,
				"outbound", false)
			if len(unavailable) != 0 {
				o.log.Error("ONBOARD_PROFILE_UPGRADE_PARKED",
					"reason", "better_equipment_requires_unavailable_transfer",
					"upgrades", equipmentUpgradeSummary(unavailable),
					"action", "keep_profile_repair_pending")
			}
		}
		return
	}
	o.profileUpgradeLogKey = ""
	horse := snapshotHorseAvailability(snapshot, o.craftCatalog)
	switch horse.state {
	case horseAvailabilityUnknown:
		// An absent or partially synchronized horse slot is not proof that this
		// character has no horse. Keep the current state until both snapshots are
		// authoritative.
		if o.state == onboardProfileRepairPending || o.state == onboardIdle {
			key := fmt.Sprintf("unknown:%s:%d:%d", horse.reason,
				snapshot.Inventory.Meta.Revision, snapshot.Equipment.Meta.Revision)
			if key != o.profileHorseLogKey {
				o.profileHorseLogKey = key
				o.log.Event("ONBOARD_HORSE_RECOVERY_WAIT",
					"reason", horse.reason,
					"inventory_revision", snapshot.Inventory.Meta.Revision,
					"equipment_revision", snapshot.Equipment.Meta.Revision,
					"outbound", false)
			}
		}
		return
	case horseAvailabilityBagCandidate:
		if o.state == onboardEquip {
			return
		}
		if o.state != onboardProfileRepairPending && o.state != onboardDone && o.state != onboardIdle {
			return
		}
		ready, reason, retryAt := o.horseRecoveryReady(horse.item.ID,
			snapshot.Inventory.Meta.Revision, now)
		if ready {
			o.profileRecovery = true
			o.profileHorseLogKey = ""
			o.log.Event("ONBOARD_HORSE_RECOVERY_REOPENED",
				"item_id", horse.item.ID,
				"inventory_revision", snapshot.Inventory.Meta.Revision,
				"equipment_revision", snapshot.Equipment.Meta.Revision,
				"previous_phase", o.state.name(),
				"outbound", false)
			o.startEquip(now)
			return
		}
		key := fmt.Sprintf("candidate:%d:%d:%s:%d", horse.item.ID,
			snapshot.Inventory.Meta.Revision, reason, retryAt.UnixNano())
		if key != o.profileHorseLogKey {
			o.profileHorseLogKey = key
			o.log.Event("ONBOARD_HORSE_RECOVERY_WAIT",
				"item_id", horse.item.ID,
				"inventory_revision", snapshot.Inventory.Meta.Revision,
				"equipment_revision", snapshot.Equipment.Meta.Revision,
				"reason", reason,
				"retry_at", retryAt.Format(time.RFC3339Nano),
				"outbound", false)
		}
		// Horse recovery is optional for the ten-slot combat profile. A rejected
		// unchanged candidate must not trap all other progression in onboarding.
	case horseAvailabilityReins:
		if o.state != onboardProfileRepairPending && o.state != onboardDone && o.state != onboardIdle {
			return
		}
		if o.horseReinsRecoveryItemID != horse.item.ID ||
			o.horseReinsRecoveryRevision != snapshot.Inventory.Meta.Revision {
			o.horseReinsRecoveryItemID = horse.item.ID
			o.horseReinsRecoveryRevision = snapshot.Inventory.Meta.Revision
			o.profileRecovery = true
			o.profileHorseLogKey = ""
			o.log.Event("ONBOARD_HORSE_REINS_RECOVERY_REOPENED",
				"item_id", horse.item.ID,
				"inventory_revision", snapshot.Inventory.Meta.Revision,
				"equipment_revision", snapshot.Equipment.Meta.Revision,
				"previous_phase", o.state.name(),
				"outbound", false)
			o.advance(now, onboardHorseStart)
			return
		}
		key := fmt.Sprintf("reins:%d:%d", horse.item.ID, snapshot.Inventory.Meta.Revision)
		if key != o.profileHorseLogKey {
			o.profileHorseLogKey = key
			o.log.Event("ONBOARD_HORSE_RECOVERY_WAIT",
				"item_id", horse.item.ID,
				"inventory_revision", snapshot.Inventory.Meta.Revision,
				"equipment_revision", snapshot.Equipment.Meta.Revision,
				"reason", "reins_recovery_already_attempted",
				"outbound", false)
		}
	case horseAvailabilityNone:
		o.clearHorseRecoveryFailure()
		o.horseReinsRecoveryItemID = 0
		o.horseReinsRecoveryRevision = 0
		key := "none"
		if key != o.profileHorseLogKey {
			o.profileHorseLogKey = key
			o.log.Event("NO_ELIGIBLE_HORSE",
				"inventory_revision", snapshot.Inventory.Meta.Revision,
				"equipment_revision", snapshot.Equipment.Meta.Revision,
				"reason", horse.reason,
				"outbound", false)
		}
	case horseAvailabilityEquipped:
		o.clearHorseRecoveryFailure()
		o.horseReinsRecoveryItemID = 0
		o.horseReinsRecoveryRevision = 0
		o.profileHorseLogKey = ""
	}
	if o.state != onboardProfileRepairPending && o.state != onboardIdle {
		return
	}
	o.log.Event("ONBOARD_PROFILE_REPAIR_CONFIRMED",
		"minimum_enhance", minimumCombatEnhanceTarget,
		"snapshot_revision", snapshot.Equipment.Meta.Revision,
		"outbound", false)
	o.advance(now, onboardDone)
}

func profileSnapshotStatus(snapshot ServerSnapshot) (ready bool, missing, unknown, under []uint8) {
	worn := make(map[uint8][]gsitem.Item, len(snapshot.Equipment.Worn))
	for _, entry := range snapshot.Equipment.Worn {
		if isPrimaryEquipmentSlot(entry.Slot) {
			worn[entry.Slot] = append(worn[entry.Slot], entry.Item)
		}
		if entry.Item.X != entry.Slot && isPrimaryEquipmentSlot(entry.Item.X) {
			worn[entry.Item.X] = append(worn[entry.Item.X], entry.Item)
		}
	}
	for _, slot := range primaryEquipmentSlots {
		items := worn[slot]
		switch {
		case len(items) == 0:
			missing = append(missing, slot)
		case len(items) != 1:
			unknown = append(unknown, slot)
		default:
			item := items[0]
			templateSlot, slotKnown := gsitem.EquipSlot(item.Template.Detail)
			switch {
			case item.Room != gsitem.RoomEquip || item.X != slot || item.Y != 0 ||
				!gsitem.IsEquipGenre(item.Template.Genre) || !slotKnown || templateSlot != slot ||
				!item.HasSyncFields(gsitem.SyncEquipmentFields):
				unknown = append(unknown, slot)
			case item.Enhance < minimumCombatEnhanceTarget:
				under = append(under, slot)
			}
		}
	}
	return len(missing) == 0 && len(unknown) == 0 && len(under) == 0,
		missing, unknown, under
}

func profileUpgradeStatus(snapshot ServerSnapshot) (direct, transfer, unavailable []EquipmentUpgradeSnapshot) {
	for _, upgrade := range snapshot.Equipment.Upgrades {
		if !isPrimaryEquipmentSlot(upgrade.Slot) {
			continue
		}
		switch {
		case !upgrade.TransferRequired:
			direct = append(direct, upgrade)
		case upgrade.TransferAvailable:
			transfer = append(transfer, upgrade)
		default:
			unavailable = append(unavailable, upgrade)
		}
	}
	return direct, transfer, unavailable
}

func equipmentUpgradeSummary(upgrades []EquipmentUpgradeSnapshot) string {
	if len(upgrades) == 0 {
		return ""
	}
	parts := make([]string, 0, len(upgrades))
	for _, upgrade := range upgrades {
		parts = append(parts, fmt.Sprintf("%s:%d->%d", gsitem.SlotName(upgrade.Slot),
			upgrade.CurrentItemID, upgrade.CandidateItemID))
	}
	return strings.Join(parts, ",")
}

func (o *Onboarder) missingCombatEquipmentSlots() []uint8 {
	_, missing, _, _ := o.combatProfileStatus()
	return missing
}

func equipmentSlotNames(slots []uint8) string {
	if len(slots) == 0 {
		return ""
	}
	names := make([]string, 0, len(slots))
	for _, slot := range slots {
		names = append(names, gsitem.SlotName(slot))
	}
	return strings.Join(names, ",")
}

func (o *Onboarder) finishOrDeferProfile(now time.Time, reason string) {
	_, missing, unknown, under := o.combatProfileStatus()
	o.log.Event("ONBOARD_PROFILE_REPAIR_PENDING",
		"reason", reason,
		"missing_slots", equipmentSlotNames(missing),
		"unknown_slots", equipmentSlotNames(unknown),
		"below_minimum_slots", equipmentSlotNames(under),
		"minimum_enhance", minimumCombatEnhanceTarget,
		"outbound", false)
	o.advance(now, onboardProfileRepairPending)
}

func (o *Onboarder) delegateProfileRecovery(now time.Time, reason string, keyValues ...any) {
	fields := append([]any{"reason", reason}, keyValues...)
	o.log.Event("ONBOARD_PROFILE_REPAIR_DELEGATED", fields...)
	if o.pendingUI.active() {
		o.profileRecoveryNext = onboardProfileRepairPending
		o.pendingUI = pendingUIOperation{}
		o.resetStateClock(now)
		return
	}
	o.advance(now, onboardProfileRepairPending)
}

// advance chuyển sang bước kế tiếp và ghi lại mốc thời gian.
func (o *Onboarder) advance(now time.Time, next onboardState) {
	if o.state == next {
		return
	}
	previous := o.state
	enteredAt := o.stateSince
	o.pendingUI = pendingUIOperation{}
	o.throttleAt = time.Time{}
	o.state = next
	o.resetStateClock(now)
	// [FIX_FENCE_BEGIN 2026-09-05] Hàng rào PENDING phải ĐƯỢC GHI TRƯỚC khi bước
	// một-lần gửi hành động vào game, không chỉ hoàn tất ở bước sau. Bước vào
	// đúng các state sẽ gửi hành động một-lần thì dựng hàng rào (best-effort:
	// không có DB thì bot vẫn chạy, mất mỗi lớp đối soát crash). Đồng bộ với
	// notePermanentStage bên dưới: begin ở state GỬI, complete ở state XÁC NHẬN.
	o.fenceBlocked = gameStateStore() != nil && !o.beginPermanentFence(next)
	if o.fenceBlocked {
		if o.fenceBlockedSince.IsZero() {
			o.fenceBlockedSince = now
		}
	} else {
		o.fenceBlockedSince = time.Time{}
	}
	// [GAMESTATE 2026-09-05] Server đã phản ánh kết quả bước này (packet xác
	// nhận) — ghi state vĩnh viễn vào wsjx_botstate và hoàn tất hàng rào
	// PENDING. Nhờ vậy restart tiến trình không bao giờ làm lại bước đã xong.
	o.notePermanentStage(previous, next)
	logFSMTransition(o.log, "onboard", previous.name(), next.name(), "advance",
		now, enteredAt,
		"deadline", formatTaskTime(o.stateDeadline),
		"equip_index", o.equipIndex,
		"equip_total", len(o.equipQueue),
		"bag_retries", o.bagRetries,
		"route_tries", o.routeTries)
}

// beginPermanentFence dựng hàng rào PENDING (pending_op) cho bước một-lần mà
// state `next` sắp thực hiện. Cặp begin/complete:
//
//	onboardJoinOpen  (gửi nhập môn)  → perm.faction  (complete tại JoinVerify)
//	onboardGearOpen  (gửi cấp đồ)    → perm.gear     (complete tại rời Equip)
//	onboardSignet    (gửi xin ấn)    → perm.signet   (complete tại rời Signet)
//	onboardHorseStart (gửi đổi ngựa) → perm.horse    (complete tại HorseWait)
//
// Gọi lại nhiều lần là an toàn (BeginOp idempotent theo dedup key; bản ghi đã
// COMPLETED không bị kéo về PENDING lại). Ghi lỗi thì chỉ log — không có DB vẫn
// phải chạy onboarding như cũ.
func (o *Onboarder) beginPermanentFence(next onboardState) bool {
	if o == nil || o.role == "" {
		return false
	}
	kind := ""
	switch next {
	case onboardJoinOpen:
		kind = gameStateFenceFaction
	case onboardGearOpen:
		kind = gameStateFenceGear
	case onboardSignet:
		kind = gameStateFenceSignet
	case onboardHorseStart:
		kind = gameStateFenceHorse
	default:
		return true
	}
	ok, recordBlocked := gameStateBeginFenceRoleDetailed(o.role, kind)
	if !ok {
		// [FIX_FENCE_LIVENESS 2026-09-06] LỖ HỔNG ĐÃ SỬA: trước đây mọi thất bại
		// đều chặn chuyển state, kể cả khi DB đã có fence COMPLETED/PENDING. Mà
		// FSM chỉ tới được state này khi BẰNG CHỨNG SERVER nói bước đó CHƯA
		// xong (nFaction == 0, thiếu món đồ, chưa có ngựa...). Kết quả: một bản
		// ghi cũ trong pending_op khóa cứng onboarding của nhân vật đó vĩnh
		// viễn — cứ onboardExternalPoll lại thử, không bao giờ thoát, không log.
		// Nay bản ghi cũ nhường cho bằng chứng (luật core §5), chỉ lỗi hạ tầng
		// mới được chặn — và chặn thì có log để vận hành thấy.
		if recordBlocked {
			o.log.Event("ONBOARD_FENCE_EVIDENCE_OVERRIDE", "fence", kind,
				"state", next.name(),
				"reason", "db_record_says_done_but_server_evidence_says_pending")
			return true
		}
		return false
	}
	o.log.Event("ONBOARD_FENCE_BEGIN", "fence", kind, "state", next.name())
	return true
}

// beginFenceBestEffort bọc gameStateBeginFence cho chỗ không được phép chặn
// chuyển state: false = chưa có hàng rào (không có store hoặc ghi lỗi).
func (o *Onboarder) beginFenceBestEffort(kind string) bool {
	return gameStateBeginFenceRole(o.role, kind)
}

// notePermanentStage map chuyển tiếp FSM onboarding sang cột state_permanent.
// next == onboardFailed KHÔNG bao giờ được tính là hoàn thành.
func (o *Onboarder) notePermanentStage(previous, next onboardState) {
	if o == nil || o.role == "" || next == onboardFailed {
		return
	}
	switch previous {
	case onboardExtBags:
		gameStateMarkPermanent(o.role, "ext_bags_done")
	case onboardJoinVerify:
		// Rời JoinVerify về phía trước nghĩa là packet 124 đã báo nFaction đổi.
		gameStateMarkPermanent(o.role, "faction_done")
		gameStateCompleteFenceRole(o.role, gameStateFenceFaction)
	case onboardRouteVerify:
		// Cộng điểm hệ phái đã được server nhận (nRouteId đổi).
		gameStateMarkPermanent(o.role, "skill_alloc_done")
	case onboardSignet:
		gameStateMarkPermanent(o.role, "signet_done")
		gameStateCompleteFenceRole(o.role, gameStateFenceSignet)
	case onboardHorseWait:
		o.closeHorseStage("horse_wait_finished")
	case onboardEquip:
		gameStateMarkPermanent(o.role, "newbie_gear_done")
		gameStateCompleteFenceRole(o.role, gameStateFenceGear)
	}
}

func (o *Onboarder) pauseThrottleClock(now time.Time) {
	if o == nil || !o.throttleAt.IsZero() {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	o.throttleAt = now
}

func (o *Onboarder) resumeThrottleClock(now time.Time) {
	if o == nil || o.throttleAt.IsZero() {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	paused := now.Sub(o.throttleAt)
	o.throttleAt = time.Time{}
	if paused <= 0 {
		return
	}
	if !o.stateSince.IsZero() {
		o.stateSince = o.stateSince.Add(paused)
	}
	if !o.stateDeadline.IsZero() {
		o.stateDeadline = o.stateDeadline.Add(paused)
	}
	if o.pendingUI.active() && !o.pendingUI.deadline.IsZero() {
		o.pendingUI.deadline = o.pendingUI.deadline.Add(paused)
	}
}

func (o *Onboarder) resetStateClock(now time.Time) {
	o.stateSince = now
	// route_verify may spend an arbitrary amount of time queued behind the
	// process-wide packet governor. It owns no confirmation timeout until the
	// first skill-point request has actually left the client.
	if o.state == onboardRouteVerify && o.routeTries == 0 {
		o.stateDeadline = time.Time{}
		return
	}
	limit := o.stateTimeout(o.state)
	if limit <= 0 {
		o.stateDeadline = time.Time{}
		return
	}
	o.stateDeadline = now.Add(limit)
}

func (o *Onboarder) stateTimeout(state onboardState) time.Duration {
	switch state {
	case onboardIdle, onboardDone, onboardFailed:
		return 0
	case onboardWaitReady, onboardJoinOpen, onboardGearOpen:
		return o.config.OnboardReadyTimeout
	case onboardExtBags:
		return o.config.OnboardStepTimeout * time.Duration(gsitem.ExtBagBarSlots+1)
	case onboardSignet:
		// Bước này chờ một biên nhận của kênh cấp đồ, không chờ hộp thoại. Hạn
		// phải bao trọn GrantWait, nếu không stateDeadline hết trước khi tickSignet
		// kịp kết luận và bước bị coi là quá hạn dù đang chờ đúng.
		return o.config.GrantWait + o.config.OnboardStepTimeout
	case onboardEquip:
		steps := len(o.equipQueue) + 1
		if steps < 2 {
			steps = 2
		}
		return o.config.OnboardStepTimeout * time.Duration(steps)
	default:
		return o.config.OnboardStepTimeout
	}
}

func (o *Onboarder) stateExpired(now time.Time) bool {
	return !o.stateDeadline.IsZero() && !now.Before(o.stateDeadline)
}

// failAfter dừng quá trình khi một bước chờ quá lâu.
func (o *Onboarder) failAfter(now time.Time, limit time.Duration, reason string) {
	if now.Sub(o.stateSince) < limit {
		return
	}
	o.fail(now, reason)
}

// fail dừng hẳn quá trình. KHÔNG tự thử lại: mọi bước ở đây đều một chiều, và
// thử lại một chuỗi hộp thoại đã lệch chỉ làm hỏng thêm.
func (o *Onboarder) fail(now time.Time, reason string, keyValues ...any) {
	if o.profileRecovery && o.state != onboardEquip {
		o.delegateProfileRecovery(now, reason, keyValues...)
		return
	}
	fields := append([]any{"reason", reason, "state", o.state.name(),
		"faction", o.faction.Name, "route", o.route.Name}, keyValues...)
	o.log.Error("ONBOARD_ABORTED", fields...)
	o.advance(now, onboardFailed)
}

// tickDialogTimeout xử lý trường hợp hộp thoại không tới.
//
// Mở lại túi là thao tác vô hại — chỉ sinh một hộp thoại mới — nên thử lại được
// vài lần. Bấm chọn thì không: server bỏ qua lần bấm thứ hai vào cùng một hộp
// thoại, và bấm vào hộp thoại khác thì chọn nhầm mục.
func (o *Onboarder) tickDialogTimeout(now time.Time) {
	if now.Sub(o.stateSince) < o.config.OnboardStepTimeout {
		return
	}
	// Hộp thoại dây cương không tới thì bỏ con ngựa, không bỏ bộ đồ.
	if o.state == onboardHorsePick || o.state == onboardHorseConfirm {
		o.abandonHorse(now, true, "dialog_timeout")
		return
	}
	retryable := o.state == onboardJoinRoot || o.state == onboardGearRoot
	if !retryable || o.bagRetries >= o.config.OnboardBagRetries {
		o.fail(now, "dialog_timeout", "retries", o.bagRetries)
		return
	}
	o.closeDialog(now, pendingUICloseRetryBag, "")
}

// stripDialogTags bóc tag định dạng khỏi một dòng hộp thoại.
//
// Chuỗi server gửi còn nguyên <color=yellow>...<color>, <pic=135>, <enter>.
// So sánh mà không bóc thì không bao giờ khớp.
func stripDialogTags(value string) string {
	var builder strings.Builder
	builder.Grow(len(value))
	depth := 0
	for _, character := range value {
		switch character {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				builder.WriteRune(character)
			}
		}
	}
	return builder.String()
}

// normalizeDialogText chuẩn hoá một dòng để so khớp: bóc tag, gộp khoảng trắng,
// hạ chữ thường.
func normalizeDialogText(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(stripDialogTags(value)), " "))
}

// matchDialogOption tìm dòng khớp want trong danh sách lựa chọn.
//
// Hai vòng, cố ý theo thứ tự này:
//
//  1. Khớp CHÍNH XÁC. Bắt buộc phải ưu tiên, vì "Thiên Vương" vừa là tên một
//     môn phái vừa là tiền tố của "Thiên Vương Thương".
//  2. Khớp tiền tố hai chiều, dùng khi server đã CẮT dòng còn 100 byte.
//
// Vòng 2 chỉ chấp nhận khi có ĐÚNG MỘT dòng khớp. Nhập nhằng thì trả về false —
// thà dừng còn hơn bấm nhầm một cửa một chiều.
func matchDialogOption(options []string, want string) (int, bool) {
	target := normalizeDialogText(want)
	if target == "" {
		return 0, false
	}
	for index, option := range options {
		if normalizeDialogText(option) == target {
			return index, true
		}
	}

	found := -1
	for index, option := range options {
		normalized := normalizeDialogText(option)
		if normalized == "" {
			continue
		}
		if !strings.HasPrefix(target, normalized) && !strings.HasPrefix(normalized, target) {
			continue
		}
		if found >= 0 {
			return 0, false
		}
		found = index
	}
	if found < 0 {
		return 0, false
	}
	return found, true
}
