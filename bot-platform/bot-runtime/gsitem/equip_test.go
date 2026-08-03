package gsitem

import "testing"

// TestEquipSlotTable đối chiếu bảng g_anEquipPos với 12 DetailType mà hai bộ đồ
// hỗ trợ thực sự dùng. Sai một ô là món đó không mặc được và server bỏ im lặng.
func TestEquipSlotTable(t *testing.T) {
	cases := map[uint16]uint8{
		1:  SlotWeapon,   // đao/kiếm/thương — cận chiến
		2:  SlotWeapon,   // ám khí — tầm xa, VẪN vào ô vũ khí
		3:  SlotBody,     // y phục
		4:  SlotRing,     // nhẫn
		5:  SlotNecklace, // hạng liên
		6:  SlotAmulet,   // hộ thân phù
		7:  SlotFoot,     // giày
		8:  SlotBelt,     // yêu đái
		9:  SlotHead,     // nón
		10: SlotCuff,     // hộ uyển
		11: SlotPendant,  // ngọc bội
		14: SlotBook,     // mật tịch
	}
	for detail, want := range cases {
		got, ok := EquipSlot(detail)
		if !ok {
			t.Errorf("EquipSlot(%d): không tra được", detail)
			continue
		}
		if got != want {
			t.Errorf("EquipSlot(%d) = %d (%s), mong đợi %d (%s)",
				detail, got, SlotName(got), want, SlotName(want))
		}
	}
	if _, ok := EquipSlot(0); ok {
		t.Error("DetailType 0 không phải trang bị, phải trả về false")
	}
	if _, ok := EquipSlot(99); ok {
		t.Error("DetailType ngoài bảng phải trả về false")
	}
}

// TestBuildEquip kiểm bố cục 7 byte của KITEM_C2S_SWITCH_SYNC.
func TestBuildEquip(t *testing.T) {
	packet := BuildEquip(RoomMainBag, 3, 4, SlotHead)
	want := []byte{ProtocolSwitchItem, RoomMainBag, 3, 4, RoomEquip, SlotHead, 0}
	if len(packet) != len(want) {
		t.Fatalf("dài %d byte, mong đợi %d", len(packet), len(want))
	}
	for index := range want {
		if packet[index] != want[index] {
			t.Fatalf("byte %d = 0x%02x, mong đợi 0x%02x (gói: %v)", index, packet[index], want[index], packet)
		}
	}
	// byDropY phải luôn 0: phòng trang bị chỉ cao 1 ô, khác 0 là server từ chối.
	if packet[6] != 0 {
		t.Error("byDropY phải là 0")
	}
}

func TestParseSwitchResult(t *testing.T) {
	payload := []byte{ProtocolSwitchResult, 1, RoomMainBag, 3, 4, RoomEquip, SlotHead, 0}
	result, ok := ParseSwitchResult(payload)
	if !ok {
		t.Fatal("không đọc được gói 8 byte hợp lệ")
	}
	if !result.Success || result.PickRoom != RoomMainBag || result.PickX != 3 ||
		result.PickY != 4 || result.DropRoom != RoomEquip || result.DropX != SlotHead {
		t.Fatalf("đọc sai: %+v", result)
	}
	if _, ok := ParseSwitchResult(payload[:7]); ok {
		t.Error("gói ngắn phải trả về false")
	}
	failed, _ := ParseSwitchResult([]byte{ProtocolSwitchResult, 0, 2, 0, 0, 0, 0, 0})
	if failed.Success {
		t.Error("bSuccess = 0 phải cho Success = false")
	}
}

func TestRoomHelpers(t *testing.T) {
	for _, room := range []uint8{RoomMainBag, RoomExtBag1, RoomExtBag2, RoomExtBag3} {
		if !IsBagRoom(room) {
			t.Errorf("phòng %d phải là ô túi", room)
		}
	}
	for _, room := range []uint8{RoomEquip, RoomEquipEx, RoomRepository, RoomExtBagBar} {
		if IsBagRoom(room) {
			t.Errorf("phòng %d không phải ô túi", room)
		}
	}
	// KD_ISEQUIP: genre 1..4.
	for genre := uint8(1); genre <= 4; genre++ {
		if !IsEquipGenre(genre) {
			t.Errorf("genre %d phải là trang bị", genre)
		}
	}
	if IsEquipGenre(GenreScriptItem) {
		t.Error("genre 18 (vật phẩm script) không phải trang bị")
	}
}
