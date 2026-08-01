# Tài liệu `src-bot`

Đây là bộ tài liệu cho toàn bộ mã nguồn hiện tại trong `src-bot`, được lập từ code đang có tại thời điểm viết. Thư mục `old_src` bị loại khỏi phạm vi vì chỉ là code gốc đã cũ để tham khảo logic.

## Bắt đầu từ đâu

1. Đọc [Kiến trúc tổng thể](architecture.md) để hiểu các thành phần và luồng chạy.
2. Đọc [Build và vận hành](build-and-run.md) để đóng gói, cấu hình và chạy `loginprobe.exe`.
3. Khi sửa một phần cụ thể, mở tài liệu module tương ứng trong bảng dưới.
4. Khi muốn lấy code dùng lại, xem [Cẩm nang tái sử dụng](reuse-cookbook.md).

## Mục lục theo nhóm

### Tổng quan và vận hành

| Tài liệu | Nội dung |
|---|---|
| [Kiến trúc tổng thể](architecture.md) | Thành phần, dependency, lifecycle, luồng đăng nhập và luồng điều khiển |
| [Build và vận hành](build-and-run.md) | Yêu cầu môi trường, build hardened, triển khai, chạy và dừng chương trình |
| [Cấu hình](configuration.md) | Toàn bộ biến môi trường, giá trị mặc định, nguồn cấu hình và hằng số vận hành |
| [Cẩm nang tái sử dụng](reuse-cookbook.md) | Cách tách và dùng lại parser, vault, DB registrar, API, queue và protocol |
| [Kiểm thử và giới hạn](testing-and-limitations.md) | Trạng thái test, rủi ro, giới hạn nền tảng và checklist thay đổi |
| [Danh mục mã nguồn](source-inventory.md) | Ánh xạ từng file hiện tại sang tài liệu giải thích |

### Tính năng runtime

| Tài liệu | Package/chức năng |
|---|---|
| [Đọc và kiểm tra danh sách tài khoản](features/accounts.md) | `bot-runtime/accounts` |
| [Kho tài khoản mã hóa](features/account-vault.md) | `bot-runtime/accountvault` |
| [Đăng ký DB và bảo vệ theo máy](features/registration-and-machine-protection.md) | `bot-runtime/registration`, `bot-runtime/machineprotect` |
| [Giao thức Bishop](features/bishop-protocol.md) | `bot-runtime/bishop` |
| [Admin HTTP API](features/admin-api.md) | `bot-runtime/adminapi` |
| [Hàng đợi lệnh GameServer/Lua](features/control-queue.md) | `bot-runtime/controlqueue` |

### Chương trình và công cụ

| Tài liệu | Chương trình |
|---|---|
| [Loginprobe](tools/loginprobe.md) | Tiến trình bot chính, controller, đăng nhập và giữ phiên |
| [Accountpack](tools/accountpack.md) | Sinh catalog mã hóa nhúng vào executable |

### Tham chiếu

| Tài liệu | Nội dung |
|---|---|
| [Giao thức mạng](reference/network-protocol.md) | Frame bảo mật, Bishop packet, GameServer stream và phản hồi challenge |
| [Định dạng lệnh](reference/command-api.md) | HTTP request/response và lệnh TSV từ Lua |
| [Định dạng dữ liệu](reference/data-formats.md) | File account, env, generated Go, journal và checkpoint |
| [Log và xử lý sự cố](reference/logging-and-troubleshooting.md) | Ý nghĩa log, lỗi khởi động, lỗi đăng nhập và cách khoanh vùng |

## Bản đồ mã nguồn

```text
src-bot/
|-- bot-platform/
|   |-- bot-runtime/
|   |   |-- accounts/          # Parse và validate file account
|   |   |-- accountvault/      # Catalog mã hóa + journal đổi mật khẩu
|   |   |-- adminapi/          # HTTP API có Basic Auth
|   |   |-- bishop/            # Packet login/create/select role
|   |   |-- controlqueue/      # Đọc TSV queue + checkpoint
|   |   |-- machineprotect/    # Windows DPAPI LocalMachine
|   |   `-- registration/      # Đồng bộ account với MySQL
|   |-- data_account/          # Dữ liệu đầu vào nhạy cảm
|   `-- tools/
|       |-- accountpack/       # Generator catalog nhúng
|       `-- loginprobe/        # Executable chính
|-- build/                     # Script build và artifact triển khai
`-- docs/                      # Bộ tài liệu này
```

## Nguyên tắc an toàn khi đọc và cập nhật tài liệu

- Không đưa username, password hoặc role thật từ `data_account/data.txt` vào tài liệu, log mẫu hay issue.
- Không sửa trực tiếp `embedded_data_generated.go`; chạy `tools/accountpack` để sinh lại.
- `loginprobe.credentials` và `loginprobe.queue-state.bin` là state mã hóa gắn với máy tạo/chạy, không phải file portable.
- Mọi mô tả protocol trong tài liệu phản ánh đúng code hiện tại; chỗ nào chưa có xác nhận từ server thật phải được ghi là giả định hoặc giới hạn.

## Kiểm chứng snapshot

Ở snapshot này đã chạy thành công:

```text
go test ./...
go vet ./...
```

Các package hiện không có file test, nên kết quả trên xác nhận compile/vet chứ chưa thay thế test hồi quy protocol, journal, queue hoặc end-to-end login. Markdown đã được kiểm tra link nội bộ, code fence và trailing whitespace; không tìm thấy credential account thật trong nội dung docs.
