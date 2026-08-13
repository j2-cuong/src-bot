package botbehavior

import (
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
	config    Config
	log       *botlog.Logger
	send      Sender
	character *gschar.Tracker
	skills    *gsskill.Tracker
	inventory *gsitem.Inventory
	team      *TeamState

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
	equipSent        time.Time
	equipWait        bool
	equipWaitingID   uint32
	equipWaitingRoom uint8
	equipWaitingX    uint8
	equipWaitingY    uint8
	equipWaitingSlot uint8
	equipOK          int
	equipFailed      int

	// switchWait đánh dấu đang chờ kết quả một lệnh gắn túi mở rộng.
	switchWait bool
	switchSent time.Time
	// switchItemID là id túi vừa gửi lệnh gắn. Nhớ id chứ không tra ngược theo
	// toạ độ trong gói trả về: hai ô túi có thể đã đổi chỗ trong lúc chờ.
	switchItemID uint32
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
}

// maxRouteTries là số lần tối đa gửi lệnh chốt hệ phái.
//
// Server báo kết quả bằng s2c_playerfactiondata ngay trong cùng lượt xử lý; gói
// đó không tới nghĩa là lệnh đã trượt, gửi thêm chỉ đốt điểm kỹ năng vô ích.
const (
	maxRouteTries           = 1
	routeSkillRequiredLevel = 10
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

	onboarder := &Onboarder{
		config:      config,
		log:         log,
		send:        send,
		character:   character,
		skills:      skills,
		inventory:   inventory,
		team:        team,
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

// Active cho biết quá trình còn đang chạy. Khi true, bot không đi lang thang:
// hộp thoại script khoá thao tác nhân vật, và đi lại giữa chừng chỉ làm rối.
func (o *Onboarder) Active() bool {
	return o != nil && o.state.active()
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
		onboardJoinVerify, onboardRouteVerify, onboardGearRoot, onboardGearSupport,
		onboardGearFaction, onboardGearRoute, onboardGearWait, onboardHorsePick,
		onboardHorseConfirm, onboardHorseWait:
		return !o.pendingUI.active()
	default:
		return false
	}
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
	if o == nil || !o.state.active() {
		return false
	}
	switch packet.Protocol {
	case gsitem.ProtocolSwitchResult:
		o.onSwitchResult(packet.Payload, now)
		return true
	case gsitem.ProtocolSwitchEnd:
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
			o.log.Event("ONBOARD_SKIPPED",
				"reason", "already_joined",
				"faction", character.Faction,
				"route", character.Route)
			o.advance(now, onboardIdle)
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
		if now.Sub(o.switchSent) < o.config.OnboardStepTimeout {
			return
		}
		o.log.Error("ONBOARD_EXTBAG_TIMEOUT", "item_id", o.switchItemID, "attached", o.extBagsOn)
		// Hết giờ cũng coi như trượt: thử lại cùng một túi mà server đang im
		// chỉ tạo vòng lặp.
		if o.switchItemID != 0 {
			o.extBagFails[o.switchItemID] = true
		}
		o.switchWait = false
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
	if err := o.send.Send(gsitem.BuildAttachExtBag(item.Room, item.X, item.Y, slot)); err != nil {
		if SendThrottled(err) {
			o.pauseThrottleClock(now)
			return
		}
		o.fail(now, "extbag_send_failed", "error", err.Error())
		return
	}
	o.log.Event("ONBOARD_EXTBAG_SENT",
		"slot", slot, "room", item.Room, "x", item.X, "y", item.Y,
		"detail", item.Template.Detail)
	o.barClaimed[slot] = true
	o.switchItemID = item.ID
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
		o.startEquip(now)
		return
	}
	reins, ok := o.inventory.Find(MysticReins...)
	if !ok || !gsitem.IsBagRoom(reins.Room) {
		o.log.Event("ONBOARD_HORSE_SKIP", "reason", "no_reins")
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
	o.startEquip(now)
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

func (o *Onboarder) bestHorseAlreadyAvailable() bool {
	who := characterFor(o.character.State())
	best := candidate{}
	found := false
	for _, item := range o.inventory.Snapshot() {
		if !gsitem.IsEquipGenre(item.Template.Genre) ||
			(item.Room != gsitem.RoomEquip && !gsitem.IsBagRoom(item.Room)) {
			continue
		}
		slot, ok := gsitem.EquipSlot(item.Template.Detail)
		if !ok || slot != gsitem.SlotHorse {
			continue
		}
		entry := scoreCandidate(item, who)
		if !entry.usable() {
			continue
		}
		if !found || entry.better(best) {
			best = entry
			found = true
		}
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
	if o.stateExpired(now) {
		remaining := len(o.equipQueue) - o.equipIndex
		if remaining < 0 {
			remaining = 0
		}
		o.log.Error("ONBOARD_EQUIP_WORKFLOW_TIMEOUT",
			"index", o.equipIndex, "remaining", remaining)
		o.equipFailed += remaining
		o.clearEquipWait()
		if o.profileRecovery {
			o.log.Event("ONBOARD_PROFILE_REPAIR_DELEGATED",
				"reason", "equip_workflow_timeout",
				"remaining", remaining,
				"missing_slots", equipmentSlotNames(o.missingCombatEquipmentSlots()))
		}
		o.equipIndex = len(o.equipQueue)
	}
	if o.equipWait {
		if now.Sub(o.equipSent) < o.config.OnboardStepTimeout {
			return
		}
		o.log.Error("ONBOARD_EQUIP_TIMEOUT", "index", o.equipIndex)
		o.equipFailed++
		o.clearEquipWait()
		if o.profileRecovery {
			// Continuous auto-equip owns retries and backoff after recovery. Rebuilding
			// the same queue here would resend the same silent request forever.
			o.equipIndex++
			o.lastAction = now
			return
		}
		o.equipIndex++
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
	packet := gsitem.BuildEquip(current.Room, current.X, current.Y, slot)
	if err := o.send.Send(packet); err != nil {
		if SendThrottled(err) {
			o.pauseThrottleClock(now)
			return
		}
		if o.profileRecovery {
			o.log.Error("ONBOARD_RECOVERY_EQUIP_SEND_FAILED",
				"item_id", current.ID, "slot", gsitem.SlotName(slot), "error", err.Error())
			o.equipFailed++
			o.equipIndex++
			o.lastAction = now
			return
		}
		o.fail(now, "equip_send_failed", "error", err.Error())
		return
	}
	o.log.Event("ONBOARD_EQUIP_SENT",
		"index", o.equipIndex, "slot", gsitem.SlotName(slot),
		"genre", current.Template.Genre, "detail", current.Template.Detail,
		"particular", current.Template.Particular, "level", current.Template.Level)
	o.lastAction = now
	o.equipSent = now
	o.equipWait = true
	o.equipWaitingID = current.ID
	o.equipWaitingRoom = current.Room
	o.equipWaitingX = current.X
	o.equipWaitingY = current.Y
	o.equipWaitingSlot = slot
}

// onSwitchResult đọc s2c_switchitem — kết quả THẬT của một lệnh mặc đồ.
//
// bSuccess = 0 gần như luôn là TestInvalid: thiếu cấp hoặc sai giới tính. Thử
// lại chỉ tốn gói tin, nên bỏ qua món đó và đi tiếp.
func (o *Onboarder) onSwitchResult(payload []byte, now time.Time) {
	result, ok := gsitem.ParseSwitchResult(payload)
	if !ok {
		o.log.Error("ONBOARD_SWITCH_PARSE_FAIL", "bytes", len(payload))
		return
	}
	if o.state == onboardExtBags && o.switchWait {
		o.onExtBagResult(result, now)
		return
	}
	if o.state != onboardEquip || !o.equipWait {
		return
	}
	if result.PickRoom != o.equipWaitingRoom || result.PickX != o.equipWaitingX ||
		result.PickY != o.equipWaitingY || result.DropRoom != gsitem.RoomEquip ||
		result.DropX != o.equipWaitingSlot || result.DropY != 0 {
		o.log.Error("ONBOARD_EQUIP_RESULT_MISMATCH",
			"item_id", o.equipWaitingID,
			"pick_room", result.PickRoom, "pick_x", result.PickX, "pick_y", result.PickY,
			"drop_room", result.DropRoom, "drop_x", result.DropX, "drop_y", result.DropY)
		return
	}
	if result.Success {
		o.inventory.ApplyEquipResult(result, o.equipWaitingID)
		o.equipOK++
		o.log.Event("ONBOARD_EQUIP_OK", "slot", gsitem.SlotName(result.DropX))
	} else {
		o.equipFailed++
		o.log.Error("ONBOARD_EQUIP_REJECTED",
			"slot", gsitem.SlotName(result.DropX),
			"hint", "thường là thiếu cấp hoặc sai giới tính (TestInvalid)")
	}
	o.clearEquipWait()
	if o.profileRecovery && result.Success {
		o.startEquip(now)
	} else {
		o.equipIndex++
	}
	o.lastAction = now
}

// onSwitchEnd xử lý s2c_switchitem_end khi bot vẫn đang chờ kết quả.
//
// Tới được đây nghĩa là server đã xử lý xong lệnh mà KHÔNG gửi s2c_switchitem —
// chỉ xảy ra ở hai nhánh thoát sớm của c2sSwitchItem. Coi như trượt.
func (o *Onboarder) onSwitchEnd(now time.Time) {
	switch {
	case o.state == onboardExtBags && o.switchWait:
		o.log.Error("ONBOARD_EXTBAG_NO_RESULT", "item_id", o.switchItemID)
		o.switchWait = false
		o.lastAction = now
		if o.switchItemID != 0 {
			o.extBagFails[o.switchItemID] = true
		}
	case o.state == onboardEquip && o.equipWait:
		o.log.Error("ONBOARD_EQUIP_NO_RESULT", "index", o.equipIndex)
		o.equipFailed++
		o.clearEquipWait()
		// ProtocolSwitchEnd without a matching result is terminal for this
		// onboarding attempt. Advance once; the continuous Equipper retries the
		// same candidate later with its normal per-item backoff.
		o.equipIndex++
		o.lastAction = now
	}
}

func (o *Onboarder) clearEquipWait() {
	o.equipWait = false
	o.equipWaitingID = 0
	o.equipWaitingRoom = 0
	o.equipWaitingX = 0
	o.equipWaitingY = 0
	o.equipWaitingSlot = 0
}

// onExtBagResult đọc kết quả một lệnh gắn túi mở rộng.
//
// Thất bại không dừng cả quá trình: túi mở rộng chỉ để nới chỗ chứa, thiếu một
// cái vẫn còn hai cái. Nhớ id đã trượt để vòng sau không thử lại chính nó.
func (o *Onboarder) onExtBagResult(result gsitem.SwitchResult, now time.Time) {
	o.switchWait = false
	o.lastAction = now
	if result.Success {
		o.extBagsOn++
		o.log.Event("ONBOARD_EXTBAG_OK", "slot", result.DropX, "attached", o.extBagsOn)
		return
	}
	// Trả ô lại cho túi kế tiếp: lệnh trượt thì ô vẫn trống.
	if result.DropX < gsitem.ExtBagBarSlots {
		o.barClaimed[result.DropX] = false
	}
	if o.switchItemID != 0 {
		o.extBagFails[o.switchItemID] = true
	}
	o.log.Error("ONBOARD_EXTBAG_REJECTED",
		"item_id", o.switchItemID, "slot", result.DropX)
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
	if o.profileRecovery && o.state == onboardGearRoot {
		o.closeDialog(now, pendingUICloseProfileRepair, "root_option_missing",
			"want", want, "options", strings.Join(script.Options, " | "))
		return true
	}
	o.closeDialog(now, pendingUICloseFail, "root_option_missing",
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
			// Do not consume the one-shot route deadline while the shared
			// packet governor is deliberately deferring the first request.
			if retryDelay > 0 && !o.stateDeadline.IsZero() {
				o.stateDeadline = o.stateDeadline.Add(retryDelay)
			}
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
	if o.routeTries == 0 {
		// Confirmation timeout starts only after the first packet was actually sent.
		o.resetStateClock(now)
	}
	o.routeTries++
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
	worn := make(map[uint8]bool, len(primaryEquipmentSlots))
	for _, item := range o.inventory.Snapshot() {
		if !gsitem.IsEquipGenre(item.Template.Genre) {
			continue
		}
		if item.Room == gsitem.RoomEquip && isPrimaryEquipmentSlot(item.X) {
			worn[item.X] = true
			continue
		}
		if !gsitem.IsBagRoom(item.Room) {
			continue
		}
		slot, ok := gsitem.EquipSlot(item.Template.Detail)
		if !ok {
			continue
		}
		if o.profileRecovery && isPrimaryEquipmentSlot(slot) && worn[slot] {
			continue
		}
		entry := scoreCandidate(item, who)
		if !entry.usable() {
			continue
		}
		if current, exists := best[slot]; exists && !entry.better(current) {
			continue
		}
		best[slot] = entry
	}

	queue := make([]gsitem.Item, 0, len(best))
	if o.profileRecovery {
		// Recovery exists to fill the mandatory combat set. Optional horse/mask/
		// book work belongs to the continuous equip controller and must not delay
		// the ten-slot profile handoff.
		for _, slot := range primaryEquipmentSlots {
			if worn[slot] {
				continue
			}
			if entry, ok := best[slot]; ok {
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
	worn := make(map[uint8]gsitem.Item, len(primaryEquipmentSlots))
	for _, item := range o.inventory.Snapshot() {
		if item.Room == gsitem.RoomEquip && gsitem.IsEquipGenre(item.Template.Genre) &&
			isPrimaryEquipmentSlot(item.X) {
			worn[item.X] = item
		}
	}
	for _, slot := range primaryEquipmentSlots {
		item, exists := worn[slot]
		switch {
		case !exists:
			missing = append(missing, slot)
		case !item.HasSyncFields(gsitem.SyncEquipmentFields):
			unknown = append(unknown, slot)
		case item.Enhance < minimumCombatEnhanceTarget:
			under = append(under, slot)
		}
	}
	return len(missing) == 0 && len(unknown) == 0 && len(under) == 0, missing, unknown, under
}

func (o *Onboarder) ReconcileProfileSnapshot(snapshot ServerSnapshot, now time.Time) {
	if o == nil || o.state != onboardProfileRepairPending {
		return
	}
	if !snapshot.Character.LoginCompleted || !snapshot.Character.IdentityKnown ||
		snapshot.Character.Faction == 0 || snapshot.Character.Route == 0 ||
		!snapshot.Equipment.Meta.Known || !snapshot.Equipment.FieldsKnown {
		return
	}
	worn := make(map[uint8]gsitem.Item, len(snapshot.Equipment.Worn))
	for _, entry := range snapshot.Equipment.Worn {
		if entry.Item.Room == gsitem.RoomEquip && entry.Item.HasSyncFields(gsitem.SyncEquipmentFields) {
			worn[entry.Slot] = entry.Item
		}
	}
	for _, slot := range primaryEquipmentSlots {
		item, exists := worn[slot]
		if !exists || item.Enhance < minimumCombatEnhanceTarget {
			return
		}
	}
	o.log.Event("ONBOARD_PROFILE_REPAIR_CONFIRMED",
		"minimum_enhance", minimumCombatEnhanceTarget,
		"snapshot_revision", snapshot.Equipment.Meta.Revision,
		"outbound", false)
	o.advance(now, onboardDone)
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
	logFSMTransition(o.log, "onboard", previous.name(), next.name(), "advance",
		now, enteredAt,
		"deadline", formatTaskTime(o.stateDeadline),
		"equip_index", o.equipIndex,
		"equip_total", len(o.equipQueue),
		"bag_retries", o.bagRetries,
		"route_tries", o.routeTries)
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
