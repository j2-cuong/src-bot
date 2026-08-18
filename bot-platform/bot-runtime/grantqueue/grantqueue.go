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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Tên các file trong thư mục bot-control. Đặt tên khác hẳn hàng đợi lệnh
// (commands_gs_*.tsv) vì hai kênh chạy ngược chiều nhau.
const (
	requestFileName              = "grants.tsv"     // Go ghi, Lua đọc
	rosterFileName               = "bot_roster.tsv" // Go ghi, Lua đọc để biết đâu là bot
	doneFileName                 = "grants_done.tsv"
	mantleReceiptRefreshInterval = 250 * time.Millisecond
	mantleReceiptTailProbeBytes  = int64(4096)

	// requestColumnCount là SỐ CỘT CỐ ĐỊNH của mọi dòng trong grants.tsv.
	//
	// Đây không phải chuyện thẩm mỹ, nó là điều kiện để phía Lua ĐỌC ĐƯỢC dòng.
	// KLib.LoadTabFile dựng bảng theo mô hình "hàng 1 là hàng nhãn cột":
	// LuaLoadTabFile lấy nWidth = tabFile.GetWidth() MỘT LẦN rồi đẩy đúng nWidth
	// ô cho MỌI hàng (old_src/gameworld/jxex_lib/klibscript.cpp:480), còn
	// KTabFile::FindColumn tra nhãn trong hàng 1 (base/include/engine/ktabfile.h).
	// Hàng nào dài hơn bề rộng đó thì phần đuôi bị cắt.
	//
	// Hậu quả đã đo trên log phase13 (18/08/2026, 20:15–20:30): dòng ĐẦU TIÊN của
	// grants.tsv là một dòng v2 ITEM 10 cột, nên bề rộng chốt ở 10 và MỌI dòng v3
	// MANTLE (11 cột) mất cột băm. ParseRowMeta của bot_item_grant.lua đòi
	// #tbRow == 11 nên nó trả nil, và dòng đó thành vô hình: không được cấp, cũng
	// không có biên nhận nào — kể cả STALE_EPOCH. Đếm được 510 dòng MANTLE nằm
	// lại trong grants.tsv và 0 biên nhận v3 trong grants_done.tsv, đi cùng 427
	// lần BOT_MANTLE_TERMINAL status=GRANT_RECEIPT_TIMEOUT. Mỗi lần là trung bình
	// 129 giây nhân vật đứng chết ở Tiền Trang mà vẫn GIỮ làn vật phẩm
	// (MantleController gọi arbiter.Acquire suốt lượt), tức không cường hoá,
	// không chế đồ, không mặc đồ: 55.302 giây-nhân-vật trên tổng khoảng 138.600.
	//
	// Vì lỗi phụ thuộc dòng NÀO tình cờ được ghi trước, nó biểu hiện khác nhau
	// giữa các phiên. Cách chữa dứt điểm là làm bề rộng KHÔNG phụ thuộc thứ tự:
	// một hàng nhãn cố định ở đầu file và mọi dòng đệm đủ số cột.
	requestColumnCount = 11
	// requestHeaderLine là hàng nhãn — đúng requestColumnCount cột. Phía Lua bỏ
	// qua nó vì cột đầu không phải "v1"/"v2"/"v3".
	requestHeaderLine = "Version\tRequestId\tRoleId\tRoleName\tGeneration\t" +
		"ExpectedGs\tKind\tRunId\tEpoch\tIssuedAt\tPayloadSha256"
	// requestLedgerMaxAge là tuổi mà một dòng yêu cầu chắc chắn đã chết ở CẢ HAI
	// phía: Lua bỏ qua từ nMaxAgeSeconds = 300 giây, còn phía Go hết hạn chờ biên
	// nhận ở AdminRequestWait = 120 giây. Dọn ở mốc gấp đôi để không bao giờ cắt
	// mất một dòng còn có thể được phục vụ.
	requestLedgerMaxAge = 10 * time.Minute

	// MaxCountPerRequest chặn số lượng mỗi lần xin. Phía Lua chặn lần nữa;
	// đây chỉ là lớp đầu tiên.
	MaxCountPerRequest = 5

	MantleGenre         = 1
	MantleDetail        = 17
	MantleEquipSlot     = 15
	MantleTimeoutPolicy = 43200
)

const (
	MantleStatusOK                   = "OK"
	MantleStatusOKEquipped           = "OK_EQUIPPED"
	MantleStatusAlreadyEquipped      = "ALREADY_EQUIPPED"
	MantleStatusAlreadyOwned         = "ALREADY_OWNED"
	MantleStatusAlreadyOwnedEquipped = "ALREADY_OWNED_EQUIPPED"
	MantleStatusGrantedWaitingSync   = "GRANTED_WAITING_SYNC"
	MantleStatusNoHonorLevel         = "NO_HONOR_LEVEL"
	MantleStatusNoSeries             = "NO_SERIES"
	MantleStatusInvalidSex           = "INVALID_SEX"
	MantleStatusCatalogMissing       = "CATALOG_MAPPING_MISSING"
	MantleStatusNotAtMoneyBank       = "NOT_AT_MONEY_BANK"
	MantleStatusBagFull              = "BAG_FULL"
	MantleStatusStaleEpoch           = "STALE_EPOCH"
	MantleStatusSessionChanged       = "SESSION_CHANGED"
	MantleStatusRequestIDCollision   = "REQUEST_ID_COLLISION"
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

// MantleRequest carries only identity and epoch fencing. The GameServer must
// derive series, sex, wealth rank, and the concrete item tuple authoritatively.
type MantleRequest struct {
	RoleID            uint32
	RoleName          string
	SessionGeneration uint64
	// ExpectedGS is zero when any GameServer may accept the online role. It must
	// never be populated from the source GS that emitted the Admin command.
	ExpectedGS  int
	RunID       string
	LadderEpoch uint64
}

// SessionPresence is the authoritative online fence published for MANTLE.
// GSID may be zero when the client runtime cannot map its network endpoint to a
// server id; the local Lua consumer then uses GetServerId while still fencing
// RoleID and SessionGeneration.
type SessionPresence struct {
	RoleName          string
	RoleID            uint32
	SessionGeneration uint64
	GSID              int
}

// MantleReceipt is the authoritative v3 result written by GameServer. ItemDWID
// is the immutable item identity used for the later inventory/equip fence.
type MantleReceipt struct {
	RequestID         string
	RoleID            uint32
	SessionGeneration uint64
	GSID              int
	RunID             string
	LadderEpoch       uint64
	Status            string
	Template          Template
	Bound             bool
	TimeoutPolicy     int64
	ItemDWID          uint32
	PayloadSHA256     string
	AppliedAtUnix     int64
	Message           string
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
	online        map[string]sessionPresence
	lastHeartbeat time.Time

	mantleReceiptCheckedAt time.Time
	mantleReceiptSize      int64
	mantleReceiptModTime   time.Time
	mantleReceiptLoaded    bool
	mantleReceiptLineCount int
	mantleReceiptTailStart int64
	mantleReceiptTailHash  [sha256.Size]byte
	mantleReceipts         map[string]MantleReceipt
	mantleReceiptErrors    map[string]error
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
	queue := &Queue{
		directory:           directory,
		bootID:              hex.EncodeToString(boot[:]),
		online:              make(map[string]sessionPresence),
		mantleReceipts:      make(map[string]MantleReceipt),
		mantleReceiptErrors: make(map[string]error),
	}
	if err := queue.normalizeRequestLedger(time.Now()); err != nil {
		return nil, fmt.Errorf("chuẩn hoá %s: %w", requestFileName, err)
	}
	return queue, nil
}

// normalizeRequestLedger viết lại grants.tsv thành ĐÚNG MỘT bề rộng.
//
// Chạy một lần lúc mở kênh, tức trước khi phiên này ghi bất kỳ yêu cầu nào. An
// toàn vì tiến trình Go là NGƯỜI GHI DUY NHẤT của file (xem chú thích đầu gói):
// không có ai append song song trong lúc đổi tên.
//
// Ba việc trong một lượt, cùng một lý do — làm hàng 1 luôn là hàng nhãn 11 cột
// và giữ sổ ngắn:
//
//  1. Chèn hàng nhãn nếu file cũ chưa có. Không có nó thì bề rộng do dòng dữ
//     liệu đầu tiên tình cờ được ghi quyết định — đúng lỗi đã đo được.
//  2. Đệm mọi dòng cũ cho đủ requestColumnCount cột.
//  3. Bỏ dòng đã chết hẳn: quá requestLedgerMaxAge, hoặc đã có biên nhận trong
//     grants_done.tsv. Không dọn thì sổ chỉ dài thêm, mà mỗi lần
//     KLib.LoadTabFile là một lần đọc lại TOÀN BỘ tệp trên MỖI GameServer, ba
//     giây một lần.
func (q *Queue) normalizeRequestLedger(now time.Time) error {
	path := filepath.Join(q.directory, requestFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return writeFileAtomic(path, requestHeaderLine+"\n")
		}
		return err
	}
	terminal := q.terminalRequestIDs()
	var builder strings.Builder
	builder.WriteString(requestHeaderLine)
	builder.WriteByte('\n')
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		version := strings.TrimSpace(fields[0])
		if version != "v1" && version != "v2" && version != "v3" {
			// Hàng nhãn cũ hoặc dòng rác: bỏ, hàng nhãn mới đã ghi ở trên.
			continue
		}
		if len(fields) < 2 {
			continue
		}
		requestID := strings.TrimSpace(fields[1])
		if requestID == "" || terminal[requestID] {
			continue
		}
		if issued, ok := requestIssuedAt(version, fields); ok &&
			now.Sub(issued) > requestLedgerMaxAge {
			continue
		}
		builder.WriteString(padRequestLine(line))
		builder.WriteByte('\n')
	}
	return writeFileAtomic(path, builder.String())
}

// terminalRequestIDs đọc grants_done.tsv thành tập id đã có biên nhận. Lỗi đọc
// trả về tập rỗng: giữ lại một dòng thừa an toàn hơn bỏ mất một dòng còn sống.
func (q *Queue) terminalRequestIDs() map[string]bool {
	terminal := make(map[string]bool)
	raw, err := os.ReadFile(filepath.Join(q.directory, doneFileName))
	if err != nil {
		return terminal
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Split(line, "\t")
		// v2 đặt id ở cột 1, v3 đặt ở cột 2 — xem AppendDone / AppendMantleDone.
		id := strings.TrimSpace(fields[0])
		if id == "v3" && len(fields) > 1 {
			id = strings.TrimSpace(fields[1])
		}
		if id != "" {
			terminal[id] = true
		}
	}
	return terminal
}

// requestIssuedAt lấy mốc phát hành của một dòng yêu cầu, theo đúng vị trí cột
// mà mỗi phiên bản dùng (giống ParseRowMeta bên bot_item_grant.lua).
func requestIssuedAt(version string, fields []string) (time.Time, bool) {
	column := 0
	switch {
	case version == "v1" && len(fields) >= 9:
		column = 9
	case version == "v2" && len(fields) >= 10 && strings.TrimSpace(fields[3]) == "ITEM":
		column = 10
	case version == "v2" && len(fields) >= 6 && strings.TrimSpace(fields[3]) == "CASH":
		column = 6
	case version == "v3" && len(fields) >= 10:
		column = 10
	}
	if column == 0 {
		return time.Time{}, false
	}
	seconds, err := strconv.ParseInt(strings.TrimSpace(fields[column-1]), 10, 64)
	if err != nil || seconds <= 0 {
		return time.Time{}, false
	}
	return time.Unix(seconds, 0), true
}

// padRequestLine đệm một dòng cho đủ requestColumnCount cột. Chỉ THÊM ô rỗng ở
// đuôi, không bao giờ đụng vào ô đã có: chữ ký SHA-256 của yêu cầu phi phong
// tính trên phần thân, nên phần thân phải nguyên vẹn từng byte.
func padRequestLine(line string) string {
	line = strings.TrimRight(line, "\r\n")
	missing := requestColumnCount - strings.Count(line, "\t") - 1
	if missing <= 0 {
		return line
	}
	return line + strings.Repeat("\t", missing)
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

// RequestMantle emits the v3 semantic request used by the Admin mantle run.
func (q *Queue) RequestMantle(request MantleRequest, now time.Time) (string, string, error) {
	return q.requestMantleWithID("", request, now)
}

// RequestMantleWithID keeps one identity across ambiguous shard-bridge retries.
func (q *Queue) RequestMantleWithID(requestID string, request MantleRequest, now time.Time) (string, string, error) {
	return q.requestMantleWithID(requestID, request, now)
}

func (q *Queue) requestMantleWithID(requestID string, request MantleRequest, now time.Time) (string, string, error) {
	request.RoleName = strings.TrimSpace(request.RoleName)
	request.RunID = strings.TrimSpace(request.RunID)
	if err := validateRole(request.RoleName); err != nil {
		return "", "", err
	}
	if request.RoleID == 0 {
		return "", "", fmt.Errorf("role id must be positive")
	}
	if request.SessionGeneration == 0 {
		return "", "", fmt.Errorf("session generation must be positive")
	}
	if request.ExpectedGS < 0 {
		return "", "", fmt.Errorf("expected GS must be zero or positive")
	}
	if !validRequestID(request.RunID) {
		return "", "", fmt.Errorf("run id is invalid")
	}
	if request.LadderEpoch == 0 {
		return "", "", fmt.Errorf("ladder epoch must be positive")
	}
	if now.IsZero() {
		return "", "", fmt.Errorf("issued-at time is required")
	}
	if requestID != "" && !validRequestID(requestID) {
		return "", "", fmt.Errorf("request id is invalid")
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	if requestID == "" {
		requestID = q.nextRequestIDLocked(request.RoleName, now)
	}
	// Publish the exact session fence before making the semantic request
	// visible to Lua. A newly connected proxy shard may not have reached its
	// periodic presence flush yet; appending first would produce a false
	// SESSION_CHANGED terminal for an otherwise valid bot session.
	if q.online == nil {
		q.online = make(map[string]sessionPresence)
	}
	presenceGS := request.ExpectedGS
	if previous, exists := q.online[request.RoleName]; exists && presenceGS == 0 &&
		previous.roleID == request.RoleID && previous.sessionGeneration == request.SessionGeneration {
		// ExpectedGS=0 is a wildcard request, not evidence that a previously
		// known session lost its actual GameServer identity.
		presenceGS = previous.gsID
	}
	q.online[request.RoleName] = sessionPresence{
		roleName: request.RoleName, seen: now, roleID: request.RoleID,
		sessionGeneration: request.SessionGeneration, gsID: presenceGS,
	}
	q.lastHeartbeat = now
	if err := q.flushHeartbeatLocked(now); err != nil {
		return "", "", fmt.Errorf("publish mantle session fence: %w", err)
	}
	canonical := mantleCanonicalPayload(requestID, request, now)
	payloadSHA256 := MantlePayloadSHA256(requestID, request, now)
	if err := q.appendLocked(canonical + "\t" + payloadSHA256 + "\n"); err != nil {
		return "", "", err
	}
	return requestID, payloadSHA256, nil
}

// MantlePayloadSHA256 computes the request fingerprint shared by a direct
// queue writer and the shard bridge proxy.
func MantlePayloadSHA256(requestID string, request MantleRequest, now time.Time) string {
	payloadHash := sha256.Sum256([]byte(mantleCanonicalPayload(requestID, request, now)))
	return hex.EncodeToString(payloadHash[:])
}

func mantleCanonicalPayload(requestID string, request MantleRequest, now time.Time) string {
	return fmt.Sprintf("v3\t%s\t%d\t%s\t%d\t%d\tMANTLE\t%s\t%d\t%d",
		requestID, request.RoleID, strings.TrimSpace(request.RoleName), request.SessionGeneration,
		request.ExpectedGS, strings.TrimSpace(request.RunID), request.LadderEpoch, now.Unix())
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
//
// Mọi dòng đi qua đây đều được đệm về requestColumnCount cột và file luôn mở đầu
// bằng hàng nhãn. Xem chú thích của requestColumnCount: bề rộng lệch nhau làm
// phía Lua MẤT HẲN dòng, không phải chỉ đọc thiếu một ô.
func (q *Queue) appendLocked(line string) error {
	line = padRequestLine(line) + "\n"
	file, err := os.OpenFile(filepath.Join(q.directory, requestFileName),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if err := ensureRequestHeader(file); err != nil {
		file.Close()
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

// MantleReceipt returns the immutable v3 receipt for requestID. Every line is
// parsed; a repeated request with a different payload is rejected as a ledger
// collision instead of waking the current task with stale data.
func (q *Queue) MantleReceipt(requestID string) (MantleReceipt, bool, error) {
	if !validRequestID(requestID) {
		return MantleReceipt{}, false, fmt.Errorf("request id is invalid")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := q.refreshMantleReceiptsLocked(time.Now()); err != nil {
		return MantleReceipt{}, false, err
	}
	if receiptErr := q.mantleReceiptErrors[requestID]; receiptErr != nil {
		return MantleReceipt{}, false, receiptErr
	}
	receipt, found := q.mantleReceipts[requestID]
	return receipt, found, nil
}

func (q *Queue) refreshMantleReceiptsLocked(now time.Time) error {
	if q.mantleReceipts == nil {
		q.mantleReceipts = make(map[string]MantleReceipt)
	}
	if q.mantleReceiptErrors == nil {
		q.mantleReceiptErrors = make(map[string]error)
	}
	if !q.mantleReceiptCheckedAt.IsZero() &&
		now.Sub(q.mantleReceiptCheckedAt) < mantleReceiptRefreshInterval {
		return nil
	}
	q.mantleReceiptCheckedAt = now
	path := filepath.Join(q.directory, doneFileName)
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			q.mantleReceiptSize = 0
			q.mantleReceiptModTime = time.Time{}
			q.mantleReceiptLoaded = true
			q.mantleReceiptLineCount = 0
			q.mantleReceiptTailStart = 0
			q.mantleReceiptTailHash = [sha256.Size]byte{}
			clear(q.mantleReceipts)
			clear(q.mantleReceiptErrors)
			return nil
		}
		return err
	}
	if info.Size() == q.mantleReceiptSize && info.ModTime().Equal(q.mantleReceiptModTime) {
		return nil
	}
	if q.mantleReceiptLoaded && info.Size() > q.mantleReceiptSize {
		appended, stable, appendErr := q.readMantleReceiptAppend(path, info)
		if appendErr != nil {
			return appendErr
		}
		if stable {
			applyMantleReceiptLedger(appended, q.mantleReceiptLineCount,
				q.mantleReceipts, q.mantleReceiptErrors)
			q.mantleReceiptLineCount += strings.Count(string(appended), "\n")
			return nil
		}
	}
	return q.rebuildMantleReceiptCache(path)
}

func parseMantleReceiptLedger(raw []byte) (map[string]MantleReceipt, map[string]error) {
	receipts := make(map[string]MantleReceipt)
	receiptErrors := make(map[string]error)
	applyMantleReceiptLedger(raw, 0, receipts, receiptErrors)
	return receipts, receiptErrors
}

func applyMantleReceiptLedger(raw []byte, lineBase int, receipts map[string]MantleReceipt,
	receiptErrors map[string]error) {

	for lineNumber, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 2 || fields[0] != "v3" || !validRequestID(fields[1]) {
			continue
		}
		requestID := fields[1]
		receipt, err := parseMantleReceipt(fields)
		if err != nil {
			delete(receipts, requestID)
			receiptErrors[requestID] = fmt.Errorf("parse mantle receipt line %d: %w", lineBase+lineNumber+1, err)
			continue
		}
		if receiptErrors[requestID] != nil {
			continue
		}
		if matched, found := receipts[requestID]; found && matched != receipt {
			delete(receipts, requestID)
			receiptErrors[requestID] = fmt.Errorf("conflicting mantle receipts for request %s", requestID)
			continue
		}
		receipts[requestID] = receipt
	}
}

func (q *Queue) rebuildMantleReceiptCache(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// Lua appends one complete TSV line. If this read overlaps that append,
	// retain the previous stable cache and retry instead of classifying a
	// partial terminal receipt as malformed.
	if len(raw) != 0 && raw[len(raw)-1] != '\n' {
		q.mantleReceiptCheckedAt = time.Time{}
		return nil
	}
	infoAfter, err := os.Stat(path)
	if err != nil {
		return err
	}
	if int64(len(raw)) != infoAfter.Size() {
		q.mantleReceiptCheckedAt = time.Time{}
		return nil
	}
	q.mantleReceipts, q.mantleReceiptErrors = parseMantleReceiptLedger(raw)
	q.mantleReceiptSize = infoAfter.Size()
	q.mantleReceiptModTime = infoAfter.ModTime()
	q.mantleReceiptLoaded = true
	q.mantleReceiptLineCount = strings.Count(string(raw), "\n")
	q.setMantleReceiptTail(raw)
	return nil
}

func (q *Queue) readMantleReceiptAppend(path string, before os.FileInfo) ([]byte, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	if q.mantleReceiptSize > 0 {
		probeLength := q.mantleReceiptSize - q.mantleReceiptTailStart
		probe, readErr := io.ReadAll(io.NewSectionReader(file, q.mantleReceiptTailStart, probeLength))
		if readErr != nil {
			return nil, false, readErr
		}
		if int64(len(probe)) != probeLength || sha256.Sum256(probe) != q.mantleReceiptTailHash {
			return nil, false, nil
		}
	}
	deltaLength := before.Size() - q.mantleReceiptSize
	delta, err := io.ReadAll(io.NewSectionReader(file, q.mantleReceiptSize, deltaLength))
	if err != nil {
		return nil, false, err
	}
	if int64(len(delta)) != deltaLength || len(delta) == 0 || delta[len(delta)-1] != '\n' {
		q.mantleReceiptCheckedAt = time.Time{}
		return nil, true, nil
	}
	after, err := file.Stat()
	if err != nil {
		return nil, false, err
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		q.mantleReceiptCheckedAt = time.Time{}
		return nil, true, nil
	}
	q.mantleReceiptSize = after.Size()
	q.mantleReceiptModTime = after.ModTime()
	q.mantleReceiptLoaded = true
	tailLength := q.mantleReceiptSize
	if tailLength > mantleReceiptTailProbeBytes {
		tailLength = mantleReceiptTailProbeBytes
	}
	tail, err := io.ReadAll(io.NewSectionReader(file, q.mantleReceiptSize-tailLength, tailLength))
	if err != nil {
		return nil, false, err
	}
	if int64(len(tail)) != tailLength {
		return nil, false, io.ErrUnexpectedEOF
	}
	q.mantleReceiptTailStart = q.mantleReceiptSize - tailLength
	q.mantleReceiptTailHash = sha256.Sum256(tail)
	return delta, true, nil
}

func (q *Queue) setMantleReceiptTail(raw []byte) {
	start := 0
	if int64(len(raw)) > mantleReceiptTailProbeBytes {
		start = len(raw) - int(mantleReceiptTailProbeBytes)
	}
	q.mantleReceiptTailStart = int64(start)
	q.mantleReceiptTailHash = sha256.Sum256(raw[start:])
}

func parseMantleReceipt(fields []string) (MantleReceipt, error) {
	if len(fields) != 18 {
		return MantleReceipt{}, fmt.Errorf("expected 18 TSV fields, got %d", len(fields))
	}
	roleID, err := parseUint32Field("role id", fields[2])
	if err != nil {
		return MantleReceipt{}, err
	}
	generation, err := strconv.ParseUint(fields[3], 10, 64)
	if err != nil || generation == 0 {
		return MantleReceipt{}, fmt.Errorf("invalid session generation %q", fields[3])
	}
	gsID, err := strconv.Atoi(fields[4])
	if err != nil || gsID < 1 {
		return MantleReceipt{}, fmt.Errorf("invalid GS id %q", fields[4])
	}
	if !validRequestID(fields[5]) {
		return MantleReceipt{}, fmt.Errorf("invalid run id")
	}
	epoch, err := strconv.ParseUint(fields[6], 10, 64)
	if err != nil || epoch == 0 {
		return MantleReceipt{}, fmt.Errorf("invalid ladder epoch %q", fields[6])
	}
	if fields[7] == "" || strings.ContainsAny(fields[7], "\r\n\t") {
		return MantleReceipt{}, fmt.Errorf("invalid mantle status")
	}
	genre, err := parseIntField("genre", fields[8], 0, 255)
	if err != nil {
		return MantleReceipt{}, err
	}
	detail, err := parseIntField("detail", fields[9], 0, 65535)
	if err != nil {
		return MantleReceipt{}, err
	}
	particular, err := parseIntField("particular", fields[10], 0, 65535)
	if err != nil {
		return MantleReceipt{}, err
	}
	level, err := parseIntField("level", fields[11], 0, 255)
	if err != nil {
		return MantleReceipt{}, err
	}
	bind, err := strconv.Atoi(fields[12])
	if err != nil || bind < 0 || bind > 1 {
		return MantleReceipt{}, fmt.Errorf("invalid bind flag %q", fields[12])
	}
	timeoutPolicy, err := strconv.ParseInt(fields[13], 10, 64)
	if err != nil || timeoutPolicy < 0 {
		return MantleReceipt{}, fmt.Errorf("invalid timeout policy %q", fields[13])
	}
	itemID, err := parseUint32FieldAllowZero("item id", fields[14])
	if err != nil {
		return MantleReceipt{}, err
	}
	if len(fields[15]) != sha256.Size*2 {
		return MantleReceipt{}, fmt.Errorf("invalid payload sha256")
	}
	if _, err := hex.DecodeString(fields[15]); err != nil {
		return MantleReceipt{}, fmt.Errorf("invalid payload sha256: %w", err)
	}
	appliedAt, err := strconv.ParseInt(fields[16], 10, 64)
	if err != nil || appliedAt < 1 {
		return MantleReceipt{}, fmt.Errorf("invalid applied-at value %q", fields[16])
	}
	if strings.ContainsAny(fields[17], "\r\n\t") {
		return MantleReceipt{}, fmt.Errorf("invalid receipt message")
	}
	return MantleReceipt{
		RequestID: fields[1], RoleID: roleID, SessionGeneration: generation, GSID: gsID,
		RunID: fields[5], LadderEpoch: epoch, Status: fields[7],
		Template: Template{Genre: genre, Detail: detail, Particular: particular, Level: level},
		Bound:    bind == 1, TimeoutPolicy: timeoutPolicy, ItemDWID: itemID,
		PayloadSHA256: strings.ToLower(fields[15]), AppliedAtUnix: appliedAt, Message: fields[17],
	}, nil
}

func parseIntField(name, value string, minimum, maximum int) (int, error) {
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < minimum || parsed > maximum {
		return 0, fmt.Errorf("invalid %s %q", name, value)
	}
	return parsed, nil
}

func parseUint32Field(name, value string) (uint32, error) {
	parsed, err := parseUint32FieldAllowZero(name, value)
	if err != nil || parsed == 0 {
		if err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("invalid %s %q", name, value)
	}
	return parsed, nil
}

func parseUint32FieldAllowZero(name, value string) (uint32, error) {
	parsed, err := strconv.ParseUint(value, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q", name, value)
	}
	return uint32(parsed), nil
}

// ensureRequestHeader ghi hàng nhãn khi file còn rỗng. Phải nằm trong cùng lần
// mở file với lần append, nếu không hai lượt ghi sát nhau có thể cùng thấy file
// rỗng rồi cùng ghi hàng nhãn.
func ensureRequestHeader(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() > 0 {
		return nil
	}
	_, err = file.WriteString(requestHeaderLine + "\n")
	return err
}

// Cleanup xoá sạch file yêu cầu. Chỉ gọi khi không còn yêu cầu nào đang chờ,
// vì Go là người ghi duy nhất nên việc dọn cũng là của Go.
//
// Giữ lại hàng nhãn: một file rỗng hoàn toàn sẽ để dòng dữ liệu đầu tiên quyết
// định bề rộng bảng một lần nữa.
func (q *Queue) Cleanup() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	return writeFileAtomic(filepath.Join(q.directory, requestFileName),
		requestHeaderLine+"\n")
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
	q.markOnlineSession(SessionPresence{RoleName: role}, now)
}

// MarkOnlineSession publishes the immutable role/session fence required by a
// semantic mantle request.
func (q *Queue) MarkOnlineSession(role string, roleID uint32, generation uint64, gsID int, now time.Time) {
	q.markOnlineSession(SessionPresence{
		RoleName: role, RoleID: roleID, SessionGeneration: generation, GSID: gsID,
	}, now)
}

type sessionPresence struct {
	roleName          string
	seen              time.Time
	roleID            uint32
	sessionGeneration uint64
	gsID              int
}

func (q *Queue) markOnlineSession(presence SessionPresence, now time.Time) {
	role := strings.TrimSpace(presence.RoleName)
	if role == "" {
		return
	}
	if presence.GSID < 0 {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.online == nil {
		q.online = make(map[string]sessionPresence)
	}
	if previous, exists := q.online[role]; exists && presence.RoleID == 0 &&
		presence.SessionGeneration == 0 && presence.GSID == 0 {
		presence.RoleID = previous.roleID
		presence.SessionGeneration = previous.sessionGeneration
		presence.GSID = previous.gsID
	}
	q.online[role] = sessionPresence{
		roleName: role, seen: now, roleID: presence.RoleID,
		sessionGeneration: presence.SessionGeneration, gsID: presence.GSID,
	}
	if now.Sub(q.lastHeartbeat) < heartbeatInterval {
		return
	}
	q.lastHeartbeat = now
	_ = q.flushHeartbeatLocked(now)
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
	_ = q.flushHeartbeatLocked(now)
}

// flushHeartbeatLocked ghi file nhịp tim. Người gọi phải đang giữ khoá.
func (q *Queue) flushHeartbeatLocked(now time.Time) error {
	var builder strings.Builder
	builder.WriteString("RoleName\tUnixTime\tRoleID\tSessionGeneration\tGSID\n")
	for role, presence := range q.online {
		// Bỏ qua bản ghi đã quá cũ: phiên đó chắc chắn đã chết.
		if now.Sub(presence.seen) > 2*heartbeatInterval {
			continue
		}
		fmt.Fprintf(&builder, "%s\t%d\t%d\t%d\t%d\n", role, presence.seen.Unix(),
			presence.roleID, presence.sessionGeneration, presence.gsID)
	}
	return writeFileAtomic(filepath.Join(q.directory, heartbeatFileName), builder.String())
}

// TokenizeRole đổi tên nhân vật thành một token hợp lệ cho RequestId/RunId.
//
// Vì sao phải có: validRequestID (và IsMantleToken bên Lua) chỉ nhận
// [A-Za-z0-9._:-]. Mọi tên nhân vật tiếng Việt đều có ký tự ngoài dải đó, nên
// một RunId ghép thẳng tên vào sẽ bị chính hàng rào của mình từ chối.
//
// Đo trên log 18/08/2026: 26/32 lượt phi phong kết thúc bằng GRANT_WRITE_FAILED
// với request rỗng, và 26 lượt đó là ĐÚNG 26 nhân vật có dấu — MộDungPhục,
// HồngThất, TiểuNgưNhi... Bốn lượt còn lại (Mundus, LeonKennedy, ShaoKahn,
// AlbertWesker) là những cái tên thuần ASCII duy nhất trong lô.
func TokenizeRole(role string) string {
	return sanitize(strings.TrimSpace(role))
}
