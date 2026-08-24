package gsscript

// Chúc Phúc dùng ĐÚNG hai lệnh c2s có sẵn của client, không thêm cầu nối nào.
//
// Cả cơ chế nằm trọn trong script\task\help\playerpray.lua: PlayerPrayCmd thêm
// một chữ ngũ hành vào chuỗi đang ghép, và khi chuỗi khớp một dòng của
// setting\task\help\playerpray.txt thì server tự trừ lượt (DecPrayCount), tự
// đặt cờ có thưởng, tự phát thông báo. ApplyGetPrayAward lĩnh phần thưởng đó.
//
// Vì sao KHÔNG viết bảng thưởng phía bot: bảng đã có sẵn và server là bên duy
// nhất được quyền quay nó. Bot chỉ bấm đúng hai nút mà người chơi bấm, nên tỷ
// lệ, danh hiệu, buff và thông báo đều giống hệt một lượt chúc phúc thật.
//
// playerpray.lua đặt MAX_INTERVAL = 1 giây giữa hai lệnh; gửi dày hơn thì server
// im lặng bỏ qua. Bên gọi phải tự giãn nhịp.
const (
	commandPlayerPray          = "PlayerPrayCmd"
	commandGetPrayAward        = "ApplyGetPrayAward"
	PrayTaskGroup       uint16 = 2049
)

// Chỉ số biến nhiệm vụ trong nhóm 2049, chép từ playerpray.lua.
const (
	PrayTaskUsedCount     uint16 = 2 // TSK_PRAYCOUNT: số lượt hệ thống đã tiêu
	PrayTaskAwardPending  uint16 = 3 // TSK_INDIRAWARDFLAG: đang có thưởng chờ lĩnh
	PrayTaskExtraCount    uint16 = 4 // TSK_EXPRAYCOUNT: lượt cộng thêm từ lệnh bài
	PrayTaskTodayUsed     uint16 = 5 // TSK_TODAYUSEDCOUNT: tổng lượt đã chúc phúc
	PrayTaskTokenUsedTime uint16 = 6 // TSK_USEDPRAYITEMFLAG: lần cuối dùng lệnh bài
	PrayTaskGiveCount     uint16 = 7 // TSK_GIVECOUNT: lượt miễn phí cộng thêm, server đặt lúc đăng nhập
)

// PrayTaskKey ghép nhóm và chỉ số thành khoá của gstask.Tracker.
func PrayTaskKey(index uint16) uint32 {
	return uint32(PrayTaskGroup)<<16 | uint32(index)
}

// BuildPrayRoll gieo thêm một chữ ngũ hành vào chuỗi đang ghép.
func BuildPrayRoll() ([]byte, error) {
	return BuildCall(Table(Str(commandPlayerPray)))
}

// BuildPrayClaim lĩnh phần thưởng của chuỗi vừa khớp.
func BuildPrayClaim() ([]byte, error) {
	return BuildCall(Table(Str(commandGetPrayAward)))
}
