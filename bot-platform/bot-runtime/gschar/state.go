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
	"kiemthe/bot-platform/bot-runtime/gsskill"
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
	// ProtocolSyncNpc là s2c_syncnpc: KNPC_SYNC, biến độ dài. Dùng để lấy CẤP ĐỘ
	// (CURPLAYER_SYNC không có trường đó) và PHE.
	ProtocolSyncNpc uint8 = 78
	// ProtocolSyncMoney là s2c_syncmoney: KPLAYER_MONEY_SYNC, 9 byte. Đây là gói
	// DUY NHẤT báo tiền đổi sau khi đã vào game.
	ProtocolSyncMoney uint8 = 100
	// ProtocolSyncGatherPoint/MakePoint chỉ đồng bộ giá trị hiện tại.
	ProtocolSyncGatherPoint uint8 = 196
	ProtocolSyncMakePoint   uint8 = 197
	// Hai gói Ex đồng bộ cả giá trị hiện tại lẫn giới hạn.
	ProtocolSyncGatherPointEx uint8 = 198
	ProtocolSyncMakePointEx   uint8 = 199
	// ProtocolPlayerLevelUp is emitted once for each level gained after the
	// initial NPC snapshot.
	ProtocolPlayerLevelUp uint8 = gsprotocol.S2CPlayerlevelup
	ProtocolNpcDeath      uint8 = 90
	ProtocolPlayerRevive  uint8 = 137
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
	// Camp là trận doanh (1 Tống, 2 Kim, 3 trung lập). 0 nghĩa là chưa chọn phe,
	// và server từ chối mọi thao tác lập tộc/lập bang khi camp bằng 0.
	//
	// Có HAI nguồn và cả hai đều cần: gói s2c_playerfactiondata chỉ được gửi khi
	// ĐỔI môn phái/hệ phái, nên lúc mới đăng nhập nó không tới. KNPC_SYNC của
	// chính bot mới là nguồn có mặt ngay từ đầu.
	Camp byte
	// Cash là bạc thường mang trên người. Lập tộc cần 500.000, lập bang cần
	// 3.000.000, và server trừ tiền ở đúng trường này.
	Cash uint32
	// SaveMoney là bạc gửi ngân hàng; không tính vào điều kiện lập tộc/bang.
	SaveMoney uint32
	// HasCash là true khi đã đọc được số bạc ít nhất một lần.
	HasCash bool
	// GatherPoint là hoạt lực; MakePoint là tinh lực theo tên trường của source gốc.
	GatherPoint uint32
	MakePoint   uint32
	// Hai giới hạn chỉ có trong gói sync mở rộng 198/199.
	GatherPointMax    uint32
	MakePointMax      uint32
	HasGatherPoint    bool
	HasMakePoint      bool
	HasGatherPointMax bool
	HasMakePointMax   bool
	// SkillPoints là wRemainFightSkillPoint — số điểm kỹ năng chưa tiêu. Phải
	// lớn hơn 0 mới chốt được hệ phái.
	SkillPoints    uint16
	HasSkillPoints bool
	// Potential là wRemainPotential, chỉ để log.
	Potential uint16
	// Level là cấp nhân vật, lấy từ KNPC_SYNC của chính mình.
	Level byte
	// HasCurPlayer là true khi đã nhận ít nhất một gói 68. Trước lúc đó mọi
	// trường trên đều là 0 và KHÔNG được hiểu là "chưa nhập môn".
	HasCurPlayer bool
	// HasLevel là true khi đã đọc được cấp độ.
	HasLevel bool
	// CurrentLife is the authoritative lower 28 bits from KNPC_SYNC for the
	// character's own NPC. Zero means dead; a positive value means alive.
	CurrentLife uint32
	HasLife     bool
	Reviving    bool
	ReviveType  uint8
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

// pendingNpcLimit chặn bản đồ chờ phình ra nếu vì lý do gì đó gói 68 không bao
// giờ tới. Một region đông người vẫn chỉ vài chục thực thể, nên con số này rộng
// gấp nhiều lần mức cần thiết mà vẫn có trần.
const (
	pendingNpcLimit        = 1024
	npcSyncFixedPrefixSize = 54
)

// npcVitals là phần KNPC_SYNC mà package này quan tâm.
type npcVitals struct {
	level byte
	camp  byte
	life  uint32
}

// Tracker giữ trạng thái nhân vật. An toàn khi dùng từ nhiều goroutine.
type Tracker struct {
	mu               sync.RWMutex
	state            State
	resourceRevision uint64
	gatherRevision   uint64
	makeRevision     uint64
	cashRevision     uint64

	// pendingNpc giữ cấp độ và phe của những gói KNPC_SYNC tới TRƯỚC khi bot biết
	// npc id của chính mình.
	//
	// Thứ tự của server cố định và ngược với thứ tự bot cần. KPlayer::SendSyncData_BaseInfo
	// ($OLDSRC kplayer.cpp:1671) làm đúng ba việc theo thứ tự này:
	//
	//	1673  SubWorld[...].SendSyncData(m_nPlayerIndex)      // NPC xung quanh
	//	1678  Npc[m_nIndex].SendSyncData(m_nNetConnectIdx)    // KNPC_SYNC của CHÍNH MÌNH
	//	1685  SendSyncData_BaseInfo_PlayerAttr(...)           // s2c_synccurplayer
	//
	// Chú thích ngay trên dòng 1685 nói rõ thứ tự đó là bắt buộc, để client kịp
	// dựng đối tượng Npc trước khi nhận thuộc tính nhân vật. Nhưng gói duy nhất
	// mang cấp độ và phe lại chính là KNPC_SYNC ở dòng 1678, còn npc id để nhận ra
	// nó là của mình thì mãi dòng 1685 mới tới.
	//
	// Server KHÔNG gửi lại gói đó: `Npc[m_nIndex].SendSyncData(<client của chính
	// mình>)` chỉ xuất hiện ở đường đăng nhập này và đường xem trận
	// (kplayer.cpp:4698). Bỏ qua đợt đầu là mất cấp độ và phe SUỐT PHIÊN — và cả
	// hai đều là hàng rào cứng của việc lập tộc.
	//
	// gsworld không dính lỗi này vì nó cất mọi thực thể vào bản đồ rồi nhặt lại
	// lúc biết id (`gsworld.setSelfID`). Đây là bản tương đương, thu hẹp còn đúng
	// hai trường package này cần.
	pendingNpc map[uint32]npcVitals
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
	case ProtocolSyncMoney:
		return t.applyMoney(packet.Payload)
	case ProtocolSyncGatherPoint:
		return t.applyPoint(packet.Payload, false, false)
	case ProtocolSyncMakePoint:
		return t.applyPoint(packet.Payload, true, false)
	case ProtocolSyncGatherPointEx:
		return t.applyPoint(packet.Payload, false, true)
	case ProtocolSyncMakePointEx:
		return t.applyPoint(packet.Payload, true, true)
	case ProtocolPlayerLevelUp:
		return t.applyLevelUp(packet.Payload)
	case gsskill.ProtocolS2C:
		return t.applySkillPoints(packet.Payload)
	case ProtocolNpcDeath:
		return t.applyNpcDeath(packet.Payload)
	case ProtocolPlayerRevive:
		return t.applyPlayerRevive(packet.Payload)
	}
	return false
}

// applyLevelUp mirrors the native client's Player.LevelUp -> ChangeLevel(1).
// The packet has no body, so every notification represents exactly one gained
// level and one newly available fight-skill point.
func (t *Tracker) applyLevelUp(payload []byte) bool {
	if len(payload) != 1 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.state.HasLevel || t.state.Level == ^byte(0) {
		return false
	}
	t.state.Level++
	if t.state.SkillPoints != ^uint16(0) {
		t.state.SkillPoints++
	}
	t.state.HasSkillPoints = true
	return true
}

// applySkillPoints consumes the incremental remaining-point event emitted
// when scripts grant levels in an already active GameServer session.
func (t *Tracker) applySkillPoints(payload []byte) bool {
	points, ok := gsskill.ParseSkillPoint(payload)
	if !ok || points < 0 || points > int32(^uint16(0)) {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.state.SkillPoints = uint16(points)
	t.state.HasSkillPoints = true
	return true
}

// applyPoint đọc PLAYER_GTP/MKP_SNYC. Gói thường dài 5 byte chứa current;
// gói Ex dài 9 byte chứa current rồi max.
func (t *Tracker) applyPoint(payload []byte, makePoint, extended bool) bool {
	required := 5
	if extended {
		required = 9
	}
	if len(payload) < required {
		return false
	}
	current := gsprotocol.U32(payload, 1)
	t.mu.Lock()
	defer t.mu.Unlock()
	if makePoint {
		t.state.MakePoint = current
		t.state.HasMakePoint = true
		if extended {
			t.state.MakePointMax = gsprotocol.U32(payload, 5)
			t.state.HasMakePointMax = true
		}
		t.resourceRevision++
		t.makeRevision++
		return true
	}
	t.state.GatherPoint = current
	t.state.HasGatherPoint = true
	if extended {
		t.state.GatherPointMax = gsprotocol.U32(payload, 5)
		t.state.HasGatherPointMax = true
	}
	t.resourceRevision++
	t.gatherRevision++
	return true
}

// applyMoney đọc KPLAYER_MONEY_SYNC (9 byte, $OLDSRC kprotocol.h:2451):
//
//	[1..4] dwCash   [5..8] dwSave
func (t *Tracker) applyMoney(payload []byte) bool {
	if len(payload) < 9 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.state.Cash = gsprotocol.U32(payload, 1)
	t.state.SaveMoney = gsprotocol.U32(payload, 5)
	t.state.HasCash = true
	t.cashRevision++
	return true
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
//	[36..37] wSectStat   [38..39] wWorldStat
//	[40..43] nCashMoney  [44..47] nSaveMoney  [48..49] nPrestige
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
	t.state.HasSkillPoints = true
	t.state.GatherPoint = gsprotocol.U32(payload, 25)
	t.state.MakePoint = gsprotocol.U32(payload, 29)
	t.state.HasGatherPoint = true
	t.state.HasMakePoint = true
	t.resourceRevision++
	t.gatherRevision++
	t.makeRevision++
	t.state.Sex = byte(gsprotocol.Bits(uint32(payload[34]), 0, 2))
	t.state.Faction = byte(gsprotocol.Bits(flags, 0, 4))
	t.state.Route = byte(gsprotocol.Bits(flags, 4, 4))
	t.state.HasCurPlayer = true
	// Gói này là lần DUY NHẤT bot biết số bạc lúc vào game; mọi thay đổi sau đó
	// đi bằng s2c_syncmoney.
	if len(payload) >= 48 {
		t.state.Cash = gsprotocol.U32(payload, 40)
		t.state.SaveMoney = gsprotocol.U32(payload, 44)
		t.state.HasCash = true
		t.cashRevision++
	}
	// Tới đây mới biết npc id của chính mình, nên bây giờ mới nhặt được cấp độ và
	// phe từ gói KNPC_SYNC đã tới trước đó. Xem chú thích ở Tracker.pendingNpc.
	if t.state.NpcID != 0 {
		if vitals, waiting := t.pendingNpc[t.state.NpcID]; waiting {
			t.applyOwnVitals(vitals)
		}
	}
	// Đã biết id thì bản đồ chờ hết việc; giữ lại chỉ tốn bộ nhớ.
	t.pendingNpc = nil
	return true
}

// applyNpcSync lấy cấp độ từ KNPC_SYNC của chính bot ($OLDSRC kprotocol.h:115):
//
//	[1..2]   wLength
//	[3..6]   dwId
//	[7..8]   wNpcEnchant
//	[9..10]  wTemplateId
//	[11..12] byKind:4 | byLevel:8 | bySeries:3 | byIgnoreBarrier:1  (WORD)
//	[13]     byDoing:5 | byChangeColorScheme:3
//	[14..17] dwCurrentLife:28 | byCamp:4       (DWORD, camp ở 4 BIT CAO)
//
// Chỉ nhận gói của chính mình; NPC khác không liên quan tới trạng thái nhân vật.
//
// Phe đọc ở đây chứ không chờ gói 124: KNpc::SendSyncData gán
// `sNpcSync.byCamp = (BYTE)m_Camp` ($OLDSRC knpc.cpp:5149) và LuaGetCamp trả về
// đúng `m_Camp` đó, nên hai bên nhìn cùng một giá trị. Gói 124 chỉ được gửi khi
// ĐỔI môn phái/hệ phái nên không bao giờ tới ở một phiên đăng nhập bình thường.
func (t *Tracker) applyNpcSync(payload []byte) bool {
	if !validNpcSyncPayload(payload) {
		return false
	}
	id := gsprotocol.U32(payload, 3)
	if id == 0 {
		return false
	}
	vitals := npcVitals{
		level: byte(gsprotocol.Bits(uint32(gsprotocol.U16(payload, 11)), 4, 8)),
		camp:  byte(gsprotocol.Bits(gsprotocol.U32(payload, 14), 28, 4)),
		life:  gsprotocol.Bits(gsprotocol.U32(payload, 14), 0, 28),
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	// Chưa biết mình là npc nào thì cất lại đã: gói của CHÍNH BOT nằm trong đợt
	// này và server không gửi lại nó. Xem chú thích ở Tracker.pendingNpc.
	if t.state.NpcID == 0 {
		t.rememberNpcVitals(id, vitals)
		return false
	}
	if id != t.state.NpcID {
		return false
	}
	t.applyOwnVitals(vitals)
	return true
}

// validNpcSyncPayload accepts the fixed KNPC_SYNC prefix and verifies that the
// dynamic packet framing agrees with the payload delivered by gsprotocol.
func validNpcSyncPayload(payload []byte) bool {
	if len(payload) < npcSyncFixedPrefixSize {
		return false
	}
	declared := 1 + int(gsprotocol.U16(payload, 1))
	return declared >= npcSyncFixedPrefixSize && declared == len(payload)
}

func (t *Tracker) applyNpcDeath(payload []byte) bool {
	if len(payload) < 5 {
		return false
	}
	id := gsprotocol.U32(payload, 1)
	t.mu.Lock()
	defer t.mu.Unlock()
	if id == 0 || id != t.state.NpcID {
		return false
	}
	t.state.CurrentLife = 0
	t.state.HasLife = true
	t.state.Reviving = false
	t.state.ReviveType = 0
	return true
}

func (t *Tracker) applyPlayerRevive(payload []byte) bool {
	if len(payload) < 6 {
		return false
	}
	id := gsprotocol.U32(payload, 1)
	t.mu.Lock()
	defer t.mu.Unlock()
	if id == 0 || id != t.state.NpcID {
		return false
	}
	// NPC_REVIVE_SYNC carries no HP. Keep the previous value opaque until a
	// later authoritative vitals packet supplies life again.
	t.state.HasLife = false
	t.state.Reviving = true
	t.state.ReviveType = payload[5]
	return true
}

// rememberNpcVitals cất một gói KNPC_SYNC lại chờ tới lúc biết id của chính mình.
// Nơi gọi phải đang giữ khoá ghi.
func (t *Tracker) rememberNpcVitals(id uint32, vitals npcVitals) {
	if len(t.pendingNpc) >= pendingNpcLimit {
		return
	}
	if t.pendingNpc == nil {
		t.pendingNpc = make(map[uint32]npcVitals)
	}
	t.pendingNpc[id] = vitals
}

// applyOwnVitals nạp cấp độ và phe lấy từ KNPC_SYNC của chính bot. Nơi gọi phải
// đang giữ khoá ghi.
//
// Phe bằng 0 KHÔNG được ghi đè: nó nghĩa là chưa chọn phe, mà gói 124 có thể đã
// nói một giá trị thật trước đó.
func (t *Tracker) applyOwnVitals(vitals npcVitals) {
	t.state.Level = vitals.level
	t.state.HasLevel = true
	t.state.CurrentLife = vitals.life
	t.state.HasLife = true
	if vitals.life > 0 {
		t.state.Reviving = false
	}
	if vitals.camp != 0 {
		t.state.Camp = vitals.camp
	}
}

// State trả về ảnh chụp hiện tại.
func (t *Tracker) State() State {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.state
}

// ResourceRevision advances whenever the server supplies a fresh gather/make
// point snapshot, even if the value is capped and therefore unchanged.
func (t *Tracker) ResourceRevision() uint64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.resourceRevision
}

// ResourceRevisions exposes independent authoritative refresh counters so a
// two-field grant cannot be confirmed after only one point packet arrives.
func (t *Tracker) ResourceRevisions() (gather, makePoint uint64) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.gatherRevision, t.makeRevision
}

func (t *Tracker) CashRevision() uint64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.cashRevision
}
