package gsscript

import "fmt"

const (
	botYoulongCommand = "BotYoulongCmd"
	maxYoulongKeyLen  = 160

	// maxYoulongFastRuns là trần SỐ LƯỢT ghi nhận trong MỘT lệnh.
	//
	// Hạn mức thật của server là ServerOpenDay * 50, tức sau vài tuần mở server
	// nó lên tới hàng nghìn. Ghi nghìn lượt trong một lệnh thì mọi thứ hỏng ở
	// giữa đều không chia nhỏ lại được, còn ghi từng lượt một thì tốn đúng bằng
	// số lượt trên cầu nối 8 lệnh/3 giây. Năm mươi là hạn một NGÀY của server —
	// một lệnh gói trọn phần thưởng của một ngày, và phần dư ngày cũ được ghi
	// bằng nhiều lệnh liên tiếp.
	maxYoulongFastRuns = int32(50)

	// maxYoulongQuota chặn trên mọi con số đếm lượt trong biên nhận. Mở server
	// 20 năm cũng chỉ tới 365000.
	maxYoulongQuota = int32(1000000)

	// maxYoulongNoticeLen giới hạn dòng thông báo thế giới. Chuỗi này đi thẳng
	// vào KDialog.NewsMsg nên phải chặn cả độ dài lẫn ký tự điều khiển: một dòng
	// dài vô hạn hoặc có ký tự xuống dòng là một kênh phá giao diện của mọi
	// người chơi đang online.
	maxYoulongNoticeLen = 240

	youlongReceiptSize = 12
)

// Ai được gọi những lệnh này.
//
// c2s_scriptcall đi thẳng vào dispatcher c2s của GameServer, nên bất kỳ client
// nào cũng GỬI được gói này — kể cả người chơi thật dùng client sửa đổi. Cầu
// nối Lua vì thế không tin gói, nó tin DANH TÍNH NGƯỜI GỌI: server tự giải ra
// `me`, rồi Lua đối chiếu me.szName với danh bạ bot (bot_ops_roster.tsv) và
// nhịp tim phiên (bot_ops_online.tsv) — cả hai đều do tiến trình bot ghi ra
// trong thư mục bot-control phía server.
//
// Không có bí mật nào đi trong gói, nên cũng không có gì để nghe lén hay phát
// lại: người chơi thật muốn qua được cửa này thì phải đăng nhập bằng chính tài
// khoản bot, mà khi đó họ đã sở hữu con bot rồi.

// YoulongItemIdentity là bộ bốn số định danh một vật phẩm của server.
type YoulongItemIdentity struct {
	Genre      uint8
	Detail     uint16
	Particular uint16
	Level      uint8
}

func (identity YoulongItemIdentity) Valid() bool {
	return identity.Genre != 0 && identity.Detail != 0 && identity.Particular != 0 && identity.Level != 0
}

func (identity YoulongItemIdentity) String() string {
	return fmt.Sprintf("%d,%d,%d,%d", identity.Genre, identity.Detail,
		identity.Particular, identity.Level)
}

// BuildYoulongInspect hỏi sổ Du Long QUYỀN LỰC của server: đã dùng bao nhiêu
// lượt, hạn mức bao nhiêu, nhân vật có đang ở trong mật thất không. Chỉ đọc.
func BuildYoulongInspect(day string) ([]byte, error) {
	if !validYoulongDay(day) {
		return nil, fmt.Errorf("gsscript: invalid Youlong inspect day")
	}
	return BuildCall(Table(Str(botYoulongCommand), Str("INSPECT"), Str(day)))
}

// BuildYoulongEnter đưa nhân vật vào một phòng mật thất bằng đúng đường của
// hoạt động thật (Youlongmibao.Manager:JoinPlayer).
//
// Bot không đánh NPC trong đó, nhưng vẫn phải đứng trong phòng suốt lượt: một
// nhân vật đứng giữa thôn mà có thông báo thế giới "trong mật thất Du Long nhận
// được…" là thứ người chơi nhận ra ngay.
func BuildYoulongEnter(day string) ([]byte, error) {
	if !validYoulongDay(day) {
		return nil, fmt.Errorf("gsscript: invalid Youlong enter day")
	}
	return BuildCall(Table(Str(botYoulongCommand), Str("ENTER"), Str(day)))
}

// BuildYoulongLeave dọn phòng rồi đưa nhân vật ra điểm thoát chuẩn của hoạt
// động. Gọi được cả khi nhân vật đã ở ngoài — khi đó nó chỉ dọn nốt phần dư.
func BuildYoulongLeave(day string) ([]byte, error) {
	if !validYoulongDay(day) {
		return nil, fmt.Errorf("gsscript: invalid Youlong leave day")
	}
	return BuildCall(Table(Str(botYoulongCommand), Str("LEAVE"), Str(day)))
}

// BuildYoulongFastComplete ghi nhận `runs` lượt Du Long ĐÃ HOÀN TẤT và cấp phần
// thưởng mà Go đã quay.
//
// usedBefore là chốt so-rồi-mới-ghi (compare-and-swap): server chỉ áp dụng khi
// bộ đếm 2106:14 còn đúng bằng con số Go đọc được ở lần INSPECT gần nhất. Nhờ
// vậy lệnh này AN TOÀN khi gửi lại — bản sao thứ hai thấy bộ đếm đã nhích nên
// trả ALREADY_DONE thay vì cộng thưởng lần nữa. Đây là lý do không cần sổ ghi
// TSV nào bên Lua: bộ đếm của chính server là nguồn xác thực duy nhất, và nó
// không bị rách như tệp chung của chín GameServer.
//
// Phần thưởng do Go quay và dòng thông báo do Go soạn; Lua chỉ cấp đúng bộ bốn
// số nhận được và phát đúng dòng chữ nhận được.
func BuildYoulongFastComplete(day, intent string, runs, usedBefore int32,
	reward YoulongItemIdentity, count int32, notice string) ([]byte, error) {

	if !validYoulongDay(day) || !validYoulongKey(intent) {
		return nil, fmt.Errorf("gsscript: invalid Youlong fast-complete identity")
	}
	if runs < 1 || runs > maxYoulongFastRuns {
		return nil, fmt.Errorf("gsscript: invalid Youlong run count %d", runs)
	}
	if usedBefore < 0 || usedBefore > maxYoulongQuota {
		return nil, fmt.Errorf("gsscript: invalid Youlong used-before %d", usedBefore)
	}
	if !reward.Valid() || count < 1 || count > 20000 {
		return nil, fmt.Errorf("gsscript: invalid Youlong reward payload")
	}
	if !validYoulongNotice(notice) {
		return nil, fmt.Errorf("gsscript: invalid Youlong notice")
	}
	return BuildCall(Table(Str(botYoulongCommand), Str("FAST"), Str(day), Str(intent),
		Int(runs), Int(usedBefore), Int(int32(reward.Genre)), Int(int32(reward.Detail)),
		Int(int32(reward.Particular)), Int(int32(reward.Level)), Int(count), Str(notice)))
}

// YoulongReceipt là câu trả lời của server cho mọi lệnh Du Long.
type YoulongReceipt struct {
	Action     string
	Intent     string
	Status     string
	Day        string
	Runs       int32 // số lượt lệnh này vừa ghi nhận; chỉ FAST khác 0
	UsedBefore int32
	UsedAfter  int32
	Limit      int32
	Granted    int32
	Inside     bool // nhân vật có đang đứng trong mật thất không
	Detail     string
}

// Remaining là số lượt còn lại theo sổ của server sau lệnh này.
func (receipt YoulongReceipt) Remaining() int32 {
	remaining := receipt.Limit - receipt.UsedAfter
	if remaining < 0 {
		return 0
	}
	return remaining
}

// ParseYoulongReceipt đọc biên nhận BotYoulong:Receipt. Trả về ok=false khi
// callback không phải của Du Long, để bộ điều phối chuyển tiếp cho chủ khác.
func ParseYoulongReceipt(event CallbackEvent) (YoulongReceipt, bool, error) {
	if event.callback.Name != "BotYoulong:Receipt" {
		return YoulongReceipt{}, false, nil
	}
	args := event.callback.Args
	if len(args) != youlongReceiptSize {
		return YoulongReceipt{}, true,
			fmt.Errorf("gsscript: Youlong receipt has %d fields", len(args))
	}
	var receipt YoulongReceipt
	var ok bool
	if receipt.Action, ok = callbackString(args, 0); !ok || !validYoulongReceiptAction(receipt.Action) {
		return YoulongReceipt{}, true, fmt.Errorf("gsscript: invalid Youlong receipt action")
	}
	if receipt.Intent, ok = callbackString(args, 1); !ok {
		return YoulongReceipt{}, true, fmt.Errorf("gsscript: invalid Youlong receipt intent")
	}
	if receipt.Status, ok = callbackString(args, 2); !ok || !validYoulongReceiptStatus(receipt.Status) {
		return YoulongReceipt{}, true, fmt.Errorf("gsscript: invalid Youlong receipt status")
	}
	if receipt.Day, ok = callbackString(args, 3); !ok || !validYoulongDay(receipt.Day) {
		return YoulongReceipt{}, true, fmt.Errorf("gsscript: invalid Youlong receipt day")
	}
	integers := []struct {
		index int
		value *int32
	}{
		{4, &receipt.Runs}, {5, &receipt.UsedBefore}, {6, &receipt.UsedAfter},
		{7, &receipt.Limit}, {8, &receipt.Granted},
	}
	for _, target := range integers {
		value, valid := callbackInt(args, target.index)
		if !valid || value < 0 || value > maxYoulongQuota {
			return YoulongReceipt{}, true,
				fmt.Errorf("gsscript: invalid Youlong receipt integer %d", target.index)
		}
		*target.value = value
	}
	if receipt.UsedAfter < receipt.UsedBefore || receipt.Runs > maxYoulongFastRuns {
		return YoulongReceipt{}, true, fmt.Errorf("gsscript: Youlong receipt range check failed")
	}
	inside, valid := callbackInt(args, 9)
	if !valid || inside < 0 || inside > 1 {
		return YoulongReceipt{}, true, fmt.Errorf("gsscript: invalid Youlong inside flag")
	}
	receipt.Inside = inside == 1
	if receipt.Detail, ok = callbackString(args, 10); !ok {
		return YoulongReceipt{}, true, fmt.Errorf("gsscript: invalid Youlong receipt detail")
	}
	if receipt.Action == "FAST" && !validYoulongKey(receipt.Intent) {
		// Authorization and day-boundary guards run before Lua reads the FAST
		// payload, so those replies intentionally carry no intent identity.
		controlReply := receipt.Intent == "" && (receipt.Status == "UNAUTHORIZED" ||
			receipt.Status == "REJECTED" && receipt.Detail == "server_day_mismatch")
		if !controlReply {
			return YoulongReceipt{}, true, fmt.Errorf("gsscript: invalid Youlong receipt intent")
		}
	}
	// Ô cuối là dấu thời gian của server, chỉ dùng để đọc log.
	if _, valid := callbackInt(args, 11); !valid {
		return YoulongReceipt{}, true, fmt.Errorf("gsscript: invalid Youlong receipt timestamp")
	}
	return receipt, true, nil
}

func callbackString(args []Value, index int) (string, bool) {
	if index < 0 || index >= len(args) || args[index].Kind != KindString {
		return "", false
	}
	return args[index].Str, true
}

func callbackInt(args []Value, index int) (int32, bool) {
	if index < 0 || index >= len(args) {
		return 0, false
	}
	return valueAsInt32(args[index])
}

func validYoulongDay(value string) bool {
	if len(value) != 8 {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}
	return true
}

func validYoulongKey(value string) bool {
	if value == "" || len(value) > maxYoulongKeyLen {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == ':' || character == '-' ||
			character == '_' || character == '.' {
			continue
		}
		return false
	}
	return true
}

func validYoulongNotice(value string) bool {
	if value == "" {
		return true
	}
	if len(value) > maxYoulongNoticeLen {
		return false
	}
	for index := 0; index < len(value); index++ {
		// Chặn mọi ký tự điều khiển, kể cả NUL và xuống dòng. Ký tự tiếng Việt
		// là UTF-8 nhiều byte, tất cả đều >= 0x80 nên không dính bộ lọc này.
		if value[index] < 0x20 || value[index] == 0x7f {
			return false
		}
	}
	return true
}

func validYoulongReceiptAction(value string) bool {
	switch value {
	case "INSPECT", "ENTER", "FAST", "LEAVE":
		return true
	default:
		return false
	}
}

func validYoulongReceiptStatus(value string) bool {
	switch value {
	case "OK", "ALREADY_DONE", "EXHAUSTED", "REJECTED", "UNAUTHORIZED":
		return true
	default:
		return false
	}
}
