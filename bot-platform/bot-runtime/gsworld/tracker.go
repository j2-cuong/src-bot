// Package gsworld theo dõi vị trí bot và thế giới xung quanh, hoàn toàn THỤ ĐỘNG.
//
// Mọi dữ liệu ở đây đến từ các gói server vốn đã broadcast sẵn cho mọi client
// trong vùng. Package này TUYỆT ĐỐI không được sinh ra gói hỏi thông tin
// (c2s_requestnpc / c2s_requestplayer / c2s_requestworld): những gói đó đẩy
// thêm việc cho GameServer trong khi dữ liệu đã có sẵn trên luồng.
package gsworld

import (
	"sync"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

// Id các protocol mà tracker quan tâm.
const (
	ProtocolSyncWorld     uint8 = 73 // s2c_syncworld: map hiện tại
	ProtocolSyncNpc       uint8 = 78 // s2c_syncnpc: vị trí đầy đủ của một NPC
	ProtocolSyncNpcMin    uint8 = 79 // s2c_syncnpcmin: đồng bộ vị trí định kỳ
	ProtocolSyncNpcMin2   uint8 = 80 // s2c_syncnpcmin2: bản đầy đủ hơn, cùng phần đầu
	ProtocolSyncCurPlayer uint8 = 68 // s2c_synccurplayer: cho biết npc id của chính bot
	ProtocolNpcRemove     uint8 = 82 // s2c_npcremove: đối tượng rời khỏi tầm nhìn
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
	Position Position
	// DeltaX/DeltaY là vector tới đích của đối tượng. Cả hai bằng 0 nghĩa là
	// đối tượng đang đứng yên — đây là cách bot biết mình đã đi tới nơi.
	DeltaX int16
	DeltaY int16
	Doing  uint8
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
	entities   map[uint32]Entity
	players    map[uint32]uint32
	// mapChanges đếm số lần bot thực sự đổi map. Phần bám theo đội trưởng dùng
	// nó để biết cú dịch chuyển bằng Càn Khôn Phù đã tới nơi.
	mapChanges uint64
}

// NewWorld tạo một bộ theo dõi thế giới rỗng.
func NewWorld() *World {
	return &World{
		entities: make(map[uint32]Entity),
		players:  make(map[uint32]uint32),
	}
}

// Apply nạp một packet đã tách khung và cập nhật trạng thái. Trả về true nếu
// packet thuộc nhóm tracker quan tâm, để nơi gọi biết có cần log hay không.
func (w *World) Apply(packet gsprotocol.Packet) bool {
	switch packet.Protocol {
	case ProtocolSyncCurPlayer:
		w.setSelfID(gsprotocol.U32(packet.Payload, 1))
		return true
	case ProtocolSyncWorld:
		w.applyWorldSync(packet.Payload)
		return true
	case ProtocolSyncNpc:
		w.applyNpcSync(packet.Payload)
		return true
	case ProtocolSyncNpcMin, ProtocolSyncNpcMin2:
		w.applyNpcMin(packet.Payload)
		return true
	case ProtocolNpcRemove:
		w.removeEntity(gsprotocol.U32(packet.Payload, 1))
		return true
	}
	return false
}

// setSelfID ghi nhận npc id của chính bot, lấy từ s2c_synccurplayer.
func (w *World) setSelfID(id uint32) {
	if id == 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.selfID = id
	if entity, ok := w.entities[id]; ok {
		w.self = entity
		w.hasSelf = true
	}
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
func (w *World) applyWorldSync(payload []byte) {
	if len(payload) < 18 {
		return
	}
	templateID := gsprotocol.I32(payload, 1)
	subWorldID := gsprotocol.I32(payload, 5)

	w.mu.Lock()
	defer w.mu.Unlock()
	changed := w.templateID != templateID || w.subWorldID != subWorldID
	w.templateID = templateID
	w.subWorldID = subWorldID
	w.region = gsprotocol.I32(payload, 9)
	w.mapName = gsprotocol.CString(payload, 18, 16)
	if !changed {
		return
	}
	// Đổi map thì mọi thứ nhìn thấy ở map cũ đều hết giá trị. Giữ lại là bot sẽ
	// tưởng đội trưởng vẫn đứng ở toạ độ cũ và chạy tới một chỗ vô nghĩa.
	clear(w.entities)
	clear(w.players)
	w.hasSelf = false
	w.mapChanges++
}

// applyNpcSync reads the packed KNPC_SYNC prefix. Team packets identify a
// player by PlayerID, while movement packets identify the same actor by NPC
// dwID, so the owner field is required to join the two streams.
func (w *World) applyNpcSync(payload []byte) {
	if len(payload) < 46 {
		return
	}
	id := gsprotocol.U32(payload, 3)
	if id == 0 {
		return
	}
	kind := uint8(gsprotocol.Bits(uint32(gsprotocol.U16(payload, 11)), 0, 4))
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
	entity := w.entities[id]
	if entity.PlayerID != 0 && entity.PlayerID != playerID && w.players[entity.PlayerID] == id {
		delete(w.players, entity.PlayerID)
	}
	entity.ID = id
	entity.PlayerID = playerID
	entity.Position = position
	w.entities[id] = entity
	if playerID != 0 {
		w.players[playerID] = id
	}
	if id == w.selfID {
		w.self = entity
		w.hasSelf = true
	}
}

// applyNpcMin đọc NPC_NORMAL_SYNC_MINI (17 byte) — nguồn cập nhật vị trí chính.
// Bố cục: [1..4] ID, [5..8] Camp:4 + MapX:28, [9..12] byDoing:5 + bySyncLevel:1
// + MapY:26, [13..14] wDx, [15..16] wDy.
//
// Cảnh báo tên gọi: MapX/MapY ở đây LÀ TOẠ ĐỘ MPS chứ không phải chỉ số ô;
// server gán thẳng GetMpsPos() vào chúng.
func (w *World) applyNpcMin(payload []byte) {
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
	entity := w.entities[id]
	entity.ID = id
	entity.Position = Position{
		X: int32(gsprotocol.Bits(first, 4, 28)),
		Y: int32(gsprotocol.Bits(second, 6, 26)),
	}
	entity.DeltaX = gsprotocol.I16(payload, 13)
	entity.DeltaY = gsprotocol.I16(payload, 15)
	entity.Doing = uint8(gsprotocol.Bits(second, 0, 5))
	w.entities[id] = entity
	if id == w.selfID {
		w.self = entity
		w.hasSelf = true
	}
}

// removeEntity xoá một đối tượng đã rời khỏi tầm nhìn để bảng không phình mãi.
func (w *World) removeEntity(id uint32) {
	if id == 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if id != w.selfID {
		if entity, ok := w.entities[id]; ok && entity.PlayerID != 0 && w.players[entity.PlayerID] == id {
			delete(w.players, entity.PlayerID)
		}
		delete(w.entities, id)
	}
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
	return entity, ok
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
	return entity, ok
}

// EntityCount trả về số đối tượng đang trong tầm nhìn, dùng cho log chẩn đoán.
func (w *World) EntityCount() int {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return len(w.entities)
}
