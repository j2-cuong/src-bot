# Kiến trúc và vận hành

## 1. Thành phần

```text
data.txt -> accountpack -> embedded_data_generated.go -> loginprobe.exe
                                                            |
   Admin HTTP client --> adminapi ---.                       |
   GameServer Lua --> commands_gs_N.tsv --> controlqueue --> botController
                                                            |
                                            accountvault (DPAPI) + registration (MySQL)
                                                            |
                                              Bishop 127.0.0.1:3517 --> GameServer
```

Dependency: mỗi package `bot-runtime/*` độc lập, chỉ `tools/loginprobe` ghép lại.

- `accounts` — parse/validate, không biết gì khác.
- `machineprotect` — primitive mã hoá gắn máy.
- `accountvault` — catalog + journal, **không** chạm DB/network.
- `registration` — chỉ MySQL.
- `adminapi` — chỉ HTTP transport + interface `Backend`.
- `controlqueue` — chỉ đọc lệnh + checkpoint, gọi interface `Processor`.
- `bishop` — chỉ build/parse packet, **không** mở socket.

Điểm mở rộng: implement `adminapi.Backend`, `controlqueue.Processor`, `controlqueue.CheckpointStore`; thêm action Lua trong `command.go` + switch của `luaCommandProcessor.Process`; thêm GS protocol trong `gsProtocolStream.feed`.

## 2. Thứ tự khởi động

`main()` nạp `loginprobe.env` (chỉ 5 key `BOT_DB_*`, và chỉ khi key đó chưa có trong process env) rồi gọi `runApplication()`. Lỗi khởi động → in `STARTUP_ERROR`, exit code `2`.

Nếu `BOT_HANDSHAKE_ONLY=true`: chỉ kết nối Bishop, chờ handshake, in `HANDSHAKE_OK` rồi thoát. Không mở DB/vault/API/queue. Biến này **chỉ đọc từ process env**, không đọc từ file.

Chế độ đầy đủ, thứ tự có chủ ý — bước nào lỗi thì các bước sau không chạy:

1. Validate config Bishop, protocol version, native place, DB.
2. Mở MySQL + `PingContext`.
3. Mở catalog nhúng.
4. Reconcile các pending đổi mật khẩu còn lại.
5. So fingerprint catalog, đồng bộ account nếu cần.
6. Tạo `botController`.
7. Tạo admin API (DB credential làm Basic Auth), bind `127.0.0.1:18080`.
8. Tìm `Sever/Gameserver`, tạo `bot-control/`, mở checkpoint mã hoá.
9. Chạy HTTP server + queue poller trên 2 goroutine.
10. Chờ `Ctrl+C` / `SIGTERM` / lỗi fatal. Signal → shutdown HTTP timeout 5 s; goroutine lỗi → trả lỗi ngay.

## 3. Build

```bat
build\build-loginprobe.bat
```

Pipeline: kiểm tra tiền đề → tạo `build/bot-platform/loginprobe.env` từ `.example` nếu thiếu → từ chối key env không được hỗ trợ → chạy `accountpack` và `protocolgen` → kiểm tra rồi stage `mapdata.db` nếu có → build Windows static (`CGO_ENABLED=0`, `-trimpath`, tắt VCS metadata, strip symbol/debug/build ID) → xác nhận đã strip build ID → **quét binary tìm plaintext username/password/role** → copy sang `build/bot-platform` → đồng bộ đúng 9 Lua vào cây `Sever/Gameserver` + `Sever/Gamecenter` → chỉ cho phép runtime/state và manifest Lua đã biết → quét state tìm dữ liệu plaintext → in kích thước + SHA-256 của executable và dữ liệu địa hình.

Nguồn dữ liệu địa hình chuẩn là `build/bot-platform/mapdata.db`, sinh bằng `go run ./tools/mapdb -assets ..\build\map-assets-extracted -gs "<Gameserver>" -out ..\build\bot-platform\mapdata.db`; có thể chỉ định file khác bằng biến build-time `BOT_MAPDATA_SOURCE`. Nếu nguồn không tồn tại, build vẫn thành công nhưng xóa file deploy cũ để runtime không âm thầm dùng dữ liệu stale. `BOT_MAPDATA_PATH` là override lúc chạy và bình thường nên để trống để bot đọc `mapdata.db` cạnh executable.

Build lại **giữ nguyên** hai file state mã hoá: đổi executable không tự xoá password override hay queue checkpoint.

Yêu cầu: Windows (DPAPI), Go ≥ 1.22, MySQL có bảng `account(loginName, password_hash)` + quyền tạo/ghi `bot_runtime_state`, Bishop nghe loopback, và có cây `Sever/Gameserver` ở thư mục cha nào đó.

Module `kiemthe/bot-platform`, direct dep duy nhất `github.com/go-sql-driver/mysql v1.9.3`.

## 4. Cấu hình

Hai nguồn: process environment (ưu tiên cao) và file `loginprobe.env` cạnh executable. Loader chỉ set key từ file nếu key đó đang rỗng trong env.

| Biến | Mặc định | Hợp lệ | Nguồn |
|---|---:|---|---|
| `BOT_DB_HOST` | `127.0.0.1` | khác rỗng | file hoặc process |
| `BOT_DB_PORT` | `3306` | `1..65535` | file hoặc process |
| `BOT_DB_USER` | *(bắt buộc)* | khác rỗng | file hoặc process |
| `BOT_DB_PASSWORD` | *(bắt buộc)* | khác rỗng | file hoặc process |
| `BOT_DB_NAME` | *(bắt buộc)* | khác rỗng | file hoặc process |
| `BOT_BISHOP_PORT` | `3517` | `1..65535` | **chỉ process** |
| `BOT_HANDSHAKE_ONLY` | `false` | `1/true/yes/on` hoặc `0/false/no/off` | **chỉ process** |
| `BOT_GAME_PROTOCOL_VERSION` | `79` | `0..255` | **chỉ process** |
| `BOT_NATIVE_PLACE` | `1` | `1..8` | **chỉ process** |
| `BOT_ONBOARD` | `true` | `1/true/yes/on` hoặc `0/false/no/off` | **chỉ process** |

Biến hành vi khác (`BOT_TEAM_AUTO_ACCEPT`, `BOT_MOVEMENT`, `BOT_MOUNT`, `BOT_FOLLOW_LEADER`, `BOT_TELEPORT_ITEM`, `BOT_ITEM_GRANT`, `BOT_GRANT_COUNT`, `BOT_FOLLOW_*`, `BOT_IDLE_*`, `BOT_MAX_NEW_REGIONS_PER_MINUTE`, `BOT_TEAM_WHITELIST`) đọc trong `behaviorConfigFromEnvironment` (`tools/loginprobe/runtime.go`), đều **chỉ process**.

**Môn phái và hệ phái KHÔNG có biến môi trường.** Chúng là thuộc tính của từng nhân vật, nằm ở bảng tạo nhân vật `data_account/data.txt` (cột `Môn phái`, `Hệ phái`) — xem [phase2/07 §2](phase2/07-hien-thuc-trong-bot.md#2-cấu-hình-nằm-ở-bảng-tạo-nhân-vật). `BOT_ONBOARD` chỉ là công tắc dừng khẩn cho cả tính năng.

Hằng số chưa cấu hình được (hard-code): admin API `127.0.0.1:18080`, body limit 16 KiB, HTTP timeout 5/10/15/60 s, queue poll 500 ms, queue max line 4096 B, nhớ 4096 request ID, cửa sổ lệnh Lua ±5 phút, reconnect 5 s, Bishop connect 5 s / handshake 3 s.

`registration.Config` còn có `Timeout`/`ReadTimeout`/`WriteTimeout` 5 s, `MaxOpenConns` 10, `MaxIdleConns` 5, `ConnMaxLifetime` 5 phút — không expose ra env.

## 5. Log

Thành công ra **stdout**, lỗi ra **stderr**. Định dạng `KEY key=value`, giá trị lỗi được `clean()` (timeout → `timeout`).

| Log | Nghĩa |
|---|---|
| `STARTUP_ERROR` | Chết lúc khởi động, exit 2 |
| `ACCOUNT_CATALOG_OK` / `REGISTER_*` | Catalog + đồng bộ DB |
| `PASSWORD_CHANGE_OK` / `_ERROR` / `_RECOVERED` | Journal mật khẩu |
| `ADMIN_API_OK` / `BOT_COMMAND_QUEUE_OK` | Hai service đã sẵn sàng |
| `BOT_COMMAND_OK` / `_REJECT` / `_ERROR` | Lệnh từ Lua |
| `BOT_LOGIN_ACCEPTED` / `BOT_BATCH_START` | Controller nhận lệnh |
| `ACCOUNT_CONNECT_START` / `RECONNECT_SCHEDULED` | Vòng đời worker |
| `BISHOP_LOGIN_OK` / `_ERROR` | Giai đoạn Bishop |
| `ROLE_CREATE_OK` / `_SKIP` / `_ERROR`, `ROLE_SELECT_OK` / `_ERROR` | Nhân vật |
| `GAME_ENTER_OK` + `LOGIN_OK` | Đã vào game (`evidence=sync_ack` hoặc `login_end`) |
| `DISCONNECTED` | Rớt sau khi đã vào game |
| `LOGIN_ERROR stage=...` | Lỗi chung, `stage` chỉ ra bước hỏng |

Khoanh vùng nhanh: có `BISHOP_LOGIN_OK` mà không có `ROLE_SELECT_OK` → vấn đề role/catalog. Có `ROLE_SELECT_OK` mà không có `GAME_ENTER_OK` → vấn đề GameServer stream (thường là bảng protocol, xem [features.md §7](features.md#7-vào-gameserver-và-giữ-phiên)). Có `LOGIN_OK` rồi `DISCONNECTED` lặp lại mỗi ~5 s → worker retry loop.
