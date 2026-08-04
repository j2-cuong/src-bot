package botbehavior

import (
	"strings"
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsfaction"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsskill"
)

// --- dựng gói giả -----------------------------------------------------------

// charPacket dựng CURPLAYER_SYNC với môn phái, hệ phái, giới tính, điểm kỹ năng.
func charPacket(npcID uint32, sex, faction, route byte, skillPoints uint16) gsprotocol.Packet {
	payload := make([]byte, 50)
	payload[0] = gschar.ProtocolCurPlayer
	gsprotocol.PutU32(payload, 1, npcID)
	gsprotocol.PutU16(payload, 7, skillPoints)
	payload[34] = sex
	payload[35] = faction | (route << 4)
	return gsprotocol.Packet{Protocol: gschar.ProtocolCurPlayer, Payload: payload}
}

// factionDataPacket dựng KPLAYER_FACTION_DATA (3 byte) — gói DUY NHẤT server
// gửi khi môn phái hoặc hệ phái đổi. CURPLAYER_SYNC chỉ tới lúc vào game.
func factionDataPacket(faction, route, camp byte) gsprotocol.Packet {
	payload := make([]byte, 3)
	payload[0] = gschar.ProtocolFactionData
	gsprotocol.PutU16(payload, 1, uint16(faction)|uint16(route)<<4|uint16(camp)<<8)
	return gsprotocol.Packet{Protocol: gschar.ProtocolFactionData, Payload: payload}
}

// bagItemPacket dựng KITEM_SYNC cho một vật phẩm nằm trong túi chính.
func bagItemPacket(id uint32, x, y uint8, genre uint8, detail, particular uint16, level uint8) gsprotocol.Packet {
	payload := make([]byte, 80)
	payload[0] = gsitem.ProtocolSyncItem
	gsprotocol.PutU16(payload, 1, uint16(len(payload)-1))
	payload[3] = gsitem.RoomMainBag
	payload[4] = y
	payload[5] = x
	gsprotocol.PutU32(payload, 14, id)
	payload[18] = genre
	gsprotocol.PutU16(payload, 19, detail)
	gsprotocol.PutU16(payload, 21, particular)
	payload[23] = level
	gsprotocol.PutU16(payload, 78, 1)
	return gsprotocol.Packet{Protocol: gsitem.ProtocolSyncItem, Payload: payload}
}

// dialogPacket dựng PLAYER_UISCRIPT_SYNC như LuaSelect sinh ra: câu hỏi rồi các
// lựa chọn, mỗi lựa chọn mở đầu bằng dấu '|'.
func dialogPacket(question string, options ...string) gsprotocol.Packet {
	content := question
	for _, option := range options {
		content += "|" + option
	}
	body := []byte(content)
	payload := make([]byte, 13+len(body))
	payload[0] = gsitem.ProtocolUIScript
	gsprotocol.PutU16(payload, 1, uint16(12+len(body)))
	payload[3] = gsitem.UISelectDialog
	payload[4] = byte(len(options))
	payload[5] = 0
	payload[6] = 1
	gsprotocol.PutU16(payload, 11, uint16(len(body)))
	copy(payload[13:], body)
	return gsprotocol.Packet{Protocol: gsitem.ProtocolUIScript, Payload: payload}
}

// switchResultPacket dựng s2c_switchitem cho một lệnh mặc đồ.
func switchResultPacket(success bool, slot uint8) gsprotocol.Packet {
	return switchResultAt(success, gsitem.RoomMainBag, 0, 0, gsitem.RoomEquip, slot)
}

// switchResultAt dựng s2c_switchitem với đầy đủ toạ độ hai đầu, đúng như server
// dội lại.
func switchResultAt(success bool, pickRoom, pickX, pickY, dropRoom, dropX uint8) gsprotocol.Packet {
	payload := []byte{gsitem.ProtocolSwitchResult, 0, pickRoom, pickX, pickY, dropRoom, dropX, 0}
	if success {
		payload[1] = 1
	}
	return gsprotocol.Packet{Protocol: gsitem.ProtocolSwitchResult, Payload: payload}
}

// --- tiện ích cho test ------------------------------------------------------

// lastSelectIndex trả về chỉ số của lệnh c2s_playerselui gần nhất.
func lastSelectIndex(t *testing.T, sender *captureSender) int32 {
	t.Helper()
	for index := len(sender.packets) - 1; index >= 0; index-- {
		packet := sender.packets[index]
		if len(packet) == 17 && packet[0] == gsitem.ProtocolSelectUI {
			return gsprotocol.I32(packet, 1)
		}
	}
	t.Fatal("chưa gửi lệnh chọn nào")
	return 0
}

func countPackets(sender *captureSender, protocol uint8) int {
	total := 0
	for _, packet := range sender.packets {
		if len(packet) > 0 && packet[0] == protocol {
			total++
		}
	}
	return total
}

// onboardConfig dựng cấu hình với thời gian chờ rất ngắn để test chạy nhanh.
func onboardConfig(factionID, routeID byte) Config {
	config := DefaultConfig()
	config.EnableTeam = false
	config.EnableMovement = false
	config.EnableMount = false
	config.EnableFollowLeader = false
	config.EnableItemGrant = false
	config.OnboardFaction = factionID
	config.OnboardRoute = routeID
	config.OnboardGearSettle = 0
	config.OnboardEquipDelay = 0
	config.OnboardRetryDelay = time.Second
	return config
}

// --- kiểm tra khớp chuỗi hộp thoại ------------------------------------------

func TestMatchDialogOptionExactBeatsPrefix(t *testing.T) {
	// "Thiên Vương" vừa là tên một môn phái vừa là tiền tố của "Thiên Vương
	// Thương". Khớp chính xác phải thắng, nếu không bot bấm nhầm dòng.
	options := []string{"Thiên Vương Thương", "Thiên Vương", "Thiên vương Chùy"}
	index, ok := matchDialogOption(options, "Thiên Vương")
	if !ok || index != 1 {
		t.Fatalf("matchDialogOption = %d, %v; mong đợi 1, true", index, ok)
	}
}

func TestMatchDialogOptionStripsColorTags(t *testing.T) {
	options := []string{"<color=cyan>Gia nhập môn phái (12 phái)<color>", "<color=yellow>Hỗ Trợ Tân Thủ<color>"}
	index, ok := matchDialogOption(options, optionSupportMenu)
	if !ok || index != 1 {
		t.Fatalf("matchDialogOption = %d, %v; mong đợi 1, true", index, ok)
	}
}

func TestMatchDialogOptionHandlesTruncation(t *testing.T) {
	// Server cắt mỗi lựa chọn còn 100 byte, nên dòng nhận được có thể là tiền
	// tố của chuỗi ta đang tìm.
	options := []string{"Sư phụ, xin nhận của đệ"}
	index, ok := matchDialogOption(options, optionJoinConfirm)
	if !ok || index != 0 {
		t.Fatalf("matchDialogOption = %d, %v; mong đợi 0, true", index, ok)
	}
}

func TestMatchDialogOptionRejectsAmbiguous(t *testing.T) {
	// Hai dòng cùng khớp tiền tố thì thà không bấm còn hơn bấm nhầm: mọi bước ở
	// đây đều là cửa một chiều.
	options := []string{"Thiếu Lâm Đao", "Thiếu Lâm Bỗng"}
	if _, ok := matchDialogOption(options, "Thiếu Lâm"); ok {
		t.Fatal("chuỗi nhập nhằng phải bị từ chối")
	}
}

func TestStripDialogTags(t *testing.T) {
	got := stripDialogTags("<pic=135> <color=green>Vào trạng thái<color> chiến đấu")
	if strings.Contains(got, "<") || !strings.Contains(got, "Vào trạng thái") {
		t.Fatalf("stripDialogTags = %q", got)
	}
}

// --- luồng đầy đủ -----------------------------------------------------------

// TestOnboardFullFlow chạy trọn chuỗi: nhập môn -> chốt hệ phái -> nhận đồ ->
// mặc, với môn phái Thiên Vương (id 2) hệ Thương (route 1) và nhân vật nam.
func TestOnboardFullFlow(t *testing.T) {
	const selfNPC = 0x1000
	faction, _ := gsfaction.Get(2)
	route := faction.Routes[0]

	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(onboardConfig(faction.ID, route.ID), botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, true, OrganizationHooks{})

	// Chưa có gói 68 thì chưa làm gì.
	bot.Tick(now)
	if countPackets(sender, gsitem.ProtocolUseItem) != 0 {
		t.Fatal("dùng túi khi chưa biết trạng thái nhân vật")
	}

	// Nhân vật nam, chưa nhập môn, còn điểm kỹ năng; Túi Tân Thủ ở ô (1,2).
	bot.Handle(charPacket(selfNPC, gsfaction.SexMale, 0, 0, 30), now)
	bot.Handle(bagItemPacket(1, 1, 2,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)

	now = now.Add(time.Second)
	bot.Tick(now)
	if countPackets(sender, gsitem.ProtocolUseItem) != 1 {
		t.Fatal("chưa dùng Túi Tân Thủ")
	}

	// Menu gốc: dòng nhập môn ở vị trí 1 (chỉ số 0).
	bot.Handle(dialogPacket("Khai Mở Chính Thức",
		"<color=cyan>Gia nhập môn phái (12 phái)<color>",
		"<color=yellow>Hỗ Trợ Tân Thủ<color>",
		"Hiện tại ta chưa muốn"), now)
	if got := lastSelectIndex(t, sender); got != 0 {
		t.Fatalf("chọn dòng %d ở menu gốc, mong đợi 0", got)
	}

	// Menu 12 môn phái theo đúng thứ tự id; Thiên Vương là id 2 -> chỉ số 1.
	names := make([]string, 0, gsfaction.Count+1)
	for _, item := range gsfaction.All() {
		names = append(names, item.Name)
	}
	names = append(names, "Kết thúc đối thoại")
	bot.Handle(dialogPacket("Chọn môn phái muốn đối thoại?", names...), now)
	if got := lastSelectIndex(t, sender); got != 1 {
		t.Fatalf("chọn môn phái ở dòng %d, mong đợi 1", got)
	}

	// Hộp thoại bái sư.
	bot.Handle(dialogPacket("Chưởng môn: Ngươi có cốt cách dị thường",
		optionJoinConfirm, "Để ta suy nghĩ đã"), now)
	if got := lastSelectIndex(t, sender); got != 0 {
		t.Fatalf("chọn dòng %d khi bái sư, mong đợi 0", got)
	}

	// Hộp thoại xác nhận, một dòng.
	bot.Handle(dialogPacket("Đã là đệ tử phái ta", optionJoinAck), now)

	// Chưa có gói 68 mới thì KHÔNG được coi là đã nhập môn.
	if countPackets(sender, gsskill.ProtocolC2S) != 0 {
		t.Fatal("cộng điểm kỹ năng trước khi server xác nhận đã nhập môn")
	}

	// Server xác nhận bằng s2c_playerfactiondata, KHÔNG phải CURPLAYER_SYNC.
	bot.Handle(factionDataPacket(faction.ID, 0, 1), now)
	now = now.Add(time.Second)
	bot.Tick(now)

	if countPackets(sender, gsskill.ProtocolC2S) != 1 {
		t.Fatal("chưa gửi lệnh chốt hệ phái")
	}
	skillPacket := sender.packets[len(sender.packets)-1]
	if gotRoute := gsprotocol.I32(skillPacket, 5); gotRoute != int32(route.ID) {
		t.Fatalf("nRouteId = %d, mong đợi %d", gotRoute, route.ID)
	}
	if gotSkill := gsprotocol.I32(skillPacket, 9); gotSkill != route.FirstSkillID {
		t.Fatalf("nSkillId = %d, mong đợi %d", gotSkill, route.FirstSkillID)
	}

	// Server xác nhận hệ phái -> bot mở túi lần hai.
	bot.Handle(factionDataPacket(faction.ID, route.ID, 1), now)
	now = now.Add(time.Second)
	bot.Tick(now)
	if countPackets(sender, gsitem.ProtocolUseItem) != 2 {
		t.Fatal("chưa mở lại Túi Tân Thủ để nhận đồ")
	}

	// Menu gốc lần hai KHÔNG còn dòng nhập môn — mọi dòng dịch lên một bậc.
	bot.Handle(dialogPacket("Khai Mở Chính Thức",
		"<color=yellow>Hỗ Trợ Tân Thủ<color>",
		"<color=green>Tinh Hoạt Lực 50 Uy Danh<color>",
		"Hiện tại ta chưa muốn"), now)
	if got := lastSelectIndex(t, sender); got != 0 {
		t.Fatalf("chọn dòng %d ở menu gốc lần hai, mong đợi 0", got)
	}

	bot.Handle(dialogPacket("Nhân Vật",
		"<color=orange>Nhận thưởng thăng cấp<color>",
		"<color=wheat>Trang Bị 5x<color>",
		"Để ta suy nghĩ đã!"), now)
	if got := lastSelectIndex(t, sender); got != 1 {
		t.Fatalf("chọn dòng %d ở menu Hỗ Trợ Tân Thủ, mong đợi 1", got)
	}

	// Menu chọn phái của bộ đồ: thứ tự KHÁC menu nhập môn.
	bot.Handle(dialogPacket("Bộ Trang Bị 5x (4%)",
		"Thiếu Lâm", "Thiên Vương", "Đường Môn", "Ngũ Độc", "Minh Giáo", "Cái Bang",
		"Thiên Nhẫn", "Đoàn Thị", "Thúy Yên", "Võ Đang", "Côn Lôn",
		"Hiện tại ta chưa muốn"), now)
	if got := lastSelectIndex(t, sender); got != 1 {
		t.Fatalf("chọn phái ở dòng %d trong menu đồ, mong đợi 1", got)
	}

	bot.Handle(dialogPacket("Chọn tiếp hệ phái",
		"Thiên Vương Thương", "Thiên vương Chùy", "Hiện tại ta chưa muốn"), now)
	if got := lastSelectIndex(t, sender); got != 0 {
		t.Fatalf("chọn hệ phái ở dòng %d, mong đợi 0", got)
	}

	// Server cấp đồ: nón (detail 9) và vũ khí (detail 1).
	bot.Handle(bagItemPacket(10, 0, 0, gsitem.GenreEquipPurple, 9, 825, 5), now)
	bot.Handle(bagItemPacket(11, 1, 0, gsitem.GenreEquipPurple, 1, 566, 5), now)

	now = now.Add(time.Second)
	bot.Tick(now)
	if countPackets(sender, gsitem.ProtocolSwitchItem) != 1 {
		t.Fatalf("gửi %d lệnh mặc, mong đợi 1", countPackets(sender, gsitem.ProtocolSwitchItem))
	}
	// Món đầu tiên phải là nón, KHÔNG phải vũ khí: vũ khí có mốc cấp cao nhất
	// nên luôn để cuối.
	first := sender.packets[len(sender.packets)-1]
	if first[5] != gsitem.SlotHead {
		t.Fatalf("mặc ô %s trước, mong đợi head", gsitem.SlotName(first[5]))
	}

	bot.Handle(switchResultPacket(true, gsitem.SlotHead), now)
	now = now.Add(time.Second)
	bot.Tick(now)
	if countPackets(sender, gsitem.ProtocolSwitchItem) != 2 {
		t.Fatal("chưa mặc món thứ hai")
	}
	second := sender.packets[len(sender.packets)-1]
	if second[5] != gsitem.SlotWeapon {
		t.Fatalf("món thứ hai vào ô %s, mong đợi weapon", gsitem.SlotName(second[5]))
	}

	bot.Handle(switchResultPacket(true, gsitem.SlotWeapon), now)
	now = now.Add(time.Second)
	bot.Tick(now)
	if bot.onboarder.Phase() != "done" {
		t.Fatalf("kết thúc ở bước %q, mong đợi done", bot.onboarder.Phase())
	}
	if bot.onboarder.Active() {
		t.Fatal("xong rồi mà vẫn giữ quyền điều khiển")
	}
}

// extBagPacket dựng KITEM_SYNC cho một túi mở rộng 15 ô nằm trong túi chính.
func extBagPacket(id uint32, x, y uint8) gsprotocol.Packet {
	return bagItemPacket(id, x, y, gsitem.GenreExtBag, 6, 1, 1)
}

// barItemPacket dựng KITEM_SYNC cho một túi đã nằm trên thanh gắn túi.
func barItemPacket(id uint32, slot uint8) gsprotocol.Packet {
	packet := bagItemPacket(id, slot, 0, gsitem.GenreExtBag, 6, 1, 1)
	packet.Payload[3] = gsitem.RoomExtBagBar
	return packet
}

// TestOnboardAttachesExtBagsBeforeJoining là thứ tự thao tác bắt buộc: nhân vật
// mới có sẵn 3 túi 15 ô rời trong hành trang, phải gắn lên thanh TRƯỚC rồi mới
// nhập môn và nhận đồ — bước nhận đồ đòi 20 ô trống cho 11 món.
func TestOnboardAttachesExtBagsBeforeJoining(t *testing.T) {
	const selfNPC = 0x1000
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(onboardConfig(2, 1), botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, true, OrganizationHooks{})

	bot.Handle(charPacket(selfNPC, gsfaction.SexMale, 0, 0, 30), now)
	bot.Handle(bagItemPacket(1, 0, 0,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)
	bot.Handle(extBagPacket(2, 1, 0), now)
	bot.Handle(extBagPacket(3, 2, 0), now)
	bot.Handle(extBagPacket(4, 3, 0), now)

	// Túi mở rộng phải đi trước, và Túi Tân Thủ chưa được dùng.
	for slot := uint8(0); slot < gsitem.ExtBagBarSlots; slot++ {
		now = now.Add(time.Second)
		bot.Tick(now)
		if countPackets(sender, gsitem.ProtocolUseItem) != 0 {
			t.Fatalf("dùng Túi Tân Thủ khi mới gắn %d túi mở rộng", slot)
		}
		sent := sender.packets[len(sender.packets)-1]
		if sent[0] != gsitem.ProtocolSwitchItem {
			t.Fatalf("gói cuối là 0x%02x, mong đợi c2s_switchitem", sent[0])
		}
		if sent[4] != gsitem.RoomExtBagBar {
			t.Fatalf("gắn vào phòng %d, mong đợi %d", sent[4], gsitem.RoomExtBagBar)
		}
		// Mỗi túi phải vào một ô khác nhau, kể cả khi s2c_syncitem về muộn.
		if sent[5] != slot {
			t.Fatalf("gắn vào ô %d, mong đợi %d", sent[5], slot)
		}
		if sent[6] != 0 {
			t.Fatal("byDropY phải là 0")
		}
		bot.Handle(switchResultAt(true, gsitem.RoomMainBag, 1+slot, 0, gsitem.RoomExtBagBar, slot), now)
		bot.Handle(barItemPacket(uint32(2+slot), slot), now)
	}

	if countPackets(sender, gsitem.ProtocolSwitchItem) != 3 {
		t.Fatalf("gắn %d túi, mong đợi 3", countPackets(sender, gsitem.ProtocolSwitchItem))
	}

	// Hết túi để gắn -> mới dùng Túi Tân Thủ để nhập môn.
	now = now.Add(time.Second)
	bot.Tick(now)
	if countPackets(sender, gsitem.ProtocolUseItem) != 1 {
		t.Fatal("gắn xong túi mà chưa mở Túi Tân Thủ")
	}
	if bot.onboarder.Phase() != "join_root" {
		t.Fatalf("bước hiện tại %q, mong đợi join_root", bot.onboarder.Phase())
	}
}

// TestOnboardSkipsExtBagsWhenBarFull: thanh đã đầy thì đi thẳng tới nhập môn.
func TestOnboardSkipsExtBagsWhenBarFull(t *testing.T) {
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(onboardConfig(2, 1), botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, true, OrganizationHooks{})

	bot.Handle(charPacket(0x1000, gsfaction.SexMale, 0, 0, 30), now)
	bot.Handle(bagItemPacket(1, 0, 0,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)
	for slot := uint8(0); slot < gsitem.ExtBagBarSlots; slot++ {
		bot.Handle(barItemPacket(uint32(10+slot), slot), now)
	}
	// Một túi thừa còn nằm trong hành trang, không có ô nào để gắn.
	bot.Handle(extBagPacket(20, 1, 0), now)

	bot.Tick(now.Add(time.Second))
	if countPackets(sender, gsitem.ProtocolSwitchItem) != 0 {
		t.Fatal("thanh đã đầy mà vẫn gửi lệnh gắn túi")
	}
	if countPackets(sender, gsitem.ProtocolUseItem) != 1 {
		t.Fatal("phải đi thẳng tới bước nhập môn")
	}
}

// TestOnboardContinuesWhenExtBagRejected: gắn túi trượt không được làm hỏng cả
// quá trình — túi mở rộng chỉ để nới chỗ, thiếu một cái vẫn đi tiếp được.
func TestOnboardContinuesWhenExtBagRejected(t *testing.T) {
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(onboardConfig(2, 1), botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, true, OrganizationHooks{})

	bot.Handle(charPacket(0x1000, gsfaction.SexMale, 0, 0, 30), now)
	bot.Handle(bagItemPacket(1, 0, 0,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)
	bot.Handle(extBagPacket(2, 1, 0), now)

	now = now.Add(time.Second)
	bot.Tick(now)
	bot.Handle(switchResultAt(false, gsitem.RoomMainBag, 1, 0, gsitem.RoomExtBagBar, 0), now)

	now = now.Add(time.Second)
	bot.Tick(now)
	// Không thử lại chính cái túi vừa bị từ chối.
	if countPackets(sender, gsitem.ProtocolSwitchItem) != 1 {
		t.Fatalf("gửi %d lệnh gắn, mong đợi 1", countPackets(sender, gsitem.ProtocolSwitchItem))
	}
	if countPackets(sender, gsitem.ProtocolUseItem) != 1 {
		t.Fatal("phải đi tiếp tới bước nhập môn")
	}
}

// TestOnboardSkippedWhenAlreadyJoined là hàng rào quan trọng nhất: đăng nhập lại
// một nhân vật ĐÃ CÓ PHÁI tuyệt đối không được chạy lại chuỗi một chiều này.
//
// Mốc là môn phái đọc từ server, không phải cờ roleCreated: nhân vật đã có phái
// thì mọi bước còn lại đều bị server chặn sẵn.
func TestOnboardSkippedWhenAlreadyJoined(t *testing.T) {
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(onboardConfig(2, 1), botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, false, OrganizationHooks{})

	bot.Handle(charPacket(0x1000, gsfaction.SexMale, 2, 1, 30), now)
	bot.Handle(bagItemPacket(1, 1, 2,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)
	bot.Tick(now.Add(time.Minute))

	if len(sender.packets) != 0 {
		t.Fatalf("gửi %d gói với nhân vật đã có môn phái", len(sender.packets))
	}
	if bot.onboarder.Active() {
		t.Fatal("Onboarder không được kích hoạt")
	}
}

// TestOnboardRecoversRouteAfterReconnect kiểm đúng trạng thái bị kẹt ngoài
// thực tế: phiên trước đã nhập môn rồi rớt mạng trước khi chốt hệ. Phiên mới
// không còn cờ roleCreated nhưng vẫn phải đi tiếp thay vì bỏ qua vĩnh viễn.
func TestOnboardRecoversRouteAfterReconnect(t *testing.T) {
	now := time.Date(2026, 8, 4, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	config := onboardConfig(2, 1)
	if config.OnboardExistingRole {
		t.Fatal("test cần cấu hình phục hồi role cũ đang tắt")
	}
	bot := New(config, botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, false, OrganizationHooks{})

	bot.Handle(charPacket(0x1000, gsfaction.SexMale, 2, 0, 30), now)
	bot.Handle(bagItemPacket(1, 1, 2,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)
	bot.Tick(now.Add(time.Second))

	if countPackets(sender, gsitem.ProtocolUseItem) != 0 {
		t.Fatal("đã có phái mà vẫn mở túi để nhập môn lại")
	}
	if countPackets(sender, gsskill.ProtocolC2S) != 1 {
		t.Fatalf("gửi %d lệnh chốt hệ, mong đợi 1", countPackets(sender, gsskill.ProtocolC2S))
	}
	if bot.onboarder.Phase() != "route_verify" {
		t.Fatalf("bước hiện tại %q, mong đợi route_verify", bot.onboarder.Phase())
	}

	// Khi server xác nhận hệ phái, luồng phục hồi phải tiếp tục sang nhận đồ,
	// không chỉ gửi được lệnh chốt hệ rồi lại dừng.
	now = now.Add(2 * time.Second)
	bot.Handle(factionDataPacket(2, 1, 1), now)
	bot.Tick(now)
	if countPackets(sender, gsitem.ProtocolUseItem) != 1 {
		t.Fatalf("mở Túi Tân Thủ %d lần sau khi chốt hệ, mong đợi 1",
			countPackets(sender, gsitem.ProtocolUseItem))
	}
	if bot.onboarder.Phase() != "gear_root" {
		t.Fatalf("bước hiện tại %q, mong đợi gear_root", bot.onboarder.Phase())
	}
}

// TestOnboardDoesNotRecoverWrongFaction giữ hàng rào một chiều: nếu nhân vật
// đã vào phái khác cấu hình thì không được cộng điểm hệ hay mở menu nhận đồ.
func TestOnboardDoesNotRecoverWrongFaction(t *testing.T) {
	now := time.Date(2026, 8, 4, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(onboardConfig(2, 1), botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, false, OrganizationHooks{})

	bot.Handle(charPacket(0x1000, gsfaction.SexMale, 3, 0, 30), now)
	bot.Handle(bagItemPacket(1, 1, 2,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)
	bot.Tick(now.Add(time.Second))

	if len(sender.packets) != 0 {
		t.Fatalf("gửi %d gói dù nhân vật đang ở sai môn phái", len(sender.packets))
	}
	if bot.onboarder.Active() {
		t.Fatal("Onboarder phải dừng khi môn phái hiện tại không khớp cấu hình")
	}
}

// TestOnboardStopsOnSexLimit kiểm hàng rào giới tính: Thiếu Lâm chỉ nhận nam.
// Server sẽ từ chối trong im lặng, nên bot phải tự dừng trước khi gửi gì.
func TestOnboardStopsOnSexLimit(t *testing.T) {
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(onboardConfig(1, 1), botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, true, OrganizationHooks{})

	bot.Handle(charPacket(0x1000, gsfaction.SexFemale, 0, 0, 30), now)
	bot.Handle(bagItemPacket(1, 1, 2,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)
	bot.Tick(now.Add(time.Second))

	if len(sender.packets) != 0 {
		t.Fatalf("gửi %d gói dù giới tính không hợp lệ", len(sender.packets))
	}
	if bot.onboarder.Phase() != "failed" {
		t.Fatalf("bước hiện tại %q, mong đợi failed", bot.onboarder.Phase())
	}
}

// TestOnboardStopsWhenGearMenuRejected: túi chưa đủ 20 ô trống hoặc đã nhận đồ
// rồi thì script trả về hộp thoại một dòng thay vì menu 12 phái.
func TestOnboardStopsWhenGearMenuRejected(t *testing.T) {
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(onboardConfig(2, 1), botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, true, OrganizationHooks{})

	// Vào thẳng bước chờ menu chọn phái của bộ đồ.
	bot.onboarder.state = onboardGearFaction
	bot.onboarder.stateSince = now

	bot.Handle(dialogPacket("Hành trang yêu cầu 20 ô trống"), now)
	if bot.onboarder.Phase() != "failed" {
		t.Fatalf("bước hiện tại %q, mong đợi failed", bot.onboarder.Phase())
	}
	if countPackets(sender, gsitem.ProtocolSelectUI) != 0 {
		t.Fatal("không được bấm gì vào hộp thoại báo lỗi")
	}
}

// TestOnboardSkipsJoinWhenAlreadyInFaction: chạy lại trên nhân vật đã có phái
// thì bỏ qua bước nhập môn và đi thẳng tới chốt hệ phái.
func TestOnboardSkipsJoinWhenAlreadyInFaction(t *testing.T) {
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(onboardConfig(2, 1), botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, true, OrganizationHooks{})

	bot.Handle(charPacket(0x1000, gsfaction.SexMale, 2, 0, 30), now)
	bot.Handle(bagItemPacket(1, 1, 2,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)
	bot.Tick(now.Add(time.Second))

	if countPackets(sender, gsitem.ProtocolUseItem) != 0 {
		t.Fatal("đã có phái mà vẫn mở túi để nhập môn")
	}
	if countPackets(sender, gsskill.ProtocolC2S) != 1 {
		t.Fatal("phải đi thẳng tới bước chốt hệ phái")
	}
}

// TestOnboardDoesNotRelyOnCurPlayerSyncForFactionChange là bài kiểm chống lại
// đúng cái bug đã suýt lọt: server KHÔNG gửi lại CURPLAYER_SYNC khi nhập môn.
//
// Nếu bot chỉ chờ gói 68 thì nó sẽ hết giờ ở join_verify và không bao giờ tới
// bước nhận đồ. Ở đây chỉ đưa gói 124 và bot phải đi tiếp được.
func TestOnboardDoesNotRelyOnCurPlayerSyncForFactionChange(t *testing.T) {
	const selfNPC = 0x1000
	now := time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(onboardConfig(2, 1), botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, true, OrganizationHooks{})

	// Chỉ có một gói 68 lúc vào game: chưa phái, chưa hệ.
	bot.Handle(charPacket(selfNPC, gsfaction.SexMale, 0, 0, 30), now)
	bot.Handle(bagItemPacket(1, 1, 2,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)

	now = now.Add(time.Second)
	bot.Tick(now)
	bot.Handle(dialogPacket("Khai Mở Chính Thức",
		"<color=cyan>Gia nhập môn phái (12 phái)<color>", "Hiện tại ta chưa muốn"), now)

	names := make([]string, 0, gsfaction.Count)
	for _, item := range gsfaction.All() {
		names = append(names, item.Name)
	}
	bot.Handle(dialogPacket("Chọn môn phái muốn đối thoại?", names...), now)
	bot.Handle(dialogPacket("Chưởng môn", optionJoinConfirm, "Để ta suy nghĩ đã"), now)
	bot.Handle(dialogPacket("Đã là đệ tử phái ta", optionJoinAck), now)

	// KHÔNG có gói 68 mới. Chỉ có s2c_playerfactiondata.
	bot.Handle(factionDataPacket(2, 0, 1), now)
	now = now.Add(time.Second)
	bot.Tick(now)

	if countPackets(sender, gsskill.ProtocolC2S) != 1 {
		t.Fatalf("gửi %d lệnh chốt hệ phái, mong đợi 1 — bot đang chờ nhầm gói xác nhận",
			countPackets(sender, gsskill.ProtocolC2S))
	}
	if bot.onboarder.Phase() != "route_verify" {
		t.Fatalf("bước hiện tại %q, mong đợi route_verify", bot.onboarder.Phase())
	}
}

// TestOnboardLimitsSkillPointSpending: mỗi lần gửi lệnh cộng điểm mà server
// chấp nhận là tiêu một điểm kỹ năng THẬT. Không bao giờ được bơm theo chu kỳ.
func TestOnboardLimitsSkillPointSpending(t *testing.T) {
	now := time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	config := onboardConfig(2, 1)
	config.OnboardRetryDelay = 0
	config.OnboardStepTimeout = time.Hour // để timeout không che mất lỗi
	bot := New(config, botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, true, OrganizationHooks{})

	// Đã có phái, chưa có hệ -> vào thẳng bước chốt hệ phái.
	bot.Handle(charPacket(0x1000, gsfaction.SexMale, 2, 0, 30), now)
	bot.Handle(bagItemPacket(1, 1, 2,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)

	// Server im lặng suốt: bot tick nhiều lần.
	for i := 0; i < 20; i++ {
		now = now.Add(time.Second)
		bot.Tick(now)
	}
	if sent := countPackets(sender, gsskill.ProtocolC2S); sent > maxRouteTries {
		t.Fatalf("gửi %d lệnh cộng điểm kỹ năng, tối đa cho phép %d", sent, maxRouteTries)
	}
}

// TestOnboardTreatsSwitchEndWithoutResultAsFailure: server luôn trả 141 nhưng
// chỉ trả 126 khi thực sự chạy tới hàm đổi chỗ. Thiếu 126 là đã trượt.
func TestOnboardTreatsSwitchEndWithoutResultAsFailure(t *testing.T) {
	now := time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(onboardConfig(2, 1), botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, true, OrganizationHooks{})

	bot.Handle(charPacket(0x1000, gsfaction.SexMale, 0, 0, 30), now)
	bot.Handle(bagItemPacket(1, 0, 0,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)
	bot.Handle(extBagPacket(2, 1, 0), now)

	now = now.Add(time.Second)
	bot.Tick(now)
	if countPackets(sender, gsitem.ProtocolSwitchItem) != 1 {
		t.Fatal("chưa gửi lệnh gắn túi")
	}

	// Chỉ có 141, không có 126.
	bot.Handle(gsprotocol.Packet{
		Protocol: gsitem.ProtocolSwitchEnd,
		Payload:  []byte{gsitem.ProtocolSwitchEnd},
	}, now)

	// Không phải chờ hết thời gian chờ: nhịp kế tiếp đã đi tiếp.
	now = now.Add(time.Second)
	bot.Tick(now)
	if countPackets(sender, gsitem.ProtocolUseItem) != 1 {
		t.Fatal("phải coi 141-không-126 là trượt rồi đi tiếp ngay")
	}
}

// TestOnboardStopsWhenNoSkillPoints: hết điểm kỹ năng thì không chốt được hệ
// phái, và gửi lại bao nhiêu lần cũng vô ích.
func TestOnboardStopsWhenNoSkillPoints(t *testing.T) {
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(onboardConfig(2, 1), botlog.New("test", "onboard", false),
		sender, nil, nil, "onboard", 1, true, OrganizationHooks{})

	bot.Handle(charPacket(0x1000, gsfaction.SexMale, 2, 0, 0), now)
	bot.Handle(bagItemPacket(1, 1, 2,
		NewbieBag.Genre, NewbieBag.Detail, NewbieBag.Particular, NewbieBag.Level), now)
	bot.Tick(now.Add(time.Second))
	bot.Tick(now.Add(2 * time.Second))

	if bot.onboarder.Phase() != "failed" {
		t.Fatalf("bước hiện tại %q, mong đợi failed", bot.onboarder.Phase())
	}
}
