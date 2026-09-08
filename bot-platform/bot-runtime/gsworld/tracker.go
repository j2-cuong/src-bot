// Package gsworld theo dõi vị trí bot và thế giới xung quanh, hoàn toàn THỤ ĐỘNG.
//
// Mọi dữ liệu ở đây đến từ các gói server vốn đã broadcast sẵn cho mọi client
// trong vùng. Package này TUYỆT ĐỐI không được sinh ra gói hỏi thông tin
// (c2s_requestnpc / c2s_requestplayer / c2s_requestworld): những gói đó đẩy
// thêm việc cho GameServer trong khi dữ liệu đã có sẵn trên luồng.
package gsworld

import (
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"kiemthe/bot-platform/bot-runtime/gsmove"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

// Id các protocol mà tracker quan tâm.
const (
	ProtocolSyncWorld     uint8 = 73  // s2c_syncworld: map hiện tại
	ProtocolSyncPlayer    uint8 = 74  // s2c_syncplayer: PK mode và quan hệ người chơi
	ProtocolSyncNpc       uint8 = 78  // s2c_syncnpc: vị trí đầy đủ của một NPC
	ProtocolSyncNpcMin    uint8 = 79  // s2c_syncnpcmin: đồng bộ vị trí định kỳ
	ProtocolSyncNpcMin2   uint8 = 80  // s2c_syncnpcmin2: bản đầy đủ hơn, cùng phần đầu
	ProtocolSyncCurPlayer uint8 = 68  // s2c_synccurplayer: cho biết npc id của chính bot
	ProtocolNpcRemove     uint8 = 82  // s2c_npcremove: đối tượng rời khỏi tầm nhìn
	ProtocolNpcDeath      uint8 = 90  // s2c_npcdeath: đối tượng chết
	ProtocolPlayerRevive  uint8 = 137 // s2c_playerrevive: người chơi bắt đầu hồi sinh
	ProtocolNpcPos        uint8 = 193 // s2c_npcpos: dịch chuyển tại chỗ, không đi bộ
	// ProtocolProtectedState là s2c_protectedstate: server báo cờ bảo hộ của một
	// npc vừa ĐỔI. KNpc::SetProtected phát gói này ra cả region ngay tại chỗ đổi
	// (knpc.cpp:11930), nên đây là nguồn duy nhất giữ cho cờ bảo hộ đúng sau khi
	// gói đồng bộ đầy đủ đầu tiên đã tới. Thiếu nó thì bot phải đoán bằng đồng
	// hồ — xem gscombat.TargetFreshnessPolicy.IdentityMaxAge.
	//
	// Lấy thẳng số hiệu từ bảng sinh tự động, KHÔNG chép tay: thứ tự khai báo
	// trong kprotocoldef.h có vài mục điều kiện biên dịch, đếm bằng mắt ra 219 —
	// mà 219 là s2c_askgamecode. Bảng sinh nói 222, kích thước 6 byte
	// (KNPCSTATE_PROTECTED = header 1 + DWORD dwNpcId + BYTE byProtected).
	ProtocolProtectedState       = gsprotocol.S2CProtectedstate
	npcSyncFixedPrefixSize       = 54
	MaximumNearbyEntityLimit     = 64
	maximumInvisiblePlayerCache  = 128
	invisiblePlayerCacheLowWater = 96
)

// Position là một vị trí trong hệ toạ độ MPS.
type Position struct {
	X int32
	Y int32
}

// Entity là một đối tượng bot đang nhìn thấy quanh mình.
type Entity struct {
	ID       uint32
	PlayerID uint32
	// Visible means the position is current enough for player/team tracking.
	// RegionVisible is stricter: only entities present in the local GS region
	// may participate in NPC lookup, nearby scans, or combat targeting.
	Visible       bool
	RegionVisible bool
	Position      Position
	// TemplateID là wTemplateId trong KNPC_SYNC — id BẢN MẪU của NPC, tra được
	// trong $GS\setting\map\map_info\<map>\info.txt. Đây là cách duy nhất nhận ra
	// một NPC cụ thể (Xa Phu 2597, Đặc sứ 2606) mà không hard-code dwID, vì dwID
	// được cấp lại mỗi lần server dựng lại thế giới.
	//
	// Chỉ gói 78 mang trường này; gói đồng bộ rút gọn không có, nên giá trị được
	// GIỮ LẠI qua các lần cập nhật vị trí.
	TemplateID uint16
	// Kind là byKind: 1 là người chơi, các giá trị khác là NPC.
	Kind           uint8
	Level          uint8
	Series         uint8
	BaseCamp       uint8
	CurrentCamp    uint8
	HasCurrentCamp bool
	FactionID      uint8
	HasFactionID   bool
	CurrentLife    uint32
	MaxLife        uint32
	CurrentMana    uint32
	MaxMana        uint32
	Protected      bool
	LifePermille   uint16
	ManaPermille   uint16
	HasVitals      bool
	FightMode      bool
	HasFightMode   bool
	PKMode         uint8
	HasPKMode      bool
	KinID          uint32
	TongID         uint32
	UnionID        uint32
	HasPlayerSync  bool
	SyncBits       uint32
	Dead           bool
	Reviving       bool
	ReviveType     uint8
	// DeathEpochActive prevents duplicate 78/80/90 evidence from advancing
	// lifecycle generation more than once for the same death.
	DeathEpochActive bool
	// DeltaX/DeltaY là vector tới đích của đối tượng. Cả hai bằng 0 nghĩa là
	// đối tượng đang đứng yên — đây là cách bot biết mình đã đi tới nơi.
	DeltaX int16
	DeltaY int16
	Doing  uint8

	// [FIX_SIGHTING_LATENCY 2026-09-04] FirstObservedAt là lần ĐẦU TIÊN thực
	// thể này xuất hiện trong bảng thế giới của bot, và KHÔNG BAO GIỜ bị ghi đè
	// bởi các lần đồng bộ sau.
	//
	// Vì sao cần một mốc riêng: ObservedAt là lần đồng bộ GẦN NHẤT, nên nó luôn
	// mới và không trả lời được câu "từ lúc quét thấy tới lúc phản ứng là bao
	// lâu". Đó là nửa đầu của độ trễ ra đòn, mà log cũ chỉ có nửa sau
	// (in_range_latency_ms — từ lúc vào tầm chiêu tới lúc bắn).
	//
	// Mốc bị xoá cùng thực thể khi thực thể rời bảng, nên một npc hồi sinh /
	// vào lại region được tính là một lần nhìn thấy mới — đúng ý nghĩa cần đo.
	FirstObservedAt       time.Time
	Revision              uint64
	FullSyncRevision      uint64
	PositionRevision      uint64
	CurrentCampRevision   uint64
	VitalsRevision        uint64
	FightModeRevision     uint64
	PlayerSyncRevision    uint64
	LifecycleGeneration   uint64
	Generation            uint64
	ObservedAt            time.Time
	PositionObservedAt    time.Time
	CurrentCampObservedAt time.Time
	VitalsObservedAt      time.Time
	FightModeObservedAt   time.Time
	PlayerSyncObservedAt  time.Time
	LastFullSyncAt        time.Time
	LastMiniSyncAt        time.Time
	LastMiniProtocol      uint8
	LastMiniRevision      uint64
	// SyncInterval là khoảng cách giữa HAI lần gần nhất mà CHÍNH thực thể này
	// được server đồng bộ. Một ô cho mỗi npc, không phải một vòng mẫu chung —
	// xem SyncCadence.
	SyncInterval time.Duration
}

// NearbyEntityQuery bounds the immutable entity set returned to planners.
// MatchKind is explicit because Kind zero is itself a valid NPC kind.
type NearbyEntityQuery struct {
	Anchor          Position
	Radius          uint32
	Limit           int
	Generation      uint64
	RequireFullSync bool
	MatchKind       bool
	Kind            uint8
	ExcludeIDs      []uint32
	// [FIX_COMBAT_SCAN_CAP 2026-09-08] Lọc trước giới hạn để đồng minh/xác
	// không chiếm hết chỗ của địch. Accept không được gọi lại World (đang giữ khóa).
	Accept        func(Entity) bool
	PreferKind    bool
	PreferredKind uint8
}

type nearbyEntity struct {
	id              uint32
	distanceSquared uint64
	priority        uint8
}

type nearbyEntityMaxHeap []nearbyEntity

func (h nearbyEntityMaxHeap) Len() int { return len(h) }
func nearbyEntityWorse(left, right nearbyEntity) bool {
	if left.priority != right.priority {
		return left.priority > right.priority
	}
	if left.distanceSquared != right.distanceSquared {
		return left.distanceSquared > right.distanceSquared
	}
	return left.id > right.id
}

func (h *nearbyEntityMaxHeap) Push(value nearbyEntity) {
	*h = append(*h, value)
	for child := len(*h) - 1; child > 0; {
		parent := (child - 1) / 2
		if !nearbyEntityWorse((*h)[child], (*h)[parent]) {
			break
		}
		(*h)[parent], (*h)[child] = (*h)[child], (*h)[parent]
		child = parent
	}
}

func (h *nearbyEntityMaxHeap) FixRoot() {
	for parent := 0; ; {
		left := parent*2 + 1
		if left >= len(*h) {
			return
		}
		worst := left
		right := left + 1
		if right < len(*h) && nearbyEntityWorse((*h)[right], (*h)[left]) {
			worst = right
		}
		if !nearbyEntityWorse((*h)[worst], (*h)[parent]) {
			return
		}
		(*h)[parent], (*h)[worst] = (*h)[worst], (*h)[parent]
		parent = worst
	}
}

// Moving cho biết đối tượng có đang di chuyển hay không.
func (e Entity) Moving() bool {
	return e.DeltaX != 0 || e.DeltaY != 0
}

// World giữ trạng thái thế giới quanh bot. An toàn khi dùng từ nhiều goroutine.
type World struct {
	mu sync.RWMutex

	selfID     uint32
	self       Entity
	hasSelf    bool
	subWorldID int32
	templateID int32
	region     int32
	mapName    string
	gameState  uint32
	entities   map[uint32]Entity
	fullSynced map[uint32]struct{}
	// players và owners là HAI CHIỀU của cùng một liên kết PlayerID <-> npc id.
	//
	// Liên kết này sống LÂU HƠN bản thân đối tượng trong tầm nhìn, và đó là điều
	// quyết định cả tính năng bám theo đội trưởng — xem removeEntity.
	players map[uint32]uint32
	owners  map[uint32]uint32
	// Out-of-region player identities prevent team mini-sync from causing
	// repeated full-sync requests. Bound them because long-lived bots may
	// otherwise retain every player seen on a busy map.
	outOfRegionPlayers int
	// mapChanges đếm số lần bot thực sự đổi map. Phần bám theo đội trưởng dùng
	// nó để biết cú dịch chuyển bằng Càn Khôn Phù đã tới nơi.
	mapChanges uint64
	// selfJumps đếm số lần server DỜI bot tới một chỗ khác mà không phải do bot
	// tự đi (s2c_npcpos). Càn Khôn Phù dùng trong CÙNG map chỉ để lại dấu vết
	// này chứ không sinh gói đổi map nào.
	selfJumps uint64
	// Entity observations advance revision when accepted; map, self-id, and
	// removal packets advance it only when they actually mutate tracked state.
	// Combat generation changes when map or self lifecycle invalidates combat.
	revision         uint64
	combatGeneration uint64
	// Nhịp làm mới quan sát được của server cho một npc. Xem sync_cadence.go:
	// chính sách tươi mới của gscombat phải bám theo con số ĐO ĐƯỢC này, không
	// phải một hằng số đoán trước.
	syncCadenceScratch       []time.Duration
	syncCadenceVersion       uint64
	syncCadenceCachedVersion uint64
	syncCadenceCached        time.Duration
}

// SnapshotHeader returns map metadata and the self entity under one read lock.
// Snapshot builders request these fields together on every bot tick.
type SnapshotHeader struct {
	MapTemplateID int32
	SubWorldID    int32
	RegionID      int32
	MapName       string
	Self          Entity
	SelfKnown     bool
}

func (w *World) SnapshotHeader() SnapshotHeader {
	if w == nil {
		return SnapshotHeader{}
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	return SnapshotHeader{
		MapTemplateID: w.templateID,
		SubWorldID:    w.subWorldID,
		RegionID:      w.region,
		MapName:       w.mapName,
		Self:          w.self,
		SelfKnown:     w.hasSelf && w.selfID != 0,
	}
}

// NewWorld tạo một bộ theo dõi thế giới rỗng.
func NewWorld() *World {
	return &World{
		entities:   make(map[uint32]Entity),
		fullSynced: make(map[uint32]struct{}),
		players:    make(map[uint32]uint32),
		owners:     make(map[uint32]uint32),
	}
}

// Apply nạp một packet đã tách khung và cập nhật trạng thái. Trả về true nếu
// packet thuộc nhóm tracker quan tâm, để nơi gọi biết có cần log hay không.
func (w *World) Apply(packet gsprotocol.Packet) bool {
	return w.ApplyAt(packet, time.Now())
}

// ApplyAt is Apply with an explicit observation time for deterministic replay.
func (w *World) ApplyAt(packet gsprotocol.Packet, observedAt time.Time) bool {
	switch packet.Protocol {
	case ProtocolSyncCurPlayer:
		if len(packet.Payload) < 5 {
			return false
		}
		return w.setSelfID(gsprotocol.U32(packet.Payload, 1))
	case ProtocolSyncWorld:
		return w.applyWorldSync(packet.Payload)
	case gsprotocol.S2CGamestate:
		if len(packet.Payload) != 5 {
			return false
		}
		w.mu.Lock()
		w.gameState = gsprotocol.U32(packet.Payload, 1)
		w.nextRevisionLocked()
		w.mu.Unlock()
		return true
	case gsprotocol.S2CReplyreuniondata:
		return w.applyReunionSync(packet.Payload, observedAt)
	case ProtocolSyncPlayer, gsprotocol.S2CSyncplayermin, gsprotocol.S2CSyncplayermin2, gsprotocol.S2CSyncplayermin3:
		return w.applyPlayerSync(packet.Payload, observedAt)
	case ProtocolSyncNpc:
		return w.applyNpcSync(packet.Payload, observedAt)
	case ProtocolSyncNpcMin:
		w.applyNpcMini(packet.Payload, observedAt)
		return true
	case ProtocolSyncNpcMin2:
		w.applyNpcNormal(packet.Payload, observedAt)
		return true
	case ProtocolNpcDeath:
		w.applyNpcDeath(packet.Payload, observedAt)
		return true
	case ProtocolPlayerRevive:
		w.applyPlayerRevive(packet.Payload, observedAt)
		return true
	case ProtocolNpcPos:
		w.applyNpcPos(packet.Payload, observedAt)
		return true
	case ProtocolProtectedState:
		return w.applyProtectedState(packet.Payload, observedAt)
	case gsmove.ProtocolWalkSync, gsmove.ProtocolRunSync:
		return w.applyMoveSync(packet.Protocol, packet.Payload, observedAt)
	case ProtocolNpcRemove:
		if len(packet.Payload) < 5 {
			return false
		}
		return w.removeEntity(gsprotocol.U32(packet.Payload, 1), observedAt)
	}
	return false
}

func (w *World) applyPlayerSync(payload []byte, observedAt time.Time) bool {
	parse := gsprotocol.ParsePlayerSync
	if len(payload) > 0 && payload[0] != ProtocolSyncPlayer {
		parse = gsprotocol.ParsePlayerNormalSync
	}
	sync, err := parse(payload)
	if err != nil || sync.NpcID == 0 {
		return false
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	revision := w.nextRevisionLocked()
	entity := w.entities[sync.NpcID]
	if entity.FirstObservedAt.IsZero() {
		entity.FirstObservedAt = observedAt
	}
	entity.ID = sync.NpcID
	entity.PlayerID = w.owners[sync.NpcID]
	entity.Kind = 1
	entity.PKMode = sync.PKMode
	entity.HasPKMode = sync.PKModeKnown
	// [FIX_PLAYER_MINI_PK 2026-09-08] Gói rút gọn chỉ đổi cờ; giữ danh tính đã học.
	if sync.OrganizationKnown {
		entity.KinID = sync.KinID
		entity.TongID = sync.TongID
		entity.UnionID = sync.UnionID
	}
	entity.HasPlayerSync = true
	entity.FightMode = sync.FightMode
	entity.HasFightMode = true
	entity.Revision = revision
	entity.PlayerSyncRevision = revision
	entity.FightModeRevision = revision
	entity.Generation = w.combatGeneration
	entity.ObservedAt = observedAt
	entity.PlayerSyncObservedAt = observedAt
	entity.FightModeObservedAt = observedAt
	w.entities[sync.NpcID] = entity
	if sync.NpcID == w.selfID {
		w.self = entity
		w.hasSelf = true
	}
	return true
}

// applyMoveSync records the destination carried by the server's walk/run
// acknowledgement. This packet is not a position snapshot: actual position
// continues to come from NPC sync packets.
func (w *World) applyMoveSync(protocol uint8, payload []byte, observedAt time.Time) bool {
	var move gsmove.MoveSync
	var ok bool
	switch protocol {
	case gsmove.ProtocolWalkSync:
		move, ok = gsmove.ParseWalkSync(payload)
	case gsmove.ProtocolRunSync:
		move, ok = gsmove.ParseRunSync(payload)
	default:
		return false
	}
	if !ok || move.NpcID == 0 {
		return false
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	revision := w.nextRevisionLocked()
	entity := w.entities[move.NpcID]
	if entity.FirstObservedAt.IsZero() {
		entity.FirstObservedAt = observedAt
	}
	entity.ID = move.NpcID
	entity.PlayerID = w.owners[move.NpcID]
	w.markEntityRegionVisibleLocked(move.NpcID, &entity)
	if entity.PositionRevision != 0 {
		entity.DeltaX = clampMoveDelta(move.MpsX - entity.Position.X)
		entity.DeltaY = clampMoveDelta(move.MpsY - entity.Position.Y)
	}
	entity.Revision = revision
	entity.Generation = w.combatGeneration
	entity.ObservedAt = observedAt
	w.entities[move.NpcID] = entity
	if move.NpcID == w.selfID {
		w.self = entity
		w.hasSelf = true
	}
	return true
}

func clampMoveDelta(delta int32) int16 {
	if delta > 32767 {
		return 32767
	}
	if delta < -32768 {
		return -32768
	}
	return int16(delta)
}

// setSelfID ghi nhận npc id của chính bot, lấy từ s2c_synccurplayer.
func (w *World) setSelfID(id uint32) bool {
	if id == 0 {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	changed := w.selfID != id
	w.selfID = id
	if entity, ok := w.entities[id]; ok {
		changed = changed || !w.hasSelf || w.self.ID != entity.ID || w.self.Revision != entity.Revision
		w.self = entity
		w.hasSelf = true
	} else if changed {
		w.self = Entity{}
		w.hasSelf = false
	}
	if changed {
		w.nextRevisionLocked()
	}
	return true
}

// applyWorldSync đọc WORLD_SYNC (34 byte) để biết bot đang ở map nào:
// [1..4] nMapCopyID, [5..8] SubWorld, [9..12] Region, [13] Weather,
// [14..17] Frame, [18..33] szName.
//
// Hai trường đầu KHÁC NHAU và rất dễ dùng nhầm (KSubWorld::SendSyncData):
//
//   - nMapCopyID = m_MapTemplateID: id BẢN MẪU map, tức id trong maplist.txt.
//     Đây là thứ dùng để tra dữ liệu địa hình.
//   - SubWorld   = m_SubWorldID: id BẢN CHẠY của map. Với map thường hai giá
//     trị bằng nhau, nhưng phó bản sinh động thì khác. Đây mới là thứ khớp với
//     dwMapId trong gói tổ đội, vì KNpc::GetMapID trả về m_SubWorldID.
//
// Dùng nhầm nghĩa là ở phó bản bot sẽ nạp sai địa hình hoặc tưởng đội trưởng ở
// map khác trong khi đang đứng cạnh nhau.
func (w *World) applyWorldSync(payload []byte) bool {
	if len(payload) < 34 {
		return false
	}
	templateID := gsprotocol.I32(payload, 1)
	subWorldID := gsprotocol.I32(payload, 5)
	region := gsprotocol.I32(payload, 9)
	mapName := cleanFixedUTF8Name(gsprotocol.CString(payload, 18, 16))

	w.mu.Lock()
	defer w.mu.Unlock()
	mapChanged := w.templateID != templateID || w.subWorldID != subWorldID
	changed := mapChanged || w.region != region
	w.templateID = templateID
	w.subWorldID = subWorldID
	w.region = region
	w.mapName = mapName
	if !changed {
		return true
	}
	w.nextRevisionLocked()
	if !mapChanged {
		return true
	}
	// Đổi map thì mọi thứ nhìn thấy ở map cũ đều hết giá trị. Giữ lại là bot sẽ
	// tưởng đội trưởng vẫn đứng ở toạ độ cũ và chạy tới một chỗ vô nghĩa.
	//
	// Liên kết PlayerID <-> npc id cũng phải xoá: npc id được cấp lại theo từng
	// SubWorld, id cũ ở map mới có thể là một đối tượng hoàn toàn khác.
	clear(w.entities)
	clear(w.fullSynced)
	clear(w.players)
	clear(w.owners)
	// Region density and server load can change sharply across a transfer. Do
	// not let the previous SubWorld's percentile determine target freshness.
	w.syncCadenceScratch = w.syncCadenceScratch[:0]
	w.syncCadenceVersion++
	w.syncCadenceCachedVersion = w.syncCadenceVersion
	w.syncCadenceCached = 0
	w.outOfRegionPlayers = 0
	w.hasSelf = false
	w.mapChanges++
	w.combatGeneration++
	return true
}

func cleanFixedUTF8Name(value string) string {
	value = strings.TrimSpace(value)
	for value != "" && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

// applyNpcSync đọc phần đầu đã đóng gói của KNPC_SYNC.
//
// Gói tổ đội gọi tên người chơi bằng PlayerID, còn gói di chuyển gọi cùng nhân
// vật đó bằng npc dwID. Trường dwOwnerId trong gói NÀY là cây cầu duy nhất nối
// hai luồng lại — và server chỉ gửi nó theo region ($OLDSRC knpc.cpp:5255,
// SendSyncData -> SendDataToNearRegion). Đó là lý do liên kết thu được ở đây
// phải được giữ lại kể cả khi đối tượng ra khỏi tầm nhìn.
func (w *World) applyNpcSync(payload []byte, observedAt time.Time) bool {
	if !validNpcSyncPayload(payload) {
		return false
	}
	id := gsprotocol.U32(payload, 3)
	if id == 0 {
		return false
	}
	identity := uint32(gsprotocol.U16(payload, 11))
	kind := uint8(gsprotocol.Bits(identity, 0, 4))
	doing := uint8(gsprotocol.Bits(uint32(payload[13]), 0, 5))
	playerID := uint32(0)
	if kind == 1 { // NPCKIND::kind_player
		playerID = gsprotocol.Bits(gsprotocol.U32(payload, 42), 0, 23)
	}
	position := Position{
		X: int32(gsprotocol.Bits(gsprotocol.U32(payload, 30), 6, 26)),
		Y: int32(gsprotocol.Bits(gsprotocol.U32(payload, 34), 6, 26)),
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	revision := w.nextRevisionLocked()
	entity := w.entities[id]
	if entity.FirstObservedAt.IsZero() {
		entity.FirstObservedAt = observedAt
	}
	previousKind := entity.Kind
	previousPlayerID := entity.PlayerID
	samePlayerIdentity := kind == 1 && previousKind == 1 &&
		(previousPlayerID == 0 || previousPlayerID == playerID)
	if !samePlayerIdentity {
		clearPlayerSyncObservation(&entity)
	}
	w.markEntityRegionVisibleLocked(id, &entity)
	if previous, bound := w.owners[id]; bound && previous != playerID {
		if w.players[previous] == id {
			delete(w.players, previous)
		}
		delete(w.owners, id)
	}
	entity.ID = id
	entity.PlayerID = playerID
	entity.Position = position
	entity.DeltaX = gsprotocol.I16(payload, 38)
	entity.DeltaY = gsprotocol.I16(payload, 40)
	entity.Doing = doing
	entity.TemplateID = gsprotocol.U16(payload, 9)
	entity.Kind = kind
	entity.Level = uint8(gsprotocol.Bits(identity, 4, 8))
	entity.Series = uint8(gsprotocol.Bits(identity, 12, 3))
	lifeAndCamp := gsprotocol.U32(payload, 14)
	maxLifeAndCamp := gsprotocol.U32(payload, 18)
	manaAndFaction := gsprotocol.U32(payload, 22)
	maxManaAndMenu := gsprotocol.U32(payload, 26)
	entity.BaseCamp = uint8(gsprotocol.Bits(lifeAndCamp, 28, 4))
	entity.CurrentCamp = uint8(gsprotocol.Bits(maxLifeAndCamp, 28, 4))
	entity.HasCurrentCamp = true
	entity.FactionID = uint8(gsprotocol.Bits(manaAndFaction, 28, 4))
	entity.HasFactionID = true
	entity.CurrentLife = gsprotocol.Bits(lifeAndCamp, 0, 28)
	entity.MaxLife = gsprotocol.Bits(maxLifeAndCamp, 0, 28)
	entity.CurrentMana = gsprotocol.Bits(manaAndFaction, 0, 28)
	entity.MaxMana = gsprotocol.Bits(maxManaAndMenu, 0, 28)
	entity.Protected = gsprotocol.Bits(gsprotocol.U32(payload, 34), 0, 1) != 0
	// [FIX_CLIENT_BATTLE_RELATION 2026-09-08] KNPC_SYNC.dwBitsSolt, offset 46.
	entity.SyncBits = gsprotocol.U32(payload, 46)
	entity.HasVitals = entity.MaxLife > 0
	entity.LifePermille = 0
	if entity.MaxLife > 0 {
		entity.LifePermille = uint16(uint64(entity.CurrentLife) * 1000 / uint64(entity.MaxLife))
	}
	entity.ManaPermille = 0
	if entity.MaxMana > 0 {
		entity.ManaPermille = uint16(uint64(entity.CurrentMana) * 1000 / uint64(entity.MaxMana))
	}
	w.applyVitalsLifecycleLocked(&entity, id)
	// [FIX_CLIENT_NPC_DELTA 2026-09-08] SyncNpc không mang FightMode; chỉ gói
	// player được đổi cờ này, giống KProtocolMgr::SyncNpc/SyncPlayerMin.
	if kind != 1 {
		entity.FightMode = false
		entity.HasFightMode = false
		entity.FightModeRevision = revision
		entity.FightModeObservedAt = observedAt
	}
	entity.Revision = revision
	entity.FullSyncRevision = revision
	entity.PositionRevision = revision
	entity.CurrentCampRevision = revision
	entity.VitalsRevision = revision
	entity.Generation = w.combatGeneration
	w.noteSyncCadenceLocked(&entity, observedAt)
	entity.ObservedAt = observedAt
	entity.PositionObservedAt = observedAt
	entity.CurrentCampObservedAt = observedAt
	entity.VitalsObservedAt = observedAt
	entity.LastFullSyncAt = observedAt
	w.entities[id] = entity
	w.fullSynced[id] = struct{}{}
	if playerID != 0 {
		w.players[playerID] = id
		w.owners[id] = playerID
	}
	if id == w.selfID {
		w.self = entity
		w.hasSelf = true
	}
	return true
}

func clearPlayerSyncObservation(entity *Entity) {
	if entity == nil {
		return
	}
	entity.PKMode = 0
	entity.HasPKMode = false
	entity.KinID = 0
	entity.TongID = 0
	entity.UnionID = 0
	entity.HasPlayerSync = false
	entity.PlayerSyncRevision = 0
	entity.PlayerSyncObservedAt = time.Time{}
	// [FIX_PLAYER_MINI_PK 2026-09-08] ID tái sử dụng không được giữ cờ của người cũ.
	entity.FightMode = false
	entity.HasFightMode = false
	entity.FightModeRevision = 0
	entity.FightModeObservedAt = time.Time{}
}

// validNpcSyncPayload checks KNPC_SYNC's 54-byte fixed prefix and the dynamic
// wLength framing. Packet.Payload is already one complete stream packet, so a
// mismatch is malformed rather than an ignorable suffix.
func validNpcSyncPayload(payload []byte) bool {
	if len(payload) < npcSyncFixedPrefixSize {
		return false
	}
	declared := 1 + int(gsprotocol.U16(payload, 1))
	return declared >= npcSyncFixedPrefixSize && declared == len(payload)
}

// applyNpcMin đọc NPC_NORMAL_SYNC_MINI (17 byte) — nguồn cập nhật vị trí chính.
// Bố cục: [1..4] ID, [5..8] Camp:4 + MapX:28, [9..12] byDoing:5 + bySyncLevel:1
// + MapY:26, [13..14] wDx, [15..16] wDy.
//
// Cảnh báo tên gọi: MapX/MapY ở đây LÀ TOẠ ĐỘ MPS chứ không phải chỉ số ô;
// server gán thẳng GetMpsPos() vào chúng.
//
// Gói này là thứ DUY NHẤT cho biết đồng đội đang ở đâu khi họ đứng ngoài tầm
// nhìn: KNpc::SyncMin gửi nó thẳng cho mọi thành viên tổ đội cùng SubWorld, bất
// kể khoảng cách ($OLDSRC knpc.cpp:5520-5560). Nhưng nó KHÔNG mang PlayerID,
// nên phải tra lại liên kết đã học được từ gói 78.
func (w *World) applyNpcMini(payload []byte, observedAt time.Time) {
	if len(payload) < 17 {
		return
	}
	id := gsprotocol.U32(payload, 1)
	if id == 0 {
		return
	}
	first := gsprotocol.U32(payload, 5)
	second := gsprotocol.U32(payload, 9)
	w.mu.Lock()
	defer w.mu.Unlock()
	revision := w.nextRevisionLocked()
	entity := w.entities[id]
	if entity.FirstObservedAt.IsZero() {
		entity.FirstObservedAt = observedAt
	}
	w.applyMiniPrefixLocked(&entity, id, first, second, payload, revision, observedAt, ProtocolSyncNpcMin)
	// [FIX_CLIENT_NPC_DELTA 2026-09-08] SyncNpcMin giữ trường không có trong
	// gói (kprotocolmgr.cpp:1984). Tọa độ mới không làm mất máu/PK đã biết.
	w.entities[id] = entity
	if id == w.selfID {
		w.self = entity
		w.hasSelf = true
	}
}

// applyNpcNormal reads the 25-byte NPC_NORMAL_SYNC packet (opcode 80).
func (w *World) applyNpcNormal(payload []byte, observedAt time.Time) {
	if len(payload) < 25 {
		return
	}
	id := gsprotocol.U32(payload, 1)
	if id == 0 {
		return
	}
	first := gsprotocol.U32(payload, 5)
	second := gsprotocol.U32(payload, 9)
	maxLife := gsprotocol.I32(payload, 17)
	combat := gsprotocol.U32(payload, 21)

	w.mu.Lock()
	defer w.mu.Unlock()
	revision := w.nextRevisionLocked()
	entity := w.entities[id]
	if entity.FirstObservedAt.IsZero() {
		entity.FirstObservedAt = observedAt
	}
	w.applyMiniPrefixLocked(&entity, id, first, second, payload, revision, observedAt, ProtocolSyncNpcMin2)
	w.markEntityRegionVisibleLocked(id, &entity)
	entity.LifePermille = uint16(gsprotocol.Bits(combat, 12, 10))
	entity.ManaPermille = uint16(gsprotocol.Bits(combat, 22, 10))
	entity.HasVitals = maxLife > 0 && entity.LifePermille <= 1000 && entity.ManaPermille <= 1000
	if entity.HasVitals {
		entity.MaxLife = uint32(maxLife)
		entity.CurrentLife = uint32(uint64(entity.MaxLife) * uint64(entity.LifePermille) / 1000)
		if entity.MaxMana > 0 {
			entity.CurrentMana = uint32(uint64(entity.MaxMana) * uint64(entity.ManaPermille) / 1000)
		}
		w.applyVitalsLifecycleLocked(&entity, id)
	}
	entity.Generation = w.combatGeneration
	entity.VitalsRevision = revision
	entity.VitalsObservedAt = observedAt
	// [FIX_CLIENT_NPC_DELTA 2026-09-08] Gói máu không thay thế cờ FightMode
	// nhận từ PLAYER_NORMAL_SYNC; nhận tọa độ không có nghĩa là bật chiến đấu.
	w.entities[id] = entity
	if id == w.selfID {
		w.self = entity
		w.hasSelf = true
	}
}

func (w *World) applyMiniPrefixLocked(entity *Entity, id uint32, first, second uint32, payload []byte, revision uint64, observedAt time.Time, protocol uint8) {
	w.noteSyncCadenceLocked(entity, observedAt)
	entity.ID = id
	entity.PlayerID = w.owners[id]
	w.markEntityTrackableLocked(entity)
	entity.CurrentCamp = uint8(gsprotocol.Bits(first, 0, 4))
	entity.HasCurrentCamp = true
	entity.Position = Position{
		X: int32(gsprotocol.Bits(first, 4, 28)),
		Y: int32(gsprotocol.Bits(second, 6, 26)),
	}
	entity.DeltaX = gsprotocol.I16(payload, 13)
	entity.DeltaY = gsprotocol.I16(payload, 15)
	entity.Doing = uint8(gsprotocol.Bits(second, 0, 5))
	entity.Revision = revision
	entity.PositionRevision = revision
	entity.CurrentCampRevision = revision
	entity.Generation = w.combatGeneration
	entity.ObservedAt = observedAt
	entity.PositionObservedAt = observedAt
	entity.CurrentCampObservedAt = observedAt
	entity.LastMiniSyncAt = observedAt
	entity.LastMiniProtocol = protocol
	entity.LastMiniRevision = revision
}

func (w *World) applyVitalsLifecycleLocked(entity *Entity, id uint32) {
	if entity == nil || !entity.HasVitals {
		return
	}
	if entity.CurrentLife > 0 {
		if entity.LifecycleGeneration == 0 {
			entity.LifecycleGeneration = 1
		}
		entity.Dead = false
		entity.Reviving = false
		entity.DeathEpochActive = false
		return
	}
	if entity.Reviving {
		return
	}
	if !entity.DeathEpochActive {
		entity.DeathEpochActive = true
		entity.LifecycleGeneration++
		if id == w.selfID {
			w.combatGeneration++
		}
	}
	entity.Dead = true
}

func (w *World) applyNpcDeath(payload []byte, observedAt time.Time) {
	if len(payload) < 5 {
		return
	}
	id := gsprotocol.U32(payload, 1)
	if id == 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	entity := w.entities[id]
	if entity.FirstObservedAt.IsZero() {
		entity.FirstObservedAt = observedAt
	}
	w.markEntityRegionVisibleLocked(id, &entity)
	wasReviving := entity.Reviving
	lifecycleChanged := !entity.DeathEpochActive || wasReviving
	if id == w.selfID && lifecycleChanged {
		w.combatGeneration++
	}
	revision := w.nextRevisionLocked()
	entity.ID = id
	entity.CurrentLife = 0
	entity.LifePermille = 0
	entity.HasVitals = true
	entity.Dead = true
	entity.Reviving = false
	entity.DeathEpochActive = true
	entity.HasFightMode = false
	if lifecycleChanged {
		entity.LifecycleGeneration++
	} else if entity.LifecycleGeneration == 0 {
		entity.LifecycleGeneration = 1
	}
	entity.Revision = revision
	entity.VitalsRevision = revision
	entity.FightModeRevision = revision
	entity.Generation = w.combatGeneration
	entity.ObservedAt = observedAt
	entity.VitalsObservedAt = observedAt
	entity.FightModeObservedAt = observedAt
	w.entities[id] = entity
	if id == w.selfID {
		w.self = entity
		w.hasSelf = true
	}
}

func (w *World) applyPlayerRevive(payload []byte, observedAt time.Time) {
	if len(payload) < 6 {
		return
	}
	id := gsprotocol.U32(payload, 1)
	if id == 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	entity := w.entities[id]
	if entity.FirstObservedAt.IsZero() {
		entity.FirstObservedAt = observedAt
	}
	w.markEntityRegionVisibleLocked(id, &entity)
	wasReviving := entity.Reviving
	lifecycleChanged := !wasReviving
	if id == w.selfID && lifecycleChanged {
		w.combatGeneration++
	}
	revision := w.nextRevisionLocked()
	entity.ID = id
	entity.CurrentLife = 0
	entity.LifePermille = 0
	entity.HasVitals = false
	entity.Dead = false
	entity.Reviving = true
	entity.DeathEpochActive = false
	entity.ReviveType = payload[5]
	entity.HasFightMode = false
	if lifecycleChanged {
		entity.LifecycleGeneration++
	}
	entity.Revision = revision
	entity.VitalsRevision = revision
	entity.FightModeRevision = revision
	entity.Generation = w.combatGeneration
	entity.ObservedAt = observedAt
	entity.VitalsObservedAt = observedAt
	entity.FightModeObservedAt = observedAt
	w.entities[id] = entity
	if id == w.selfID {
		w.self = entity
		w.hasSelf = true
	}
}

func (w *World) nextRevisionLocked() uint64 {
	w.revision++
	return w.revision
}

// applyNpcPos đọc NPC_POS_SYNC (17 byte): [1..4] ID, [5..8] MapY, [9..12] MapX,
// [13..16] ExParam. Chú ý Y ĐỨNG TRƯỚC X, đúng theo khai báo struct gốc.
//
// Server gửi gói này khi DỜI một nhân vật tới chỗ khác thay vì cho đi bộ
// (KNpc::SyncPos). Với bot thì trường hợp quan trọng nhất là Càn Khôn Phù dùng
// trong cùng một map: KNpc::ChangeWorld thấy SubWorld không đổi nên chỉ SetPos
// rồi SyncPos, KHÔNG hề gửi s2c_syncworld. Không đọc gói này thì bot không có
// cách nào biết mình vừa được dịch chuyển.
// applyProtectedState nhận gói s2c_protectedstate: cờ bảo hộ của một npc vừa
// đổi.
//
// Chỉ ghi cho thực thể ĐÃ có gói đồng bộ đầy đủ. Gói này chỉ mang đúng một bit
// nên nó không đủ để dựng danh tính một npc lạ; coi nó là bằng chứng "đã đồng
// bộ đầy đủ" sẽ cho bộ chọn mục tiêu một ứng viên không biết Kind, không biết
// máu. Với thực thể đã biết thì nó là bằng chứng MỚI NHẤT và mạnh hơn hẳn gói
// 78 cũ, nên mốc danh tính được đẩy lên theo.
// [FIX_CLIENT_BATTLE_RELATION 2026-09-08] s2cGameState và s2cReplyReunionData
// là hai nguồn client dùng để quyết định có lọc quan hệ tộc/bang trong trận.
func (w *World) InBattle() bool {
	if w == nil {
		return false
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.gameState&1 != 0
}

func (w *World) applyReunionSync(payload []byte, observedAt time.Time) bool {
	if len(payload) != 15 {
		return false
	}
	id := gsprotocol.U32(payload, 1)
	w.mu.Lock()
	defer w.mu.Unlock()
	entity, tracked := w.entities[id]
	if !tracked || entity.FullSyncRevision == 0 {
		return false
	}
	revision := w.nextRevisionLocked()
	entity.Protected = payload[5]&0x7f != 0
	entity.SyncBits = gsprotocol.U32(payload, 11)
	entity.Revision = revision
	entity.FullSyncRevision = revision
	entity.Generation = w.combatGeneration
	entity.ObservedAt = observedAt
	entity.LastFullSyncAt = observedAt
	w.entities[id] = entity
	if id == w.selfID {
		w.self = entity
	}
	return true
}

func (w *World) applyProtectedState(payload []byte, observedAt time.Time) bool {
	if len(payload) < 6 {
		return false
	}
	id := gsprotocol.U32(payload, 1)
	if id == 0 {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, full := w.fullSynced[id]; !full {
		return false
	}
	entity, tracked := w.entities[id]
	if !tracked {
		return false
	}
	revision := w.nextRevisionLocked()
	entity.Protected = payload[5] != 0
	entity.Revision = revision
	entity.FullSyncRevision = revision
	entity.Generation = w.combatGeneration
	entity.ObservedAt = observedAt
	entity.LastFullSyncAt = observedAt
	w.entities[id] = entity
	if id == w.selfID {
		w.self = entity
		w.hasSelf = true
	}
	return true
}

func (w *World) applyNpcPos(payload []byte, observedAt time.Time) {
	if len(payload) < 17 {
		return
	}
	id := gsprotocol.U32(payload, 1)
	if id == 0 {
		return
	}
	position := Position{
		X: gsprotocol.I32(payload, 9),
		Y: gsprotocol.I32(payload, 5),
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	revision := w.nextRevisionLocked()
	entity := w.entities[id]
	if entity.FirstObservedAt.IsZero() {
		entity.FirstObservedAt = observedAt
	}
	entity.ID = id
	entity.PlayerID = w.owners[id]
	w.markEntityRegionVisibleLocked(id, &entity)
	entity.Position = position
	// Bị dời chỗ thì vector di chuyển cũ hết nghĩa; giữ lại là nơi gọi tưởng
	// nhân vật vẫn đang chạy về đích cũ.
	entity.DeltaX, entity.DeltaY = 0, 0
	entity.Revision = revision
	entity.PositionRevision = revision
	entity.Generation = w.combatGeneration
	entity.ObservedAt = observedAt
	entity.PositionObservedAt = observedAt
	w.entities[id] = entity
	if id == w.selfID {
		w.self = entity
		w.hasSelf = true
		w.selfJumps++
	}
}

// removeEntity xoá một đối tượng đã rời khỏi tầm nhìn để bảng không phình mãi.
//
// Liên kết PlayerID <-> npc id thì GIỮ LẠI, và đây là điểm mấu chốt của việc
// bám theo đội trưởng trong cùng một map:
//
//	s2c_npcremove chỉ có nghĩa "ra khỏi region của bot", không phải "rời map".
//	Server vẫn tiếp tục gửi s2c_syncnpcmin của đội trưởng cho bot vì hai bên
//	cùng tổ đội. Nếu xoá liên kết ở đây thì những gói vị trí đó trở thành vô
//	danh, bot không nhận ra đội trưởng nữa và đứng im vĩnh viễn — trong khi
//	toạ độ vẫn đang chảy về đều đặn.
//
// Liên kết ưu tiên sống tới khi đổi map hoặc npc id được gán cho người khác.
// Một cache LRU thô có trần chỉ loại identity ngoài region cũ nhất khi bản đồ
// quá đông; thành viên đội đang gửi mini-sync liên tục luôn là nhóm mới nhất.
func (w *World) removeEntity(id uint32, observedAt time.Time) bool {
	if id == 0 {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if id == w.selfID {
		return true
	}
	entity, exists := w.entities[id]
	_, playerIdentity := w.owners[id]
	playerIdentity = playerIdentity || entity.Kind == 1 || entity.PlayerID != 0
	changed := false
	if exists && playerIdentity {
		if entity.RegionVisible || entity.Visible {
			revision := w.nextRevisionLocked()
			if entity.RegionVisible {
				w.outOfRegionPlayers++
			}
			entity.Visible = false
			entity.RegionVisible = false
			entity.DeltaX, entity.DeltaY = 0, 0
			entity.Revision = revision
			entity.ObservedAt = observedAt
			w.entities[id] = entity
			w.pruneOutOfRegionPlayersLocked()
		}
		// Keep both identity maps and full-sync knowledge. Old GS continues to
		// send team mini-sync outside the visual region; deleting these fields
		// would make every mini-sync trigger another expensive c2s_requestnpc.
		return true
	}
	if exists {
		delete(w.entities, id)
		changed = true
	}
	if _, full := w.fullSynced[id]; full {
		delete(w.fullSynced, id)
		changed = true
	}
	if changed {
		w.nextRevisionLocked()
	}
	return true
}

type outOfRegionPlayerCandidate struct {
	id         uint32
	observedAt time.Time
}

func (w *World) markEntityTrackableLocked(entity *Entity) {
	if entity != nil {
		entity.Visible = true
	}
}

func (w *World) markEntityRegionVisibleLocked(id uint32, entity *Entity) {
	if w == nil || entity == nil {
		return
	}
	if !entity.RegionVisible && w.isPlayerIdentityLocked(id, *entity) && w.outOfRegionPlayers > 0 {
		w.outOfRegionPlayers--
	}
	entity.Visible = true
	entity.RegionVisible = true
}

func (w *World) isPlayerIdentityLocked(id uint32, entity Entity) bool {
	return entity.Kind == 1 || entity.PlayerID != 0 || w.owners[id] != 0
}

func (w *World) pruneOutOfRegionPlayersLocked() {
	if w == nil || w.outOfRegionPlayers <= maximumInvisiblePlayerCache {
		return
	}
	candidates := make([]outOfRegionPlayerCandidate, 0, w.outOfRegionPlayers)
	for id, entity := range w.entities {
		if entity.RegionVisible || !w.isPlayerIdentityLocked(id, entity) {
			continue
		}
		candidates = append(candidates, outOfRegionPlayerCandidate{id: id, observedAt: entity.ObservedAt})
	}
	w.outOfRegionPlayers = len(candidates)
	if len(candidates) <= maximumInvisiblePlayerCache {
		return
	}
	sort.Slice(candidates, func(left, right int) bool {
		if candidates[left].observedAt.Equal(candidates[right].observedAt) {
			return candidates[left].id < candidates[right].id
		}
		return candidates[left].observedAt.Before(candidates[right].observedAt)
	})
	removeCount := len(candidates) - invisiblePlayerCacheLowWater
	for _, candidate := range candidates[:removeCount] {
		playerID := w.owners[candidate.id]
		if playerID != 0 && w.players[playerID] == candidate.id {
			delete(w.players, playerID)
		}
		delete(w.owners, candidate.id)
		delete(w.fullSynced, candidate.id)
		delete(w.entities, candidate.id)
	}
	w.outOfRegionPlayers -= removeCount
}

// Self trả về trạng thái của chính bot. Kết quả thứ hai là false khi chưa nhận
// đủ gói đồng bộ để biết mình đang ở đâu.
func (w *World) Self() (Entity, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.self, w.hasSelf && w.selfID != 0
}

// SelfID trả về npc id của bot, 0 khi chưa biết.
func (w *World) SelfID() uint32 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.selfID
}

// MapIndex trả về SubWorldID hiện tại của bot — giá trị so được với trường
// dwMapId trong gói tổ đội.
func (w *World) MapIndex() int32 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.subWorldID
}

// MapTemplateID trả về id bản mẫu map, tức id trong maplist.txt. Dùng để tra
// dữ liệu địa hình.
func (w *World) MapTemplateID() int32 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.templateID
}

// MapName trả về tên tài nguyên map hiện tại theo server báo.
func (w *World) MapName() string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.mapName
}

// RegionID trả về mã region hiện tại theo server báo, dùng cho log chẩn đoán.
func (w *World) RegionID() int32 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.region
}

// Entity tra một đối tượng theo id, ví dụ để biết đội trưởng đang đứng ở đâu.
func (w *World) Entity(id uint32) (Entity, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	entity, ok := w.entities[id]
	return entity, ok && entity.RegionVisible
}

// HasFullNpc reports whether protocol 78 supplied the identity fields for an
// NPC. Mini sync packets contain coordinates but cannot identify a PlayerID.
func (w *World) HasFullNpc(id uint32) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	_, ok := w.fullSynced[id]
	return ok
}

// EntityByPlayerID resolves a team PlayerID to the NPC entity used by world
// movement packets.
func (w *World) EntityByPlayerID(playerID uint32) (Entity, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	npcID, ok := w.players[playerID]
	if !ok {
		return Entity{}, false
	}
	entity, ok := w.entities[npcID]
	return entity, ok && entity.Visible
}

// EntitiesByPlayerIDs resolves several team members while holding one read
// lock. The caller supplies output buffers at least as long as playerIDs.
func (w *World) EntitiesByPlayerIDs(playerIDs []uint32, out []Entity, known []bool) {
	if len(out) < len(playerIDs) || len(known) < len(playerIDs) {
		return
	}
	if w == nil {
		for index := range playerIDs {
			out[index] = Entity{}
			known[index] = false
		}
		return
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	for index, playerID := range playerIDs {
		out[index] = Entity{}
		known[index] = false
		npcID, playerKnown := w.players[playerID]
		if !playerKnown {
			continue
		}
		entity, visible := w.entities[npcID]
		if visible && entity.Visible {
			out[index], known[index] = entity, true
		}
	}
}

// KnowsPlayer cho biết bot đã học được npc id của một PlayerID hay chưa.
//
// Biết id mà chưa thấy đối tượng là chuyện bình thường: người đó vừa ra khỏi
// region, gói vị trí kế tiếp sẽ dựng lại họ.
// IsSelfOrPlayerNPC reports whether npcID belongs to this client or to one of
// the supplied player IDs while holding a single world read lock.
func (w *World) IsSelfOrPlayerNPC(npcID uint32, playerIDs []uint32) bool {
	if w == nil || npcID == 0 {
		return false
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if npcID == w.selfID {
		return true
	}
	for _, playerID := range playerIDs {
		if playerID != 0 && w.players[playerID] == npcID {
			return true
		}
	}
	return false
}

func (w *World) KnowsPlayer(playerID uint32) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	_, ok := w.players[playerID]
	return ok
}

// MapGeneration changes whenever the authoritative world sync moves the
// character to another map instance. Session-local NPC indexes from an older
// generation must not be reused for friend or trade requests.
func (w *World) MapGeneration() uint64 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.mapChanges
}

// CombatGeneration changes when map or self lifecycle invalidates combat state.
func (w *World) CombatGeneration() uint64 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.combatGeneration
}

// Revision is the latest accepted entity observation or world-state mutation.
func (w *World) Revision() uint64 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.revision
}

// SelfJumps trả về số lần server DỜI bot đi chỗ khác (s2c_npcpos). Nơi gọi so
// sánh hai lần đọc để biết một cú dịch chuyển trong cùng map đã xảy ra.
func (w *World) SelfJumps() uint64 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.selfJumps
}

// NearestByTemplate tìm NPC sống gần một điểm nhất theo id bản mẫu.
//
// Không hard-code dwID của NPC: id đó được cấp lại mỗi lần server dựng thế giới,
// và một map có thể có nhiều bản sao cùng bản mẫu (Phượng Tường có 4 Xa Phu).
// Kết quả thứ hai là false khi chưa nhìn thấy NPC nào thuộc bản mẫu đó.
func (w *World) NearestByTemplate(templateID uint16, from Position) (Entity, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	var best Entity
	var bestDistance float64
	found := false
	for _, entity := range w.entities {
		if !entity.RegionVisible || entity.TemplateID != templateID || entity.ID == w.selfID {
			continue
		}
		deltaX := float64(entity.Position.X - from.X)
		deltaY := float64(entity.Position.Y - from.Y)
		distance := deltaX*deltaX + deltaY*deltaY
		if !found || distance < bestDistance {
			best, bestDistance, found = entity, distance, true
		}
	}
	return best, found
}

// EntityCount trả về số đối tượng đang trong tầm nhìn, dùng cho log chẩn đoán.
func (w *World) EntityCount() int {
	w.mu.RLock()
	defer w.mu.RUnlock()
	count := 0
	for _, entity := range w.entities {
		if entity.RegionVisible {
			count++
		}
	}
	return count
}

// NearbyEntities returns at most 64 nearest matching entities. It scans the
// tracker under the read lock but keeps only a bounded heap, so callers never
// materialize or sort the entire visible world.
func (w *World) NearbyEntities(query NearbyEntityQuery) []Entity {
	if w == nil {
		return nil
	}
	limit := query.Limit
	if limit <= 0 {
		return nil
	}
	if limit > MaximumNearbyEntityLimit {
		limit = MaximumNearbyEntityLimit
	}
	radiusSquared := uint64(query.Radius) * uint64(query.Radius)
	var scratch [MaximumNearbyEntityLimit]nearbyEntity
	w.mu.RLock()
	bounded := nearbyEntityMaxHeap(scratch[:0:limit])
	for id, entity := range w.entities {
		if id == 0 || !entity.RegionVisible {
			continue
		}
		if nearbyExcluded(query.ExcludeIDs, id) {
			continue
		}
		if query.Generation != 0 && entity.Generation != query.Generation {
			continue
		}
		if query.RequireFullSync {
			if _, known := w.fullSynced[id]; !known {
				continue
			}
		}
		if query.MatchKind && entity.Kind != query.Kind {
			continue
		}
		distanceSquared := positionDistanceSquared(query.Anchor, entity.Position)
		if distanceSquared > radiusSquared {
			continue
		}
		if query.Accept != nil && !query.Accept(entity) {
			continue
		}
		entry := nearbyEntity{id: id, distanceSquared: distanceSquared}
		if query.PreferKind && entity.Kind != query.PreferredKind {
			entry.priority = 1
		}
		if bounded.Len() < limit {
			bounded.Push(entry)
			continue
		}
		if nearbyEntityCloser(entry, bounded[0]) {
			bounded[0] = entry
			bounded.FixRoot()
		}
	}
	sortNearbyEntities(bounded)
	entities := make([]Entity, len(bounded))
	for index := range bounded {
		entities[index] = w.entities[bounded[index].id]
	}
	w.mu.RUnlock()
	return entities
}

// NearbyEntitiesByKindPair returns the nearest bounded set for two kinds in a
// single world scan. Combat normally asks for NPCs and players separately;
// sharing the read lock and traversal halves the hot-path work in a crowded
// map while preserving one total candidate cap across both kinds.
func (w *World) NearbyEntitiesByKindPair(query NearbyEntityQuery, firstKind, secondKind uint8) ([]Entity, []Entity) {
	entities := w.NearbyEntitiesByKindPairInto(query, firstKind, secondKind, nil)
	firstCount := 0
	for firstCount < len(entities) && entities[firstCount].Kind == firstKind {
		firstCount++
	}
	return entities[:firstCount:firstCount], entities[firstCount:]
}

// NearbyEntitiesByKindPairInto is the allocation-reuse form used by combat.
// The returned slice is grouped by firstKind then secondKind and aliases reuse.
func (w *World) NearbyEntitiesByKindPairInto(query NearbyEntityQuery, firstKind, secondKind uint8, reuse []Entity) []Entity {
	if w == nil || query.Limit <= 0 {
		return reuse[:0]
	}
	limit := query.Limit
	if limit > MaximumNearbyEntityLimit {
		limit = MaximumNearbyEntityLimit
	}
	radiusSquared := uint64(query.Radius) * uint64(query.Radius)
	var scratch [MaximumNearbyEntityLimit]nearbyEntity
	w.mu.RLock()
	bounded := nearbyEntityMaxHeap(scratch[:0:limit])
	for id, entity := range w.entities {
		if id == 0 || !entity.RegionVisible || nearbyExcluded(query.ExcludeIDs, id) ||
			query.Generation != 0 && entity.Generation != query.Generation {
			continue
		}
		if query.RequireFullSync {
			if _, known := w.fullSynced[id]; !known {
				continue
			}
		}
		if entity.Kind != firstKind && entity.Kind != secondKind {
			continue
		}
		distanceSquared := positionDistanceSquared(query.Anchor, entity.Position)
		if distanceSquared > radiusSquared {
			continue
		}
		if query.Accept != nil && !query.Accept(entity) {
			continue
		}
		entry := nearbyEntity{id: id, distanceSquared: distanceSquared}
		if query.PreferKind && entity.Kind != query.PreferredKind {
			entry.priority = 1
		}
		if bounded.Len() < limit {
			bounded.Push(entry)
		} else if nearbyEntityCloser(entry, bounded[0]) {
			bounded[0] = entry
			bounded.FixRoot()
		}
	}
	sortNearbyEntities(bounded)
	firstCount := 0
	for index := range bounded {
		if w.entities[bounded[index].id].Kind == firstKind {
			firstCount++
		}
	}
	if cap(reuse) < len(bounded) {
		reuse = make([]Entity, len(bounded))
	} else {
		reuse = reuse[:len(bounded)]
	}
	firstIndex := 0
	secondIndex := firstCount
	for index := range bounded {
		entity := w.entities[bounded[index].id]
		if entity.Kind == firstKind {
			reuse[firstIndex] = entity
			firstIndex++
		} else {
			reuse[secondIndex] = entity
			secondIndex++
		}
	}
	w.mu.RUnlock()
	return reuse
}

// nearbyExcluded avoids a short-lived map allocation on every combat scan.
// Party/member exclusion lists are normally single-digit, so a linear check
// is cheaper and keeps the hot path allocation-free apart from the bounded
// result heap.
func nearbyExcluded(ids []uint32, candidate uint32) bool {
	for _, id := range ids {
		if id != 0 && id == candidate {
			return true
		}
	}
	return false
}

func nearbyEntityCloser(left, right nearbyEntity) bool {
	if left.priority != right.priority {
		return left.priority < right.priority
	}
	if left.distanceSquared != right.distanceSquared {
		return left.distanceSquared < right.distanceSquared
	}
	return left.id < right.id
}

func sortNearbyEntities(values []nearbyEntity) {
	for index := 1; index < len(values); index++ {
		value := values[index]
		position := index
		for position > 0 && nearbyEntityCloser(value, values[position-1]) {
			values[position] = values[position-1]
			position--
		}
		values[position] = value
	}
}

func positionDistanceSquared(left, right Position) uint64 {
	deltaX := coordinateDelta(left.X, right.X)
	deltaY := coordinateDelta(left.Y, right.Y)
	xSquared := deltaX * deltaX
	ySquared := deltaY * deltaY
	if ^uint64(0)-xSquared < ySquared {
		return ^uint64(0)
	}
	return xSquared + ySquared
}

func coordinateDelta(left, right int32) uint64 {
	delta := int64(left) - int64(right)
	if delta < 0 {
		return uint64(-delta)
	}
	return uint64(delta)
}

// Entities returns a deterministic immutable copy for bounded shadow planners.
func (w *World) Entities() []Entity {
	if w == nil {
		return nil
	}
	w.mu.RLock()
	entities := make([]Entity, 0, len(w.entities))
	for _, entity := range w.entities {
		if entity.RegionVisible {
			entities = append(entities, entity)
		}
	}
	w.mu.RUnlock()
	sort.Slice(entities, func(left, right int) bool { return entities[left].ID < entities[right].ID })
	return entities
}
