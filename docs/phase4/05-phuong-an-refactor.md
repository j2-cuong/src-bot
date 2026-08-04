# Phương án refactor

Refactor ở đây có mục tiêu hẹp và đo được: **làm cho những lỗi ở [02](02-diem-dut-gay-logic.md) không thể tái diễn**. Không phải dọn code cho đẹp.

Sáu thay đổi. Mỗi thay đổi trả lời câu hỏi "lỗi nào đã xảy ra vì cấu trúc hiện tại cho phép nó xảy ra".

## 0. Cái KHÔNG refactor

Ghi trước để khỏi mở rộng phạm vi:

- **Ranh giới `bot-runtime/*` hiện tại là đúng.** `accounts` / `machineprotect` / `accountvault` / `registration` / `adminapi` / `controlqueue` / `bishop` tách sạch, không package nào biết package khác quá mức cần thiết ([../architecture.md §1](../architecture.md#1-thành-phần)). Giữ nguyên.
- **Các package `gs*` (codec giao thức).** Không giữ trạng thái, chỉ dựng/đọc byte. Đây là phần đúng nhất của codebase.
- **Bảng kích thước protocol sinh tự động.** Giữ nguyên `tools/protocolgen` + `verifiedSizes`.
- **Mô hình `Plan` của `organization`.** Việc coordinator trả `Plan` cho phiên tự gửi là quyết định đúng và phải giữ; chỉ khoá bên trong nó là sai.

## 1. Tách `tools/loginprobe` thành package `botfleet`

**Lỗi mà cấu trúc hiện tại cho phép**: `tools/loginprobe` là `package main` với 12 file và **10 biến toàn cục có thể ghi** (`runtime.go:21-39`):

```go
runtimeProtocolTable, runtimeRouter, runtimeBehavior, runtimeVerboseLog,
runtimeMapLibrary, runtimeGranter, runtimeCashGranter,
runtimeCoordinator, runtimeGeneration, stderrTarget
```

`controller.go:520` đọc `runtimeCoordinator`. `teamstatus.go:33` đọc `runtimeCoordinator`. `session.go` đọc bốn cái. Không có chữ ký hàm nào nói ra những phụ thuộc đó, nên không có cách nào nhìn code mà biết `botController` cần `Coordinator` — cho tới lúc nó nil.

**Đổi thành**:

```text
bot-runtime/botfleet/
    fleet.go       Fleet — sở hữu MỌI thứ hiện đang là biến toàn cục
    worker.go      vòng đời một tài khoản (controller.go: startCredential + retry)
    admission.go   loginPolicy + loginAdmission (đang ở controller.go:60-168)
    session.go     gameSession (chuyển nguyên từ tools/loginprobe/session.go)
    handoff.go     runBot + runGameServerTarget + connectGameServer (từ main.go)

tools/loginprobe/
    main.go        chỉ còn: nạp env, dựng Fleet, chạy, chờ tín hiệu
```

`Fleet` là struct nhận mọi phụ thuộc qua constructor:

```go
type Fleet struct {
    protocol    *gsprotocol.Table
    router      botbehavior.Router
    behavior    botbehavior.Config
    granter     botbehavior.ItemGranter
    cash        botbehavior.CashGranter
    coordinator *organization.Coordinator
    budget      *botbudget.Budget      // xem §3
    log         *botlog.Sink           // xem §4
    ...
}
```

Lợi ích thật, không phải lý thuyết:

- `botController.DismissTeam` sẽ nhận `coordinator` qua field thay vì đọc biến gói — hết một nguồn nil ngầm.
- `Fleet` là chỗ **duy nhất** biết tổng số bot đang chạy. Đó là điều kiện cần cho §3.
- Vòng đời phiên rời khỏi `package main` nên `tools/` quay lại đúng vai trò: chỉ là điểm vào.

**Công sức**: chủ yếu là di chuyển file + đổi tham chiếu. Không đổi logic.

## 2. `botbehavior.Bot`: chuỗi ưu tiên khai báo được

**Lỗi mà cấu trúc hiện tại cho phép**: thứ tự ưu tiên nằm trong thân hàm `Bot.Tick` (`bot.go:280-352`) và `Bot.Handle` (`bot.go:121-163`) dưới dạng chuỗi `if ... return`. Mọi ràng buộc thứ tự chỉ tồn tại trong **comment**:

- `bot.go:118-120` — "gschak chạy TRƯỚC và không kết thúc việc phân phối"
- `bot.go:150-152` — "Onboarder được quyền nhận kết quả đổi chỗ vật phẩm TRƯỚC"
- `bot.go:300-302` — "Nghi thức lập tộc/bang đứng trên bám theo và đi lang thang"

Thêm một hành vi mới (đánh quái, nhặt đồ, làm nhiệm vụ — đúng những thứ ở roadmap) nghĩa là chèn tay vào hai chuỗi và tự nhớ hết các ràng buộc trên. Đây là chỗ chắc chắn sẽ hỏng lần sau.

**Đổi thành** hai bảng khai báo:

```go
// Phân phối gói: bảng protocol -> danh sách handler, thay chuỗi if.
// Một protocol có thể có NHIỀU handler (68 và 78 dùng chung giữa gschar và
// gsworld) và mỗi handler nói rõ nó có kết thúc việc phân phối hay không.
type packetRoute struct {
    protocols []uint8
    handler   func(gsprotocol.Packet, time.Time) bool
    exclusive bool
}

// Quyết định: hành vi kèm ưu tiên khai báo và quyền sở hữu di chuyển.
type behavior interface {
    Priority() int          // nhỏ hơn chạy trước
    Tick(now time.Time) tickResult
}

type tickResult uint8
const (
    tickIdle       tickResult = iota // không giữ gì, chạy tiếp hành vi sau
    tickOwnsMove                     // đang giữ quyền di chuyển
    tickExclusive                    // giữ tất cả, không chạy hành vi nào sau nữa
)
```

`Bot.Tick` rút gọn thành một vòng lặp trên danh sách đã sắp xếp. Mỗi hành vi khai báo ưu tiên của chính nó ngay cạnh code của nó, thay vì để ở một chuỗi `if` cách đó vài file.

**Lợi ích cho phase 4 cụ thể**: `tickOwnsMove` biến quy ước ngầm hiện tại (`Follower.Tick` trả `true` nghĩa là "đừng đi lang thang") thành thứ có tên. Đó chính là quy ước mà `Organizer.Tick` phải lặp lại bằng tay ở `organizer.go:390-399`.

## 3. Lớp ngân sách toàn đàn (`botbudget`)

**Đây là thay đổi kiến trúc quan trọng nhất của phase.**

**Lỗi mà cấu trúc hiện tại cho phép**: mọi giới hạn trong hệ thống là per-bot ([01 §4](01-kiem-tra-du-an.md#4-đường-điều-khiển-và-giới-hạn-hiện-có)). Không có chỗ nào biết cả đàn đang gửi bao nhiêu. Đó là nguyên nhân cấu trúc của [02 §5](02-diem-dut-gay-logic.md#5-c2s_requestnpc-không-có-ngân-sách-toàn-đàn), [§7](02-diem-dut-gay-logic.md#7-c2s_team-apply_info-lặp-vô-hạn), [§14](02-diem-dut-gay-logic.md#14-a-chạy-inline-ngân-sách-60-000-ô-không-giới-hạn-đồng-thời) và [§15](02-diem-dut-gay-logic.md#15-reconnect-xoá-sạch-ngân-sách-hảo-hữu) — bốn lỗi khác nhau, một gốc.

**Package mới** `bot-runtime/botbudget`:

```go
// Budget là ngân sách DÙNG CHUNG cho cả đàn bot trong một tiến trình.
//
// Vì sao phải ở đây chứ không phải trong từng hành vi: chi phí mà GameServer
// phải trả là chi phí của CẢ ĐÀN. Một giới hạn "mỗi bot 4 gói/giây" không
// nói gì về việc server nhận bao nhiêu — 4 và 1200 chỉ khác nhau ở số bot,
// mà số bot thì không hành vi nào nhìn thấy.
type Budget struct { ... }

// Allow lấy một token của một loại chi phí. Trả false thì NGƯỜI GỌI PHẢI BỎ
// nhịp này, không được xếp hàng chờ: xếp hàng chỉ dời tải chứ không giảm.
func (b *Budget) Allow(kind Kind) bool

// Acquire lấy một suất cho công việc TỐN CPU CỦA CHÍNH BOT (tìm đường). Khác
// Allow ở chỗ nó chặn có thời hạn, vì ở đây xếp hàng đúng là điều cần làm.
func (b *Budget) Acquire(ctx context.Context, kind Kind) (release func(), ok bool)
```

Các loại và trần đề xuất:

| `Kind` | Trần toàn tiến trình | Thay cho |
|---|---:|---|
| `NpcRequest` | 50/s | `maxNpcRequestsInFlight` 20/bot |
| `TeamRefresh` | 10/s | cooldown 5 s/bot |
| `Teleport` | 5/s | `TeleportCooldown` 3 s/bot |
| `ItemGrant` | 5/s | `GrantCooldown` 5 phút/bot |
| `Relation` | 20/s | `FriendshipInterval` 3 s/role |
| `Pathfind` | `GOMAXPROCS` suất đồng thời | không có gì |
| `RegionChange` | `4 × số bot` mỗi phút | `MaxNewRegionsPerMinute` 2/bot |

Trần đọc từ biến môi trường `BOT_BUDGET_*`, để siết về gần 0 ngay khi thấy server có dấu hiệu quá tải mà không phải build lại — đúng nguyên tắc đã ghi ở `runtime.go:251-254`.

Cùng với đó, `Budget` là chỗ tự nhiên để **đếm**: mỗi `Allow` bị từ chối tăng một bộ đếm, và [06](06-do-luong-va-kiem-thu.md) đọc thẳng từ đây.

**Điểm quan trọng về thiết kế**: `Allow` trả `false` thì bỏ nhịp, **không xếp hàng**. Xếp hàng cho gói tin chỉ dời tải sang sau chứ không giảm tổng — và tệ hơn, nó dồn thành từng đợt. Chỉ `Pathfind` được xếp hàng, vì đó là CPU của chính máy chạy bot chứ không phải của server.

## 4. `botlog`: không chặn, có trần, đo được

**Lỗi mà cấu trúc hiện tại cho phép**: [02 §10](02-diem-dut-gay-logic.md#10-bộ-lọc-console-qua-ospipe-có-thể-treo-toàn-đàn). Một mutex toàn cục giữ qua một syscall, ghi vào một pipe mà người rút không được giám sát ⇒ toàn đàn có thể treo mà không có dòng lỗi nào.

**Đổi thành**:

```text
Logger (mỗi phiên, chỉ giữ account/role/verbose)
   -> Sink (một cái cho cả tiến trình)
        chan []byte sức chứa 8192, gửi KHÔNG CHẶN
        goroutine ghi: rút hàng đợi -> lọc -> ghi ra đích thật
        bộ đếm dropped (atomic), in "LOG_DROPPED count=N" mỗi 10 giây
```

Ba hệ quả:

1. **Không có đường nào mà một bot chặn được bot khác qua log.** Hàng đầy thì bỏ dòng, không bao giờ chờ.
2. **Bộ lọc chuyển từ `os.Pipe` sang thẳng trong `Sink`.** Lý do dùng pipe (`consolefilter.go:12-18`: "hơn 30 điểm `fmt.Printf` rải khắp") vẫn còn, nên **giữ pipe cho `fmt.Printf`** nhưng cho nó chảy vào cùng `Sink` — và người rút pipe phải không bao giờ chết ([04 §1.5](04-phuong-an-khac-phuc.md#15-bộ-lọc-console-không-được-phép-chặn)).
   Về lâu dài: chuyển dần 30 điểm `fmt.Printf` đó sang `Sink` rồi bỏ hẳn pipe.
3. **`LOG_DROPPED` là chỉ số quá tải.** Hiện nay quá tải log biểu hiện thành "bot đứng im", tức là không phân biệt được với quá tải server.

## 5. `mapdata`: tách dữ liệu bất biến khỏi bộ nạp

**Lỗi mà cấu trúc hiện tại cho phép**: [02 §13](02-diem-dut-gay-logic.md#13-mapdatalibrary-một-mutex-toàn-cục-qua-cả-io--giải-nén). `Library` vừa là cache, vừa là bộ nạp, vừa là API tìm đường, và tất cả dùng chung một `sync.Mutex`. Cấu trúc đó **buộc** mọi lần tìm đường phải đi qua khoá của bộ nạp.

**Đổi thành ba lớp**:

```text
MapRuntime   (bất biến sau khi dựng: lưới, vật cản, tập ô tránh)
             mọi phương thức tìm đường nằm ở đây, KHÔNG có khoá nào

Loader       nạp MapRuntime từ DB; singleflight theo tài nguyên
             khoá chỉ bảo vệ bảng "đang nạp", KHÔNG giữ qua IO

Library      cache map[int32]*MapRuntime dưới RWMutex; đường trúng cache
             chỉ RLock rồi trả con trỏ và nhả ngay
```

Sau đó `Route` trở thành:

```go
runtime, err := l.get(mapID)     // RLock, nhả ngay; trượt thì qua Loader
if err != nil { return Route{}, err }
return runtime.Route(from, to)   // KHÔNG giữ khoá nào của Library
```

Vì `MapRuntime` bất biến, nhiều goroutine dùng chung một con trỏ là an toàn tuyệt đối, và việc `evict` xoá nó khỏi cache không ảnh hưởng ai đang cầm — GC lo phần còn lại. Đây cũng chính là lý do mô hình hiện tại "gần đúng": `prepare` trả con trỏ rồi mới nhả khoá. Chỉ cần làm cho tính chất đó **rõ ràng bằng kiểu dữ liệu** thay vì tình cờ.

Trần đồng thời cho A\* (`botbudget.Pathfind`) đặt ở lớp gọi, không ở `mapdata` — `mapdata` không được biết gì về bot ([mapdata/coord.go:3-5](../../bot-platform/bot-runtime/mapdata/coord.go) đã đặt nguyên tắc này).

## 6. `organization.Coordinator`: chia khoá theo tộc/bang

**Lỗi mà cấu trúc hiện tại cho phép**: [02 §12](02-diem-dut-gay-logic.md#12-coordinatorplan-dưới-một-khoá-toàn-cục-gọi-mỗi-tick). Một `sync.Mutex` bảo vệ `roles`, `teams`, `kins`, `tongs`, `friendRetries`, `events` — sáu thứ có nhịp truy cập khác nhau hàng bậc, và mọi thao tác của mọi bot đều đi qua nó. `coordinator.go` đã là 1 082 dòng.

**Đổi thành**:

| Dữ liệu | Khoá | Vì sao |
|---|---|---|
| `roles` (ảnh chụp phiên) | `sync.Map` hoặc shard theo băm tên | ghi rất dày (mỗi Tick), đọc chéo hiếm |
| `kins[name]` | một mutex **cho mỗi tộc** | FSM tộc chỉ đụng tộc của chính nó |
| `tongs[name]` | một mutex **cho mỗi bang** | như trên |
| `teams[number]` | một mutex **cho mỗi PT cấu hình** | như trên |
| `events` | hàng đợi riêng, khoá riêng | chỉ append + rút |
| `friendRetries` | shard theo nhân vật nguồn | mỗi nhân vật chỉ đụng phần của mình |

Thứ tự lấy khoá phải cố định (**tong → kin → role**) để không có deadlock; ghi rõ trong doc comment của package.

Kèm theo, tách file: `coordinator.go` (1 082 dòng) hiện chứa cả điều phối, cả API admin (`TeamSummaries`, `KinSummaries`, `RequestTeamDismiss` — ~290 dòng). Đưa phần admin sang `admin_view.go`; nó có nhịp truy cập hoàn toàn khác (5 giây/lần từ `teamstatus.go`) và không nên chia khoá với đường nóng.

## 7. Thêm: lớp quan trắc toàn đàn

Không phải refactor mà là thứ **còn thiếu**, và không có nó thì không vận hành nổi 300 bot.

Hiện nay chỉ số duy nhất là `BOT_STATS` — **mỗi bot in một dòng riêng mỗi phút**. Ở 300 bot đó là 300 dòng/phút mà không có tổng nào. Không có cách nào trả lời "cả đàn đang gửi bao nhiêu gói mỗi giây" ngoài việc grep và cộng tay.

`Fleet` (§1) và `Budget` (§3) đã nắm sẵn mọi con số. Chỉ cần phơi ra:

```text
GET /v1/fleet/stats     (adminapi, đã có Basic Auth sẵn)
{
  "bots":            {"total": 300, "logged_in": 287, "reconnecting": 13},
  "packets_out_sec": {"npcrun": 24, "requestnpc": 41, "team_refresh": 8, "total": 96},
  "budget_denied":   {"npc_request": 1240, "team_refresh": 310},
  "sync_period_ms":  {"p50": 2100, "p90": 4800, "max": 11200},
  "pathfind":        {"inflight": 6, "per_sec": 31, "failures_sec": 2},
  "log_dropped":     0
}
```

`sync_period_ms` là chỉ số quan trọng nhất trong cả bảng: nó **là** mật độ region đo trực tiếp ([04 §2.3](04-phuong-an-khac-phuc.md#23-điều-khiển-mật-độ-thay-vì-điều-khiển-số-bot)), và nó là thứ duy nhất cho biết server đang chịu thế nào mà không phải đăng nhập vào server.

Thêm một dòng `FLEET_STATS` gộp ra stdout mỗi 60 giây, thay cho 300 dòng `BOT_STATS` (hạ `BOT_STATS` xuống mức `Debug`).

## 8. Thứ tự làm

Chọn theo tiêu chí: mỗi bước phải **build được và chạy thật được ngay**, không có bước nào để codebase ở trạng thái dở dang.

| Bước | Việc | Phụ thuộc | Ghi chú |
|---:|---|---|---|
| 1 | [§4](#4-botlog-không-chặn-có-trần-đo-được) `botlog` không chặn | không | độc lập hoàn toàn; làm trước vì nó chống treo |
| 2 | [§3](#3-lớp-ngân-sách-toàn-đàn-botbudget) `botbudget` (chỉ package + đấu vào `requestnpc`) | không | bật được từng loại một |
| 3 | [§1](#1-tách-tools-loginprobe-thành-package-botfleet) tách `botfleet` | 2 | thuần di chuyển; `Fleet` sở hữu `Budget` |
| 4 | [§7](#7-thêm-lớp-quan-trắc-toàn-đàn) quan trắc toàn đàn | 1, 2, 3 | phải có trước lần chạy 300 bot thật |
| 5 | [§5](#5-mapdata-tách-dữ-liệu-bất-biến-khỏi-bộ-nạp) `mapdata` ba lớp | 2 | đấu `Pathfind` vào đây |
| 6 | [§2](#2-botbehaviorbot-chuỗi-ưu-tiên-khai-báo-được) bảng ưu tiên hành vi | 3 | làm trước khi thêm hành vi mới bất kỳ |
| 7 | [§6](#6-organizationcoordinator-chia-khoá-theo-tộcbang) chia khoá coordinator | 3 | chỉ cần khi `BOT_ORGANIZATION=1` ở quy mô lớn |

Bước 1–4 nên xong **trước** lần chạy 300 bot đầu tiên; chúng cùng với nhóm P0 ở [04](04-phuong-an-khac-phuc.md#1-p0--phải-làm-trước-khi-gọi-300-bot) là điều kiện để lần chạy đó nói lên được điều gì. Bước 5–7 làm sau, dựa trên số liệu thật thu được.

## 9. Kiểm chứng

Theo cách làm việc hiện tại của dự án: **không viết file test, kiểm chứng bằng chạy thật trên server và đọc log**. Mỗi bước refactor ở trên đều có một chỉ số quan sát được tương ứng — bảng đối chiếu đầy đủ ở [06-do-luong-va-kiem-thu.md](06-do-luong-va-kiem-thu.md).

Điều kiện tối thiểu cho mỗi bước: `go build ./...` và `go vet ./...` sạch, và chuỗi log của lần chạy nhỏ (10–20 bot) không đổi so với trước khi refactor.
