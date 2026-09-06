package gamestate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"
)

// writeOp là một yêu cầu ghi vào DB chạy nền. Mọi op phải idempotent: apply
// dùng INSERT ... ON DUPLICATE KEY UPDATE hoặc UPDATE theo khóa chính, nên
// retry bao nhiêu lần cũng không sinh bản ghi trùng.
type writeOp struct {
	desc string
	// apply thực thi truy vấn. Nhận *sql.DB để retry độc lập giữa các lần.
	apply func(ctx context.Context, db *sql.DB) error
	// attempts đếm số lần thử LIÊN TIẾP của op này. Chỉ goroutine writer đơn
	// chạm vào, không cần khoá.
	attempts int
}

// writeQueue là persistence queue: một goroutine ghi duy nhất, retry với
// backoff khi MySQL lỗi, KHÔNG drop op. Flush đóng kênh và chờ cạn.
//
// Vì sao một goroutine: các state bot đều là "đến đích là đúng", thứ tự trong
// cùng một (role, key) phải giữ nguyên để counter không nhảy lùi. Một writer
// duy nhất đảm bảo FIFO trong khi chi phí khóa là một channel.
//
// [FIX_QUEUE_PARK 2026-09-05] LỖ HỔNG ĐÃ SỬA: bản trước retry VÔ HẠN một op
// lỗi cố định (vd "Data too long" — lỗi không bao giờ tự hết) ngay tại chỗ,
// với backoff trần 30 giây. Một op như vậy KHÓA TOÀN BỘ queue cho mọi bot: từ
// đó không một ghi state nào của 300 nhân vật tới đích nữa. Nay op bị lỗi cố
// định quá queueMaxInlineAttempts lần liên tiếp được PARK sang danh sách
// riêng, writer tiếp tục phục vụ op mới; op đã park KHÔNG bị drop — được retry
// xoay vòng mỗi queueParkRetryInterval, mỗi lần một op, tới khi thành công.
// Lỗi tạm thời (MySQL rớt, timeout) vẫn retry tại chỗ như cũ.
type writeQueue struct {
	ops             chan writeOp
	done            chan struct{}
	closed          sync.Once
	parked          []writeOp // op lỗi cố định chờ retry xoay vòng (KHÔNG drop)
	dropped         int64     // số op bị hủy do panic lập trình (không phải lỗi MySQL)
	retried         int64
	lastErr         error
	flushIncomplete bool // Có op park không ghi được trong lần Flush gần nhất.
	mu              sync.Mutex
	stopped         chan struct{}
	stopOnce        sync.Once
	// enqueueMu đóng vai trò hàng rào giữa send và close. Không được dùng
	// recover để nuốt panic ở đây: một lệnh state bị rơi đúng lúc shutdown sẽ
	// làm mất tiến trình dù caller đã yêu cầu flush.
	enqueueMu sync.RWMutex
}

const (
	queueRetryInitial = 500 * time.Millisecond
	queueRetryMax     = 30 * time.Second
	// queueParkRetryInterval là nhịp retry xoay vòng của các op đã park.
	queueParkRetryInterval = 30 * time.Second
)

// queueMaxInlineAttempts: số lần thử liên tiếp tối đa TẠI CHỖ trước khi op bị
// park (tổng ≈ 2 phút backoff). Đủ dài cho mọi lỗi tạm thời thật — đứt
// connection, deadlock, failover — nhưng không giữ cả hạm đội chờ một op hỏng
// cố định. Biến (không phải const) chỉ để test hạ giá trị; runtime không đổi.
var queueMaxInlineAttempts = 8

func newWriteQueue(capacity int) *writeQueue {
	q := &writeQueue{
		ops:     make(chan writeOp, capacity),
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
	go q.run()
	return q
}

// enqueue đẩy op vào hàng đợi. Trả về false nếu queue đã đóng (sau Close) —
// gọi sau Close là lỗi vòng đời, không phải mất dữ liệu giữa chừng.
func (q *writeQueue) enqueue(op writeOp) bool {
	q.enqueueMu.RLock()
	defer q.enqueueMu.RUnlock()
	defer func() {
		if recover() != nil {
			// Không còn đường hợp lệ để gửi sau khi Flush đã đóng queue. Giữ
			// recover như lớp bảo vệ cuối cho lỗi vòng đời, nhưng mọi shutdown
			// bình thường đều được chặn bởi enqueueMu nên không rơi op.
		}
	}()
	select {
	case q.ops <- op:
		return true
	default:
		// Buffer đầy: MySQL chậm hơn bot. Không drop — chặn lại cho đến khi có
		// chỗ; bot vẫn tiếp tục chạy vì enqueue gọi từ nhiều goroutine nhưng độ
		// trễ chấp nhận được với tốc độ ghi thực tế (vài op/giây).
		q.ops <- op
		return true
	}
}

func (q *writeQueue) run() {
	defer close(q.done)
	ticker := time.NewTicker(queueParkRetryInterval)
	defer ticker.Stop()
	for {
		select {
		case op, ok := <-q.ops:
			if !ok {
				// Flush: kênh đã đóng và cạn. Thử nốt một lượt các op đã park
				// rồi mới kết thúc — Flush có ctx riêng để không treo app.
				q.drainParkedOnFlush()
				return
			}
			q.execute(op)
		case <-ticker.C:
			q.retryOneParked()
		}
	}
}

// execute chạy một op với retry theo backoff. Lỗi MySQL tạm thời (connection
// refused, deadlock, lock timeout...) không được phép drop op; lỗi cố định quá
// queueMaxInlineAttempts lần thì park để writer phục vụ op khác.
func (q *writeQueue) execute(op writeOp) {
	backoff := queueRetryInitial
	for attempt := 1; ; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := op.apply(ctx, globalDB())
		cancel()
		if err == nil {
			return
		}
		op.attempts = attempt
		q.noteError(err)
		if attempt >= queueMaxInlineAttempts {
			// Park có chủ đích: không drop, nhưng nhường writer cho op khác.
			q.park(op)
			return
		}
		time.Sleep(backoff)
		backoff *= 2
		if backoff > queueRetryMax {
			backoff = queueRetryMax
		}
	}
}

// retryOneParked thử MỘT op đã park mỗi nhịp; thất bại thì xoay xuống cuối
// danh sách để các op khác có lượt — không op nào bị bỏ đói, không op nào
// độc chiếm writer.
func (q *writeQueue) retryOneParked() {
	q.mu.Lock()
	if len(q.parked) == 0 {
		q.mu.Unlock()
		return
	}
	op := q.parked[0]
	q.parked = q.parked[1:]
	q.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	err := op.apply(ctx, globalDB())
	cancel()
	if err == nil {
		return
	}
	op.attempts++
	q.noteError(err)
	q.mu.Lock()
	q.parked = append(q.parked, op)
	q.mu.Unlock()
}

// drainParkedOnFlush được gọi khi kênh đã đóng: thử mỗi op đã park thêm một
// lượt (15s/op). Op nào vẫn lỗi thì giữ lại trong parked để log thống kê cuối —
// Flush trả false và lần chạy sau đối soát, đúng chính sách hiện hành.
func (q *writeQueue) drainParkedOnFlush() {
	incomplete := false
	q.mu.Lock()
	count := len(q.parked)
	q.mu.Unlock()
	for i := 0; i < count; i++ {
		q.mu.Lock()
		if len(q.parked) == 0 {
			q.mu.Unlock()
			q.mu.Lock()
			q.flushIncomplete = incomplete
			q.mu.Unlock()
			return
		}
		op := q.parked[0]
		q.parked = q.parked[1:]
		q.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := op.apply(ctx, globalDB())
		cancel()
		if err != nil {
			q.noteError(err)
			q.mu.Lock()
			q.parked = append(q.parked, op)
			q.mu.Unlock()
			incomplete = true
		}
	}
	q.mu.Lock()
	q.flushIncomplete = incomplete
	q.mu.Unlock()
}

func (q *writeQueue) park(op writeOp) {
	q.mu.Lock()
	q.parked = append(q.parked, op)
	parkedCount := len(q.parked)
	q.mu.Unlock()
	// Log ở mức stdlib thay vì botlog để queue không phụ thuộc logger: một dòng
	// MỖI LẦN PARK (hiếm) chứ không phải mỗi lần retry.
	fmt.Printf("GAMESTATE_QUEUE_OP_PARKED op=%q parked_total=%d attempts=%d last_error=%q\n",
		op.desc, parkedCount, op.attempts, errText(q.lastErrSnapshot()))
}

func (q *writeQueue) noteError(err error) {
	q.mu.Lock()
	q.retried++
	q.lastErr = err
	q.mu.Unlock()
}

func (q *writeQueue) lastErrSnapshot() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.lastErr
}

// errOpDiscarded đánh dấu SQL lỗi cố định (syntax/ràng buộc) — chỉ dùng khi
// xây dựng truy vấn sai, không phải lỗi vận hành.
var errOpDiscarded = errors.New("gamestate: op will never succeed")

// [FIX_PENDING_COMPLETED_GUARD 2026-09-05] ErrOpAlreadyCompleted chặn việc gửi lại hành động một-lần sau khi fence đã
// nhận ACK nhưng process chết trước khi mirror state nghiệp vụ.
//
// [FIX_FENCE_LIVENESS 2026-09-06] Hai sentinel này được XUẤT ra ngoài package:
// caller cần phân biệt "DB nói đã xong" với "DB đang hỏng". Trước đây cả hai
// đều rơi về một `false` duy nhất, và FSM onboarding coi mọi false là chặn —
// một fence COMPLETED trong DB nhưng bằng chứng server nói CHƯA làm được thì
// bot kẹt vĩnh viễn ở state đó, không có log, không có đường thoát.
var ErrOpAlreadyCompleted = errors.New("gamestate: op already completed")

// ErrOpPendingRecovery chặn việc gửi lại hành động một-lần khi fence PENDING
// đã tồn tại từ lần chạy trước; caller phải đối soát bằng chứng server.
var ErrOpPendingRecovery = errors.New("gamestate: op pending recovery")

// errOpAlreadyCompleted/errOpPendingRecovery giữ tên cũ cho code trong package.
var (
	errOpAlreadyCompleted = ErrOpAlreadyCompleted
	errOpPendingRecovery  = ErrOpPendingRecovery
)

// OpBlockedByRecord báo lỗi của BeginOp có phải là "bản ghi fence đã tồn tại"
// (đã COMPLETED hoặc PENDING sót lại) hay không — khác hẳn lỗi hạ tầng như
// MySQL sập. Caller nào chỉ tới được điểm gọi nhờ BẰNG CHỨNG server (ví dụ
// snapshot báo nFaction == 0 nên chắc chắn chưa nhập môn) thì được phép đi
// tiếp khi hàm này trả true: bằng chứng thắng bản ghi cũ, đúng luật core §5
// "đối soát bằng bằng chứng hồ sơ từ game server".
func OpBlockedByRecord(err error) bool {
	return errors.Is(err, ErrOpAlreadyCompleted) || errors.Is(err, ErrOpPendingRecovery)
}

// Flush đóng hàng đợi nhận op mới và chờ mọi op đã nhận được ghi xong (hoặc
// hết giờ). Gọi đúng một lần khi tắt app, TRƯỚC khi đóng connection DB.
func (q *writeQueue) Flush(ctx context.Context) bool {
	q.enqueueMu.Lock()
	q.closed.Do(func() {
		close(q.ops)
	})
	q.enqueueMu.Unlock()
	select {
	case <-q.done:
		q.mu.Lock()
		incomplete := q.flushIncomplete
		q.mu.Unlock()
		return !incomplete
	case <-ctx.Done():
		return false
	}
}

// Stats trả về số op đã phải retry, số op đang park và lỗi gần nhất (để log
// định kỳ).
func (q *writeQueue) Stats() (retried int64, parked int, lastErr error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.retried, len(q.parked), q.lastErr
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// dbHolder giữ con trỏ DB cho writer goroutine. Store set nó sau khi mở.
var dbHolder struct {
	mu sync.RWMutex
	db *sql.DB
}

func globalDB() *sql.DB {
	dbHolder.mu.RLock()
	defer dbHolder.mu.RUnlock()
	return dbHolder.db
}

func setGlobalDB(db *sql.DB) {
	dbHolder.mu.Lock()
	dbHolder.db = db
	dbHolder.mu.Unlock()
}

// pendingOpStatus là các trạng thái của hàng rào started/pending.
const (
	pendingStatusPending   = "PENDING"
	pendingStatusCompleted = "COMPLETED"
)

// insertPendingOpSync ghi PENDING theo kiểu đồng bộ (chờ commit xong mới trả
// về) — đây là HÀNG RÀO trước khi gửi hành động vào game. App crash sau đó thì
// lần khởi động kế tiếp đọc được PENDING và đối soát với server thay vì chạy
// lại từ đầu.
func insertPendingOpSync(ctx context.Context, db *sql.DB, dedupKey, role, kind, payload string) error {
	_, err := db.ExecContext(ctx,
		// [FIX_MYSQL55_SCHEMA 2026-09-06] created_at đổi sang DATETIME nên phải tự
		// ghi NOW(); loadPendingOps ORDER BY created_at dựa vào cột này.
		"INSERT INTO `pending_op` (`dedup_key`, `role_name`, `op_kind`, `payload`, `status`, `created_at`) "+
			"VALUES (?, ?, ?, ?, ?, NOW()) "+
			"ON DUPLICATE KEY UPDATE `status` = IF(`status` = 'COMPLETED', `status`, VALUES(`status`)), "+
			"`updated_at` = CURRENT_TIMESTAMP",
		dedupKey, role, kind, payload, pendingStatusPending)
	if err != nil {
		return fmt.Errorf("insert pending op %s: %w", dedupKey, err)
	}
	return nil
}

// pendingOpRecord là một dòng nhật ký op chờ đối soát lúc khởi động.
type pendingOpRecord struct {
	DedupKey string
	RoleName string
	Kind     string
	Payload  string
}

// loadPendingOps đọc mọi op PENDING (toàn tiến trình) — dùng lúc khởi động để
// đối soát với bằng chứng phía server trước khi tiếp tục.
func loadPendingOps(ctx context.Context, db *sql.DB) ([]pendingOpRecord, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT `dedup_key`, `role_name`, `op_kind`, COALESCE(`payload`, '') "+
			"FROM `pending_op` WHERE `status` = ? ORDER BY `created_at`", pendingStatusPending)
	if err != nil {
		return nil, fmt.Errorf("load pending ops: %w", err)
	}
	defer rows.Close()
	var result []pendingOpRecord
	for rows.Next() {
		var record pendingOpRecord
		if err := rows.Scan(&record.DedupKey, &record.RoleName, &record.Kind, &record.Payload); err != nil {
			return nil, fmt.Errorf("scan pending op: %w", err)
		}
		result = append(result, record)
	}
	return result, rows.Err()
}

// upsertPendingOpStatus đổi trạng thái một op (COMPLETED/PENDING) idempotent.
func upsertPendingOpStatus(dedupKey, status string) writeOp {
	return writeOp{
		desc: "pending_op:" + dedupKey + ":" + status,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"UPDATE `pending_op` SET `status` = ? WHERE `dedup_key` = ? AND `status` <> ?",
				status, dedupKey, status)
			if err != nil {
				return fmt.Errorf("update pending op %s: %w", dedupKey, err)
			}
			return nil
		},
	}
}
