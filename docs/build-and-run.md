# Build và vận hành

## 1. Yêu cầu

### Bắt buộc cho bản chạy đầy đủ

- Windows: catalog, password journal và queue checkpoint dùng Windows DPAPI LocalMachine.
- Go 1.22 trở lên trong `PATH`.
- MySQL có database chứa bảng `account(loginName, password_hash)`.
- DB user có quyền `SELECT`, `INSERT`, `UPDATE` trên bảng `account` và quyền tạo/ghi bảng `bot_runtime_state`.
- Bishop đang nghe trên loopback, mặc định `127.0.0.1:3517`.
- Có cây thư mục `Sever/Gameserver` ở một trong các thư mục cha của executable hoặc current working directory.

Tên `Sever` đang được hard-code đúng theo code hiện tại; không tự sửa thành `Server` nếu cấu trúc triển khai thực tế vẫn dùng tên này.

### Go dependency

Module: `kiemthe/bot-platform`

- Direct dependency: `github.com/go-sql-driver/mysql v1.9.3`.
- Indirect dependency: `filippo.io/edwards25519 v1.1.0` do driver MySQL kéo vào.

## 2. Quy trình build khuyến nghị

Từ root `src-bot` trên Windows:

```bat
build\build-loginprobe.bat
```

Script thực hiện toàn bộ pipeline sau:

1. Kiểm tra `bot-platform/go.mod`, `data_account/data.txt`, env template và lệnh `go`.
2. Nếu chưa có `build/loginprobe.env`, copy từ `build/loginprobe.env.example`.
3. Từ chối các entry env ngoài năm key `BOT_DB_*` để tránh vô tình đóng gói cấu hình không được runtime loader hỗ trợ.
4. Xóa và tạo lại staging directory an toàn bên trong `build`.
5. Chạy `go run ./tools/accountpack` để parse, validate, mã hóa và sinh `embedded_data_generated.go`.
6. Build static Windows executable với `CGO_ENABLED=0`, `-trimpath`, tắt VCS metadata và strip symbol/debug/build ID.
7. Chỉ cho phép `loginprobe.exe` và `loginprobe.env` xuất hiện trong staging.
8. Kiểm tra Go build ID đã bị loại bỏ.
9. Quét binary để phát hiện username/password/role plaintext từ source account.
10. Copy executable và env vào `build/bot-platform`.
11. Xóa state queue JSON plaintext kiểu cũ nếu còn.
12. Chỉ cho phép bốn file trong thư mục triển khai:
    - `loginprobe.exe`
    - `loginprobe.env`
    - `loginprobe.credentials` nếu runtime đã tạo
    - `loginprobe.queue-state.bin` nếu runtime đã tạo
13. Quét state runtime để phát hiện dữ liệu catalog plaintext.
14. In kích thước artifact và SHA-256 của executable.

Script giữ lại hai file state mã hóa khi build lại. Vì vậy đổi executable không tự xóa password override hoặc queue checkpoint.

## 3. Chuẩn bị cấu hình DB

File local để build:

```text
build/loginprobe.env
```

Mẫu:

```dotenv
BOT_DB_HOST=127.0.0.1
BOT_DB_PORT=3306
BOT_DB_USER=bot_writer
BOT_DB_PASSWORD=<secret>
BOT_DB_NAME=jxaccount
```

Không commit file có secret. `.gitignore` hiện chỉ bỏ qua `build/loginprobe.env`; file env nằm cạnh executable (`build/bot-platform/loginprobe.env`) không được rule này bao phủ và phải được quản lý/bảo vệ riêng.

Lưu ý: `adminapi.New` yêu cầu password không rỗng vì DB password đồng thời được dùng làm HTTP Basic Auth. Dù MySQL có thể cho phép password rỗng, ứng dụng đầy đủ sẽ không khởi động nếu `BOT_DB_PASSWORD` rỗng.

## 4. Chạy executable

```powershell
Set-Location D:\Soucre\dev_kiemthe\src-bot\build\bot-platform
.\loginprobe.exe
```

Các dấu hiệu startup thành công:

```text
ACCOUNT_CATALOG_OK ...
BOT_START_MODE mode=gm_command_only ...
ADMIN_API_OK address=http://127.0.0.1:18080 ...
BOT_COMMAND_QUEUE_OK ...
```

Ở lần đầu hoặc khi catalog đổi, trước các dòng trên sẽ có `REGISTER_OK` cho từng account và `REGISTER_CATALOG_DONE`.

## 5. Chạy từ source khi phát triển

Từ `bot-platform`:

```powershell
go run ./tools/accountpack -input data_account/data.txt -output bot-runtime/accountvault/embedded_data_generated.go
go run ./tools/loginprobe
```

Điều kiện quan trọng:

- `accountpack` và `loginprobe` phải chạy trên cùng máy Windows nếu muốn giải mã catalog đã sinh.
- `go run` tạo executable tạm; file `loginprobe.env` và state path được resolve cạnh executable tạm, không nhất thiết cạnh source tree. Với phát triển, đặt DB variables trực tiếp trong process environment sẽ dễ kiểm soát hơn.
- Queue directory vẫn được dò từ executable/current working directory qua các thư mục cha.

Để build trực tiếp mà không qua hardening script:

```powershell
Set-Location bot-platform
$env:CGO_ENABLED='0'
go build -o ..\build\bot-platform\loginprobe.exe ./tools/loginprobe
```

Cách này không chạy các bước kiểm tra plaintext, artifact allowlist và build ID của script chính.

## 6. Chạy kiểm tra handshake

Chế độ này không cần DB hay account vault:

```powershell
$env:BOT_HANDSHAKE_ONLY='true'
$env:BOT_BISHOP_PORT='3517'
.\loginprobe.exe
```

Kết quả tốt:

```text
HANDSHAKE_OK service=bishop
```

Biến `BOT_HANDSHAKE_ONLY` phải đặt ở process/service environment; loader của `loginprobe.env` không đọc biến này.

## 7. Vị trí file runtime

Hai file sau luôn nằm cạnh executable:

| File | Vai trò | Có thể xóa? |
|---|---|---|
| `loginprobe.credentials` | Password override và giao dịch đổi mật khẩu pending, mã hóa DPAPI | Chỉ xóa khi chấp nhận mất override/pending và quay về password nhúng |
| `loginprobe.queue-state.bin` | Byte offset đã đọc của từng queue file, mã hóa DPAPI | Có thể xóa nhưng queue cũ có thể bị đọc lại từ đầu |

Queue input nằm tại:

```text
<Gameserver>/bot-control/commands_gs_<server-id>.tsv
```

Ứng dụng tự tạo `bot-control`, nhưng thư mục `Sever/Gameserver` phải tồn tại trước.

## 8. Dừng và restart

- `Ctrl+C` hoặc `SIGTERM` hủy context chính.
- HTTP server có tối đa 5 giây để shutdown.
- Queue poller dừng ở ranh giới polling/processing theo context.
- Controller hủy worker context, nhưng kết nối bot đang nằm trong vòng đọc network chỉ quan sát việc hủy sau khi `runBot` trả về. Khi process thoát, OS sẽ đóng socket.
- Sau restart, pending password được reconcile trước khi provision catalog.
- Queue tiếp tục từ checkpoint nếu state DPAPI còn giải mã được trên cùng máy.

## 9. Di chuyển sang máy khác

Không copy nguyên bộ state từ máy A sang máy B và kỳ vọng chạy được:

1. Copy source và account input an toàn sang máy B.
2. Chạy lại `build-loginprobe.bat` trên máy B để sinh catalog DPAPI mới.
3. Không mang `loginprobe.credentials` và `loginprobe.queue-state.bin` từ máy A sang, trừ khi đã xác nhận DPAPI LocalMachine của môi trường cho phép; thông thường không cho phép.
4. Đồng bộ password hiện hành: catalog nhúng có thể đã cũ nếu password từng đổi qua API. Cần cập nhật nguồn account hoặc thiết lập lại password theo quy trình vận hành trước khi bỏ journal cũ.
5. Queue checkpoint mới bắt đầu từ 0; archive hoặc rotate file queue cũ để tránh replay.

## 10. Rollback bản build

Rollback executable nhưng giữ state cần thận trọng:

- Journal và checkpoint hiện có version `1`; bản binary cũ phải hiểu cùng format.
- Catalog fingerprint của executable cũ có thể khác, khiến startup chạy lại `Ensure` toàn catalog.
- Nếu DB password đã đổi qua API nhưng executable cũ chứa catalog trước đổi, state `loginprobe.credentials` là phần giúp giữ password mới. Không xóa state trong lúc rollback.
