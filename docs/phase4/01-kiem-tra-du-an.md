# Kiểm tra dự án

Ảnh chụp cây `main` tại thời điểm viết (commit `3288710`).

## 1. Hiện trạng build

```text
go build ./...   -> sạch
go vet   ./...   -> sạch, không cảnh báo
```

23 832 dòng Go không kể test và file sinh tự động. Một module `kiemthe/bot-platform`, một direct dependency ngoài (`github.com/go-sql-driver/mysql`) cộng `modernc.org/sqlite` cho `mapdata`.

## 2. Những thứ đang ĐÚNG và phải giữ nguyên khi refactor

Nêu ra ở đây vì phần lớn tài liệu này nói về chỗ hỏng; những thứ dưới đây đã được thiết kế đúng và **không** nằm trong phạm vi sửa.

| Invariant | Chỗ giữ | Vì sao quan trọng ở 300 bot |
|---|---|---|
| Bảng kích thước protocol sinh tự động, có bảng ghi đè đã kiểm chứng | `gsprotocol/table.go`, `tools/protocolgen` | Sai một mục là mọi phiên đều "điếc"; ở 300 bot thì không cách nào khoanh vùng bằng log |
| Mất đồng bộ khung thì VỨT buffer, không lặp lỗi | `gsprotocol/stream.go:106` | Không có nó thì một gói lạ khoá cứng một phiên vĩnh viễn |
| Liên kết `PlayerID ↔ npc id` sống lâu hơn thực thể trong tầm nhìn | `gsworld/tracker.go:322-332` | Đây là điều kiện cần để bám đội trưởng khi họ ra khỏi region |
| Chỉ `SELF_INFO` / `CREATE_OK` mới được đổi `TeamID` cục bộ | `botbehavior/team.go:16` | Suy diễn trạng thái đội là nguồn lỗi phổ biến nhất khi nhiều bot cùng vào/ra PT |
| Kênh cấp vật phẩm đi qua FILE, không qua gói tin, có 3 lớp chặn + nhịp tim | `grantqueue`, `bot_item_grant.lua` | Người chơi thật không kích hoạt được; đúng thiết kế |
| Mốc bạc là **tuyệt đối** nên yêu cầu tự idempotent | `grantqueue.go:152-177` | Đọc lại file hai lần cộng 0, không in tiền |
| Coordinator không giữ socket, chỉ trả `Plan` cho phiên tự gửi | `organization/config.go:8-11` | Không có goroutine lạ chen gói vào giữa luồng phiên khác |
| Ảnh chụp phiên gắn `Generation`, phiên chết bị bỏ | `runtime.go:35`, `coordinator.go:187-190` | Ở 300 bot, reconnect là chuyện thường xuyên; không có nó thì trạng thái lẫn lộn |
| Nhánh nil an toàn cho `Organizer` | `organizer.go:99,105,113,123,363,423` | `bot.organizer` là nil khi tắt phần tổ chức, và mọi hàm đều tự kiểm |

## 3. Bản đồ đường nóng — nơi 300 bot đi qua

Ba vòng lặp quyết định mọi thứ về khả năng chịu tải.

### 3.1 Vòng đọc của một phiên (`tools/loginprobe/session.go:135-171`)

```text
for {
    conn.SetReadDeadline(now + 2s)
    payload, err := stream.recv()
    nếu timeout  -> bot.Tick(now); continue
    packets := stream.Feed(payload)
    cho từng packet -> bot.dispatch() -> bot.Handle()
    bot.Tick(now)
}
```

Hệ quả quan trọng: **`Bot.Tick` chạy mỗi lần có gói tới, không phải theo nhịp cố định.** Bot ở chỗ đông người nhận nhiều gói hơn nên Tick nhiều hơn — tức là tải phía bot **tăng đúng lúc đáng ra phải giảm**. Ngưỡng sàn là 0,5 Hz (timeout 2 s), không có trần.

### 3.2 Vòng quyết định (`botbehavior/bot.go:280-352`)

Thứ tự ưu tiên, ai trả `true` thì các bước sau không chạy:

```text
granter.MarkOnline      <- LUÔN chạy, khoá toàn cục
team.Tick
onboarder.Tick          -> nếu true: mover.Tick, thoát
equipper.Tick
organizer.Tick          -> coordinator.Plan (KHOÁ TOÀN CỤC) + drainEvents (KHOÁ TOÀN CỤC)
follower.Tick  || spreader.Tick || mover.Wander
mover.Tick
mỗi 60 s: BOT_STATS
```

Trong đó ba lời gọi chạm vào trạng thái **dùng chung cho cả 300 phiên**: `granter.MarkOnline`, `coordinator.Plan`, `coordinator.DrainEvents`. Xem [02 §11–12](02-diem-dut-gay-logic.md).

### 3.3 Vòng tìm đường (`mapdata/library.go` → `mapdata/route.go`)

```text
Mover.GoTo -> Library.NearestWalkable -> Library.prepare  [KHOÁ TOÀN CỤC l.mu]
           -> Library.Route          -> Library.prepare  [KHOÁ TOÀN CỤC l.mu]
                                     -> NativePath.Route -> A* ngân sách 60 000 ô
```

Chạy **trên chính goroutine của phiên**, không có hàng đợi, không có trần số lần tìm đường đồng thời. Xem [02 §13–14](02-diem-dut-gay-logic.md).

## 4. Đường điều khiển và giới hạn hiện có

| Cơ chế | Trần hiện tại | Nguồn | Đủ cho 300 bot? |
|---|---|---|---|
| Số phiên đăng nhập đồng thời | 4 | `controller.go:70` `MaxConcurrent` | ✅ |
| Giãn cách giữa hai lần bắt đầu đăng nhập | 500 ms | `controller.go:71` `StartInterval` | ✅ (ramp 150 s) |
| Lô gọi hàng loạt | 10 tài khoản / 1 giây | `controller.go:427-436` | ✅ (bị `admission` siết chặt hơn nữa) |
| Số region MỚI mỗi phút khi đi lang thang | 2 | `botbehavior/config.go:259` | ❌ **hỏng sau vài phút** — xem [02 §1](02-diem-dut-gay-logic.md#1-ngân-sách-region-tự-tắt-sau-vài-phút) |
| `c2s_requestnpc` đang chờ | 20/bot, thử lại sau 5 s | `bot.go:53-54` | ❌ **không có ngân sách chung** |
| `c2s_team APPLY_INFO` | 1 lần / 5 s / bot | `follow.go:626` | ❌ **không có ngân sách chung, không có trần số lần** |
| Càn Khôn Phù | 1 lần / 3 s / bot, trượt thì 20 s | `config.go:286-289` | ❌ **không có ngân sách chung** |
| Xin cấp vật phẩm | 1 lần / 5 phút / bot | `config.go:312` | ⚠️ đủ cho gói tin, **không đủ cho file** |
| Rà lại túi đồ để mặc | 1 lần / 60 s / bot, mỗi lần 1 món | `config.go:306-308` | ✅ |
| Tính lại đường khi bám đội trưởng | 1 lần / 3 s / bot | `config.go:277` | ❌ **không có trần số A\* đồng thời** |

Nhận xét chung: **mọi giới hạn đều là per-bot**. Không có một chỗ nào trong hệ thống biết "cả đàn đang gửi bao nhiêu gói mỗi giây". Đó chính là lý do hệ thống đúng ở 20 bot và sai ở 300 — đây là gốc của phần lớn nội dung [02](02-diem-dut-gay-logic.md) và là mục tiêu chính của refactor ở [05 §3](05-phuong-an-refactor.md#3-lớp-ngân-sách-toàn-đàn-botbudget).

## 5. Trạng thái dùng chung toàn tiến trình

| Biến | Kiểu khoá | Ai chạm | Tần suất ở 300 bot |
|---|---|---|---|
| `botlog.sharedMutex` | `sync.Mutex` giữ qua một syscall ghi | mọi `Event`/`Debug`/`Error` của mọi bot | hàng chục–hàng trăm lần/giây |
| `os.Stdout` (đã bị thay bằng `os.Pipe`) | buffer 64 KiB của HĐH | như trên | như trên |
| `mapdata.Library.mu` | `sync.Mutex` giữ qua đọc SQLite + giải nén | mọi lần tìm đường / nắn điểm | hàng chục–hàng trăm lần/giây |
| `grantqueue.Queue.mu` | `sync.Mutex` giữ qua `WriteFile+Sync+Rename` | mọi `Bot.Tick` | **hàng nghìn lần/giây** |
| `organization.Coordinator.mu` | `sync.Mutex` giữ qua cả FSM | mọi `Organizer.Tick` (2 lần) | **hàng nghìn lần/giây** khi bật tổ chức |
| `controller.mu` | `sync.RWMutex` | bắt đầu/kết thúc phiên, `ListAccounts` | thấp ✅ |
| `runtimeProtocolTable` | chỉ đọc | mọi phiên | ✅ |
| `runtimeCoordinator`, `runtimeRouter`, `runtimeGranter`… | biến gói `main`, ghi lúc khởi động, đọc lúc chạy | mọi phiên + `teamstatus.go` + `controller.DismissTeam` | ✅ về mặt tranh chấp, ❌ về mặt kiến trúc |

10 biến toàn cục ở `tools/loginprobe/runtime.go:21-39` là đầu mối coupling ngầm giữa `controller.go`, `teamstatus.go` và `session.go`. Đây là mục tiêu của [05 §1](05-phuong-an-refactor.md#1-tách-tools-loginprobe-thành-package-botfleet).
