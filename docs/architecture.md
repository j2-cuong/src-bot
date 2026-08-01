# Kiến trúc tổng thể

## 1. Mục tiêu hệ thống

`src-bot` hiện thực một tiến trình bot chạy cạnh cụm game Kiếm Thế với bốn trách nhiệm chính:

1. Đóng gói an toàn danh mục tài khoản và mật khẩu vào executable Windows.
2. Đảm bảo các tài khoản tồn tại trong MySQL với đúng MD5 password hash mà hệ thống game đang dùng.
3. Nhận yêu cầu đăng nhập từ admin HTTP API hoặc file lệnh do GameServer Lua ghi ra.
4. Đăng nhập qua Bishop, tạo/chọn nhân vật, kết nối GameServer và giữ phiên bằng các phản hồi protocol tối thiểu.

Hệ thống không phải một bot gameplay hoàn chỉnh. Sau khi vào game, nó chủ yếu đọc stream, nhận diện các protocol cần thiết và trả lời lock code, ping, game code hoặc sync acknowledgement để duy trì phiên.

## 2. Sơ đồ thành phần

```mermaid
flowchart LR
    A["data_account/data.txt"] --> B["tools/accountpack"]
    B --> C["accountvault/embedded_data_generated.go"]
    C --> D["loginprobe.exe"]
    D --> E["accountvault.Vault"]
    E <--> F["loginprobe.credentials\nDPAPI protected"]
    D --> G["registration.Registrar"]
    G <--> H["MySQL account + bot_runtime_state"]
    I["Admin HTTP client"] --> J["adminapi"]
    K["GameServer Lua"] --> L["commands_gs_ID.tsv"]
    L --> M["controlqueue.Poller"]
    M <--> N["loginprobe.queue-state.bin\nDPAPI protected"]
    J --> O["botController"]
    M --> O
    O --> E
    O --> P["Bishop 127.0.0.1:3517"]
    P --> Q["GameServer do Bishop trả về"]
```

## 3. Dependency giữa các package

```text
tools/accountpack
  -> accounts
  -> accountvault
       -> machineprotect

tools/loginprobe
  -> accounts
  -> accountvault -> machineprotect
  -> registration -> database/sql -> go-sql-driver/mysql
  -> adminapi
  -> controlqueue -> machineprotect
  -> bishop
```

Các package trong `bot-runtime` được thiết kế tương đối tách rời:

- `accounts` chỉ biết cách parse và validate dữ liệu tài khoản.
- `machineprotect` chỉ cung cấp primitive mã hóa/giải mã gắn với máy.
- `accountvault` sở hữu catalog và state đổi mật khẩu, không truy cập DB hay network.
- `registration` chỉ làm việc với MySQL.
- `adminapi` chỉ định nghĩa HTTP transport và interface `Backend`.
- `controlqueue` chỉ đọc lệnh, checkpoint và gọi interface `Processor`.
- `bishop` chỉ build/parse packet Bishop, không tự mở socket.
- `tools/loginprobe` là composition root, ghép tất cả phần trên thành chương trình chạy thật.

## 4. Lifecycle khởi động

Hàm `main` trong `tools/loginprobe/main.go` thực hiện:

1. Tìm `loginprobe.env` cạnh executable.
2. Chỉ nạp năm biến `BOT_DB_*` chưa tồn tại trong process environment.
3. Gọi `runApplication`.
4. Nếu lỗi khởi động, ghi `STARTUP_ERROR` và thoát với exit code `2`.

### 4.1 Chế độ handshake-only

Nếu `BOT_HANDSHAKE_ONLY=true`, chương trình:

1. Kết nối TCP đến `127.0.0.1:BOT_BISHOP_PORT` với timeout 5 giây.
2. Chờ security handshake với read deadline 3 giây.
3. In `HANDSHAKE_OK service=bishop` nếu hợp lệ rồi kết thúc.

Chế độ này không mở DB, vault, admin API hay command queue. Vì file `loginprobe.env` không nạp biến này, phải đặt nó trong môi trường của process.

### 4.2 Chế độ đầy đủ

Thứ tự khởi động là có chủ ý:

1. Đọc và validate cấu hình Bishop, protocol version, native place và DB.
2. Mở kết nối MySQL bằng `registration.Registrar` và `PingContext`.
3. Mở catalog nhúng bằng `accountvault.Open`.
4. Phục hồi các giao dịch đổi mật khẩu còn pending từ lần chạy trước.
5. So fingerprint catalog với `bot_runtime_state` và đồng bộ account khi cần.
6. Tạo `botController` quản lý worker và trạng thái `active`.
7. Tạo admin API với DB credentials làm HTTP Basic Auth.
8. Bind listener cố định `127.0.0.1:18080`.
9. Tìm thư mục `Sever/Gameserver`, tạo thư mục con `bot-control`.
10. Mở checkpoint mã hóa cạnh executable.
11. Chạy HTTP server và queue poller trên hai goroutine.
12. Chờ `Ctrl+C`, `SIGTERM` hoặc lỗi fatal từ một trong hai goroutine.
13. Nếu do signal, shutdown HTTP server với timeout 5 giây; nếu goroutine trả lỗi fatal, hàm trả lỗi ngay.
14. Registrar/controller được đóng bằng `defer` khi `runApplication` rời khỏi hàm.

Nếu bất kỳ bước 1-10 lỗi, các service phía sau không được khởi động.

## 5. Luồng provision catalog

Catalog có một SHA-256 fingerprint ổn định dựa trên username, password, role và gender đã validate.

```mermaid
sequenceDiagram
    participant App as loginprobe
    participant Vault as accountvault
    participant DB as MySQL
    App->>Vault: Fingerprint()
    App->>DB: đọc bot_runtime_state/account_catalog_sha256
    alt fingerprint khớp
        App-->>App: bỏ qua toàn bộ vòng Ensure
    else chưa có hoặc khác
        loop từng account
            App->>Vault: FindUsername()
            App->>DB: Ensure(username, password)
            DB-->>App: created / exists / mismatch / error
        end
        App->>DB: upsert fingerprint
    end
```

`Ensure` không âm thầm đổi password của account đã tồn tại. Nếu MD5 hash khác, startup thất bại sau khi báo account lỗi. Chỉ API đổi mật khẩu mới thực hiện update có kiểm tra hash cũ.

## 6. Luồng nhận lệnh

### 6.1 HTTP admin API

HTTP API chỉ nghe loopback và yêu cầu Basic Auth. Luồng hiện có:

- Liệt kê account metadata và trạng thái `idle`/`active`.
- Đăng nhập theo role name.
- Đổi password account bằng giao dịch có journal.

API không cung cấp plaintext password. Đăng nhập theo username, target tự dò và batch 10/20 hiện chỉ được controller/queue sử dụng, không có HTTP route tương ứng.

### 6.2 Queue từ GameServer Lua

Lua append lệnh TSV vào `commands_gs_<id>.tsv`. Poller mỗi 500 ms:

1. Chỉ nhận regular file đúng tên, bỏ qua directory và symlink.
2. Đọc từ byte offset đã checkpoint.
3. Chỉ xử lý dòng hoàn chỉnh có newline; dòng cuối chưa hoàn chỉnh được giữ cho lần sau.
4. Parse đúng 8 field, validate action, server ID, request ID và kích thước.
5. Loại request ID trùng trong bộ nhớ gần nhất.
6. Controller kiểm tra admin role và timestamp trong cửa sổ +/- 5 phút.
7. Thực hiện login hoặc batch.
8. Chỉ advance checkpoint sau khi dòng bị reject hợp lệ, bị duplicate hoặc xử lý thành công.
9. Nếu processor trả lỗi hạ tầng, không advance để retry ở vòng sau.

Checkpoint được mã hóa DPAPI và ghi kiểu temp-file + sync + atomic replacement.

## 7. Luồng một bot đăng nhập

```mermaid
sequenceDiagram
    participant C as botController
    participant B as Bishop
    participant G as GameServer
    C->>C: đánh dấu username active
    loop mỗi lần kết nối
        C->>B: TCP + security handshake
        C->>B: old login packet
        B-->>C: login result + role list
        alt chưa có role
            C->>B: create role
            B-->>C: create result
        end
        C->>B: select role
        B-->>C: IP, port, token, result
        C->>G: TCP + security handshake
        C->>G: logic login 0x42
        loop giữ phiên
            G-->>C: GS protocol stream
            C->>G: lock-code/ping/game-code/sync replies khi cần
        end
        C->>C: chờ 5 giây sau disconnect/lỗi
    end
```

Một username chỉ có tối đa một worker active trong một process. So sánh key không phân biệt hoa thường. Worker retry vô hạn mỗi 5 giây cho đến khi controller bị đóng và vòng `runBot` hiện tại trả về.

## 8. Giao dịch đổi mật khẩu

Đổi mật khẩu dùng mô hình gần giống two-phase journal để tránh DB và catalog runtime lệch nhau:

1. `Vault.Begin` validate password mới, ghi pending password đã mã hóa ra đĩa.
2. `Registrar.ChangePassword` update DB bằng điều kiện username + hash hiện tại.
3. Nếu DB thành công, `Vault.Commit` biến pending thành override chính thức.
4. Nếu lỗi rõ ràng là account không tồn tại hoặc hash cũ sai, `Vault.Rollback` xóa pending.
5. Nếu lỗi DB mơ hồ, chương trình query lại password mới:
   - Nếu đã có hiệu lực, commit journal.
   - Nếu chưa xác minh được, giữ pending để startup sau reconcile.
6. Khi khởi động, mỗi pending được đối chiếu với DB: password mới khớp thì commit, không khớp thì rollback.

## 9. Ranh giới bảo mật

- Catalog nhúng và state runtime dùng Windows DPAPI với cờ `LocalMachine`; dữ liệu gắn với máy, không gắn riêng user Windows.
- Purpose/entropy khác nhau giữa catalog, password journal và queue checkpoint để tránh dùng nhầm ciphertext.
- Admin API chỉ bind loopback nhưng dùng chính DB user/password làm Basic Auth.
- Queue không chứa password; controller resolve credential từ vault riêng.
- Password DB dùng MD5 để tương thích hệ thống game cũ. Đây là compatibility constraint, không phải cơ chế hash hiện đại.
- Log có username, role, admin account và request metadata; log không chủ động in plaintext password.

## 10. Điểm mở rộng chính

- Thay backend HTTP: implement `adminapi.Backend`.
- Thay nơi thực thi queue: implement `controlqueue.Processor`.
- Thay checkpoint: implement `controlqueue.CheckpointStore`.
- Thêm action Lua: mở rộng constants/parser trong `command.go` và switch trong `luaCommandProcessor.Process`.
- Thêm Bishop packet: giữ build/parse trong package `bishop`, để socket lifecycle ở ứng dụng.
- Thêm GS protocol: bổ sung fixed size hoặc parser biến độ dài, sau đó phát event trong `gsProtocolStream.feed`.
