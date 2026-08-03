// Package gschar theo dõi trạng thái NHÂN VẬT của chính bot: môn phái, hệ phái,
// giới tính, điểm kỹ năng còn lại và cấp độ.
//
// Hoàn toàn thụ động, giống gsworld: mọi giá trị đến từ gói server đã tự gửi.
// Package này tồn tại riêng vì gsworld chỉ lo vị trí và những gì nhìn thấy
// quanh mình, còn đây là thuộc tính của bản thân nhân vật.
//
// Vì sao phải đọc từ gói chứ không suy ra: mọi hàng rào của server (thiếu cấp,
// sai giới tính, đã có phái) đều trượt TRONG IM LẶNG — không có gói báo lỗi
// nào. Cách duy nhất biết một bước đã ăn là thấy trường tương ứng đổi giá trị.
package gschar

import (
	"sync"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

// Id các protocol package này đọc.
const (
	// ProtocolCurPlayer là s2c_synccurplayer: CURPLAYER_SYNC, 50 byte cố định.
	//
	// Chỉ đến lúc VÀO GAME (và lúc bật/tắt chế độ xem trận). Server KHÔNG gửi
	// lại gói này khi môn phái hay hệ phái đổi — xem ProtocolFactionData.
	ProtocolCurPlayer uint8 = 68
	// ProtocolFactionData là s2c_playerfactiondata: KPLAYER_FACTION_DATA, 3 byte.
	//
	// Đây mới là gói báo ĐỔI môn phái / hệ phái. Server gửi nó ngay trong
	// KPlayerFaction::ChangeFactionRoute ($OLDSRC ...\kplayerfaction.cpp:90-94),
	// tức là cả JoinFaction lẫn SelectRoute đều đi qua đây.
	ProtocolFactionData uint8 = 124
	// ProtocolSyncNpc là s2c_syncnpc: KNPC_SYNC, biến độ dài. Chỉ dùng để lấy
	// CẤP ĐỘ, vì CURPLAYER_SYNC không có trường đó.
	ProtocolSyncNpc uint8 = 78
)

// State là ảnh chụp trạng thái nhân vật tại một thời điểm.
type State struct {
	// NpcID là dwID trong CURPLAYER_SYNC, cũng là id thực thể của bot trong
	// thế giới. Cần nó để nhặt đúng gói KNPC_SYNC của chính mình.
	NpcID uint32
	// Faction là nFaction, 0 nghĩa là chưa gia nhập môn phái.
	Faction byte
	// Route là nRouteId, 0 nghĩa là chưa chọn hệ phái.
	Route byte
	// Sex là 0 nam, 1 nữ.
	Sex byte
	// Camp là trận doanh, chỉ có trong gói s2c_playerfactiondata.
	Camp byte
	// SkillPoints là wRemainFightSkillPoint — số điểm kỹ năng chưa tiêu. Phải
	// lớn hơn 0 mới chốt được hệ phái.
	SkillPoints uint16
	// Potential là wRemainPotential, chỉ để log.
	Potential uint16
	// Level là cấp nhân vật, lấy từ KNPC_SYNC của chính mình.
	Level byte
	// HasCurPlayer là true khi đã nhận ít nhất một gói 68. Trước lúc đó mọi
	// trường trên đều là 0 và KHÔNG được hiểu là "chưa nhập môn".
	HasCurPlayer bool
	// HasLevel là true khi đã đọc được cấp độ.
	HasLevel bool
}

// Joined cho biết nhân vật đã gia nhập môn phái chưa. Chưa có gói 68 thì trả
// về false ở cả hai kết quả — nơi gọi phải chờ, không được coi là chưa nhập môn.
func (s State) Joined() (joined, known bool) {
	return s.Faction != 0, s.HasCurPlayer
}

// RouteChosen cho biết đã chốt hệ phái chưa, kèm cờ đã biết hay chưa.
func (s State) RouteChosen() (chosen, known bool) {
	return s.Route != 0, s.HasCurPlayer
}

// Tracker giữ trạng thái nhân vật. An toàn khi dùng từ nhiều goroutine.
type Tracker struct {
	mu    sync.RWMutex
	state State
}

// NewTracker tạo một bộ theo dõi rỗng.
func NewTracker() *Tracker {
	return &Tracker{}
}

// Apply nạp một packet đã tách khung. Trả về true nếu packet thuộc nhóm này.
//
// Lưu ý: trả về true KHÔNG có nghĩa là các package khác không cần packet đó.
// gsworld cũng đọc cả 68 lẫn 78, nên nơi gọi phải đưa packet cho mọi thành
// phần chứ đừng dừng ở thành phần đầu tiên nhận.
func (t *Tracker) Apply(packet gsprotocol.Packet) bool {
	switch packet.Protocol {
	case ProtocolCurPlayer:
		return t.applyCurPlayer(packet.Payload)
	case ProtocolFactionData:
		return t.applyFactionData(packet.Payload)
	case ProtocolSyncNpc:
		return t.applyNpcSync(packet.Payload)
	}
	return false
}

// applyFactionData đọc KPLAYER_FACTION_DATA (3 byte, $OLDSRC kprotocol.h:704):
//
//	[1..2] WORD: byFactionId:4 (bit 0-3) | byRouteId:4 (bit 4-7)
//	             | byCamp:4 (bit 8-11) | byReserved:4 (bit 12-15)
//
// Gói này là cách DUY NHẤT bot biết mình vừa nhập môn hay vừa chốt hệ phái:
// CURPLAYER_SYNC chỉ được gửi lúc vào game, không gửi lại khi hai trường đó đổi
// (KPlayer::SendSyncData_BaseInfo_PlayerAttr chỉ có 3 nơi gọi, đều không phải
// đường nhập môn).
//
// Server bỏ qua khi giá trị không đổi: ChangeFactionRoute thoát sớm nếu cả môn
// phái lẫn hệ phái đều y như cũ, nên không có gói thừa.
func (t *Tracker) applyFactionData(payload []byte) bool {
	if len(payload) < 3 {
		return false
	}
	packed := uint32(gsprotocol.U16(payload, 1))

	t.mu.Lock()
	defer t.mu.Unlock()
	t.state.Faction = byte(gsprotocol.Bits(packed, 0, 4))
	t.state.Route = byte(gsprotocol.Bits(packed, 4, 4))
	t.state.Camp = byte(gsprotocol.Bits(packed, 8, 4))
	// Gói này tự nó đã đủ để biết môn phái và hệ phái, kể cả khi vì lý do gì đó
	// chưa nhận được CURPLAYER_SYNC.
	t.state.HasCurPlayer = true
	return true
}

// applyCurPlayer đọc CURPLAYER_SYNC (50 byte, $OLDSRC kprotocol.h:901):
//
//	[1..4]   dwID
//	[5..6]   wRemainPotential
//	[7..8]   wRemainFightSkillPoint
//	[9..16]  wStrength, wDexterity, wVitality, wEnergy
//	[17..24] nExp (INT64)
//	[25..32] dwGatherPoint, dwMakePoint
//	[33]     byPortrait
//	[34]     bySex:2 (bit 0-1) + byExtRepState:6 (bit 2-7)
//	[35]     byFactionId:4 (bit 0-3) + byRouteId:4 (bit 4-7)
//	[36..49] wSectStat, wWorldStat, nCashMoney, nSaveMoney, nPrestige
//
// Bitfield BYTE liên tiếp trong MSVC gói chung một byte, BIT THẤP TRƯỚC.
func (t *Tracker) applyCurPlayer(payload []byte) bool {
	if len(payload) < 36 {
		return false
	}
	flags := uint32(payload[35])

	t.mu.Lock()
	defer t.mu.Unlock()
	t.state.NpcID = gsprotocol.U32(payload, 1)
	t.state.Potential = gsprotocol.U16(payload, 5)
	t.state.SkillPoints = gsprotocol.U16(payload, 7)
	t.state.Sex = byte(gsprotocol.Bits(uint32(payload[34]), 0, 2))
	t.state.Faction = byte(gsprotocol.Bits(flags, 0, 4))
	t.state.Route = byte(gsprotocol.Bits(flags, 4, 4))
	t.state.HasCurPlayer = true
	return true
}

// applyNpcSync lấy cấp độ từ KNPC_SYNC của chính bot ($OLDSRC kprotocol.h:115):
//
//	[1..2]   wLength
//	[3..6]   dwId
//	[7..8]   wNpcEnchant
//	[9..10]  wTemplateId
//	[11..12] byKind:4 | byLevel:8 | bySeries:3 | byIgnoreBarrier:1  (WORD)
//
// Chỉ nhận gói của chính mình; NPC khác không liên quan tới trạng thái nhân vật.
func (t *Tracker) applyNpcSync(payload []byte) bool {
	if len(payload) < 13 {
		return false
	}
	id := gsprotocol.U32(payload, 3)
	if id == 0 {
		return false
	}
	packed := uint32(gsprotocol.U16(payload, 11))

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state.NpcID == 0 || id != t.state.NpcID {
		return false
	}
	t.state.Level = byte(gsprotocol.Bits(packed, 4, 8))
	t.state.HasLevel = true
	return true
}

// State trả về ảnh chụp hiện tại.
func (t *Tracker) State() State {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.state
}
