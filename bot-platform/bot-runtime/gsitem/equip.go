package gsitem

// Id các protocol liên quan tới việc đổi chỗ vật phẩm (mặc / cởi trang bị).
const (
	// ProtocolSwitchItem là c2s_switchitem — gói DUY NHẤT để mặc đồ. Game không
	// có lệnh "mặc" riêng; client thật chỉ mô phỏng thao tác kéo-thả.
	ProtocolSwitchItem uint8 = 85
	// ProtocolSwitchResult là s2c_switchitem — kết quả thật (bSuccess).
	ProtocolSwitchResult uint8 = 126
	// ProtocolSwitchEnd là s2c_switchitem_end — "đã xử lý xong", KHÔNG phải
	// "đã thành công". Server luôn gửi gói này kể cả khi thất bại.
	ProtocolSwitchEnd uint8 = 141
)

// KE_ITEM_ROOM — $OLDSRC\gameworld\include\api\gamedatadef.h:86.
const (
	RoomEquip      uint8 = 0 // trang bị đang mặc
	RoomEquipEx    uint8 = 1 // bộ trang bị thứ hai
	RoomMainBag    uint8 = 2 // túi chính, 5x8 = 40 ô
	RoomRepository uint8 = 3
	RoomExtBagBar  uint8 = 4
	RoomExtBag1    uint8 = 5
	RoomExtBag2    uint8 = 6
	RoomExtBag3    uint8 = 7
)

// KE_EQUIP_POSITION — gamedatadef.h:115. Đây là giá trị byDropX khi mặc đồ.
const (
	SlotHead     uint8 = 0
	SlotBody     uint8 = 1
	SlotBelt     uint8 = 2
	SlotWeapon   uint8 = 3
	SlotFoot     uint8 = 4
	SlotCuff     uint8 = 5
	SlotAmulet   uint8 = 6
	SlotRing     uint8 = 7
	SlotNecklace uint8 = 8
	SlotPendant  uint8 = 9
	SlotHorse    uint8 = 10
	SlotMask     uint8 = 11
	SlotBook     uint8 = 12
	SlotZhen     uint8 = 13
	SlotSignet   uint8 = 14
	SlotMantle   uint8 = 15
	SlotChop     uint8 = 16
)

// slotNames dùng cho log; log số hiệu ô trần trụi rất khó đọc khi truy lỗi.
var slotNames = [...]string{
	"head", "body", "belt", "weapon", "foot", "cuff", "amulet", "ring",
	"necklace", "pendant", "horse", "mask", "book", "zhen", "signet",
	"mantle", "chop",
}

// SlotName trả về tên ô trang bị để ghi log.
func SlotName(slot uint8) string {
	if int(slot) < len(slotNames) {
		return slotNames[slot]
	}
	return "unknown"
}

// equipSlots là g_anEquipPos[] — bảng tra từ DetailType sang ô trang bị
// ($OLDSRC\gameworld\coregroup\framework\kplayeritem.cpp:130). Chỉ số 0 không
// phải trang bị.
var equipSlots = [...]int8{
	-1,
	int8(SlotWeapon),   // 1  equip_meleeweapon
	int8(SlotWeapon),   // 2  equip_rangeweapon
	int8(SlotBody),     // 3  equip_armor
	int8(SlotRing),     // 4  equip_ring
	int8(SlotNecklace), // 5  equip_necklace
	int8(SlotAmulet),   // 6  equip_amulet
	int8(SlotFoot),     // 7  equip_boots
	int8(SlotBelt),     // 8  equip_belt
	int8(SlotHead),     // 9  equip_helm
	int8(SlotCuff),     // 10 equip_cuff
	int8(SlotPendant),  // 11 equip_pendant
	int8(SlotHorse),    // 12 equip_horse
	int8(SlotMask),     // 13 equip_mask
	int8(SlotBook),     // 14 equip_book
	int8(SlotZhen),     // 15 equip_zhen
	int8(SlotSignet),   // 16 equip_signet
	int8(SlotMantle),   // 17 equip_mantle
	int8(SlotChop),     // 18 equip_chop
}

// Genre của vật phẩm — KE_ITEM_GENRE, $OLDSRC kitemdatadef.h:39.
const (
	GenreEquipGeneral uint8 = 1  // trang bị trắng/lam, chứa cả mật tịch
	GenreEquipPurple  uint8 = 2  // trang bị tím — bộ đồ hỗ trợ nằm ở đây
	GenreEquipGold    uint8 = 3  // trang bị hoàng kim
	GenreEquipGreen   uint8 = 4  // trang bị xanh
	GenreScriptItem   uint8 = 18 // vật phẩm script, ví dụ Túi Tân Thủ
	GenreExtBag       uint8 = 21 // túi mở rộng
)

// IsEquipGenre là KD_ISEQUIP(g): genre trong khoảng [1..4] mới là trang bị
// (kitemdatadef.h:30).
func IsEquipGenre(genre uint8) bool {
	return genre >= GenreEquipGeneral && genre <= GenreEquipGreen
}

// IsWeaponDetail matches KD_ISWEAPON from the native item definitions.
func IsWeaponDetail(detail uint16) bool {
	return detail == 1 || detail == 2
}

// ExtBagBarSlots là số ô của thanh gắn túi mở rộng: KD_ROOM_EXTBAGBAR_WIDTH =
// emEXTBAGPOS_NUM = 3, cao 1 ô ($OLDSRC gamedatadef.h:179-180).
const ExtBagBarSlots uint8 = 3

// IsExtBag cho biết một vật phẩm có phải túi mở rộng không.
//
// Túi mở rộng KHÔNG phải trang bị (genre 21 nằm ngoài KD_ISEQUIP), nên nó không
// vào ô trang bị mà vào thanh gắn túi — một đường hoàn toàn khác.
func IsExtBag(genre uint8) bool {
	return genre == GenreExtBag
}

// BuildAttachExtBag dựng gói gắn một túi mở rộng từ ô túi lên thanh gắn túi.
//
// Cùng gói c2s_switchitem như mặc đồ, chỉ khác phòng đích. Server nhận xong sẽ
// nới rộng phòng túi mở rộng tương ứng (KSwitchItem::DropExtBagBar,
// $OLDSRC kswitchitem.cpp:487) — đó là lúc các ô mới dùng được.
//
// slot chạy 0..2, ánh xạ sang emROOM_EXTBAG1..3 qua g_aeExtBagPos2Room.
func BuildAttachExtBag(bagRoom, bagX, bagY, slot uint8) []byte {
	return BuildSwitchItem(bagRoom, bagX, bagY, RoomExtBagBar, slot, 0)
}

// ExtBagRoom trả về phòng túi mở rộng gắn với một ô trên thanh (g_aeExtBagPos2Room,
// $OLDSRC kplayeritem.cpp:151).
func ExtBagRoom(slot uint8) (uint8, bool) {
	if slot >= ExtBagBarSlots {
		return 0, false
	}
	return RoomExtBag1 + slot, true
}

// IsBagRoom cho biết một ô có thuộc túi hay không (g_aeBagRoom,
// kplayeritem.cpp:183). Chỉ đồ trong túi mới dùng và mặc được.
func IsBagRoom(room uint8) bool {
	switch room {
	case RoomMainBag, RoomExtBag1, RoomExtBag2, RoomExtBag3:
		return true
	}
	return false
}

// EquipSlot trả về ô trang bị của một DetailType. Kết quả thứ hai là false khi
// vật phẩm không mặc được.
func EquipSlot(detail uint16) (uint8, bool) {
	if int(detail) >= len(equipSlots) {
		return 0, false
	}
	slot := equipSlots[detail]
	if slot < 0 {
		return 0, false
	}
	return uint8(slot), true
}

// BuildSwitchItem dựng gói đổi chỗ hai ô (KITEM_C2S_SWITCH_SYNC, 7 byte):
// [1..3] pick room/x/y, [4..6] drop room/x/y.
//
// Mặc đồ = đổi ô túi với ô trang bị. Khi ô trang bị đã có đồ thì hai món HOÁN
// ĐỔI cho nhau, món cũ về đúng ô túi vừa trống — không mất gì.
func BuildSwitchItem(pickRoom, pickX, pickY, dropRoom, dropX, dropY uint8) []byte {
	return []byte{ProtocolSwitchItem, pickRoom, pickX, pickY, dropRoom, dropX, dropY}
}

// BuildEquip dựng gói mặc một món từ ô túi lên ô trang bị.
//
// byDropY luôn 0: phòng trang bị rộng 17 ô nhưng chỉ CAO 1 ô
// (KD_ROOM_EQUIP_HEIGHT, gamedatadef.h:172). Đặt khác 0 là server từ chối ngay
// ở bước kiểm giới hạn toạ độ.
func BuildEquip(bagRoom, bagX, bagY, slot uint8) []byte {
	return BuildSwitchItem(bagRoom, bagX, bagY, RoomEquip, slot, 0)
}

// SwitchResult là nội dung gói s2c_switchitem (8 byte).
type SwitchResult struct {
	// Success là kết quả THẬT của lệnh đổi chỗ.
	Success  bool
	PickRoom uint8
	PickX    uint8
	PickY    uint8
	DropRoom uint8
	DropX    uint8
	DropY    uint8
}

// ParseSwitchResult đọc s2c_switchitem: [1] bSuccess, [2..4] pick, [5..7] drop.
func ParseSwitchResult(payload []byte) (SwitchResult, bool) {
	if len(payload) < 8 {
		return SwitchResult{}, false
	}
	return SwitchResult{
		Success:  payload[1] != 0,
		PickRoom: payload[2],
		PickX:    payload[3],
		PickY:    payload[4],
		DropRoom: payload[5],
		DropX:    payload[6],
		DropY:    payload[7],
	}, true
}
