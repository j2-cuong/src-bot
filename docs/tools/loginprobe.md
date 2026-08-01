# Loginprobe

## Tổng quan

`tools/loginprobe` là executable Windows chạy bot theo lệnh quản trị. Trong chế độ đầy đủ, process:

1. Đọc cấu hình database.
2. Mở kết nối MySQL account database.
3. Mở catalog account đã mã hóa và nhúng trong executable.
4. Phục hồi password change còn dang dở.
5. Provision/reconcile catalog account vào database.
6. Mở Admin API ở loopback.
7. Tìm thư mục lệnh Lua của Gameserver và chạy control queue poller.
8. Khởi tạo worker login/reconnect khi nhận HTTP hoặc TSV command.
9. Duy trì session GameServer, trả lời lock code, ping và game-code challenge.

Ngoài ra có chế độ `BOT_HANDSHAKE_ONLY` để chỉ kiểm tra security handshake với Bishop.

Tài liệu này chỉ dựa trên source hiện tại, không dùng `old_src`.

## Thành phần source

| File | Trách nhiệm |
| --- | --- |
| `main.go` | Load env file, entrypoint, Bishop/GameServer login flow, log helpers. |
| `application.go` | Bootstrap dependency, HTTP server, queue poller, signal và shutdown. |
| `config.go` | Parse env, resolve state path và tìm thư mục Gameserver. |
| `controller.go` | Backend Admin API, worker lifecycle, batch, password change, xử lý command Lua. |
| `secure.go` | Frame và stream cipher của giao thức security. |
| `gsprotocol.go` | Tách stream packet GameServer và phát hiện event cần phản hồi. |
| `hardware.go` | Tạo packet sync-end/hardware proof. |
| `public_keys_generated.go` | Bảng key dùng bởi stream cipher. |

Các package tích hợp chính:

- `accounts`: model và validation account.
- `accountvault`: catalog nhúng, credential lookup, journal password mã hóa.
- `registration`: MySQL provisioning/password update/catalog fingerprint.
- `adminapi`: HTTP transport.
- `controlqueue`: command TSV và checkpoint.
- `bishop`: tạo/parse packet Bishop login, role list/create/select.
- `machineprotect`: Windows DPAPI machine scope.

## Danh mục type và function

### `main.go`

| Symbol | Vai trò |
| --- | --- |
| `loadLocalEnvironment` | Nạp năm biến DB từ `loginprobe.env` cạnh executable nếu environment chưa đặt. |
| `main` | Load env, gọi `runApplication`, log startup error và exit `2` khi có lỗi trả về. |
| `runAccount` | Adapter từ worker controller sang `runBot`. |
| `runHandshake` | Probe riêng security handshake Bishop. |
| `runBot` | Một attempt hoàn chỉnh: Bishop login, role create/select, GameServer login và giữ session. |
| `receiveCreateRoleResult` | Bỏ qua frame không liên quan cho tới create-role response. |
| `loginGameCodeValue` | Tính response legacy cho game-code type `0`. |
| `log*` helpers | Chuẩn hóa log theo stage cho registration/login/role/GameServer. |
| `clean` | Đổi network timeout thành `timeout`, còn lại dùng `Error()`. |

### `application.go`

| Symbol | Vai trò |
| --- | --- |
| `runApplication` | Composition root và lifecycle của toàn process. |
| `ensureAccountCatalog` | Dựa vào fingerprint để provision catalog vào DB một lần cho mỗi phiên bản catalog. |
| `reconcilePasswordChanges` | Commit/rollback pending password journal sau crash. |

### `config.go`

| Symbol | Vai trò |
| --- | --- |
| `registrationConfigFromEnvironment` | Tạo `registration.Config`, kiểm tra DB port/user/name. |
| `credentialStatePath` | Trả path `loginprobe.credentials` cạnh executable. |
| `queueCheckpointPath` | Trả path `loginprobe.queue-state.bin` cạnh executable. |
| `resolveLuaCommandDirectory` | Chọn Gameserver tree rồi tạo/trả `bot-control`. |
| `gameServerDirectories` | Sinh candidate từ exe dir/cwd và tối đa 8 ancestor. |
| `configuredBool` | Parse bool nhiều alias với default. |
| `configuredInt` | Parse integer có min/max với default. |

### `controller.go`

| Symbol | Vai trò |
| --- | --- |
| `botController` | Backend quản trị, owner của worker context và active map. |
| `newBotController` | Tạo controller và context hủy worker. |
| `Close` | Cancel worker context; không wait và không đóng socket trực tiếp. |
| `ListAccounts` | Adapter sang `adminapi.Backend`, bổ sung state active/idle. |
| `LoginRole` / `LoginAccount` / `LoginTarget` | Resolve credential theo selector rồi start worker. |
| `batchStartResult` | Counter nội bộ của một batch request. |
| `StartBatch` | Chọn 10/20 record đầu catalog và start từng worker. |
| `startResolvedCredential` | Đổi duplicate-active thành `ErrConflict` và log accepted. |
| `startCredential` | Check-and-set active, copy credential và spawn reconnect loop. |
| `ChangeAccountPassword` | Journal-first password transaction và xử lý DB result mơ hồ. |
| `luaCommandProcessor` | Adapter `controlqueue.Processor` sang controller. |
| `validateLuaCommand` | Policy admin role và cửa sổ timestamp ±5 phút. |

### Protocol helpers

| File/symbol | Vai trò |
| --- | --- |
| `securityStream` | Giữ connection và send/receive cipher state riêng. |
| `acceptSecurity` | Parse handshake 42 byte và tạo stream. |
| `decodeHandshakeKey` | Chuyển key wire format sang stream state. |
| `send` / `recv` | Frame + encrypt hoặc read frame + decrypt. |
| `readFrame` | Đọc prefix length và payload bằng `io.ReadFull`. |
| `cryptBuffer` | Legacy XOR keystream dựa vào bảng public key. |
| `gsEvents` | Các event trích ra từ một lần feed stream. |
| `gsProtocolStream` | Buffer packet gameplay qua ranh giới security frame. |
| `loadProtocolSizes` | Fixed-size table đang nhắm protocol version 79. |
| `gsDynamicPacketSize` | Tính size packet dynamic từ WORD length. |
| `pending` | Quan sát protocol/size/buffer hiện chờ; helper chẩn đoán nội bộ. |
| `feed` | Ghép stream, parse packet hoàn chỉnh và phát event. |
| `inspectGSProtocols` | Parse một payload độc lập; helper kiểm tra không giữ buffer. |
| `buildSyncEnd` | Tạo hardware sync-ack packet 17 byte. |
| `hardwareRand` | PRNG legacy dùng trong hardware proof. |

## Build và artifact

Build chuẩn hiện tại chạy:

```powershell
cd D:\Soucre\dev_kiemthe\src-bot\build
.\build-loginprobe.bat
```

Script thực hiện:

1. Kiểm tra Go, `bot-platform/go.mod`, `data_account/data.txt` và env template.
2. Tạo `build/loginprobe.env` từ template nếu chưa có.
3. Từ chối key lạ trong file env; chỉ cho phép năm key `BOT_DB_*`.
4. Chạy `go run ./tools/accountpack` để mã hóa catalog cho máy Windows hiện tại và sinh `bot-runtime/accountvault/embedded_data_generated.go`.
5. Build static với `CGO_ENABLED=0`, `-trimpath`, bỏ symbol/debug/build ID.
6. Chỉ stage `loginprobe.exe` và `loginprobe.env`.
7. Quét executable để phát hiện username/password/role plaintext từ file account.
8. Giữ lại runtime state hợp lệ trong deployment directory.
9. Xóa legacy plaintext `loginprobe.queue-state.json` nếu tồn tại.
10. Kiểm tra deployment chỉ chứa file thuộc allow-list và in SHA-256 executable.

Deployment directory `build/bot-platform` cho phép:

```text
loginprobe.exe
loginprobe.env
loginprobe.credentials
loginprobe.queue-state.bin
```

Hai file state cuối được tạo/preserve khi runtime hoạt động.

### Ràng buộc machine-bound

Catalog nhúng được accountpack bảo vệ bằng Windows DPAPI machine scope. Journal credential và queue checkpoint cũng dùng DPAPI. Vì vậy:

- Nên build và chạy trên cùng máy.
- Copy executable/state sang máy khác có thể làm decrypt thất bại.
- Build package trên non-Windows có thể compile nhánh unsupported nhưng runtime mở catalog/file checkpoint không hoạt động do `machineprotect.ErrUnsupported`.

## Cấu hình

### File `loginprobe.env`

`main` tìm file cạnh executable, không tìm theo current working directory:

```text
<directory-of-loginprobe.exe>\loginprobe.env
```

Chỉ các key sau được loader đọc:

```dotenv
BOT_DB_HOST=127.0.0.1
BOT_DB_PORT=3306
BOT_DB_USER=bot_writer
BOT_DB_PASSWORD=replace-me
BOT_DB_NAME=jxaccount
```

Parser đơn giản:

- Trim toàn dòng.
- Tách ở dấu `=` đầu tiên.
- Chỉ nhận key trong allow-list.
- Không override biến môi trường đã có giá trị.
- Trim value trước khi `os.Setenv`.
- Dòng comment/không hợp lệ bị bỏ qua gián tiếp vì key không nằm allow-list.
- Không hỗ trợ quote/unescape; dấu quote trở thành một phần value.

Build script kiểm tra chặt hơn runtime loader: dòng không comment và không thuộc `BOT_DB_(HOST|PORT|USER|PASSWORD|NAME)=...` làm build thất bại.

### Toàn bộ biến môi trường runtime

| Biến | Mặc định | Phạm vi | Ghi chú |
| --- | --- | --- | --- |
| `BOT_DB_HOST` | `127.0.0.1` | Full mode | Blank được registration đổi thành default. |
| `BOT_DB_PORT` | `3306` | Full mode | `1..65535`. |
| `BOT_DB_USER` | Không | Full mode | Bắt buộc; đồng thời là Basic Auth username. |
| `BOT_DB_PASSWORD` | Không | Full mode | Registration chấp nhận rỗng nhưng Admin API không, nên thực tế phải đặt. |
| `BOT_DB_NAME` | Không | Full mode | Bắt buộc. |
| `BOT_BISHOP_PORT` | `3517` | Cả hai mode | `1..65535`; kết nối `127.0.0.1`. |
| `BOT_HANDSHAKE_ONLY` | `false` | Startup | Nhận `1,true,yes,on` hoặc `0,false,no,off`, không phân biệt hoa/thường. |
| `BOT_GAME_PROTOCOL_VERSION` | `79` | Full mode | `0..255`. |
| `BOT_NATIVE_PLACE` | `1` | Full mode | `1..8`, dùng lúc tạo role. |

`BOT_BISHOP_PORT`, `BOT_HANDSHAKE_ONLY`, `BOT_GAME_PROTOCOL_VERSION` và `BOT_NATIVE_PLACE` **không được load từ `loginprobe.env`** hiện tại. Muốn đổi chúng phải đặt trong environment của process/service.

Executable không khai báo CLI flag. Mọi đối số command line bị bỏ qua bởi `main`.

### Parse số và bool

- Value số được trim, parse decimal và kiểm tra range.
- Value rỗng dùng default.
- Bool ngoài danh sách hợp lệ làm startup fail.
- Lỗi config dẫn đến `STARTUP_ERROR` và exit code `2`.

## Các đường dẫn runtime

### Credential journal

```text
<exe-dir>\loginprobe.credentials
```

File chứa password override và pending transaction đã được DPAPI bảo vệ; không phải plaintext.

### Queue checkpoint

```text
<exe-dir>\loginprobe.queue-state.bin
```

File chứa byte offset theo absolute queue path, mã hóa DPAPI machine scope.

### Tìm thư mục command

`resolveLuaCommandDirectory` bắt đầu từ hai vị trí theo thứ tự:

1. Thư mục chứa executable.
2. Current working directory.

Từ mỗi vị trí, hàm đi lên tối đa 8 cấp và thử:

```text
<ancestor>\Sever\Gameserver
```

Lưu ý source dùng chính tả `Sever`, không phải `Server`. Candidate được de-duplicate không phân biệt hoa/thường. Candidate đầu tiên tồn tại dưới dạng directory được chọn; sau đó tạo:

```text
<candidate>\bot-control
```

Nếu không tìm thấy, startup fail và thông báo toàn bộ candidate đã kiểm tra.

## Chế độ handshake-only

Khi `BOT_HANDSHAKE_ONLY=true`, ứng dụng:

1. Chỉ parse Bishop port.
2. Dial TCP `127.0.0.1:<port>` với context timeout 5 giây.
3. Đặt read deadline 3 giây.
4. Nhận security handshake bằng `acceptSecurity`.
5. In `HANDSHAKE_OK service=bishop` nếu thành công.

Chế độ này không:

- Đọc cấu hình DB còn lại.
- Kết nối MySQL.
- Mở catalog/vault.
- Mở Admin API.
- Chạy queue.
- Khởi tạo bot.

Một điểm vận hành quan trọng: `runHandshake` chỉ log lỗi rồi trả, nên `runApplication` vẫn trả `nil`; process có thể exit code `0` dù handshake thất bại. Hãy đánh giá kết quả bằng log `HANDSHAKE_OK`, không chỉ exit code.

## Lifecycle full mode

### 1. Parse cấu hình

Ứng dụng đọc Bishop port, handshake mode, game protocol version, native place và DB config. Sai range/missing required làm dừng ngay.

### 2. Mở registrar

`registration.New`:

- Kết nối MySQL qua TCP.
- Ping với timeout mặc định 5 giây.
- Pool mặc định: 10 open, 5 idle, lifetime 5 phút.
- Dùng bảng `account(loginName, password_hash)`.
- Password tương thích HomePage được lưu dưới dạng lowercase MD5 hex.

Registrar được defer `Close` khi `runApplication` kết thúc.

### 3. Mở vault

`accountvault.Open` decrypt catalog nhúng và nạp journal cạnh executable. Catalog chứa username, password, role, gender theo thứ tự file account lúc build.

Metadata có thể list ra ngoài nhưng password chỉ được trả trong `Credential` nội bộ và có tag JSON `-`.

### 4. Reconcile password pending

Mỗi pending transaction từ lần chạy trước được kiểm tra với database bằng timeout 8 giây:

- DB đã khớp password mới: `vault.Commit` và log `PASSWORD_CHANGE_RECOVERED ... committed`.
- DB không khớp: `vault.Rollback` và log `... rolled_back`.
- Query hoặc journal update lỗi: startup fail.

### 5. Provision account catalog

Ứng dụng lấy SHA-256 fingerprint của toàn bộ catalog, gồm credential, role, gender và thứ tự record.

- Nếu DB `bot_runtime_state` đã lưu cùng fingerprint: bỏ qua toàn catalog.
- Nếu chưa khớp: chạy `registrar.Ensure` tuần tự cho từng account với timeout 8 giây.
- Account chưa có được insert.
- Account đã có phải có MD5 password đúng; mismatch là lỗi.
- Chỉ khi tất cả thành công mới lưu fingerprint.
- Bất kỳ account fail nào làm startup fail sau khi đã thử hết catalog; account thành công trước đó không rollback.

Bảng `bot_runtime_state` được tạo lười nếu chưa tồn tại.

### 6. Tạo controller

Controller sở hữu:

- Vault và registrar dùng chung.
- Bishop port, protocol version và native place.
- `workerCtx` dùng để yêu cầu dừng reconnect worker.
- Map `active` khóa bằng `sync.RWMutex` theo lowercase username.

### 7. Tạo Admin API và listener

Admin API dùng DB username/password làm Basic Auth. Listener bind cứng:

```text
127.0.0.1:18080
```

Port/address không cấu hình được. Nếu DB password rỗng, `adminapi.New` fail trước khi listen.

Chi tiết endpoint xem [Admin API](../features/admin-api.md).

### 8. Tạo queue

Sau khi listener đã mở, ứng dụng mới resolve thư mục Gameserver, checkpoint và poller. Nếu bước này lỗi, listener được đóng thủ công trước khi trả.

Poller hiện dùng:

```text
Interval: 500ms
MaxLineBytes: default 4096
MaxRememberedRequests: default 4096
Checkpoint: loginprobe.queue-state.bin
```

Chi tiết xem [Control Queue](../features/control-queue.md) và [Command API](../reference/command-api.md).

### 9. Chạy service

Context gốc được cancel bởi `Ctrl+C` hoặc `SIGTERM`. Hai goroutine chạy song song:

- `http.Server.Serve(listener)`.
- `poller.Run(ctx)`.

Channel lỗi có buffer 2. Vì poller có `OnError`, lỗi poll thường chỉ được log và poller tiếp tục; goroutine poller chỉ gửi lỗi nếu `Run` trả lỗi khác cancellation.

Các log ready:

```text
ACCOUNT_CATALOG_OK records=<n> encrypted_journal="..."
BOT_START_MODE mode=gm_command_only catalog=<n> batch_options=10,20
ADMIN_API_OK address=http://127.0.0.1:18080 auth=db_credentials
BOT_COMMAND_QUEUE_OK directory="..." checkpoint="..."
```

## Controller và worker

### List account

`ListAccounts` lấy metadata theo thứ tự catalog và đọc map active dưới read lock. Không expose password. State chỉ phản ánh worker ownership, không xác nhận session GameServer đang healthy tại đúng thời điểm request.

### Resolve login

| Hàm | Selector | Mode log |
| --- | --- | --- |
| `LoginRole` | Chỉ role | `manual_role` |
| `LoginAccount` | Chỉ username | `manual_account` |
| `LoginTarget` | Username trước, rồi role | `manual_target` |

Lookup trim và không phân biệt hoa/thường. Không tìm thấy trả `adminapi.ErrNotFound`. Account đã active trả `adminapi.ErrConflict` qua `startResolvedCredential`.

### Đánh dấu active

`startCredential` khóa map, kiểm tra lowercase username, thêm active rồi mới spawn goroutine. Vì check-and-set nằm trong cùng write lock, hai lệnh đồng thời không thể khởi động hai worker cho cùng account.

Worker xóa active bằng defer khi goroutine thật sự kết thúc.

### Reconnect loop

Mỗi worker chạy:

```text
runAccount -> nếu trả về và chưa shutdown -> chờ 5 giây -> chạy lại
```

Không có giới hạn số attempt và không có exponential backoff/jitter. Điều này áp dụng cả lỗi credential vĩnh viễn và lỗi mạng tạm thời.

`runAccount` là lời gọi blocking. `workerCtx` chỉ được kiểm tra sau khi nó trả và trong thời gian chờ reconnect. Cancel controller không chủ động đóng socket Bishop/GameServer đang mở.

### Batch

`StartBatch` chỉ nhận `10` hoặc `20`:

- Chọn N record đầu tiên theo catalog source order.
- Nếu catalog ngắn hơn, chọn toàn bộ.
- Mỗi credential thiếu được log và đếm `Missing`.
- Account active được đếm `AlreadyActive`.
- Các account khác được spawn độc lập.
- Hàm trả `nil` dù có missing/already-active; kết quả được log.

Không có transaction “all-or-nothing” cho batch.

## Xử lý command Lua

`luaCommandProcessor.Process` thực hiện hai tầng:

### Policy trước dispatch

- `AdminRole` phải chính xác `Administrator` hoặc `GameMaster`.
- Timestamp phải nằm trong ±5 phút so với `time.Now()`.

Policy fail được log `BOT_COMMAND_REJECT` và trả `nil`, nghĩa là checkpoint tiến và không retry.

### Dispatch

| Action | Controller call |
| --- | --- |
| `LOGIN_ACCOUNT` | `LoginAccount` |
| `LOGIN_ROLE` | `LoginRole` |
| `LOGIN` | `LoginTarget` |
| `LOGIN_BATCH` | Parse target rồi `StartBatch` |

`ErrNotFound` và `ErrConflict` được coi là reject nghiệp vụ: log rồi trả `nil`. Chỉ lỗi nội bộ khác được trả ra poller để retry cùng dòng.

Log success/reject chứa request, action, target, admin account, admin role và server ID nhưng không chứa password.

## Password change

`ChangeAccountPassword` phối hợp vault với database để tránh mất đồng bộ khi crash.

### Happy path

```text
lookup credential
  -> vault.Begin(new password) và persist pending
  -> registrar.ChangePassword(old -> new, conditional)
  -> vault.Commit(pending) và persist override
```

### Conflict cục bộ

- Account không có: `ErrNotFound`.
- Account đã có pending change: `ErrConflict`.
- Password mới giống password hiệu lực: `ErrConflict`.
- Password sai validation: lỗi nội bộ hiện được Admin API ánh xạ `500 backend_error`, dù transport đã kiểm tra độ dài rune.

### DB error và xác minh

Nếu `ChangePassword` trả lỗi, controller dùng context nền timeout 8 giây để hỏi DB xem password mới đã có hiệu lực chưa:

- Đã có hiệu lực: commit journal, coi là success reconciled.
- Account không tồn tại hoặc old hash mismatch: rollback pending rồi trả not-found/conflict.
- Verification cũng lỗi: giữ pending để lần startup sau reconcile.
- DB lỗi khác nhưng xác minh cho thấy chưa đổi: giữ pending và trả lỗi.

Nếu DB update thành công nhưng commit journal lỗi, API trả lỗi; pending còn lại sẽ được startup reconciliation xử lý.

### Tác động tới worker đang chạy

Worker đã được tạo giữ bản copy `accounts.Account` gồm password tại thời điểm start. Password đổi trong vault không cập nhật record đang nằm trong reconnect loop. Vì không có endpoint stop/restart, worker active có thể tiếp tục reconnect bằng password cũ cho tới khi process restart hoặc worker được tạo lại sau khi kết thúc do shutdown/process lifecycle.

## Luồng protocol Bishop và GameServer

### Security framing

`acceptSecurity` chờ một frame:

- Prefix 2 byte little-endian là tổng kích thước frame, gồm cả prefix.
- Handshake payload phải đúng 42 byte.
- Byte đầu `0x20`, byte thứ hai `0`.
- Send key lấy từ payload `[8:12]`, recv key từ `[17:21]`, rồi decode.

`readFrame` từ chối tổng size `< 2` hoặc `> 65535`. `securityStream.send` copy payload, mã hóa in-memory rồi prefix length. `recv` đọc frame rồi giải mã payload.

Cipher dùng bảng `publicKeys` và state send/recv riêng. Đây là giao thức tương thích game, không nên coi như primitive bảo mật hiện đại để tái sử dụng ngoài protocol này.

`send` hiện gọi `net.Conn.Write` một lần và không kiểm tra short write (`n < len(frame)` khi error nil); packet ứng dụng đều nhỏ nhưng nếu tách helper thành library nên đổi sang write-full loop và chặn payload lớn hơn giới hạn frame `uint16`.

### Bishop login

Mỗi attempt:

1. Tạo old-login packet 203 byte, account lowercase, password MD5 hex, game version và Bishop version cố định `3`.
2. Dial `127.0.0.1:<BOT_BISHOP_PORT>` với timeout 5 giây.
3. Security handshake, read deadline 3 giây.
4. Gửi login packet với write deadline 3 giây.
5. Đọc tối đa 16 security frame, chờ login response và role list; read deadline tổng thể đặt 5 giây trên socket.
6. Login result phải có low byte bằng `1`.

Nếu role list không tới trong 16 frame hoặc trước deadline, attempt fail.

### Chọn hoặc tạo role

Role list được giải mã và parse theo thứ tự server.

- Không có role: tạo `record.RoleName` với gender và native place cấu hình.
- Có role: chỉ chấp nhận role khớp **case-sensitive** chính xác với role cấu hình.
- Không tự chọn role đầu tiên nếu tên khác.
- Không tự tạo role mới khi account đã có role khác.

Create-role response cung cấp success và reason code; reason được log bằng tên symbolic.

Sau đó client tạo role-select packet mã hóa role bằng password digest, gửi và chờ game notice protocol `0x23`, tối thiểu 59 byte.

Game notice cung cấp:

- Result tại byte `[33:37]`, phải bằng `1`.
- 16 byte login token tại `[37:53]`.
- GameServer IPv4 tại `[53:57]`.
- GameServer port little-endian tại `[57:59]`.

### GameServer login

1. Dial IP/port từ notice với timeout 3 giây.
2. Đặt deadline 8 giây cho handshake ban đầu.
3. Nhận security handshake.
4. Gửi logic-login packet 19 byte: protocol `0x42`, token 16 byte và game version ở byte cuối.
5. Xóa write deadline để không làm hỏng ping reply về sau.
6. Đọc/ghép packet stream vô hạn.

Read deadline được gia hạn 2 giây mỗi vòng. Timeout chỉ làm tiếp tục chờ, không reconnect.

### Protocol stream

`gsProtocolStream` giữ buffer giữa các security frame vì một packet gameplay có thể bị chia hoặc nhiều packet có thể nằm chung một frame.

- Protocol có fixed size dùng table version 79 trong `loadProtocolSizes`.
- Protocol không có trong table được coi là dynamic: tổng size bằng `1 + uint16(header[1:3])`.
- Size phải trong `1..1 MiB`.
- Packet chưa đủ được giữ lại cho frame sau.

Event quan trọng:

| Protocol | Event | Phản hồi |
| --- | --- | --- |
| `68` | Nhận player ID | Lưu `uint32` từ byte 1..4. |
| `67` | Sync end | Gửi hardware sync ack `0x43` một lần. |
| `165` | Login end | Đánh dấu login thành công. |
| `88` | Lock code | Gửi `0x4f` cùng code. |
| `130` | Ping | Gửi protocol `108`, server time và process elapsed ms. |
| `219` | Game code challenge | Nếu type `0`, tính value theo account và gửi protocol `183`. |

Nếu stream parser gặp unknown/invalid gameplay layout, session không bị đóng ngay; lock-code và ping event của batch đó bị bỏ để tránh phản hồi sai. Buffer/error có thể khiến parser không tiến đối với dữ liệu không hợp lệ, nên table protocol cần được cập nhật cẩn thận khi server version đổi.

### Bằng chứng login thành công

Bot log success ở sự kiện đầu tiên trong hai loại:

- Gửi sync ack thành công sau protocol `67` và đã có player ID.
- Nhận protocol login-end `165`.

Log:

```text
GAME_ENTER_OK account=<...> role=<...> evidence=sync_ack|login_end
LOGIN_OK account=<...> role=<...>
```

Sau login, disconnect được log `DISCONNECTED`; trước login, lỗi được phân loại theo stage.

### Hardware sync ack

Hardware ID và seed được suy ra deterministically từ MD5 của lowercase username. `buildSyncEnd` kết hợp player ID, hardware ID, timestamp hiện truyền `0`, seed và PRNG legacy để tạo packet 17 byte protocol `0x43`.

Hai account khác nhau thường có hardware proof khác nhau; cùng account tạo proof ổn định theo player ID.

## Đồng thời

Các vùng đồng thời chính:

| Thành phần | Mô hình |
| --- | --- |
| HTTP server | Một goroutine mỗi request theo `net/http`. |
| Queue poller | Một goroutine; các file/dòng xử lý tuần tự. |
| Controller active map | `RWMutex`, check-and-set nguyên tử theo username lowercase. |
| Vault | Package tự bảo vệ bằng `RWMutex`. |
| Registrar | `sql.DB` dùng pool, an toàn concurrent. |
| Bot worker | Một goroutine dài hạn cho mỗi account active. |
| Checkpoint store | Mutex theo absolute state path trong cùng process. |

HTTP và queue có thể cùng lúc yêu cầu một account. Active map bảo đảm chỉ một request thắng; request còn lại nhận conflict/reject.

Batch có thể spawn nhanh tối đa 20 worker; không có semaphore giới hạn tổng kết nối ngoài uniqueness theo account.

## Shutdown

### Khi nhận signal

1. Signal cancel root context.
2. Queue `Run` thấy cancellation và kết thúc.
3. Main select đi vào nhánh `ctx.Done`.
4. Tạo shutdown context 5 giây.
5. Gọi `http.Server.Shutdown` để chờ request HTTP đang chạy.
6. `runApplication` return; defer gọi `controller.Close`, `registrar.Close`.

`controller.Close` chỉ cancel `workerCtx`; không wait worker và không đóng socket active. Process exit là cơ chế kết thúc cuối cùng.

### Khi HTTP server lỗi

Goroutine gửi lỗi vào `errCh`; main cancel context rồi trả lỗi ngay. Nhánh này không gọi `server.Shutdown`, mặc dù process sẽ thoát sau `STARTUP_ERROR`.

### Khi queue lỗi

Vì cấu hình `OnError` chỉ log, lỗi đọc/checkpoint/processor thường không dừng ứng dụng và được retry mỗi 500 ms. Nếu `Run` trả lỗi non-cancellation vì lý do khác, app dừng như nhánh service error.

## Log vận hành

Các prefix chính:

| Prefix | Ý nghĩa |
| --- | --- |
| `STARTUP_ERROR` | Bootstrap/service error làm main exit code 2. |
| `HANDSHAKE_OK` | Bishop security handshake-only thành công. |
| `REGISTER_*` | Provision catalog/database. |
| `PASSWORD_CHANGE_*` | Transaction đổi password/recovery. |
| `BOT_COMMAND_QUEUE_OK` | Queue đã cấu hình và bắt đầu chạy. |
| `BOT_COMMAND_OK` | Command được dispatch thành công. |
| `BOT_COMMAND_REJECT` | Syntax/policy/not-found/conflict bị bỏ qua có chủ đích. |
| `BOT_COMMAND_ERROR` | Poll/processor/checkpoint lỗi và sẽ retry tùy trạng thái. |
| `BOT_LOGIN_ACCEPTED` | Worker đã được tạo, chưa phải login success. |
| `ACCOUNT_CONNECT_START` | Bắt đầu một attempt. |
| `RECONNECT_SCHEDULED` | Attempt trả về, chờ 5 giây. |
| `BISHOP_LOGIN_OK` | Gateway login thành công. |
| `ROLE_CREATE_OK/SKIP` | Kết quả role stage. |
| `ROLE_SELECT_OK` | Nhận game notice hợp lệ. |
| `GAME_ENTER_OK`, `LOGIN_OK` | Đã có bằng chứng login GameServer. |
| `DISCONNECTED` | Session đã từng login rồi bị mất. |

`clean(err)` chuẩn hóa mọi `net.Error` timeout thành chuỗi `timeout`; các lỗi khác giữ `Error()`.

## Lỗi và edge cases quan trọng

- `loginprobe.env` chỉ load DB keys; đặt flag runtime khác trong file không có tác dụng.
- DB password rỗng khiến Admin API config fail dù MySQL có thể cho phép password rỗng.
- Admin API credential dùng chung DB credential.
- Address Admin API và Bishop host đều hard-code loopback; chỉ port Bishop cấu hình được.
- Folder discovery phụ thuộc tên `Sever\Gameserver` và giới hạn 8 cấp ancestor.
- Listener HTTP được mở trước khi resolve queue; code đóng listener nếu bước queue bootstrap fail.
- Account provisioning không rollback những account đã tạo nếu một record sau fail.
- Fingerprint cache làm startup nhanh, nhưng DB thay đổi thủ công sau khi fingerprint đã lưu có thể không được phát hiện cho tới khi catalog fingerprint đổi hoặc state bị xóa.
- Active state bao gồm cả thời gian reconnect và session, không phải health chính xác.
- Worker lỗi vĩnh viễn retry mỗi 5 giây không giới hạn.
- Shutdown không ngắt ngay socket worker và không join goroutine.
- Password đổi không cập nhật password copy của worker đang active.
- Request đổi password đã bị cancel có thể vẫn kịp ghi pending journal trước khi DB call nhận cancellation; flow sẽ giữ pending hoặc reconcile theo kết quả xác minh.
- Handshake-only có thể exit 0 khi probe fail.
- Role match khi account đã có role là case-sensitive, trong khi lookup command/controller là case-insensitive.
- Game protocol table được hard-code cho version 79 dù env cho phép game version 0..255; đổi version có thể cần cập nhật `loadProtocolSizes`.
- Parser dynamic packet dựa vào two-byte length; protocol unknown có layout fixed nhưng không nằm table có thể làm stream mất đồng bộ.
- `issued_at_unix` dựa vào wall clock; lệch NTP hơn 5 phút làm toàn bộ command bị reject.
- Queue rejection nghiệp vụ trả `nil`, nên không thể tự retry chỉ bằng việc sửa dependency.
- DPAPI machine scope làm state/artifact không portable.

## Ví dụ chạy

### Full mode

```powershell
$env:BOT_BISHOP_PORT = "3517"
$env:BOT_GAME_PROTOCOL_VERSION = "79"
$env:BOT_NATIVE_PLACE = "1"
Set-Location D:\Soucre\dev_kiemthe\src-bot\build\bot-platform
.\loginprobe.exe
```

DB config được lấy từ `loginprobe.env` cạnh executable, trừ khi process environment đã đặt cùng key.

### Handshake-only

```powershell
$env:BOT_HANDSHAKE_ONLY = "true"
$env:BOT_BISHOP_PORT = "3517"
.\loginprobe.exe
```

Kiểm tra log phải có:

```text
HANDSHAKE_OK service=bishop
```

### Gọi Admin API

```powershell
curl.exe -u "bot_writer:secret" http://127.0.0.1:18080/v1/accounts

curl.exe -u "bot_writer:secret" `
  -H "Content-Type: application/json" `
  -d '{"role":"BotRole001"}' `
  http://127.0.0.1:18080/v1/bots/login
```

## Tái sử dụng từng phần

### Chỉ dùng bot controller pattern

Có thể tái sử dụng ý tưởng active-map + worker context cho service khác, nhưng nên cải thiện:

- Truyền hàm/session object có `Close` để cancellation ngắt socket.
- Dùng `sync.WaitGroup` hoặc `errgroup` để shutdown chờ worker.
- Thêm backoff có jitter và phân biệt permanent error.
- Không giữ password plaintext trong closure lâu hơn cần thiết.

### Chỉ dùng protocol client

Các file `secure.go`, `gsprotocol.go`, `hardware.go` đang thuộc `package main`, nên chưa phải reusable library. Muốn tái sử dụng nên tách thành package riêng, giữ test vector cho:

- Handshake key decode.
- Frame encrypt/decrypt và partial I/O.
- GS stream split/coalesce.
- Hardware sync packet.
- Game-code response.

Không dùng cipher này cho dữ liệu ngoài giao thức game.

### Chỉ dùng Admin API hoặc control queue

Hai phần đã là package độc lập. Xem:

- [Admin API](../features/admin-api.md)
- [Control Queue](../features/control-queue.md)
- [Command API](../reference/command-api.md)

### Checklist triển khai mới

1. Build/pack catalog trên đúng máy Windows chạy bot.
2. Điền DB credential thật, đặc biệt password không rỗng.
3. Xác nhận đường dẫn `Sever\Gameserver` có thể được tìm từ exe hoặc working directory.
4. Giới hạn ACL cho executable, env, credential journal, checkpoint và queue.
5. Không expose port 18080 ra mạng không tin cậy.
6. Đồng bộ thời gian giữa GameServer và bot host.
7. Theo dõi log reject/error/reconnect.
8. Có quy trình restart sau password change nếu account đang active.
9. Không chạy nhiều instance trên cùng queue/checkpoint.
10. Kiểm tra protocol table khi đổi game protocol version.
