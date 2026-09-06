package botbehavior

import (
	"testing"
	"time"
)

// TestPartySessionRosterSingleOwner khoá lại luật "một PT một người ghi roster".
//
// [FIX_PARTY_ROSTER_STORM 2026-09-06] Bản trước mọi thành viên đều ghi đè
// LiveMembers bằng cách nhìn của riêng mình, sinh 347.453 dòng
// FLOW_PARTY_MEMBER_JOINED/LEFT (47% toàn bộ log hạm đội) trong một giờ.
func TestPartySessionRosterSingleOwner(t *testing.T) {
	now := time.Date(2026, 9, 6, 21, 2, 39, 0, time.FixedZone("ICT", 7*3600))
	session := &partySession{TeamNumber: 9}
	roster := []string{"TiểuNgưNhi", "HoaVôKhuyết", "ThiếtTâmLan"}

	if !partySessionClaimRosterLocked(session, "TiêuPhong", "TiêuPhong", roster, now) {
		t.Fatal("đội trưởng có roster thật phải nhận được quyền ghi")
	}
	session.RosterOwner, session.RosterOwnerAt = "TiêuPhong", now

	// Thành viên khác, roster rỗng: đây đúng là p13620-s000115 của PT 9 — nó
	// báo size=0 suốt phiên. Không được phép xoá trắng roster của cả PT.
	if partySessionClaimRosterLocked(session, "ĐoànDự", "TiêuPhong", nil, now.Add(time.Second)) {
		t.Fatal("roster rỗng không được giành quyền ghi")
	}
	// Thành viên khác có roster riêng cũng không được cướp quyền của chủ còn sống.
	if partySessionClaimRosterLocked(session, "ĐoànDự", "TiêuPhong", roster, now.Add(time.Second)) {
		t.Fatal("chủ roster còn sống thì người khác không được ghi đè")
	}
	// Chủ vẫn ghi bình thường.
	if !partySessionClaimRosterLocked(session, "TiêuPhong", "TiêuPhong", roster, now.Add(2*time.Second)) {
		t.Fatal("chủ roster phải tiếp tục ghi được")
	}
}

// TestPartySessionRosterOwnerReleasesWhenEmpty kiểm tra chủ rời đội thì NHẢ
// quyền chứ không xoá trắng roster, và người còn nói được nhận quyền.
func TestPartySessionRosterOwnerReleasesWhenEmpty(t *testing.T) {
	now := time.Date(2026, 9, 6, 21, 2, 39, 0, time.FixedZone("ICT", 7*3600))
	session := &partySession{TeamNumber: 9, RosterOwner: "TiêuPhong", RosterOwnerAt: now}

	if partySessionClaimRosterLocked(session, "TiêuPhong", "", nil, now.Add(time.Second)) {
		t.Fatal("chủ mất roster thì không được ghi roster rỗng")
	}
	if session.RosterOwner != "" {
		t.Fatalf("chủ mất roster phải nhả quyền, còn %q", session.RosterOwner)
	}
	if !partySessionClaimRosterLocked(session, "ĐoànDự", "ĐoànDự",
		[]string{"ĐoànDự", "HưTrúc"}, now.Add(2*time.Second)) {
		t.Fatal("quyền đã nhả thì người có roster thật phải nhận được")
	}
}

// TestPartySessionRosterOwnerTTL: chủ im lặng quá hạn (rớt mạng / đổi
// GameServer) thì session không được đông cứng ở roster của người đã biến mất.
func TestPartySessionRosterOwnerTTL(t *testing.T) {
	now := time.Date(2026, 9, 6, 21, 2, 39, 0, time.FixedZone("ICT", 7*3600))
	session := &partySession{TeamNumber: 9, RosterOwner: "TiêuPhong", RosterOwnerAt: now}

	stillOwned := now.Add(partySessionRosterOwnerTTL - time.Second)
	if partySessionClaimRosterLocked(session, "ĐoànDự", "", []string{"ĐoànDự"}, stillOwned) {
		t.Fatal("chưa quá hạn im lặng thì chủ vẫn giữ quyền")
	}
	expired := now.Add(partySessionRosterOwnerTTL + time.Second)
	if !partySessionClaimRosterLocked(session, "ĐoànDự", "", []string{"ĐoànDự"}, expired) {
		t.Fatal("quá hạn im lặng thì người còn nói phải nhận được quyền")
	}
}
