# Log và xử lý sự cố

## 1. Định dạng log

Log là text một dòng theo kiểu:

```text
EVENT key=value key=value
```

Success/status thường ghi ra stdout. Error/reject ghi ra stderr. Hàm `clean` đổi mọi `net.Error` có timeout thành chuỗi ngắn `timeout`; lỗi khác dùng `Error()`.

Không dựa vào thứ tự log giữa nhiều account: mỗi worker chạy goroutine riêng.

## 2. Log khởi động

| Event | Ý nghĩa |
|---|---|
| `STARTUP_ERROR` | Lỗi fatal trước hoặc trong runtime; process thoát code 2 |
| `ACCOUNT_CATALOG_OK` | Vault đã giải mã và mở được; có record count và journal path |
| `BOT_START_MODE` | Chế độ điều khiển hiện tại và batch options |
| `ADMIN_API_OK` | HTTP listener đã bind thành công |
| `BOT_COMMAND_QUEUE_OK` | Queue directory và checkpoint đã sẵn sàng |
| `HANDSHAKE_OK` | Chế độ handshake-only xác nhận Bishop security handshake hợp lệ |

### Startup checklist

1. Nếu lỗi DB user/name: kiểm tra `loginprobe.env` nằm cạnh đúng executable.
2. Nếu admin API password required: đặt `BOT_DB_PASSWORD` khác rỗng.
3. Nếu decrypt embedded catalog lỗi: executable/catalog được build trên máy khác hoặc DPAPI context đã thay đổi.
4. Nếu không tìm thấy Gameserver: kiểm tra đúng spelling `Sever/Gameserver` trong tối đa 8 cấp cha.
5. Nếu bind `127.0.0.1:18080` lỗi: kiểm tra process khác đang dùng port.
6. Nếu checkpoint/journal decode lỗi: không tự xóa ngay; xác định có password override hoặc queue chưa xử lý cần khôi phục hay không.

## 3. Log provision DB

| Event | Ý nghĩa |
|---|---|
| `REGISTER_OK account=... status=created` | Account mới được insert |
| `REGISTER_OK account=... status=exists` | Account đã tồn tại và MD5 khớp |
| `REGISTER_ERROR ... stage=catalog_lookup` | Metadata có nhưng vault không resolve được credential; state bất thường |
| `REGISTER_ERROR ... stage=ensure` | Query/insert lỗi hoặc account tồn tại với hash khác |
| `REGISTER_CATALOG_SKIP` | Fingerprint đã provision trước đó |
| `REGISTER_CATALOG_DONE` | Tất cả record thành công và fingerprint đã lưu |

Nếu một account fail, vòng provision vẫn thử các account còn lại, sau đó startup trả lỗi tổng hợp và không mở service.

## 4. Log worker và reconnect

| Event | Ý nghĩa |
|---|---|
| `BOT_LOGIN_ACCEPTED` | Yêu cầu mới được chấp nhận và worker đã tạo |
| `BOT_BATCH_START` | Kết quả chọn/start batch 10 hoặc 20 |
| `ACCOUNT_CONNECT_START` | Bắt đầu một attempt của worker |
| `RECONNECT_SCHEDULED` | `runBot` đã trả về; chờ 5 giây rồi thử lại |
| `DISCONNECTED` | Phiên đã từng login thành công rồi mất kết nối |

Worker retry cả lỗi cấu hình/protocol cố định, không chỉ lỗi network tạm thời. Nếu thấy cùng account lặp lỗi mỗi 5 giây, sửa nguyên nhân hoặc restart process sau khi thay cấu hình/binary.

## 5. Log Bishop và role

| Event | Stage thường gặp | Cách hiểu |
|---|---|---|
| `BISHOP_LOGIN_ERROR` | `packet`, `send`, `receive`, `response`, `result`, `role_list` | Lỗi trước hoặc trong login Bishop |
| `BISHOP_LOGIN_OK` | - | Server trả login result `1` |
| `ROLE_CREATE_ERROR` | `config`, `build`, `send`, `response` | Tạo role không thể thực hiện |
| `ROLE_CREATE_ERROR ... reason_code` | `response` | Bishop từ chối; xem reason name |
| `ROLE_CREATE_OK` | - | Role mới tạo thành công |
| `ROLE_CREATE_SKIP` | - | Role cấu hình đã tồn tại trong role list |
| `ROLE_SELECT_ERROR` | `build`, `send`, `response`, `result` | Select role hoặc game notice lỗi |
| `ROLE_SELECT_OK` | - | Bishop trả game endpoint/token thành công |

Create-role failure names hiện có: `NONE`, `PASSWORD_INVALID`, `NOT_ALLOWED`, `UNKNOWN`, `NAME_FILTERED`, `NAME_EXISTS`, `MAX_ROLES_GATEWAY`, `MAX_ROLES_ZONE`; code ngoài bảng trả `UNRECOGNIZED`.

## 6. Log GameServer

| Event | Ý nghĩa |
|---|---|
| `GAME_ENTER_ERROR ... stage=connect` | Không kết nối được endpoint Bishop trả về |
| `GAME_ENTER_ERROR ... stage=security` | GS security handshake sai/timeout |
| `GAME_ENTER_ERROR ... stage=send` | Gửi logic login thất bại |
| `GAME_ENTER_ERROR ... stage=protocol_table` | Không load được bảng packet size; hiện hàm luôn trả map tĩnh |
| `GAME_ENTER_ERROR ... stage=receive` | Mất kết nối trước khi login được xác nhận |
| `LOGIN_ERROR ... stage=gs_sync_ack` | Nhận sync end nhưng chưa thấy player ID |
| `LOGIN_ERROR ... stage=gs_gamecode` | Server yêu cầu game-code type chưa hỗ trợ |
| `GAME_ENTER_OK ... evidence=sync_ack` | Đã gửi sync acknowledgement |
| `GAME_ENTER_OK ... evidence=login_end` | Đã nhận protocol login end |
| `LOGIN_OK` | Phiên được coi là vào game thành công |

Unknown/incomplete GS protocol không làm session chết ngay. Parser bỏ các event nhạy cảm của payload lỗi rồi tiếp tục với buffer hiện có; bảng fixed-size version 79 có thể chưa đầy đủ.

## 7. Log command queue

| Event | Ý nghĩa |
|---|---|
| `BOT_COMMAND_OK` | Command hợp lệ và controller chấp nhận |
| `BOT_COMMAND_REJECT file=... offset=...` | Lỗi parse/file-level; checkpoint sẽ bỏ qua dòng đó |
| `BOT_COMMAND_REJECT request=...` | Parse hợp lệ nhưng role/timestamp/action/state bị controller từ chối |
| `BOT_COMMAND_ERROR` | Lỗi hạ tầng từ poller/processor; dòng có thể được retry vì checkpoint chưa advance |

Reject ở controller trả `nil` cho poller để command được coi là đã xử lý và không lặp mãi. Chỉ lỗi không thuộc not-found/conflict mới bubble lên để retry.

### Các reject phổ biến

- `admin role is not allowed`: chỉ chấp nhận chính xác `Administrator` hoặc `GameMaster`, có phân biệt hoa thường.
- `command timestamp is outside the allowed window`: clock lệch hơn 5 phút hoặc command quá cũ/tương lai.
- `server id ... does not match queue file`: field ID khác ID trong filename.
- `batch target must be 10 or 20`: batch ngoài hai giá trị hỗ trợ.
- `login_rejected`/conflict: account đã có worker active.

## 8. Log đổi mật khẩu

| Event | Ý nghĩa |
|---|---|
| `PASSWORD_CHANGE_OK` | DB update và journal commit thành công |
| `PASSWORD_CHANGE_OK ... status=reconciled` | DB có thể đã đổi dù call trả lỗi; verify lại thấy password mới đúng |
| `PASSWORD_CHANGE_ERROR` | API operation thất bại; message cho biết pending được rollback hay giữ lại |
| `PASSWORD_CHANGE_RECOVERED ... committed` | Startup thấy DB đã dùng password pending và commit override |
| `PASSWORD_CHANGE_RECOVERED ... rolled_back` | Startup thấy DB không dùng password pending và bỏ pending |

Nếu startup kẹt ở reconcile vì DB unavailable, không xóa journal để “chạy tạm”; việc đó có thể làm runtime quay về password nhúng cũ trong khi DB đã đổi.

## 9. HTTP troubleshooting

```powershell
$pair = 'bot_writer:<db-password>'
$basic = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($pair))
Invoke-RestMethod `
  -Uri 'http://127.0.0.1:18080/healthz' `
  -Headers @{ Authorization = "Basic $basic" }
```

| HTTP | Error code | Nguyên nhân |
|---:|---|---|
| 400 | `invalid_json` | JSON sai, unknown field hoặc có dữ liệu thừa |
| 400 | `invalid_role` | Role rỗng, >31 byte hoặc có NUL |
| 400 | `invalid_username` | Username rỗng |
| 400 | `invalid_password` | Password mới không nằm trong 6..36 Unicode code point |
| 401 | `unauthorized` | Basic Auth sai hoặc thiếu |
| 404 | `not_found` | Không tìm thấy account/role |
| 409 | `login_rejected` | Role/account đã active hoặc state conflict |
| 409 | `password_change_rejected` | Pending đã tồn tại, password không đổi hoặc hash cũ mismatch |
| 413 | `request_too_large` | Body vượt 16 KiB mặc định |
| 415 | `content_type_must_be_json` | Thiếu/sai `Content-Type` |
| 500 | `backend_error` | DB, journal hoặc backend nội bộ lỗi |

## 10. Thu thập bằng chứng an toàn

- Có thể lưu log stdout/stderr nhưng cần coi username, role và admin account là dữ liệu vận hành nhạy cảm.
- Không dump `embedded_data_generated.go`, journal hoặc checkpoint lên kênh công khai.
- Khi kiểm tra account source, chỉ ghi line number và loại lỗi; không chép password.
- Khi gửi request mẫu, dùng placeholder thay vì DB credential thật.
