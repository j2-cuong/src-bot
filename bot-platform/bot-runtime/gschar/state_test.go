package gschar

import (
	"encoding/binary"
	"testing"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

// curPlayerPacket dựng một gói CURPLAYER_SYNC 50 byte đúng bố cục thật.
func curPlayerPacket(npcID uint32, potential, skillPoints uint16, sex, faction, route byte) gsprotocol.Packet {
	payload := make([]byte, 50)
	payload[0] = ProtocolCurPlayer
	binary.LittleEndian.PutUint32(payload[1:5], npcID)
	binary.LittleEndian.PutUint16(payload[5:7], potential)
	binary.LittleEndian.PutUint16(payload[7:9], skillPoints)
	// [34]: bySex ở bit 0-1, byExtRepState ở bit 2-7.
	payload[34] = sex | (0x2a << 2)
	// [35]: byFactionId ở bit 0-3, byRouteId ở bit 4-7.
	payload[35] = faction | (route << 4)
	return gsprotocol.Packet{Protocol: ProtocolCurPlayer, Payload: payload}
}

// npcSyncPacket dựng một gói KNPC_SYNC vừa đủ để đọc kind và cấp độ.
func npcSyncPacket(npcID uint32, kind, level byte) gsprotocol.Packet {
	payload := make([]byte, 46)
	payload[0] = ProtocolSyncNpc
	binary.LittleEndian.PutUint16(payload[1:3], 45)
	binary.LittleEndian.PutUint32(payload[3:7], npcID)
	// [11..12] WORD: byKind bit 0-3, byLevel bit 4-11.
	binary.LittleEndian.PutUint16(payload[11:13], uint16(kind)|uint16(level)<<4)
	return gsprotocol.Packet{Protocol: ProtocolSyncNpc, Payload: payload}
}

// TestBitfieldLayout là bài kiểm quan trọng nhất của package: hai trường quyết
// định toàn bộ luồng khởi tạo nhân vật đều nằm chung một byte dạng bitfield.
// Đọc lệch 4 bit là bot tưởng mình đã nhập môn trong khi chưa.
func TestBitfieldLayout(t *testing.T) {
	tracker := NewTracker()
	if !tracker.Apply(curPlayerPacket(0x1234, 12, 5, 1, 7, 2)) {
		t.Fatal("không nhận gói CURPLAYER_SYNC hợp lệ")
	}
	state := tracker.State()
	if state.NpcID != 0x1234 {
		t.Errorf("NpcID = %#x", state.NpcID)
	}
	if state.Potential != 12 || state.SkillPoints != 5 {
		t.Errorf("Potential = %d, SkillPoints = %d", state.Potential, state.SkillPoints)
	}
	if state.Sex != 1 {
		t.Errorf("Sex = %d, mong đợi 1", state.Sex)
	}
	if state.Faction != 7 {
		t.Errorf("Faction = %d, mong đợi 7", state.Faction)
	}
	if state.Route != 2 {
		t.Errorf("Route = %d, mong đợi 2", state.Route)
	}
	if !state.HasCurPlayer {
		t.Error("HasCurPlayer phải là true")
	}
}

// TestFactionRouteBoundary kiểm giá trị lớn nhất mà mỗi nửa byte chứa được:
// môn phái 12 và hệ phái 2 phải không tràn sang nhau.
func TestFactionRouteBoundary(t *testing.T) {
	tracker := NewTracker()
	tracker.Apply(curPlayerPacket(1, 0, 0, 0, 12, 2))
	state := tracker.State()
	if state.Faction != 12 || state.Route != 2 {
		t.Fatalf("Faction = %d, Route = %d; mong đợi 12 và 2", state.Faction, state.Route)
	}
}

// TestUnknownBeforeFirstSync là điều kiện an toàn: trước khi có gói 68, mọi
// trường đều bằng 0 và KHÔNG được hiểu là "chưa nhập môn".
func TestUnknownBeforeFirstSync(t *testing.T) {
	tracker := NewTracker()
	if _, known := tracker.State().Joined(); known {
		t.Error("chưa có gói 68 mà đã coi là biết trạng thái")
	}
	tracker.Apply(curPlayerPacket(1, 0, 0, 0, 0, 0))
	joined, known := tracker.State().Joined()
	if !known {
		t.Error("có gói 68 rồi mà vẫn báo chưa biết")
	}
	if joined {
		t.Error("nFaction = 0 nghĩa là chưa nhập môn")
	}
}

// TestLevelOnlyFromOwnEntity: cấp độ chỉ được lấy từ NPC của chính bot. Nhận
// nhầm cấp của NPC bên cạnh là mọi quyết định về mặc đồ đều sai.
func TestLevelOnlyFromOwnEntity(t *testing.T) {
	tracker := NewTracker()
	tracker.Apply(curPlayerPacket(0x99, 0, 0, 0, 0, 0))

	if tracker.Apply(npcSyncPacket(0x11, 0, 45)) {
		t.Error("gói của NPC khác không được nhận")
	}
	if tracker.State().HasLevel {
		t.Error("không được lấy cấp từ NPC khác")
	}

	if !tracker.Apply(npcSyncPacket(0x99, 1, 100)) {
		t.Fatal("gói của chính bot phải được nhận")
	}
	state := tracker.State()
	if !state.HasLevel || state.Level != 100 {
		t.Fatalf("Level = %d, HasLevel = %v; mong đợi 100, true", state.Level, state.HasLevel)
	}
}

// factionDataPacket dựng KPLAYER_FACTION_DATA (3 byte).
func factionDataPacket(faction, route, camp byte) gsprotocol.Packet {
	payload := make([]byte, 3)
	payload[0] = ProtocolFactionData
	binary.LittleEndian.PutUint16(payload[1:3],
		uint16(faction)|uint16(route)<<4|uint16(camp)<<8)
	return gsprotocol.Packet{Protocol: ProtocolFactionData, Payload: payload}
}

// TestFactionDataUpdatesAfterCurPlayer là lý do package này tồn tại: server chỉ
// gửi CURPLAYER_SYNC lúc vào game, còn khi nhập môn hay chốt hệ phái thì báo
// bằng s2c_playerfactiondata. Không đọc gói 124 là bot không bao giờ biết mình
// đã vào phái.
func TestFactionDataUpdatesAfterCurPlayer(t *testing.T) {
	tracker := NewTracker()
	tracker.Apply(curPlayerPacket(0x99, 0, 30, 0, 0, 0))
	if state := tracker.State(); state.Faction != 0 || state.Route != 0 {
		t.Fatalf("khởi đầu phải là chưa phái chưa hệ, có %d/%d", state.Faction, state.Route)
	}

	if !tracker.Apply(factionDataPacket(7, 0, 1)) {
		t.Fatal("không nhận gói 124 hợp lệ")
	}
	state := tracker.State()
	if state.Faction != 7 || state.Route != 0 || state.Camp != 1 {
		t.Fatalf("sau nhập môn: faction=%d route=%d camp=%d; mong đợi 7/0/1",
			state.Faction, state.Route, state.Camp)
	}
	// Những trường chỉ có trong gói 68 phải giữ nguyên.
	if state.SkillPoints != 30 || state.NpcID != 0x99 {
		t.Fatalf("gói 124 ghi đè trường không thuộc về nó: %+v", state)
	}

	tracker.Apply(factionDataPacket(7, 2, 1))
	if state := tracker.State(); state.Route != 2 {
		t.Fatalf("sau chốt hệ phái: route=%d, mong đợi 2", state.Route)
	}
}

// TestFactionDataAloneIsEnough: gói 124 tự nó đủ để coi là đã biết trạng thái,
// kể cả khi vì lý do gì đó chưa thấy gói 68.
func TestFactionDataAloneIsEnough(t *testing.T) {
	tracker := NewTracker()
	tracker.Apply(factionDataPacket(12, 2, 3))
	joined, known := tracker.State().Joined()
	if !known || !joined {
		t.Fatalf("Joined() = %v, %v; mong đợi true, true", joined, known)
	}
}

func TestShortPayloadIgnored(t *testing.T) {
	tracker := NewTracker()
	if tracker.Apply(gsprotocol.Packet{Protocol: ProtocolCurPlayer, Payload: make([]byte, 20)}) {
		t.Error("gói 68 ngắn phải bị bỏ")
	}
	if tracker.State().HasCurPlayer {
		t.Error("gói ngắn không được đánh dấu đã biết trạng thái")
	}
}
