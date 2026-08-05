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
	ProtocolSyncWorld     uint8 = 73  // s2c_syncworld: map hiện tại
	ProtocolSyncNpc       uint8 = 78  // s2c_syncnpc: vị trí đầy đủ của một NPC
	ProtocolSyncNpcMin    uint8 = 79  // s2c_syncnpcmin: đồng bộ vị trí định kỳ
	ProtocolSyncNpcMin2   uint8 = 80  // s2c_syncnpcmin2: bản đầy đủ hơn, cùng phần đầu
	ProtocolSyncCurPlayer uint8 = 68  // s2c_synccurplayer: cho biết npc id của chính bot
	ProtocolNpcRemove     uint8 = 82  // s2c_npcremove: đối tượng rời khỏi tầm nhìn
	ProtocolNpcPos        uint8 = 193 // s2c_npcpos: dịch chuyển tại chỗ, không đi bộ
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
	// TemplateID là wTemplateId trong KNPC_SYNC — id BẢN MẪU của NPC, tra được
	// trong $GS\setting\map\map_info\<map>\info.txt. Đây là cách duy nhất nhận ra
	// một NPC cụ thể (Xa Phu 2597, Đặc sứ 2606) mà không hard-code dwID, vì dwID
	// được cấp lại mỗi lần server dựng lại thế giới.
	//
	// Chỉ gói 78 mang trường này; gói đồng bộ rút gọn không có, nên giá trị được
	// GIỮ LẠI qua các lần cập nhật vị trí.
	TemplateID uint16
	// Kind là byKind: 1 là người chơi, các giá trị khác là NPC.
	Kind uint8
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
	fullSynced map[uint32]struct{}
	// players và owners là HAI CHIỀU của cùng một liên kết PlayerID <-> npc id.
	//
	// Liên kết này sống LÂU HƠN bản thân đối tượng trong tầm nhìn, và đó là điều
	// quyết định cả tính năng bám theo đội trưởng — xem removeEntity.
	players map[uint32]uint32
	owners  map[uint32]uint32
	// mapChanges đếm số lần bot thực sự đổi map. Phần bám theo đội trưởng dùng
	// nó để biết cú dịch chuyển bằng Càn Khôn Phù đã tới nơi.
	mapChanges uint64
	// selfJumps đếm số lần server DỜI bot tới một chỗ khác mà không phải do bot
	// tự đi (s2c_npcpos). Càn Khôn Phù dùng trong CÙNG map chỉ để lại dấu vết
	// này chứ không sinh gói đổi map nào.
	selfJumps uint64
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
	case ProtocolNpcPos:
		w.applyNpcPos(packet.Payload)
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
	//
	// Liên kết PlayerID <-> npc id cũng phải xoá: npc id được cấp lại theo từng
	// SubWorld, id cũ ở map mới có thể là một đối tượng hoàn toàn khác.
	clear(w.entities)
	clear(w.fullSynced)
	clear(w.players)
	clear(w.owners)
	w.hasSelf = false
	w.mapChanges++
}

// applyNpcSync đọc phần đầu đã đóng gói của KNPC_SYNC.
//
// Gói tổ đội gọi tên người chơi bằng PlayerID, còn gói di chuyển gọi cùng nhân
// vật đó bằng npc dwID. Trường dwOwnerId trong gói NÀY là cây cầu duy nhất nối
// hai luồng lại — và server chỉ gửi nó theo region ($OLDSRC knpc.cpp:5255,
// SendSyncData -> SendDataToNearRegion). Đó là lý do liên kết thu được ở đây
// phải được giữ lại kể cả khi đối tượng ra khỏi tầm nhìn.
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
	if previous, bound := w.owners[id]; bound && previous != playerID {
		if w.players[previous] == id {
			delete(w.players, previous)
		}
		delete(w.owners, id)
	}
	entity.ID = id
	entity.PlayerID = playerID
	entity.Position = position
	entity.TemplateID = gsprotocol.U16(payload, 9)
	entity.Kind = kind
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
	entity.PlayerID = w.owners[id]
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

// applyNpcPos đọc NPC_POS_SYNC (17 byte): [1..4] ID, [5..8] MapY, [9..12] MapX,
// [13..16] ExParam. Chú ý Y ĐỨNG TRƯỚC X, đúng theo khai báo struct gốc.
//
// Server gửi gói này khi DỜI một nhân vật tới chỗ khác thay vì cho đi bộ
// (KNpc::SyncPos). Với bot thì trường hợp quan trọng nhất là Càn Khôn Phù dùng
// trong cùng một map: KNpc::ChangeWorld thấy SubWorld không đổi nên chỉ SetPos
// rồi SyncPos, KHÔNG hề gửi s2c_syncworld. Không đọc gói này thì bot không có
// cách nào biết mình vừa được dịch chuyển.
func (w *World) applyNpcPos(payload []byte) {
	if len(payload) < 13 {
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
	entity := w.entities[id]
	entity.ID = id
	entity.PlayerID = w.owners[id]
	entity.Position = position
	// Bị dời chỗ thì vector di chuyển cũ hết nghĩa; giữ lại là nơi gọi tưởng
	// nhân vật vẫn đang chạy về đích cũ.
	entity.DeltaX, entity.DeltaY = 0, 0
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
// Liên kết chỉ hết hạn khi đổi map (applyWorldSync) hoặc khi chính npc id đó
// được gói 78 gán cho một người khác.
func (w *World) removeEntity(id uint32) {
	if id == 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if id != w.selfID {
		delete(w.entities, id)
	}
	delete(w.fullSynced, id)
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
	return entity, ok
}

// KnowsPlayer cho biết bot đã học được npc id của một PlayerID hay chưa.
//
// Biết id mà chưa thấy đối tượng là chuyện bình thường: người đó vừa ra khỏi
// region, gói vị trí kế tiếp sẽ dựng lại họ.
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
		if entity.TemplateID != templateID || entity.ID == w.selfID {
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
	return len(w.entities)
}
