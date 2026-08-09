// Package grantqueue xin GameServer cấp vật phẩm cho nhân vật bot.
//
// KÊNH MỘT CHIỀU, KHÔNG QUA GIAO THỨC GAME.
//
// Yêu cầu được ghi thành FILE trong thư mục bot-control trên máy server; một
// script Lua phía GameServer đọc file đó rồi gọi AddItem. Không có gói tin nào
// từ client tham gia vào việc này, nên người chơi thật KHÔNG có cách nào kích
// hoạt được — họ không ghi được vào thư mục của server.
//
// Tiến trình Go là NGƯỜI GHI DUY NHẤT của file yêu cầu: chỉ nó append và chỉ nó
// dọn file. Phía Lua chỉ đọc. Nhờ vậy không có tranh chấp ghi giữa nhiều bên.
//
// Ba lớp bảo vệ, kể cả khi kênh này bị lạm dụng:
//   - Lua chỉ cấp các vật phẩm nằm trong danh sách trắng của nó.
//   - Lua chỉ cấp cho nhân vật có tên trong file danh bạ bot do Go ghi ra.
//   - Số lượng mỗi lần và nhịp xin đều bị chặn ở cả hai phía.
package grantqueue

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Tên các file trong thư mục bot-control. Đặt tên khác hẳn hàng đợi lệnh
// (commands_gs_*.tsv) vì hai kênh chạy ngược chiều nhau.
const (
	requestFileName = "grants.tsv"     // Go ghi, Lua đọc
	rosterFileName  = "bot_roster.tsv" // Go ghi, Lua đọc để biết đâu là bot
	doneFileName    = "grants_done.tsv"

	// MaxCountPerRequest chặn số lượng mỗi lần xin. Phía Lua chặn lần nữa;
	// đây chỉ là lớp đầu tiên.
	MaxCountPerRequest = 5
)

// Hai mốc bạc DUY NHẤT được phép xin, khớp hằng số của server:
// CREATE_KIN_MONEY ($GS\script\kin\kindef.lua:33) và CREATE_TONG_MONEY
// ($GS\script\tong\tongdef.lua:16).
//
// Là danh sách trắng chứ không phải khoảng giá trị, và phía Lua kiểm lại y hệt:
// một kênh cấp tiền theo số tuỳ ý là thứ không nên tồn tại, kể cả khi chỉ bot
// mới ghi được vào file.
const (
	CashCreateKin  uint64 = 500000
	CashCreateTong uint64 = 3000000
)

// allowedCashTargets là bảng tra của hai mốc trên.
var allowedCashTargets = map[uint64]struct{}{
	CashCreateKin:  {},
	CashCreateTong: {},
}

// Template nhận dạng một loại vật phẩm theo bốn trường phân loại của game.
type Template struct {
	Genre      int
	Detail     int
	Particular int
	Level      int
}

// String trả về dạng chuỗi gọn để ghi log.
func (t Template) String() string {
	return fmt.Sprintf("%d/%d/%d/%d", t.Genre, t.Detail, t.Particular, t.Level)
}

// Queue là kênh gửi yêu cầu cấp tài nguyên tới GameServer.
type Queue struct {
	directory string
	// bootID phân biệt các lần chạy của tiến trình trong id yêu cầu.
	bootID string

	mu            sync.Mutex
	sequence      int64
	online        map[string]time.Time
	lastHeartbeat time.Time
}

// Open mở kênh trên thư mục bot-control đã có sẵn.
func Open(directory string) (*Queue, error) {
	info, err := os.Stat(directory)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s không phải thư mục", directory)
	}
	var boot [6]byte
	if _, err := rand.Read(boot[:]); err != nil {
		return nil, fmt.Errorf("sinh boot id: %w", err)
	}
	return &Queue{
		directory: directory,
		bootID:    hex.EncodeToString(boot[:]),
		online:    make(map[string]time.Time),
	}, nil
}

// PublishRoster ghi danh bạ nhân vật bot ra đĩa.
//
// Script Lua chỉ cấp vật phẩm cho tên có trong danh bạ này. Nhờ vậy một dòng
// yêu cầu sai hoặc cũ cũng không thể cấp đồ cho người chơi thật.
func (q *Queue) PublishRoster(roles []string) error {
	var builder strings.Builder
	builder.WriteString("RoleName\n")
	for _, role := range roles {
		role = strings.TrimSpace(role)
		if role == "" || strings.ContainsAny(role, "\t\r\n") {
			continue
		}
		builder.WriteString(role)
		builder.WriteByte('\n')
	}
	return writeFileAtomic(filepath.Join(q.directory, rosterFileName), builder.String())
}

// RequestItem xin cấp một vật phẩm cho nhân vật bot.
//
// Định dạng dòng (10 cột, phân tách bằng tab):
//
//	v2  requestID  roleName  ITEM  genre  detail  particular  level  count  issuedAtUnix
//
// Dòng `v1` cũ (9 cột, không có từ khoá ITEM) vẫn được script Lua hiểu để bản
// script cũ và bản mới cùng chạy được trong lúc nâng cấp.
func (q *Queue) RequestItem(role string, template Template, count int, now time.Time) (string, error) {
	return q.requestItemWithID("", role, template, count, now)
}

// RequestItemWithID lets a trusted local relay keep one request identity
// across an ambiguous IPC retry.
func (q *Queue) RequestItemWithID(requestID, role string, template Template, count int, now time.Time) (string, error) {
	return q.requestItemWithID(requestID, role, template, count, now)
}

func (q *Queue) requestItemWithID(requestID, role string, template Template, count int, now time.Time) (string, error) {
	if err := validateRole(role); err != nil {
		return "", err
	}
	if count < 1 || count > MaxCountPerRequest {
		return "", fmt.Errorf("số lượng phải trong khoảng 1..%d", MaxCountPerRequest)
	}

	if requestID != "" && !validRequestID(requestID) {
		return "", fmt.Errorf("request id is invalid")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if requestID == "" {
		requestID = q.nextRequestIDLocked(role, now)
	}
	line := fmt.Sprintf("v2\t%s\t%s\tITEM\t%d\t%d\t%d\t%d\t%d\t%d\n",
		requestID, strings.TrimSpace(role),
		template.Genre, template.Detail, template.Particular, template.Level,
		count, now.Unix())
	if err := q.appendLocked(line); err != nil {
		return "", err
	}
	return requestID, nil
}

// RequestCash xin nâng số bạc thường của nhân vật lên một MỐC TUYỆT ĐỐI.
//
// Cố tình không có API "cộng thêm N bạc": mốc tuyệt đối làm cho yêu cầu trở
// thành idempotent một cách tự nhiên. Nếu file bị đọc hai lần, hoặc bot gửi lại
// sau khi mất kết nối, phía Lua tính delta = max(0, target - hiện có) nên lần
// thứ hai cộng 0 thay vì cộng thêm một lần nữa.
//
// target phải là một trong hai mốc CashCreateKin / CashCreateTong.
func (q *Queue) RequestCash(role string, target uint64, now time.Time) (string, error) {
	return q.requestCashWithID("", role, target, now)
}

// RequestCashWithID is the idempotent relay form of RequestCash.
func (q *Queue) RequestCashWithID(requestID, role string, target uint64, now time.Time) (string, error) {
	return q.requestCashWithID(requestID, role, target, now)
}

func (q *Queue) requestCashWithID(requestID, role string, target uint64, now time.Time) (string, error) {
	if err := validateRole(role); err != nil {
		return "", err
	}
	if _, allowed := allowedCashTargets[target]; !allowed {
		return "", fmt.Errorf("mốc bạc %d không nằm trong danh sách cho phép", target)
	}

	if requestID != "" && !validRequestID(requestID) {
		return "", fmt.Errorf("request id is invalid")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if requestID == "" {
		requestID = q.nextRequestIDLocked(role, now)
	}
	line := fmt.Sprintf("v2\t%s\t%s\tCASH\t%d\t%d\n",
		requestID, strings.TrimSpace(role), target, now.Unix())
	if err := q.appendLocked(line); err != nil {
		return "", err
	}
	return requestID, nil
}

// nextRequestIDLocked sinh một id yêu cầu duy nhất. Người gọi phải giữ khoá.
//
// Gồm cả bootID: chỉ dùng thời điểm + số đếm thì sau khi tiến trình khởi động
// lại trong cùng một giây, id có thể trùng với một yêu cầu cũ mà phía Lua đã
// ghi vào danh sách đã xử lý, và yêu cầu mới sẽ bị bỏ qua im lặng.
func (q *Queue) nextRequestIDLocked(role string, now time.Time) string {
	q.sequence++
	return fmt.Sprintf("%s-%d-%s-%d", q.bootID, now.Unix(), sanitize(role), q.sequence)
}

// appendLocked ghi thêm một dòng vào file yêu cầu. Người gọi phải giữ khoá.
func (q *Queue) appendLocked(line string) error {
	file, err := os.OpenFile(filepath.Join(q.directory, requestFileName),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(line); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func validateRole(role string) error {
	role = strings.TrimSpace(role)
	if role == "" || strings.ContainsAny(role, "\t\r\n") {
		return fmt.Errorf("tên nhân vật không hợp lệ")
	}
	return nil
}

func validRequestID(value string) bool {
	if len(value) < 1 || len(value) > 128 {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || strings.ContainsRune("._:-", rune(character)) {
			continue
		}
		return false
	}
	return true
}

// Completed cho biết một yêu cầu đã được GameServer xử lý hay chưa, bằng cách
// tra file done mà phía Lua ghi thêm vào.
//
// Bot KHÔNG bắt buộc phải chờ tín hiệu này: cách xác nhận đáng tin nhất vẫn là
// thấy vật phẩm xuất hiện trong túi qua gói đồng bộ của game. Hàm này chỉ để
// ghi log và dọn file.
func (q *Queue) Completed(requestID string) bool {
	raw, err := os.ReadFile(filepath.Join(q.directory, doneFileName))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) > 0 && strings.TrimSpace(fields[0]) == requestID {
			return true
		}
	}
	return false
}

// Cleanup xoá sạch file yêu cầu. Chỉ gọi khi không còn yêu cầu nào đang chờ,
// vì Go là người ghi duy nhất nên việc dọn cũng là của Go.
func (q *Queue) Cleanup() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	return writeFileAtomic(filepath.Join(q.directory, requestFileName), "")
}

// Directory trả về thư mục kênh đang dùng, phục vụ ghi log.
func (q *Queue) Directory() string {
	return q.directory
}

// writeFileAtomic ghi file qua file tạm rồi đổi tên, để phía Lua không bao giờ
// đọc phải nội dung ghi dở.
func writeFileAtomic(path, content string) error {
	temporary := path + ".tmp"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(content); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

// sanitize bỏ các ký tự có thể phá cấu trúc TSV khỏi một chuỗi dùng làm id.
func sanitize(value string) string {
	var builder strings.Builder
	for _, char := range value {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
			builder.WriteRune(char)
		default:
			builder.WriteByte('_')
		}
	}
	return builder.String()
}

// heartbeatFileName là file Go làm mới liên tục để chứng minh phiên game của
// bot đang sống.
const heartbeatFileName = "bot_online.tsv"

// heartbeatInterval là nhịp ghi lại file nhịp tim. Ghi thưa hơn nhịp Lua kiểm
// tra để không đụng đĩa liên tục.
const heartbeatInterval = 5 * time.Second

// MarkOnline báo rằng tiến trình Go đang giữ một phiên game sống cho nhân vật này.
//
// ĐÂY LÀ CHỐT BẢO MẬT QUAN TRỌNG NHẤT của kênh cấp vật phẩm.
//
// Kiểm tra theo TÊN NHÂN VẬT là chưa đủ: nếu một người thật đăng nhập vào chính
// tài khoản của bot, họ điều khiển đúng nhân vật có tên trong danh bạ, và phía
// Lua không phân biệt được. Nhịp tim đóng lỗ đó, vì nó chỉ được ghi khi CHÍNH
// tiến trình Go đang giữ phiên game: một tài khoản chỉ đăng nhập được một lần,
// nên người thật vào nghĩa là bot đã bị đẩy ra và nhịp tim tắt trong vài giây.
//
// Phía Lua chỉ cấp đồ khi nhịp tim của nhân vật còn tươi.
func (q *Queue) MarkOnline(role string, now time.Time) {
	role = strings.TrimSpace(role)
	if role == "" {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.online == nil {
		q.online = make(map[string]time.Time)
	}
	q.online[role] = now
	if now.Sub(q.lastHeartbeat) < heartbeatInterval {
		return
	}
	q.lastHeartbeat = now
	q.flushHeartbeatLocked(now)
}

// MarkOffline xoá nhịp tim của một nhân vật ngay khi phiên game kết thúc, để
// khoảng thời gian "còn tươi nhưng thật ra đã thoát" ngắn nhất có thể.
func (q *Queue) MarkOffline(role string, now time.Time) {
	q.MarkOfflineBatch([]string{role}, now)
}

// MarkOfflineBatch collapses a mass disconnect into one heartbeat rewrite.
func (q *Queue) MarkOfflineBatch(roles []string, now time.Time) {
	if len(roles) == 0 {
		return
	}
	valid := make([]string, 0, len(roles))
	for _, role := range roles {
		role = strings.TrimSpace(role)
		if role != "" {
			valid = append(valid, role)
		}
	}
	if len(valid) == 0 {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, role := range valid {
		delete(q.online, role)
	}
	q.lastHeartbeat = now
	q.flushHeartbeatLocked(now)
}

// flushHeartbeatLocked ghi file nhịp tim. Người gọi phải đang giữ khoá.
func (q *Queue) flushHeartbeatLocked(now time.Time) {
	var builder strings.Builder
	builder.WriteString("RoleName\tUnixTime\n")
	for role, seen := range q.online {
		// Bỏ qua bản ghi đã quá cũ: phiên đó chắc chắn đã chết.
		if now.Sub(seen) > 2*heartbeatInterval {
			continue
		}
		fmt.Fprintf(&builder, "%s\t%d\n", role, seen.Unix())
	}
	_ = writeFileAtomic(filepath.Join(q.directory, heartbeatFileName), builder.String())
}
