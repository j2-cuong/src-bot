package botlog

import (
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

const runtimeSummaryInterval = time.Minute

var processRuntimeAudit = struct {
	lastReport atomic.Int64
	sampleMu   sync.Mutex
	startedAt  time.Time
	lastMalloc uint64
	lastFree   uint64
	lastGC     uint32
	lastPause  uint64
}{startedAt: time.Now()}

// MaybeRuntimeSummary emits one process-wide memory/GC sample per interval.
// Bots share the atomic gate, so no sampler goroutine or per-bot timer exists.
func MaybeRuntimeSummary(log *Logger, now time.Time) {
	if log == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	current := now.UnixNano()
	for {
		previous := processRuntimeAudit.lastReport.Load()
		if previous != 0 && current-previous < runtimeSummaryInterval.Nanoseconds() {
			return
		}
		if processRuntimeAudit.lastReport.CompareAndSwap(previous, current) {
			break
		}
	}
	processRuntimeAudit.sampleMu.Lock()
	defer processRuntimeAudit.sampleMu.Unlock()

	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	mallocWindow := memory.Mallocs - processRuntimeAudit.lastMalloc
	freeWindow := memory.Frees - processRuntimeAudit.lastFree
	gcWindow := uint64(memory.NumGC - processRuntimeAudit.lastGC)
	pauseWindow := memory.PauseTotalNs - processRuntimeAudit.lastPause
	processRuntimeAudit.lastMalloc = memory.Mallocs
	processRuntimeAudit.lastFree = memory.Frees
	processRuntimeAudit.lastGC = memory.NumGC
	processRuntimeAudit.lastPause = memory.PauseTotalNs

	log.Event("SOAK_RUNTIME_SUMMARY",
		"scope", "process",
		"process_id", os.Getpid(),
		"uptime_seconds", int64(now.Sub(processRuntimeAudit.startedAt).Seconds()),
		"goroutines", runtime.NumGoroutine(),
		"gomaxprocs", runtime.GOMAXPROCS(0),
		"heap_alloc_bytes", memory.HeapAlloc,
		"heap_inuse_bytes", memory.HeapInuse,
		"heap_idle_bytes", memory.HeapIdle,
		"heap_released_bytes", memory.HeapReleased,
		"heap_objects", memory.HeapObjects,
		"stack_inuse_bytes", memory.StackInuse,
		"sys_bytes", memory.Sys,
		"next_gc_bytes", memory.NextGC,
		"mallocs_window", mallocWindow,
		"frees_window", freeWindow,
		"gc_cycles_window", gcWindow,
		"gc_pause_ns_window", pauseWindow,
		// [FIX_STATS_PK_FIGHT_MOUNT 2026-09-04] Phần CPU của tiến trình mà GC
		// tiêu, tính từ lúc khởi động (runtime.MemStats.GCCPUFraction). Không có
		// cột này thì câu hỏi "GC có phải thủ phạm ăn 80% CPU không" chỉ trả lời
		// được bằng suy đoán — gc_pause_ns_window chỉ đo pha STOP-THE-WORLD, còn
		// phần đắt nhất của GC là pha mark chạy SONG SONG và không xuất hiện ở
		// đó. Thêm cột vào dòng đã có, không thêm dòng log nào.
		"gc_cpu_fraction", memory.GCCPUFraction)
}
