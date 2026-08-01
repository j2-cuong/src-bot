# Cẩm nang tái sử dụng

Tài liệu này tập trung vào việc lấy từng phần của code hiện tại để dùng lại mà không kéo theo toàn bộ `loginprobe`.

## 1. Nguyên tắc tách lớp

Các package `bot-runtime` không mở listener hoặc chạy process loop ngoài ý muốn. Chương trình gọi quyết định lifecycle:

- `adminapi.New` trả `http.Handler`, không gọi `ListenAndServe`.
- `controlqueue.NewPoller` tạo poller; caller chọn `Poll` hay `Run`.
- `registration.New` mở connection pool và caller phải `Close`.
- `bishop` chỉ build/parse byte slices.
- `accounts` chỉ đọc `io.Reader` hoặc path.
- `accountvault.Open` mở catalog nhúng và journal nhưng không truy cập DB.

Vì vậy nên tái sử dụng package trực tiếp, tránh copy function vào package `main` khác.

## 2. Parse account table

### Từ file

```go
records, err := accounts.LoadFile("data_account/data.txt")
if err != nil {
    return err
}
for _, record := range records {
    fmt.Println(record.SourceLine, record.Username, record.RoleName)
}
```

### Từ nội dung động

```go
records, err := accounts.Parse(strings.NewReader(tableText))
```

### Chỉ validate credential

```go
if err := accounts.ValidateCredentials(username, password); err != nil {
    return err
}
```

Dùng `Validate` khi có cả role/gender; dùng `ValidateCredentials` cho luồng chỉ liên quan login/password.

## 3. Đóng gói catalog theo máy

API package:

```go
records, err := accounts.LoadFile(inputPath)
if err != nil {
    return err
}
protected, err := accountvault.PackEmbedded(records)
if err != nil {
    return err
}
```

`PackEmbedded` trả ciphertext bytes, không sinh code Go. Nếu cần generated source chuẩn của dự án, gọi tool:

```powershell
go run ./tools/accountpack -input data_account/data.txt -output bot-runtime/accountvault/embedded_data_generated.go
```

Không dùng API này như encryption portable. Ciphertext chỉ có ý nghĩa trên Windows machine phù hợp.

## 4. Tra cứu account trong vault

```go
vault, err := accountvault.Open(journalPath)
if err != nil {
    return err
}

metadata := vault.List() // không có password
credential, found := vault.FindUsername("bot001")
roleCredential, foundByRole := vault.FindRole("DemoRole")
autoCredential, foundEither := vault.Find("bot001-or-role")
```

Quy tắc an toàn:

- Chỉ giữ `Credential` trong phạm vi ngắn cần đăng nhập.
- Không JSON-encode struct tự tạo có copy field `Password`.
- Dùng `List` cho UI/management.
- Lookup nội bộ không phân biệt hoa thường, nhưng caller nên kiểm tra semantics mong muốn nếu cần giữ exact spelling.

## 5. Dùng journal đổi mật khẩu

Mẫu giao dịch:

```go
change, err := vault.Begin(username, newPassword)
if err != nil {
    return err
}

if err := updateExternalStore(); err != nil {
    _ = vault.Rollback(change.ID) // chỉ rollback khi biết external store chưa đổi
    return err
}

if err := vault.Commit(change.ID); err != nil {
    return err
}
```

Nếu external update có thể “đã thành công nhưng client nhận lỗi”, phải verify trạng thái ngoài trước khi chọn commit/rollback. `tools/loginprobe` là ví dụ đầy đủ cho trường hợp này.

## 6. Đăng ký account vào MySQL

```go
registrar, err := registration.New(registration.Config{
    Host:     "127.0.0.1",
    Port:     3306,
    User:     "bot_writer",
    Password: dbPassword,
    Database: "jxaccount",
})
if err != nil {
    return err
}
defer registrar.Close()

ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
defer cancel()

status, err := registrar.Ensure(ctx, username, password)
```

Xử lý sentinel errors bằng `errors.Is`:

```go
switch {
case errors.Is(err, registration.ErrAccountNotFound):
case errors.Is(err, registration.ErrPasswordHashMismatch):
}
```

`Ensure` là idempotent nếu account tồn tại với đúng hash. Nó không update hash khác.

## 7. Dùng machine-bound protection

```go
purpose := []byte("my.product.secret.v1")
ciphertext, err := machineprotect.Protect(plaintext, purpose)
plaintextAgain, err := machineprotect.Unprotect(ciphertext, purpose)
```

Mỗi loại dữ liệu phải có purpose riêng, có version. Không tái sử dụng purpose catalog/journal/checkpoint của dự án cho dữ liệu khác.

Trên non-Windows, cả hai hàm trả `machineprotect.ErrUnsupported`.

## 8. Nhúng admin HTTP API

Implement interface:

```go
type Backend interface {
    ListAccounts(context.Context) ([]adminapi.Account, error)
    LoginRole(context.Context, string) error
    ChangeAccountPassword(context.Context, string, string) error
}
```

Sau đó:

```go
handler, err := adminapi.New(adminapi.Config{
    Username:     apiUser,
    Password:     apiPassword,
    MaxBodyBytes: 16 << 10,
}, backend)

server := &http.Server{
    Addr:              "127.0.0.1:18080",
    Handler:           handler,
    ReadHeaderTimeout: 5 * time.Second,
}
```

Backend trả:

- `adminapi.ErrNotFound` để transport map thành HTTP 404.
- `adminapi.ErrConflict` để transport map thành HTTP 409.
- Lỗi khác thành HTTP 500, không lộ error detail ra client.

## 9. Dùng command queue ở chương trình khác

### Parse một dòng

```go
command, err := controlqueue.ParseLine(lineWithoutNewline)
```

### Chạy một lần, phù hợp test/job

```go
poller, err := controlqueue.NewPoller(controlqueue.Config{
    Directory: queueDir,
    Processor: controlqueue.ProcessorFunc(func(ctx context.Context, command controlqueue.Command) error {
        return handle(command)
    }),
    Checkpoints: controlqueue.NewMemoryCheckpointStore(),
})
stats, err := poller.Poll(ctx)
```

### Chạy daemon với checkpoint durable

```go
store, err := controlqueue.NewFileCheckpointStore(statePath)
poller, err := controlqueue.NewPoller(controlqueue.Config{
    Directory:   queueDir,
    Interval:    500 * time.Millisecond,
    Processor:   processor,
    Checkpoints: store,
    OnReject:    onReject,
    OnError:     onError,
})
err = poller.Run(ctx)
```

Contract quan trọng: processor trả lỗi thì checkpoint không advance. Chỉ trả lỗi cho trường hợp thực sự muốn retry; business reject nên log và trả `nil`.

## 10. Build/parse Bishop packet

```go
loginPacket, err := bishop.BuildOldLoginPacket(user, pass, 79, 3)
loginResult, err := bishop.ParseLoginResponse(payload)

roles, err := bishop.ParseRoles(roleListPayload)

createPacket, err := bishop.BuildCreateRolePacket(roleName, gender, nativePlace)
createResult, err := bishop.ParseCreateRoleResponse(payload)

selectPacket, err := bishop.BuildRoleSelectPacket(roleName, password)
```

Các function không thực hiện framing/security stream; caller phải bọc packet trong transport tương ứng.

## 11. Tái sử dụng security stream và GS parser

`securityStream`, `acceptSecurity`, `gsProtocolStream`, `buildSyncEnd` hiện nằm trong package `main` và không exported. Muốn dùng ở tool khác, nên refactor chúng thành package runtime mới, ví dụ:

```text
bot-runtime/securestream
bot-runtime/gameserver
```

Khi refactor:

1. Giữ test vector cho handshake key và keystream.
2. Đổi `send` sang write-all loop hoặc `io.Copy`/helper tương đương.
3. Tách packet-size table theo protocol version, không dùng map version 79 cho mọi version.
4. Expose event structs có tên protocol rõ ràng thay vì raw numeric IDs.
5. Cho session nhận `context.Context` và đóng socket khi cancel.

## 12. Thêm action queue mới

Các nơi phải sửa đồng bộ:

1. Thêm constant trong `controlqueue/command.go`.
2. Thêm validation target trong `ParseLine`.
3. Thêm branch trong `luaCommandProcessor.Process`.
4. Nếu cần quyền khác, cập nhật `validateLuaCommand`.
5. Cập nhật Lua producer để luôn ghi đủ 8 field và newline cuối.
6. Thêm test parse, server ID mismatch, duplicate và checkpoint retry.
7. Cập nhật `docs/reference/command-api.md` và `docs/features/control-queue.md`.

## 13. Thêm HTTP route mới

Các bước:

1. Mở rộng `Backend` hoặc tạo interface nhỏ khác nếu không muốn phá implementer cũ.
2. Đăng ký method-aware route trong `http.ServeMux`.
3. Dùng `decodeJSON` để giữ body limit/unknown-field policy.
4. Validate field trước khi gọi backend.
5. Chỉ trả error code ổn định, không trả raw DB/network errors.
6. Route nhạy cảm vẫn phải qua `authenticate`.
7. Bổ sung timeout ở server/caller, không đặt network loop dài trong handler.

