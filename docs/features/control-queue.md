# Control Queue

## Phạm vi

Tài liệu này mô tả package `bot-runtime/controlqueue` trong source hiện tại:

- `command.go`: định dạng lệnh TSV và kiểm tra dữ liệu.
- `poller.go`: quét file, đọc lệnh, chống lặp trong bộ nhớ và quản lý offset.
- `checkpoint_file.go`: checkpoint bền vững, mã hóa theo máy.
- `checkpoint_replace_windows.go`: thay file nguyên tử trên Windows.
- `checkpoint_replace_other.go`: thay file và đồng bộ thư mục trên hệ điều hành khác.

Không sử dụng code trong `old_src` làm nguồn đặc tả.

Định dạng lệnh dành cho phía phát lệnh được mô tả riêng tại [Command API](../reference/command-api.md).

## Mục tiêu và ranh giới trách nhiệm

`controlqueue` là cầu nối một chiều từ lệnh dạng file do GameServer/Lua phát ra sang code Go thực thi bot. Package giải quyết các việc sau:

1. Chỉ nhận file có tên đúng chuẩn `commands_gs_<server-id>.tsv`.
2. Đọc nối tiếp từ byte offset đã xử lý gần nhất.
3. Chỉ xử lý dòng đã có ký tự xuống dòng hoàn chỉnh.
4. Kiểm tra schema và đối chiếu `server_id` trong dòng với tên file.
5. Gọi một `Processor` do ứng dụng cung cấp.
6. Chỉ tăng checkpoint sau khi dòng bị loại có chủ đích, là bản sao, hoặc xử lý thành công.
7. Ghi checkpoint bền vững và mã hóa theo máy nếu dùng `FileCheckpointStore`.

Package **không** làm các việc sau:

- Không chứa hoặc tra cứu mật khẩu.
- Không xác thực tài khoản/role quản trị; đó là trách nhiệm của `Processor`.
- Không kiểm tra tuổi của lệnh; `loginprobe` hiện kiểm tra ở lớp tích hợp.
- Không xóa, truncate hoặc rotate file queue.
- Không cung cấp khóa liên tiến trình cho nhiều consumer.
- Không bảo đảm exactly-once khi tiến trình chết giữa side effect và lần lưu checkpoint.

## API công khai

### Hằng số lệnh

| Tên | Giá trị | Ý nghĩa |
| --- | --- | --- |
| `VersionV1` | `v1` | Phiên bản schema hiện tại. |
| `ActionLogin` | `LOGIN` | Selector tương thích ngược; ứng dụng tự quyết target là username hay role. |
| `ActionLoginAccount` | `LOGIN_ACCOUNT` | Target là username. |
| `ActionLoginRole` | `LOGIN_ROLE` | Target là role name. |
| `ActionLoginBatch` | `LOGIN_BATCH` | Target chỉ được là `10` hoặc `20`. |
| `MaxTargetBytes` | `31` | Giới hạn target theo byte, không phải rune Unicode. |

### `Command`

```go
type Command struct {
    RequestID    string
    Action       string
    Target       string
    AdminAccount string
    AdminRole    string
    ServerID     int
    IssuedAtUnix int64

    SourceFile   string
    SourceOffset int64
}
```

Hai trường `SourceFile` và `SourceOffset` không đến từ TSV. `Poller` bổ sung chúng trước khi gọi `Processor`:

- `SourceFile`: basename của file, ví dụ `commands_gs_1.tsv`.
- `SourceOffset`: byte offset bắt đầu của dòng trong file.

Chúng hữu ích cho log, audit và khóa idempotency kết hợp khi cần.

### Hàm parser

`ParseLine(line string) (Command, error)` nhận **một dòng hoàn chỉnh đã bỏ line ending**. Hàm này không tự trim dữ liệu và chủ động từ chối `\r`, `\n`, NUL trong chuỗi đầu vào.

`QueueFileServerID(name string) (int, bool)` lấy basename rồi kiểm tra mẫu tên file. Giá trị hợp lệ bắt đầu từ `1`; `0`, số âm, số có zero ở đầu và suffix khác `.tsv` đều không hợp lệ.

### Processor

```go
type Processor interface {
    Process(context.Context, Command) error
}
```

`ProcessorFunc` cho phép dùng trực tiếp một function:

```go
processor := controlqueue.ProcessorFunc(func(ctx context.Context, cmd controlqueue.Command) error {
    return executeCommand(ctx, cmd)
})
```

Quy ước lỗi rất quan trọng:

- Trả `nil`: lệnh được coi là đã xử lý; poller nhớ `RequestID` và lưu checkpoint tiếp theo.
- Trả lỗi: checkpoint không tiến; cùng dòng sẽ được thử lại ở lần poll sau.
- Lỗi nghiệp vụ không cần retry nên được `Processor` tự log/chuyển thành `nil`.
- Lỗi hạ tầng tạm thời nên trả ra để giữ lại dòng.

### Checkpoint

```go
type CheckpointStore interface {
    Load(context.Context, string) (int64, error)
    Save(context.Context, string, int64) error
}
```

Key mà poller truyền vào là đường dẫn file queue đã `filepath.Clean`. `FileCheckpointStore` chuẩn hóa tiếp thành đường dẫn tuyệt đối; trên Windows còn chuyển thành chữ thường.

### Callback và thống kê

```go
type RejectedLine struct {
    File   string
    Offset int64
    Line   string
    Err    error
}

type Stats struct {
    Files      int
    Processed  int
    Rejected   int
    Duplicates int
}
```

- `OnReject` chỉ nhận lỗi cú pháp, sai server ID hoặc dòng quá dài.
- Dòng trống được bỏ qua nhưng không tăng `Rejected`.
- Lỗi `Processor`, checkpoint hoặc filesystem không đi qua `OnReject`.
- `OnError` chỉ được `Run` sử dụng để báo lỗi của cả một lần `Poll`.
- `Processed` chỉ tăng sau khi `Processor` trả `nil` **và** checkpoint lưu thành công.
- `Files` là số file thường hợp lệ đã được chọn để poll, kể cả file đó sau đó lỗi.

### Các helper nội bộ đáng chú ý

| Hàm | Vai trò |
| --- | --- |
| `readCompleteLine` | Đọc đúng một record có newline, theo dõi số byte đã consume và trạng thái quá dài/partial. |
| `trimLineEnding` | Bỏ LF bắt buộc và CR tùy chọn ngay trước LF. |
| `pollFile` | Nạp offset, xử lý truncate, parse/dispatch từng dòng và lưu checkpoint. |
| `wasSeen` / `remember` | Quản lý cửa sổ request ID FIFO trong RAM. |
| `normalizeCheckpointKey` | Absolute + clean path; lowercase trên Windows. |
| `readCheckpointFile` | Decrypt, decode và validate toàn bộ state. |
| `writeCheckpointFile` | Encode, protect, temp-write, sync và atomic replace. |
| `replaceCheckpointFile` | Implementation thay file riêng theo build target. |

## Cấu hình `Poller`

```go
type Config struct {
    Directory             string
    Interval              time.Duration
    MaxLineBytes          int
    MaxRememberedRequests int
    Processor             Processor
    Checkpoints           CheckpointStore
    OnReject              func(RejectedLine)
    OnError               func(error)
}
```

| Trường | Bắt buộc | Mặc định | Ghi chú |
| --- | --- | --- | --- |
| `Directory` | Có | Không | Được đổi thành đường dẫn tuyệt đối và clean trong `NewPoller`. |
| `Processor` | Có | Không | Consumer nghiệp vụ. |
| `Interval` | Không | `500ms` | Giá trị `<= 0` dùng mặc định. |
| `MaxLineBytes` | Không | `4096` | Độ dài sau khi bỏ `LF`/`CRLF`. Giá trị `<= 0` dùng mặc định. |
| `MaxRememberedRequests` | Không | `4096` | Kích thước cửa sổ chống trùng trong RAM. |
| `Checkpoints` | Không | `MemoryCheckpointStore` | Dùng file store cho tiến trình dài hạn. |
| `OnReject` | Không | `nil` | Quan sát dòng bị loại. |
| `OnError` | Không | `nil` | Nếu nil, `Run` dừng ngay khi `Poll` lỗi. |

`NewPoller` không yêu cầu thư mục đã tồn tại. Một thư mục chưa tồn tại được coi là queue rỗng ở thời điểm poll.

## Vòng đời một lần `Poll`

### 1. Khóa poller

`Poll` giữ mutex của `Poller` trong toàn bộ lần quét, bao gồm cả thời gian gọi `Processor` và lưu checkpoint. Vì vậy:

- Hai goroutine gọi `Poll` trên cùng instance không chạy chồng nhau.
- Các file và các dòng được xử lý tuần tự, không song song.
- Một `Processor` chạy lâu sẽ chặn toàn bộ queue.

### 2. Đọc danh sách file

`os.ReadDir` trả entry theo thứ tự tên file, nên thứ tự quét là lexicographic. Ví dụ `commands_gs_10.tsv` đứng trước `commands_gs_2.tsv`.

Poller bỏ qua:

- Tên không khớp regex `^commands_gs_([1-9][0-9]*)\.tsv$`.
- Thư mục.
- Symlink được nhận biết trực tiếp từ directory entry.
- File không phải regular file.

Lỗi `Info()` của một entry được gom lại nhưng không ngăn poller thử các entry sau.

Tương tự, lỗi khi xử lý một file dừng phần còn lại của **file đó**, nhưng `Poll` vẫn thử các file queue sau và trả lỗi tổng hợp bằng `errors.Join` khi kết thúc scan.

### 3. Nạp checkpoint và mở file

Offset âm là lỗi. Nếu kích thước file nhỏ hơn offset đã lưu, poller coi file bị truncate, đặt offset về `0` và lưu trạng thái reset trước khi đọc lại.

Nếu file mới thay thế file cũ nhưng có kích thước vẫn lớn hơn hoặc bằng offset cũ, poller không phát hiện được rotation và có thể bỏ qua phần đầu file mới. Producer nên append vào file ổn định hoặc phối hợp reset checkpoint khi rotate.

### 4. Đọc dòng hoàn chỉnh

Poller seek tới offset rồi dùng buffered reader:

- Chấp nhận `LF` và `CRLF`.
- Chỉ dòng kết thúc bằng `\n` mới được coi là hoàn chỉnh.
- Dữ liệu cuối file chưa có `\n` không bị reject và checkpoint không tiến.
- Khi producer ghi nốt `\n`, toàn bộ dòng được đọc lại từ offset cũ ở lần poll sau.
- Dòng dài hơn `MaxLineBytes` chỉ bị reject sau khi tìm thấy `\n`.
- Dòng quá dài chưa hoàn chỉnh vẫn chờ, không tiến checkpoint.

### 5. Phân loại và cập nhật offset

| Loại dòng | Gọi `Processor` | Gọi `OnReject` | Tiến checkpoint |
| --- | --- | --- | --- |
| Dòng trống | Không | Không | Có |
| Quá dài, đã có newline | Không | Có, không lưu nội dung dòng | Có |
| TSV/schema sai | Không | Có, kèm nội dung | Có |
| `server_id` khác ID trong tên file | Không | Có | Có |
| `RequestID` đã thấy | Không | Không | Có |
| Processor trả `nil` | Có | Không | Có |
| Processor trả lỗi | Có | Không | Không |
| Lưu checkpoint lỗi | Tùy giai đoạn | Không | Không bền vững |

Các dòng reject là poison message được bỏ qua có chủ đích. Muốn sửa và chạy lại chúng, phải sửa file đồng thời lùi/reset checkpoint một cách an toàn.

## `Run` và shutdown

`Run(ctx)` gọi `Poll` ngay lập tức, sau đó chờ ticker theo `Interval`:

```text
Poll ngay -> chờ interval -> Poll -> chờ interval -> ...
```

Khi `Poll` lỗi:

- Không có `OnError`: `Run` trả lỗi và dừng.
- Có `OnError`: callback được gọi, sau đó vòng lặp tiếp tục; lỗi có thể lặp lại mỗi interval.

Khi context bị hủy, `Run` trả `ctx.Err()`, thường là `context.Canceled`. Caller nên coi lỗi này là shutdown bình thường nếu chính caller đã cancel.

`Poller` không sở hữu goroutine riêng và không có `Close`. Caller sở hữu context, goroutine chạy `Run`, `Processor` và checkpoint store.

## Đồng thời, thứ tự và idempotency

### Thứ tự

- Các file: thứ tự tên lexicographic từ `os.ReadDir`.
- Trong một file: thứ tự byte từ checkpoint tới cuối file.
- Toàn poller: tuần tự vì mutex giữ xuyên suốt quá trình xử lý.

Không có thứ tự thời gian toàn cục giữa các GameServer. `IssuedAtUnix` chỉ là dữ liệu; package không dùng trường này để sort.

### Chống trùng trong RAM

Poller giữ `seen map[string]struct{}` và FIFO `seenOrder`:

- Phạm vi là toàn instance, không tách theo file/server.
- Cùng `RequestID` ở file khác vẫn bị coi là duplicate.
- Khi vượt `MaxRememberedRequests`, ID cũ nhất bị loại khỏi cửa sổ.
- Danh sách này không được persist và mất khi restart.

### Cửa sổ at-least-once

Trình tự thành công là:

```text
Processor side effect -> nhớ RequestID trong RAM -> Save checkpoint
```

Nếu `Save` lỗi sau side effect:

- Trong cùng tiến trình, lần poll sau thường nhận ra duplicate trong RAM và thử lưu checkpoint mà không gọi lại Processor.
- Nếu tiến trình chết trước khi checkpoint được lưu, restart sẽ đọc lại dòng và có thể thực hiện side effect lần nữa.

Vì vậy `Processor` nên dùng `RequestID` làm khóa idempotency bền vững nếu side effect không được phép lặp. Checkpoint không thay thế idempotency nghiệp vụ.

### Nhiều consumer

Mutex của `Poller` và `FileCheckpointStore` chỉ đồng bộ trong cùng tiến trình:

- Không chạy hai process đọc cùng queue/checkpoint.
- Không tạo hai `FileCheckpointStore` ở hai process rồi kỳ vọng chúng khóa lẫn nhau.
- `sync.Map` của file store chỉ giúp các instance trong cùng process dùng chung mutex theo đường dẫn checkpoint.

## Checkpoint store trong bộ nhớ

`NewMemoryCheckpointStore()` phù hợp cho test hoặc process ngắn hạn:

- Thread-safe bằng mutex.
- Key không được chuẩn hóa.
- Key chưa có trả offset `0`.
- `Save` từ chối offset âm.
- `Load`/`Save` bỏ qua context, nên memory store không tự trả `ctx.Err()`.
- Toàn bộ trạng thái mất khi process kết thúc.

Zero value của `MemoryCheckpointStore` vẫn dùng được cho `Save`; map sẽ được khởi tạo lười.

## Checkpoint store dạng file

### Khởi tạo và đường dẫn

```go
store, err := controlqueue.NewFileCheckpointStore("./state/controlqueue.bin")
```

- Path rỗng hoặc chỉ có whitespace bị từ chối.
- Path được đổi thành absolute và clean.
- `Path()` trả path tuyệt đối; nil receiver trả chuỗi rỗng.
- File chỉ được tạo ở lần `Save` đầu tiên.
- File chưa tồn tại tương đương state rỗng.

### Dữ liệu logic

Plaintext trước khi bảo vệ có dạng:

```json
{
  "version": 1,
  "offsets": {
    "c:\\game\\bot-control\\commands_gs_1.tsv": 1234
  }
}
```

File thực tế **không phải JSON plaintext**. JSON được bảo vệ bằng `machineprotect` với purpose:

```text
kiemthe.bot.controlqueue.checkpoint.v1
```

Trên Windows, `machineprotect` dùng DPAPI `CRYPTPROTECT_LOCAL_MACHINE`; file gắn với máy và không thể mặc định mang sang máy khác. Ngoài Windows, implementation hiện trả `machineprotect.ErrUnsupported`, vì vậy file store không hoạt động trên nền tảng đó.

### Kiểm tra khi đọc

Store từ chối:

- DPAPI decrypt lỗi hoặc purpose không khớp.
- JSON sai hoặc có dữ liệu JSON thứ hai phía sau object.
- Field lạ do decoder bật `DisallowUnknownFields`.
- Version khác `1`.
- Offset âm.
- Hai key khác nhau nhưng chuẩn hóa thành cùng đường dẫn.

Một file hỏng không tự reset; lỗi được trả về để tránh âm thầm đọc lại lệnh từ đầu.

### Ghi an toàn

Mỗi `Save` đọc toàn bộ state hiện tại, cập nhật một key rồi:

1. Marshal JSON có indent.
2. Mã hóa/bảo vệ theo máy.
3. Tạo thư mục cha với mode `0700` nếu cần.
4. Tạo temp file cùng thư mục, mode `0o600`.
5. Ghi và `Sync` temp file.
6. Đóng temp file.
7. Thay file đích nguyên tử.
8. Đồng bộ thư mục trên hệ điều hành không phải Windows.

Windows dùng `MoveFileExW` với `MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH`. Nền tảng khác dùng `os.Rename` rồi `directory.Sync()`.

Mode Unix không phải ranh giới bảo mật chính trên Windows; DPAPI mới là lớp bảo vệ nội dung.

## Ví dụ tích hợp

```go
checkpoint, err := controlqueue.NewFileCheckpointStore("./runtime/controlqueue.bin")
if err != nil {
    return err
}

poller, err := controlqueue.NewPoller(controlqueue.Config{
    Directory:   `D:\\Game\\Sever\\Gameserver\\bot-control`,
    Interval:    500 * time.Millisecond,
    Checkpoints: checkpoint,
    Processor: controlqueue.ProcessorFunc(func(ctx context.Context, cmd controlqueue.Command) error {
        // Persist cmd.RequestID with the side effect if exactly-once matters.
        return dispatch(ctx, cmd)
    }),
    OnReject: func(item controlqueue.RejectedLine) {
        log.Printf("reject file=%s offset=%d err=%v", item.File, item.Offset, item.Err)
    },
    OnError: func(err error) {
        log.Printf("queue error: %v", err)
    },
})
if err != nil {
    return err
}

ctx, cancel := context.WithCancel(context.Background())
defer cancel()
if err := poller.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
    return err
}
```

Để test xác định, gọi `Poll(ctx)` trực tiếp với `MemoryCheckpointStore` thay vì dùng ticker.

## Edge cases cần nhớ khi tái sử dụng

- `MaxTargetBytes`, độ dài admin field và request ID đều tính theo byte; Unicode nhiều byte chạm giới hạn sớm hơn số ký tự nhìn thấy.
- Parser không có cơ chế escape tab/newline. Field chứa các byte đó không thể biểu diễn trong v1.
- Một partial line giữ nguyên checkpoint; producer phải luôn kết thúc record bằng newline.
- Tên file dùng số server không có zero ở đầu.
- Rename/rotation file cùng tên có thể làm offset cũ trỏ vào nội dung mới.
- Truncate làm replay từ byte `0`; cửa sổ `seen` chỉ chặn các ID còn được nhớ trong RAM.
- Request ID phải duy nhất trên toàn bộ các file mà một poller đọc.
- `OnReject` chạy đồng bộ bên trong mutex; callback chậm sẽ làm chậm queue. `OnError` chạy sau khi `Poll` đã nhả mutex nhưng vẫn chặn vòng lặp `Run`.
- `Processor` cũng chạy đồng bộ; muốn song song phải tự thiết kế hàng đợi con, nhưng chỉ nên trả `nil` sau khi công việc đã được nhận bền vững.
- Context cancellation không thể cưỡng bức một `Processor` phớt lờ context.
- Nếu `OnError` chỉ log, lỗi checkpoint hỏng có thể được log lặp lại vô hạn theo interval.

## Checklist tái sử dụng

1. Chọn đúng một consumer process cho một thư mục queue.
2. Dùng `FileCheckpointStore` trên Windows cho runtime thật.
3. Bảo đảm producer append record hoàn chỉnh và flush/close file.
4. Sinh `RequestID` duy nhất toàn cục, không chỉ duy nhất theo server.
5. Phân biệt lỗi nghiệp vụ không retry và lỗi hạ tầng cần retry trong `Processor`.
6. Thêm idempotency bền vững nếu side effect quan trọng.
7. Theo dõi cả `OnReject` và `OnError`.
8. Có quy trình rotate/truncate phối hợp với checkpoint.
9. Cancel context khi shutdown và coi `context.Canceled` là kết thúc bình thường.
