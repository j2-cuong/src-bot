# Admin API

## Phạm vi

Tài liệu này mô tả package `bot-runtime/adminapi` và cách `tools/loginprobe` đang tích hợp package đó. Nguồn đặc tả là code hiện tại, không lấy từ `old_src`.

## Mục tiêu

`adminapi` cung cấp một `http.Handler` nhỏ cho các thao tác quản trị bot:

- Kiểm tra process còn phục vụ HTTP.
- Liệt kê account metadata mà không lộ credential.
- Yêu cầu đăng nhập bot theo role.
- Đổi mật khẩu account qua backend riêng của ứng dụng.

Package chỉ phụ trách HTTP transport, Basic Authentication, validation JSON và ánh xạ lỗi. Package không mở port, không cấu hình TLS, không giữ account, không truy cập database và không khởi tạo bot.

## API Go

### `Account`

```go
type Account struct {
    Username string `json:"username"`
    Role     string `json:"role"`
    Gender   string `json:"gender"`
    State    string `json:"state,omitempty"`
}
```

Đây là view không chứa password hoặc password hash. Backend chịu trách nhiệm không đưa bí mật vào các field text.

Trong `loginprobe`, `State` hiện có hai giá trị:

- `idle`: không có worker active cho username.
- `active`: account đã được đánh dấu active và worker đang login, reconnect hoặc giữ kết nối.

### `Backend`

```go
type Backend interface {
    ListAccounts(ctx context.Context) ([]Account, error)
    LoginRole(ctx context.Context, role string) error
    ChangeAccountPassword(ctx context.Context, username, newPassword string) error
}
```

Contract:

- Tôn trọng cancellation/deadline của `ctx`.
- `ListAccounts` không bao giờ trả plaintext password.
- Trả `adminapi.ErrNotFound` nếu account/role không tồn tại.
- Trả `adminapi.ErrConflict` nếu tài nguyên tồn tại nhưng trạng thái hiện tại từ chối thao tác.
- Các lỗi khác được che khỏi client thành `backend_error`.

`LoginRole` có thể chỉ enqueue/start công việc rồi trả ngay. HTTP `202 Accepted` không có nghĩa bot đã đăng nhập thành công vào GameServer.

### `Config`

```go
type Config struct {
    Username     string
    Password     string
    MaxBodyBytes int64
}
```

| Trường | Quy tắc |
| --- | --- |
| `Username` | Trim hai đầu; sau trim phải khác rỗng. |
| `Password` | Không trim; phải khác rỗng. |
| `MaxBodyBytes` | Âm là lỗi; `0` dùng mặc định `16 KiB`; dương là giới hạn body. |

`New(config, backend)` từ chối backend nil và trả `http.Handler` nhưng không tạo listener/server.

### Hàm nội bộ và middleware

| Hàm | Vai trò |
| --- | --- |
| `health` | Trả health response tĩnh. |
| `accounts` | Gọi backend, chuẩn hóa nil slice và serialize danh sách. |
| `login` | Decode/validate role, gọi `LoginRole`, trả accepted. |
| `changePassword` | Decode/validate input, gọi backend đổi password. |
| `authenticate` | Middleware Basic Auth dùng SHA-256 + constant-time compare. |
| `decodeJSON` | Kiểm tra content type, body limit, unknown/trailing JSON. |
| `securityHeaders` | Đặt cache/content/frame headers ngoài mux. |
| `writeBackendError` | Ánh xạ sentinel error sang HTTP status/code. |
| `writeJSON` | Đặt content type/status và encode JSON. |

## Xác thực và header bảo mật

Mọi route đã đăng ký đều yêu cầu HTTP Basic Authentication. Username/password cấu hình được SHA-256 một lần khi tạo handler. Mỗi request cũng được hash rồi so sánh bằng `subtle.ConstantTimeCompare`.

Chi tiết cần lưu ý:

- Username cấu hình đã trim; username client gửi không được trim.
- Password so sánh nguyên văn, bao gồm whitespace.
- Sai hoặc thiếu credential trả `401` và header:

```http
WWW-Authenticate: Basic realm="bot-admin", charset="UTF-8"
```

Wrapper ngoài cùng đặt các header sau cho mọi response đi qua mux, kể cả 404/405:

```http
Cache-Control: no-store
X-Content-Type-Options: nosniff
X-Frame-Options: DENY
```

API không tự cung cấp:

- TLS/HTTPS.
- CORS.
- CSRF token.
- Rate limit hoặc lockout.
- Access log/audit log.
- Panic recovery tùy chỉnh.

Vì dùng Basic Auth, chỉ nên bind loopback hoặc đặt sau một kênh HTTPS tin cậy. `loginprobe` hiện bind cứng `127.0.0.1:18080`.

## Quy tắc JSON chung

Hai endpoint có body áp dụng cùng decoder:

1. `Content-Type` phải parse được và media type phải chính xác là `application/json`.
2. Parameter hợp lệ như `application/json; charset=utf-8` được chấp nhận.
3. Body được giới hạn bằng `http.MaxBytesReader`.
4. Field không khai báo bị từ chối (`DisallowUnknownFields`).
5. Phải có đúng một JSON value; JSON thứ hai hoặc trailing token bị từ chối.
6. Whitespace sau object hợp lệ.

| Tình huống | HTTP | Body |
| --- | --- | --- |
| Sai/missing content type | `415` | `{"error":"content_type_must_be_json"}` |
| Body vượt giới hạn | `413` | `{"error":"request_too_large"}` |
| JSON sai, rỗng, field lạ, nhiều value | `400` | `{"error":"invalid_json"}` |

Mọi response do package tạo đều có:

```http
Content-Type: application/json; charset=utf-8
```

Encoder thêm newline cuối body.

## Endpoint

### `GET /healthz`

Health endpoint vẫn yêu cầu Basic Auth.

Response thành công:

```http
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8

{"status":"ok"}
```

Endpoint chỉ chứng minh handler đang phục vụ. Nó không ping database, không kiểm tra queue và không xác nhận worker bot đang kết nối.

Ví dụ:

```powershell
curl.exe -u "bot_writer:secret" http://127.0.0.1:18080/healthz
```

### `GET /v1/accounts`

Gọi `Backend.ListAccounts(request.Context())`.

Response:

```json
{
  "accounts": [
    {
      "username": "bot001",
      "role": "BotRole001",
      "gender": "male",
      "state": "active"
    }
  ]
}
```

Nếu backend trả slice nil, API chuẩn hóa thành array rỗng thay vì JSON `null`:

```json
{"accounts":[]}
```

Backend lỗi luôn trả:

```http
HTTP/1.1 500 Internal Server Error

{"error":"backend_error"}
```

Endpoint không phân trang, filter hoặc sort. Thứ tự do backend quyết định; `loginprobe` dùng thứ tự catalog nhúng.

### `POST /v1/bots/login`

Request:

```json
{"role":"BotRole001"}
```

Validation ở transport:

- `role` được trim hai đầu.
- Sau trim phải khác rỗng.
- Tối đa 31 byte theo `len`, không phải 31 rune.
- Không được chứa NUL.

Thành công trả `202 Accepted`:

```json
{"status":"accepted","role":"BotRole001"}
```

`loginprobe` resolve role không phân biệt hoa/thường nhưng sau đó yêu cầu text tìm được bằng `EqualFold`. Nếu worker của account đã active, backend trả conflict.

Ví dụ:

```powershell
curl.exe -u "bot_writer:secret" `
  -H "Content-Type: application/json" `
  -d '{"role":"BotRole001"}' `
  http://127.0.0.1:18080/v1/bots/login
```

### `PUT /v1/accounts/password`

Request:

```json
{
  "username": "bot001",
  "new_password": "new-secret"
}
```

Validation ở transport:

- `username` được trim và phải khác rỗng.
- Password không trim.
- Password phải dài từ 6 đến 36 Unicode rune.

Thành công:

```json
{"status":"ok","username":"bot001"}
```

Trong `loginprobe`, thao tác này là một transaction phục hồi được:

1. Ghi pending password vào journal mã hóa.
2. Đổi MD5 password trong database bằng conditional update dựa trên password cũ.
3. Commit password override trong journal.
4. Nếu kết quả DB mơ hồ, kiểm tra password mới rồi commit hoặc giữ pending để reconcile lúc khởi động sau.

HTTP success chỉ được trả sau khi flow trên hoàn thành.

Ví dụ:

```powershell
curl.exe -u "bot_writer:secret" `
  -X PUT `
  -H "Content-Type: application/json" `
  -d '{"username":"bot001","new_password":"new-secret"}' `
  http://127.0.0.1:18080/v1/accounts/password
```

## Ánh xạ lỗi backend

| Backend trả | HTTP | Mã JSON |
| --- | --- | --- |
| `ErrNotFound` | `404` | `not_found` |
| `ErrConflict` từ login | `409` | `login_rejected` |
| `ErrConflict` từ đổi password | `409` | `password_change_rejected` |
| Lỗi khác | `500` | `backend_error` |

API chủ động không đưa `err.Error()` ra response để tránh lộ database, filesystem hoặc credential detail.

Các lỗi validation riêng:

| Endpoint | HTTP | Code |
| --- | --- | --- |
| Login, role rỗng/quá dài/có NUL | `400` | `invalid_role` |
| Password, username rỗng | `400` | `invalid_username` |
| Password, độ dài ngoài 6..36 rune | `400` | `invalid_password` |

## Route không tồn tại và sai method

Package dùng method-aware pattern của `http.ServeMux` trong Go 1.22:

```text
GET /healthz
GET /v1/accounts
POST /v1/bots/login
PUT /v1/accounts/password
```

404/405 do `ServeMux` tạo không đi qua handler xác thực của endpoint và có thể là response text mặc định, không theo JSON error envelope. Tuy vậy security headers của wrapper ngoài vẫn được đặt.

Nếu consumer cần mọi route, kể cả 404/405, đều bị authenticate và trả JSON thống nhất, cần bọc/thay router ở tầng ứng dụng.

## Tích hợp hiện tại trong `loginprobe`

```go
handler, err := adminapi.New(adminapi.Config{
    Username: databaseConfig.User,
    Password: databaseConfig.Password,
}, controller)
```

Hệ quả:

- Basic Auth dùng chung `BOT_DB_USER` và `BOT_DB_PASSWORD`.
- `BOT_DB_PASSWORD` trên thực tế phải khác rỗng vì `adminapi.New` từ chối password rỗng.
- Body limit dùng mặc định 16 KiB.
- Address cố định `127.0.0.1:18080`.

`loginprobe` tự tạo `http.Server` với:

| Setting | Giá trị |
| --- | --- |
| `ReadHeaderTimeout` | `5s` |
| `ReadTimeout` | `10s` |
| `WriteTimeout` | `15s` |
| `IdleTimeout` | `60s` |
| `MaxHeaderBytes` | `16 KiB` |

Đây là trách nhiệm của caller; `adminapi.New` không áp các timeout này.

## Đồng thời và cancellation

`apiHandler` chỉ chứa backend, hash credential và body limit bất biến, nên bản thân handler dùng được đồng thời. Thread-safety thực tế phụ thuộc backend.

Request context được chuyển nguyên vẹn vào backend:

- Client ngắt kết nối hoặc server timeout có thể cancel backend call.
- Backend phải kiểm tra context và dùng API hỗ trợ context.
- Nếu backend tách worker riêng rồi trả về, worker đó cần lifecycle context riêng.

`loginprobe` làm đúng mô hình thứ hai cho login: request chỉ khởi động worker, worker sống theo `botController.workerCtx`, không sống theo request context.

## Shutdown

Package không có `Close` vì không sở hữu listener. Caller phải gọi `http.Server.Shutdown`.

`loginprobe` khi nhận `Ctrl+C`/`SIGTERM` tạo timeout shutdown 5 giây và gọi `server.Shutdown`. Khi goroutine server lỗi bất ngờ, `runApplication` trả lỗi trực tiếp; process kết thúc thay vì chạy cùng graceful-shutdown branch.

## Rủi ro và edge cases

- Health check cần credential và không phản ánh dependency health.
- Dùng DB credential làm HTTP credential làm tăng blast radius; không nên expose port ra mạng.
- Không có rate limit chống brute force.
- Username config bị trim nhưng password không trim ở API. Giá trị đọc từ file env được `loadLocalEnvironment` trim; giá trị process environment đã có sẵn không bị trim.
- Role giới hạn theo byte, password giới hạn theo rune; đây là hai semantics khác nhau.
- API chỉ kiểm tra username không rỗng; backend phải thực hiện validation/lookup đầy đủ.
- API không chặn control character trong password ngoài giới hạn rune; backend quyết định tính hợp lệ cuối cùng.
- Một backend trả slice chứa dữ liệu nhạy cảm trong `Username`, `Role`, `Gender` hoặc `State` vẫn sẽ bị serialize; interface chỉ ngăn password bằng quy ước, không thể chứng minh tự động.
- `202` từ login là accepted, không phải bằng chứng `LOGIN_OK`.
- Không có endpoint logout/stop, login theo username hoặc batch trong HTTP API hiện tại.

## Tái sử dụng package

```go
backend := &myBackend{}
handler, err := adminapi.New(adminapi.Config{
    Username:     os.Getenv("ADMIN_USER"),
    Password:     os.Getenv("ADMIN_PASSWORD"),
    MaxBodyBytes: 8 << 10,
}, backend)
if err != nil {
    return err
}

server := &http.Server{
    Addr:              "127.0.0.1:18080",
    Handler:           handler,
    ReadHeaderTimeout: 5 * time.Second,
    ReadTimeout:       10 * time.Second,
    WriteTimeout:      15 * time.Second,
    IdleTimeout:       60 * time.Second,
}
```

Checklist:

1. Cung cấp backend thread-safe và tôn trọng context.
2. Không trả credential qua `ListAccounts`.
3. Dùng credential HTTP riêng nếu triển khai ngoài môi trường hiện tại.
4. Bind loopback hoặc thêm TLS/reverse proxy an toàn.
5. Đặt timeout cho `http.Server`.
6. Ghi audit log tại backend vì package không log.
7. Phân biệt accepted và completed trong client.
8. Gọi `Shutdown` với deadline khi dừng process.
