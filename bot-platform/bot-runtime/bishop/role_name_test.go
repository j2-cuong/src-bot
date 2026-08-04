package bishop

import "testing"

func TestRolePacketsRejectNamesShorterThanServerMinimum(t *testing.T) {
	if _, err := BuildCreateRolePacket("Bulma", 0, 1); err == nil {
		t.Fatal("BuildCreateRolePacket accepted a five-byte role name")
	}
	if _, err := BuildRoleSelectPacket("Bulma", "0123456789abcdef0123456789abcdef"); err == nil {
		t.Fatal("BuildRoleSelectPacket accepted a five-byte role name")
	}
}

func TestRolePacketsAcceptSixByteName(t *testing.T) {
	if _, err := BuildCreateRolePacket("BulmaA", 0, 1); err != nil {
		t.Fatalf("BuildCreateRolePacket: %v", err)
	}
	if _, err := BuildRoleSelectPacket("BulmaA", "0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatalf("BuildRoleSelectPacket: %v", err)
	}
}
