package gsskill

import (
	"encoding/binary"
	"testing"
)

// TestBuildAddSkillPoint kiểm bố cục KFIGHTSKILL_ADDSKILLPOINT.
//
// Gói này chốt hệ phái vĩnh viễn tới cấp 60, nên từng byte phải đúng: sai
// wProtocol thì server bỏ im lặng, sai nRouteId thì khoá nhầm nhánh võ công.
func TestBuildAddSkillPoint(t *testing.T) {
	packet := BuildAddSkillPoint(2, 50)
	if len(packet) != 13 {
		t.Fatalf("dài %d byte, mong đợi 13", len(packet))
	}
	if packet[0] != ProtocolC2S {
		t.Errorf("protocol = %d, mong đợi %d", packet[0], ProtocolC2S)
	}
	// wLength = sizeof(struct) - sizeof(header) = 13 - 1.
	if length := binary.LittleEndian.Uint16(packet[1:3]); length != 12 {
		t.Errorf("wLength = %d, mong đợi 12", length)
	}
	if sub := binary.LittleEndian.Uint16(packet[3:5]); sub != SubAddSkillPoint {
		t.Errorf("wProtocol = %d, mong đợi %d", sub, SubAddSkillPoint)
	}
	if route := int32(binary.LittleEndian.Uint32(packet[5:9])); route != 2 {
		t.Errorf("nRouteId = %d, mong đợi 2", route)
	}
	if skill := int32(binary.LittleEndian.Uint32(packet[9:13])); skill != 50 {
		t.Errorf("nSkillId = %d, mong đợi 50", skill)
	}
	// Tổng gói phải bằng 1 + wLength theo quy ước đóng khung của gsprotocol.
	if got := 1 + int(binary.LittleEndian.Uint16(packet[1:3])); got != len(packet) {
		t.Errorf("1 + wLength = %d, gói dài %d", got, len(packet))
	}
}

func TestParseSkillPoint(t *testing.T) {
	payload := make([]byte, 9)
	payload[0] = ProtocolS2C
	binary.LittleEndian.PutUint16(payload[1:3], 8)
	binary.LittleEndian.PutUint16(payload[3:5], SubSkillPoint)
	binary.LittleEndian.PutUint32(payload[5:9], 7)

	points, ok := ParseSkillPoint(payload)
	if !ok || points != 7 {
		t.Fatalf("ParseSkillPoint = %d, %v; mong đợi 7, true", points, ok)
	}

	binary.LittleEndian.PutUint16(payload[3:5], SubAddSkillPoint)
	if _, ok := ParseSkillPoint(payload); ok {
		t.Error("lệnh con khác phải trả về false")
	}
	if _, ok := ParseSkillPoint(payload[:4]); ok {
		t.Error("gói ngắn phải trả về false")
	}
}
