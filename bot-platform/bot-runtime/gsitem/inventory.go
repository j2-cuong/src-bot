// Package gsitem theo dõi túi đồ và dựng các gói dùng vật phẩm.
//
// Vật phẩm được server định danh bằng VỊ TRÍ Ô TRONG TÚI (room, x, y) chứ không
// phải bằng id, nên muốn dùng một món đồ thì bắt buộc phải theo dõi túi trước.
package gsitem

import (
	"sort"
	"strings"
	"sync"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

// Id các protocol liên quan tới vật phẩm và hộp thoại script.
const (
	ProtocolSyncItem      uint8 = 98  // s2c_syncitem: đồng bộ một ô trong túi
	ProtocolRemoveItem    uint8 = 99  // s2c_removeitem: xoá một vật phẩm
	ProtocolUseItem       uint8 = 89  // c2s_playeruseitem
	ProtocolUIScript      uint8 = 103 // s2c_playeruiscript: hộp thoại do script mở
	ProtocolSelectUI      uint8 = 95  // c2s_playerselui: chọn một dòng trong hộp thoại
	ProtocolUseResult     uint8 = 140 // s2c_useitem_result
	ProtocolItemCountSync uint8 = 164 // s2c_itemcountsync: đổi số lượng của một stack
	UISelectDialog        uint8 = 0   // UI_SELECTDIALOG
)

// Template nhận dạng một loại vật phẩm theo bốn trường phân loại của game.
type Template struct {
	Genre      uint8
	Detail     uint16
	Particular uint16
	Level      uint8
}

// SyncFields records which variable-length KITEM_SYNC sections were present.
// A false zero value is intentionally different from a synchronized field
// whose actual value is zero (for example an unbound item).
type SyncFields uint8

const (
	SyncGenInfo SyncFields = 1 << iota
	SyncCount
	SyncRandomMagic
	SyncEnhance
	SyncPacked
	SyncCustom
)

const (
	// SyncCraftFields is the minimum needed to count a stack by series/binding.
	SyncCraftFields = SyncCount | SyncPacked
	// SyncEquipmentFields is the minimum needed to inspect enhance and durability.
	SyncEquipmentFields = SyncEnhance | SyncPacked
)

// QianKunFu10 và QianKunFu100 là hai loại Càn Khôn Phù — vật phẩm dịch chuyển
// tới chỗ đồng đội. Bảng phân loại lấy từ setting item của server: {18,1,85,1}
// cho loại 10 lần và {18,1,91,1} cho loại 100 lần.
var (
	QianKunFu10  = Template{Genre: 18, Detail: 1, Particular: 85, Level: 1}
	QianKunFu100 = Template{Genre: 18, Detail: 1, Particular: 91, Level: 1}
	// UnlimitedTeleport195/235 are the two server-supported unlimited teleport
	// talismans accepted by c2s:UseUnlimitedTrans.
	UnlimitedTeleport195 = Template{Genre: 18, Detail: 1, Particular: 195, Level: 1}
	UnlimitedTeleport235 = Template{Genre: 18, Detail: 1, Particular: 235, Level: 1}
	// Combat medicines confirmed from the native item setting.
	NineTurnRevivalPill = Template{Genre: 17, Detail: 1, Particular: 1, Level: 5}
	FiveFlowerJadePill  = Template{Genre: 17, Detail: 3, Particular: 1, Level: 5}
)

const CustomTypeMaker uint8 = 1

// Item là một vật phẩm đang nằm trong túi, kèm vị trí ô để dùng nó.
type Item struct {
	ID            uint32
	Room          uint8
	X             uint8
	Y             uint8
	Template      Template
	Count         uint16
	GenInfo       [12]int32
	RandomMagic   [6]uint8
	Enhance       uint8
	Strengthen    uint8
	Series        uint8
	Bound         bool
	MaxDurability uint16
	Durability    uint16
	CustomType    uint8
	Custom        string
	Synced        SyncFields
}

// HasSyncFields distinguishes missing packet fields from legitimate zero values.
func (item Item) HasSyncFields(fields SyncFields) bool {
	return item.Synced&fields == fields
}

// Inventory giữ toàn bộ vật phẩm bot biết. An toàn khi dùng từ nhiều goroutine.
type Inventory struct {
	mu               sync.RWMutex
	items            map[uint32]Item
	revision         uint64
	recoveryRequired bool
	recoveryDetail   InventoryRecoveryDetail
}

// InventoryRecoveryDetail records an authoritative packet that cannot be
// represented without violating the native one-item-per-coordinate invariant.
type InventoryRecoveryDetail struct {
	Reason           string
	IncomingItemID   uint32
	OccupantItemID   uint32
	OccupantCount    int
	Room             uint8
	X                uint8
	Y                uint8
	IncomingTemplate Template
	Revision         uint64
}

// NewInventory tạo một túi đồ rỗng.
func NewInventory() *Inventory {
	return &Inventory{items: make(map[uint32]Item)}
}

// Apply nạp một packet và cập nhật túi đồ. Trả về true nếu packet thuộc nhóm
// vật phẩm, để nơi gọi biết có cần ghi log hay không.
func (i *Inventory) Apply(packet gsprotocol.Packet) bool {
	switch packet.Protocol {
	case ProtocolSyncItem:
		i.applySync(packet.Payload)
		return true
	case ProtocolRemoveItem:
		i.remove(gsprotocol.U32(packet.Payload, 1))
		return true
	case ProtocolItemCountSync:
		i.applyCount(packet.Payload)
		return true
	}
	return false
}

// applySync đọc KITEM_SYNC (biến độ dài). Bố cục phần đầu:
// [0] protocol, [1..2] wProtocolSize, [3] byRoom, [4] byY, [5] byX,
// [6..9] nItemPrice, [10..13] nGameIndex, [14..17] dwID, [18] byGenre,
// [19..20] wDetail, [21..22] wParticular, [23] byLevel, [24] byLucky,
// [25..72] anGenInfo[12], [73] byVersion, [74..77] dwRandomSeed, [78..79] wCount,
// [80..85] byRandomMa[6], [86] byEnhance, [87..90] packed series/bind/durability,
// [91..94] timeout, [95] custom type, [96..] custom string (maker for F8 items).
//
// Chú ý: trong source gốc thứ tự khai báo là byRoom, byY, byX (comment trong
// header bị chú thích ngược). Bot ghi log cả ba giá trị để đối chiếu lại khi
// chạy thật trên server.
func (i *Inventory) applySync(payload []byte) {
	// Keep accepting the legacy prefix: older captures/tests may omit the trailing
	// view fields, while real GameServer packets include the complete structure.
	if len(payload) < 24 {
		return
	}
	id := gsprotocol.U32(payload, 14)
	if id == 0 {
		return
	}
	item := Item{
		ID:   id,
		Room: gsprotocol.U8(payload, 3),
		Y:    gsprotocol.U8(payload, 4),
		X:    gsprotocol.U8(payload, 5),
		Template: Template{
			Genre:      gsprotocol.U8(payload, 18),
			Detail:     gsprotocol.U16(payload, 19),
			Particular: gsprotocol.U16(payload, 21),
			Level:      gsprotocol.U8(payload, 23),
		},
		Count: 1,
	}
	if len(payload) >= 73 {
		for index := range item.GenInfo {
			item.GenInfo[index] = gsprotocol.I32(payload, 25+index*4)
		}
		item.Synced |= SyncGenInfo
	}
	if len(payload) >= 80 {
		item.Count = gsprotocol.U16(payload, 78)
		item.Synced |= SyncCount
	}
	if len(payload) >= 86 {
		copy(item.RandomMagic[:], payload[80:86])
		item.Synced |= SyncRandomMagic
	}
	if len(payload) >= 87 {
		rawEnhance := gsprotocol.U8(payload, 86)
		item.Enhance = rawEnhance & 0x3f
		item.Strengthen = rawEnhance >> 6
		item.Synced |= SyncEnhance
	}
	if len(payload) >= 91 {
		packed := gsprotocol.U32(payload, 87)
		item.Series = uint8(gsprotocol.Bits(packed, 0, 3))
		item.Bound = gsprotocol.Bits(packed, 3, 1) != 0
		item.MaxDurability = uint16(gsprotocol.Bits(packed, 4, 10))
		item.Durability = uint16(gsprotocol.Bits(packed, 14, 10))
		item.Synced |= SyncPacked
	}
	if len(payload) >= 96 {
		item.CustomType = gsprotocol.U8(payload, 95)
		item.Custom = strings.TrimRight(string(payload[96:]), "\x00")
		item.Synced |= SyncCustom
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if previous, exists := i.items[id]; exists {
		// The native client regenerates an existing item from packet 98 but does
		// not move it. A successful packet 126 is the position authority. This
		// also makes a late bind-on-equip packet harmless after a switch.
		item.Room = previous.Room
		item.X = previous.X
		item.Y = previous.Y
		mergeMissingSyncFields(&item, previous)
		if previous == item {
			return
		}
	} else if occupantID, occupantCount := i.coordinateOccupant(item.Room, item.X, item.Y, id); occupantCount != 0 {
		// Match native KItemRoom::DropItemDirectly: an occupied destination rejects
		// the incoming item. Never evict the existing occupant or fabricate a move;
		// only a fresh login snapshot can rebuild the missing switch history safely.
		detail := InventoryRecoveryDetail{
			Reason:           "new_item_coordinate_occupied",
			IncomingItemID:   id,
			OccupantItemID:   occupantID,
			OccupantCount:    occupantCount,
			Room:             item.Room,
			X:                item.X,
			Y:                item.Y,
			IncomingTemplate: item.Template,
		}
		if !i.recoveryRequired || !sameInventoryRecovery(i.recoveryDetail, detail) {
			i.revision++
			detail.Revision = i.revision
			i.recoveryDetail = detail
			i.recoveryRequired = true
		}
		return
	}
	i.items[id] = item
	i.revision++
}

func (i *Inventory) coordinateOccupant(room, x, y uint8, exceptID uint32) (uint32, int) {
	var selected uint32
	count := 0
	for id, existing := range i.items {
		if id == exceptID || existing.Room != room || existing.X != x || existing.Y != y {
			continue
		}
		count++
		if selected == 0 || id < selected {
			selected = id
		}
	}
	return selected, count
}

func sameInventoryRecovery(left, right InventoryRecoveryDetail) bool {
	return left.Reason == right.Reason && left.IncomingItemID == right.IncomingItemID &&
		left.OccupantItemID == right.OccupantItemID && left.OccupantCount == right.OccupantCount &&
		left.Room == right.Room && left.X == right.X && left.Y == right.Y &&
		left.IncomingTemplate == right.IncomingTemplate
}

func mergeMissingSyncFields(item *Item, previous Item) {
	if item == nil {
		return
	}
	if !item.HasSyncFields(SyncGenInfo) {
		item.GenInfo = previous.GenInfo
	}
	if !item.HasSyncFields(SyncCount) {
		item.Count = previous.Count
	}
	if !item.HasSyncFields(SyncRandomMagic) {
		item.RandomMagic = previous.RandomMagic
	}
	if !item.HasSyncFields(SyncEnhance) {
		item.Enhance = previous.Enhance
		item.Strengthen = previous.Strengthen
	}
	if !item.HasSyncFields(SyncPacked) {
		item.Series = previous.Series
		item.Bound = previous.Bound
		item.MaxDurability = previous.MaxDurability
		item.Durability = previous.Durability
	}
	if !item.HasSyncFields(SyncCustom) {
		item.CustomType = previous.CustomType
		item.Custom = previous.Custom
	}
	item.Synced |= previous.Synced
}

// applyCount đọc KITEM_COUNT_SYNC (7 byte): item id và số lượng stack mới.
func (i *Inventory) applyCount(payload []byte) {
	if len(payload) < 7 {
		return
	}
	id := gsprotocol.U32(payload, 1)
	if id == 0 {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	item, ok := i.items[id]
	if !ok {
		return
	}
	updated := item
	updated.Count = gsprotocol.U16(payload, 5)
	updated.Synced |= SyncCount
	if updated == item {
		return
	}
	i.items[id] = updated
	i.revision++
}

// remove xoá một vật phẩm khỏi túi khi server báo đã mất.
func (i *Inventory) remove(id uint32) {
	if id == 0 {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if _, exists := i.items[id]; !exists {
		return
	}
	delete(i.items, id)
	i.revision++
}

// Find tìm vật phẩm đầu tiên khớp một trong các loại đã cho. Dùng để tìm Càn
// Khôn Phù mà không cần biết bot đang giữ loại 10 lần hay 100 lần.
func (i *Inventory) Find(templates ...Template) (Item, bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	for _, item := range i.items {
		for _, template := range templates {
			if item.Template == template {
				return item, true
			}
		}
	}
	return Item{}, false
}

// FindID tra một vật phẩm theo id.
//
// Vị trí ô ĐỔI khi túi được sắp xếp lại, nên trước mỗi lệnh tác động lên vật
// phẩm phải tra lại theo id chứ không dùng vị trí đã ghi nhớ từ trước.
func (i *Inventory) FindID(id uint32) (Item, bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	item, ok := i.items[id]
	return item, ok
}

// FindAt tra một vật phẩm theo vị trí ô.
func (i *Inventory) FindAt(room, x, y uint8) (Item, bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	for _, item := range i.items {
		if item.Room == room && item.X == x && item.Y == y {
			return item, true
		}
	}
	return Item{}, false
}

// SwitchEndpoints captures the source item and current destination occupant
// under one lock so a switch transaction never combines two revisions.
func (i *Inventory) SwitchEndpoints(itemID uint32, dropRoom, dropX, dropY uint8) (pick Item, drop Item, dropOccupied bool, revision uint64, ok bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	pick, ok = i.items[itemID]
	if !ok || !IsBagRoom(pick.Room) {
		return Item{}, Item{}, false, i.revision, false
	}
	atPick, pickFound, pickUnique := i.findUniqueAt(pick.Room, pick.X, pick.Y)
	if !pickFound || !pickUnique || atPick.ID != itemID {
		return Item{}, Item{}, false, i.revision, false
	}
	drop, dropOccupied, ok = i.findUniqueAt(dropRoom, dropX, dropY)
	if !ok {
		return Item{}, Item{}, false, i.revision, false
	}
	return pick, drop, dropOccupied, i.revision, true
}

// EquipEndpoints is the equipment-slot specialization of SwitchEndpoints.
func (i *Inventory) EquipEndpoints(itemID uint32, slot uint8) (pick Item, drop Item, dropOccupied bool, revision uint64, ok bool) {
	return i.SwitchEndpoints(itemID, RoomEquip, slot, 0)
}

// ReconcileSwitch đổi chỗ đúng hai vật phẩm kỳ vọng theo kết quả của gói
// s2c_switchitem (126): item ở pick chuyển về drop, item ở drop chuyển về pick.
//
// Packet 126 is the position authority and may not be followed by s2c_syncitem
// (98), so the caller must apply it locally. expectedDropID may be zero for an
// empty destination such as an unused equipment or extended-bag slot.
type SwitchReconcileResult uint8

const (
	SwitchConflict SwitchReconcileResult = iota
	SwitchApplied
	SwitchAlreadyApplied
)

// ReconcileSwitch applies packet 126 exactly once. Duplicate results are
// accepted when both expected items are already in their post-switch slots.
func (i *Inventory) ReconcileSwitch(result SwitchResult, expectedPickID, expectedDropID uint32) SwitchReconcileResult {
	i.mu.Lock()
	defer i.mu.Unlock()
	if !result.Success || expectedPickID == 0 {
		return SwitchConflict
	}
	fromPick, pickOK := i.items[expectedPickID]
	if !pickOK {
		return SwitchConflict
	}
	if fromPick.Room == result.DropRoom && fromPick.X == result.DropX && fromPick.Y == result.DropY {
		atDrop, dropFound, dropUnique := i.findUniqueAt(result.DropRoom, result.DropX, result.DropY)
		if !dropFound || !dropUnique || atDrop.ID != expectedPickID {
			return SwitchConflict
		}
		if expectedDropID != 0 {
			displaced, displacedOK := i.items[expectedDropID]
			if !displacedOK || displaced.Room != result.PickRoom || displaced.X != result.PickX ||
				displaced.Y != result.PickY {
				return SwitchConflict
			}
			atPick, pickFound, pickUnique := i.findUniqueAt(result.PickRoom, result.PickX, result.PickY)
			if !pickFound || !pickUnique || atPick.ID != expectedDropID {
				return SwitchConflict
			}
		} else if _, pickFound, pickUnique := i.findUniqueAt(result.PickRoom, result.PickX, result.PickY); pickFound || !pickUnique {
			return SwitchConflict
		}
		return SwitchAlreadyApplied
	}
	if fromPick.Room != result.PickRoom || fromPick.X != result.PickX || fromPick.Y != result.PickY {
		return SwitchConflict
	}
	atPick, pickFound, pickUnique := i.findUniqueAt(result.PickRoom, result.PickX, result.PickY)
	if !pickFound || !pickUnique || atPick.ID != expectedPickID {
		return SwitchConflict
	}
	fromDrop, dropFound, dropUnique := i.findUniqueAt(result.DropRoom, result.DropX, result.DropY)
	if !dropUnique {
		return SwitchConflict
	}
	if expectedDropID == 0 {
		if dropFound {
			return SwitchConflict
		}
	} else if !dropFound || fromDrop.ID != expectedDropID {
		return SwitchConflict
	}
	fromPick.Room = result.DropRoom
	fromPick.X = result.DropX
	fromPick.Y = result.DropY
	i.items[fromPick.ID] = fromPick
	if expectedDropID != 0 {
		fromDrop.Room = result.PickRoom
		fromDrop.X = result.PickX
		fromDrop.Y = result.PickY
		i.items[fromDrop.ID] = fromDrop
	}
	i.revision++
	return SwitchApplied
}

// ReconcileEquipResult applies a successful equipment switch against the exact
// items observed when the request was sent. expectedDropID is zero only when
// the equipment slot was empty. This prevents a late receipt from swapping an
// unrelated item after the bag or the currently worn equipment has changed.
func (i *Inventory) ReconcileEquipResult(result SwitchResult, expectedPickID, expectedDropID uint32) SwitchReconcileResult {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.reconcileEquipResult(result, expectedPickID, expectedDropID)
}

func (i *Inventory) reconcileEquipResult(result SwitchResult, expectedPickID, expectedDropID uint32) SwitchReconcileResult {
	if !result.Success || expectedPickID == 0 || result.DropRoom != RoomEquip || result.DropY != 0 {
		return SwitchConflict
	}

	fromPick, pickOK := i.items[expectedPickID]
	if !pickOK {
		return SwitchConflict
	}
	// The result can be delivered twice. Once the exact item is uniquely in the
	// exact equipment slot, never replay the swap and put it back in bag.
	if fromPick.Room == result.DropRoom && fromPick.X == result.DropX && fromPick.Y == result.DropY {
		atDrop, dropOK, dropUnique := i.findUniqueAt(result.DropRoom, result.DropX, result.DropY)
		if !dropOK || !dropUnique || atDrop.ID != expectedPickID {
			return SwitchConflict
		}
		if expectedDropID != 0 {
			displaced, displacedOK := i.items[expectedDropID]
			if !displacedOK || displaced.Room != result.PickRoom || displaced.X != result.PickX ||
				displaced.Y != result.PickY {
				return SwitchConflict
			}
			atPick, pickFound, pickUnique := i.findUniqueAt(result.PickRoom, result.PickX, result.PickY)
			if !pickFound || !pickUnique || atPick.ID != expectedDropID {
				return SwitchConflict
			}
		} else if _, pickFound, pickUnique := i.findUniqueAt(result.PickRoom, result.PickX, result.PickY); pickFound || !pickUnique {
			return SwitchConflict
		}
		return SwitchAlreadyApplied
	}
	if fromPick.Room != result.PickRoom || fromPick.X != result.PickX || fromPick.Y != result.PickY {
		return SwitchConflict
	}
	atPick, pickFound, pickUnique := i.findUniqueAt(result.PickRoom, result.PickX, result.PickY)
	if !pickFound || !pickUnique || atPick.ID != expectedPickID {
		return SwitchConflict
	}
	fromDrop, dropOK, dropUnique := i.findUniqueAt(result.DropRoom, result.DropX, result.DropY)
	if !dropUnique {
		return SwitchConflict
	}
	if expectedDropID == 0 {
		if dropOK {
			return SwitchConflict
		}
	} else if !dropOK || fromDrop.ID != expectedDropID {
		return SwitchConflict
	}

	fromPick.Room = result.DropRoom
	fromPick.X = result.DropX
	fromPick.Y = result.DropY
	i.items[fromPick.ID] = fromPick
	if expectedDropID != 0 {
		fromDrop.Room = result.PickRoom
		fromDrop.X = result.PickX
		fromDrop.Y = result.PickY
		i.items[fromDrop.ID] = fromDrop
	}
	i.revision++
	return SwitchApplied
}

// IsEquipped verifies the transaction's only success condition: the exact item
// id occupies the exact equipment slot reported to the server.
func (i *Inventory) IsEquipped(itemID uint32, slot uint8) bool {
	if itemID == 0 {
		return false
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	item, ok := i.items[itemID]
	return ok && item.Room == RoomEquip && item.X == slot && item.Y == 0
}

// EquipTransactionConfirmed verifies both sides of a replacement. For an empty
// destination expectedDropID is zero, the original source cell must be empty.
// For a replacement, the exact old item must occupy that original source cell.
func (i *Inventory) EquipTransactionConfirmed(expectedPickID, expectedDropID uint32,
	pickRoom, pickX, pickY, slot uint8) bool {

	if expectedPickID == 0 {
		return false
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	atDrop, dropFound, dropUnique := i.findUniqueAt(RoomEquip, slot, 0)
	if !dropFound || !dropUnique || atDrop.ID != expectedPickID {
		return false
	}
	if expectedDropID == 0 {
		_, pickFound, pickUnique := i.findUniqueAt(pickRoom, pickX, pickY)
		return !pickFound && pickUnique
	}
	atPick, pickFound, pickUnique := i.findUniqueAt(pickRoom, pickX, pickY)
	return pickFound && pickUnique && atPick.ID == expectedDropID
}

// findAt tra item theo vị trí, gọi khi đã giữ mu.
func (i *Inventory) findAt(room, x, y uint8) (Item, bool) {
	for _, item := range i.items {
		if item.Room == room && item.X == x && item.Y == y {
			return item, true
		}
	}
	return Item{}, false
}

// findUniqueAt distinguishes an empty position from a corrupted local view
// containing multiple item IDs at the same coordinates.
func (i *Inventory) findUniqueAt(room, x, y uint8) (item Item, found bool, unique bool) {
	unique = true
	for _, candidate := range i.items {
		if candidate.Room != room || candidate.X != x || candidate.Y != y {
			continue
		}
		if found {
			return Item{}, true, false
		}
		item = candidate
		found = true
	}
	return item, found, unique
}

// Snapshot trả về bản sao toàn bộ vật phẩm đang theo dõi.
//
// Thứ tự map trong Go là ngẫu nhiên, nên hàm này sắp xếp theo (Room, Y, X) để
// bot mặc đồ theo một trình tự ỔN ĐỊNH giữa các lần chạy. Không có nó thì cùng
// một tình huống lại sinh ra chuỗi packet khác nhau, rất khó truy lỗi.
func (i *Inventory) Snapshot() []Item {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return snapshotItemsLocked(i.items)
}

// SnapshotWithRevision returns a sorted copy and the mutation revision observed
// under the same read lock. Callers can retain the revision to skip rebuilding
// derived views until the inventory actually changes.
func (i *Inventory) SnapshotWithRevision() ([]Item, uint64) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return snapshotItemsLocked(i.items), i.revision
}

// SnapshotIfChanged returns a sorted copy only when the inventory revision is
// newer than revision. The revision and changed flag are read atomically with
// the item map, so a caller never pairs stale items with a newer revision.
func (i *Inventory) SnapshotIfChanged(revision uint64) (items []Item, current uint64, changed bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	if i.revision == revision {
		return nil, i.revision, false
	}
	return snapshotItemsLocked(i.items), i.revision, true
}

// Revision returns the current mutation revision without copying the bag.
func (i *Inventory) Revision() uint64 {
	if i == nil {
		return 0
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.revision
}

// RecoveryRequired reports a coordinate conflict that the current incremental
// inventory can no longer reconcile safely.
func (i *Inventory) RecoveryRequired() bool {
	if i == nil {
		return false
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.recoveryRequired
}

// RecoveryDetail returns a stable copy suitable for logging and reconnect
// routing. Recovery state intentionally lasts for the lifetime of this session.
func (i *Inventory) RecoveryDetail() (InventoryRecoveryDetail, bool) {
	if i == nil {
		return InventoryRecoveryDetail{}, false
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	if !i.recoveryRequired {
		return InventoryRecoveryDetail{}, false
	}
	return i.recoveryDetail, true
}

func snapshotItemsLocked(itemsByID map[uint32]Item) []Item {
	result := make([]Item, 0, len(itemsByID))
	for _, item := range itemsByID {
		result = append(result, item)
	}
	sort.Slice(result, func(a, b int) bool {
		if result[a].Room != result[b].Room {
			return result[a].Room < result[b].Room
		}
		if result[a].Y != result[b].Y {
			return result[a].Y < result[b].Y
		}
		if result[a].X != result[b].X {
			return result[a].X < result[b].X
		}
		return result[a].ID < result[b].ID
	})
	return result
}

// Count trả về số vật phẩm đang theo dõi, dùng cho log chẩn đoán.
func (i *Inventory) Count() int {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return len(i.items)
}

// BuildUseItem dựng gói dùng vật phẩm theo vị trí ô (KPLAYER_USEITEM, 4 byte):
// [1] byRoom, [2] byX, [3] byY.
func BuildUseItem(room, x, y uint8) []byte {
	return []byte{ProtocolUseItem, room, x, y}
}

// UIScript là hộp thoại do script phía server mở ra, ví dụ danh sách đồng đội
// khi dùng Càn Khôn Phù.
type UIScript struct {
	UIID      uint8
	OptionNum uint8
	Param1    uint8
	Param2    uint8
	Param     int32
	Question  string
	// Options contains selectable answers only. Select dialogs use pipe
	// separators; other UI payloads may still use NUL-separated strings.
	Options []string
	Raw     []byte
}

// ParseUIScript đọc PLAYER_UISCRIPT_SYNC (biến độ dài):
// [3] m_bUIId, [4] m_bOptionNum, [5] m_bParam1, [6] m_bParam2,
// [7..10] m_nParam, [11..12] m_nBufferLen, [13..] nội dung.
//
// Định dạng nội dung chưa được xác nhận trên server thật, nên hàm giữ nguyên
// Raw để log hex và đối chiếu lại.
func ParseUIScript(payload []byte) (UIScript, bool) {
	if len(payload) < 13 {
		return UIScript{}, false
	}
	length := int(gsprotocol.U16(payload, 11))
	end := 13 + length
	if end > len(payload) {
		end = len(payload)
	}
	content := payload[13:end]
	script := UIScript{
		UIID:      gsprotocol.U8(payload, 3),
		OptionNum: gsprotocol.U8(payload, 4),
		Param1:    gsprotocol.U8(payload, 5),
		Param2:    gsprotocol.U8(payload, 6),
		Param:     gsprotocol.I32(payload, 7),
		Raw:       append([]byte(nil), content...),
	}
	if script.UIID == UISelectDialog && script.Param1 == 0 {
		parts := splitPipe(content)
		if len(parts) > 0 {
			script.Question = parts[0]
		}
		for index := 1; index < len(parts) && len(script.Options) < int(script.OptionNum); index++ {
			script.Options = append(script.Options, parts[index])
		}
		return script, true
	}
	for _, chunk := range splitNul(content) {
		if chunk != "" {
			script.Options = append(script.Options, chunk)
		}
	}
	return script, true
}

func splitPipe(data []byte) []string {
	result := make([]string, 0, 8)
	start := 0
	for index := 0; index <= len(data); index++ {
		if index == len(data) || data[index] == '|' || data[index] == 0 {
			result = append(result, string(data[start:index]))
			start = index + 1
		}
	}
	return result
}

// splitNul tách một khối byte thành các chuỗi ngăn cách bởi byte NUL.
func splitNul(data []byte) []string {
	result := make([]string, 0, 8)
	start := 0
	for index := 0; index <= len(data); index++ {
		if index == len(data) || data[index] == 0 {
			if index > start {
				result = append(result, string(data[start:index]))
			}
			start = index + 1
		}
	}
	return result
}

// BuildSelectUI dựng gói chọn một dòng trong hộp thoại script
// (PLAYER_SELECTUI_COMMAND, 17 byte): [1..4] nSelectIndex, [5..8] nSelectType,
// [9..12] nParam1, [13..16] nParam2.
func BuildSelectUI(selectIndex, selectType, param1, param2 int32) []byte {
	packet := make([]byte, 17)
	packet[0] = ProtocolSelectUI
	gsprotocol.PutI32(packet, 1, selectIndex)
	gsprotocol.PutI32(packet, 5, selectType)
	gsprotocol.PutI32(packet, 9, param1)
	gsprotocol.PutI32(packet, 13, param2)
	return packet
}
