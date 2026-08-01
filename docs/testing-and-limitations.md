# Kiểm thử, giới hạn và checklist thay đổi

## 1. Trạng thái kiểm thử hiện tại

Trong source hiện tại ngoài `old_src` không có file `*_test.go`. Vì vậy:

- `go test ./...` chủ yếu kiểm tra compile và package initialization.
- Không có regression test tự động cho packet bytes, crypto stream, account parser, journal recovery, HTTP API hay queue checkpoint.
- Những thay đổi protocol/security có rủi ro cao dù build vẫn xanh.

Nên ưu tiên khôi phục/thêm test trước khi mở rộng hành vi.

## 2. Test matrix tối thiểu nên có

### `accounts`

- Header tiếng Anh/tiếng Việt và fallback 9 cột.
- Username/password/role/gender ở biên min/max.
- Duplicate username/role không phân biệt hoa thường.
- Dòng không bắt đầu bằng `|`, thiếu cột, file rỗng, line quá dài.

### `accountvault`

- Pack/unpack round-trip qua fake protector.
- Sai version/count/checksum, duplicate record, missing generated data.
- Lookup không phân biệt hoa thường.
- Begin/Commit/Rollback và duplicate pending.
- Journal hỏng, unknown field, unknown account, crash-recovery scenarios.
- Concurrent readers/password changes.

### `machineprotect`

- Protect/Unprotect cùng machine/purpose.
- Sai purpose và ciphertext hỏng.
- Zero-length input nếu contract cho phép.
- Windows memory/free/error paths; non-Windows trả `ErrUnsupported`.

### `registration`

- Account absent, exists/hash match, exists/hash mismatch.
- Duplicate insert race.
- Conditional password update và concurrent update.
- Missing `bot_runtime_state` table, create/upsert và fingerprint validation.
- MySQL timeout/cancellation.

### `adminapi`

- Basic Auth đúng/sai, security headers.
- Method/path routing.
- Body size, content type, unknown field, multiple JSON values.
- Validation Unicode password và role byte length.
- Mapping not-found/conflict/internal errors.

### `controlqueue`

- Mọi action và malformed TSV.
- Partial line, CRLF, empty line, >4096 byte line.
- Filename/server ID mismatch, symlink/non-regular file.
- Truncate/rotate file làm reset offset.
- Processor error không advance checkpoint.
- Reject/duplicate có advance checkpoint.
- Checkpoint encryption, corruption, path normalization và atomic replace.

### `bishop` và `loginprobe`

- Golden bytes cho login/create/select packets.
- Role-list decrypt/parse với nhiều role và payload lỗi.
- Security handshake/frame/keystream test vectors.
- Partial socket write/read.
- GS stream split packet, nhiều packet trong frame, unknown protocol.
- Lock-code, ping, game-code và sync-end replies.
- Lifecycle cancel/reconnect và password-change khi worker active.

## 3. Giới hạn nền tảng và triển khai

### Windows-only cho secret state

DPAPI implementation chỉ có trên Windows. Non-Windows build có thể compile nhờ stub, nhưng `accountpack`, vault hoặc durable checkpoint sẽ trả `ErrUnsupported` khi dùng.

Ciphertext dùng `CRYPTPROTECT_LOCAL_MACHINE`, nên gắn với máy chứ không riêng Windows user. Bất kỳ principal có quyền đọc file và khả năng gọi DPAPI phù hợp trên cùng máy có thể nằm trong trust boundary.

### Catalog không portable

`embedded_data_generated.go` chứa ciphertext sinh trên máy build. Build artifact nên được sinh trên chính máy/host trust domain triển khai hoặc qua quy trình đã kiểm chứng tương đương.

### Cấu trúc thư mục hard-code

Ứng dụng chỉ dò `Sever/Gameserver`, tối đa 8 cấp cha. Không có env override cho queue directory.

## 4. Giới hạn bảo mật

### MD5 password hash

MySQL lưu lowercase MD5 để tương thích HomePage/game cũ. MD5 không chống brute-force tốt và không có salt. Không tái sử dụng cơ chế này cho hệ thống mới.

### Admin API dùng DB credentials

HTTP Basic Auth dùng trực tiếp DB username/password, không có credential riêng, rate limit hay audit store. API chỉ bind loopback và không có TLS. Nếu bị expose qua proxy/tunnel, rủi ro credential tăng đáng kể.

### Queue tin vào filesystem

`admin_role` và `admin_account` do producer ghi trong TSV. Consumer chỉ kiểm tra role name/timestamp, không có MAC/chữ ký. Bất kỳ process nào ghi được vào `bot-control` có thể giả lệnh `Administrator` hoặc `GameMaster`.

### Custom network cipher

Security stream là protocol-compatible XOR keystream, không phải encryption có authentication hiện đại. Frame không có MAC; code chỉ validate length và một số handshake byte.

### Dữ liệu nguồn nhạy cảm

`data_account/data.txt` chứa credential nguồn. Việc catalog trong executable được mã hóa không loại bỏ rủi ro của source file, backup, Git history và máy build.

## 5. Giới hạn hành vi hiện tại

### Handshake-only không phản ánh exit code thất bại

`runHandshake` chỉ ghi `LOGIN_ERROR` khi connect/handshake lỗi rồi trả về; `runApplication` vẫn trả `nil` trong chế độ này. Vì vậy probe có thể in lỗi nhưng process vẫn exit code `0`. Script giám sát nên đọc log hoặc cần sửa code nếu muốn dùng exit code làm health signal.

### Worker retry vô hạn

Mọi lỗi khiến `runBot` trả về đều được retry sau 5 giây, kể cả password sai, role sai, protocol không tương thích hay lỗi cấu hình cố định. Không có exponential backoff, max attempts hay circuit breaker.

### Không có lệnh stop một bot

Controller chỉ start và đánh dấu active. Không có API/queue action để stop một account cụ thể. `Close` chỉ hủy context chung.

### Cancel không đóng socket ngay

`runBot` không nhận context của controller. Worker chỉ kiểm tra cancel sau khi `runBot` kết thúc. Phiên GameServer khỏe có thể tiếp tục đọc cho đến khi process thực sự thoát.

### Đổi password khi bot đang active

Worker chụp `accounts.Account` và password tại thời điểm start. Sau API password change, worker đang chạy không refresh credential. Khi mất kết nối, chính worker đó tiếp tục reconnect bằng password cũ. Hiện cần restart process để worker lấy override mới.

### Fingerprint có thể che DB drift

Nếu fingerprint trong `bot_runtime_state` khớp catalog, startup bỏ qua `Ensure` từng account. Một password bị sửa trực tiếp trong DB sau lần provision có thể không được phát hiện ở startup.

### Batch chọn theo thứ tự đầu catalog

Batch 10/20 luôn lấy N record đầu tiên trong `vault.List`, không random, không round-robin và không bù thêm khi một record missing/already active.

### Trạng thái account đơn giản

Admin list chỉ trả `idle` hoặc `active`. Không phân biệt connecting, logged-in, reconnecting hay failed; không có last error/attempt/time.

### Role match có chỗ case-sensitive

Vault lookup từ API/queue không phân biệt hoa thường, nhưng khi Bishop trả role list, code chọn role bằng so sánh exact string với role cấu hình. Khác casing có thể dẫn tới “configured role is not present”.

## 6. Giới hạn protocol

### Bảng packet size cố định cho version 79

`loadProtocolSizes` hard-code layout version 79, trong khi `BOT_GAME_PROTOCOL_VERSION` cho phép `0..255`. Chạy version khác có thể làm parser lệch frame.

### Unknown packet framing

Protocol không có trong fixed map được giả định có header `ProtocolType + WORD wLength`. Nếu một unknown protocol thực ra fixed-size theo rule khác, stream có thể bị kẹt/misframe.

Khi `feed` gặp size invalid, caller hiện bỏ lỗi để giữ session nhưng buffer lỗi vẫn còn. Các payload sau có thể tiếp tục gặp cùng lỗi thay vì tự resync.

### Gửi socket chưa bảo đảm write-all

`securityStream.send` gọi `conn.Write(frame)` một lần và không kiểm tra số byte đã ghi. TCP write thường ghi đủ với frame nhỏ nhưng contract không đảm bảo; partial write có thể làm hỏng stream.

### Giá trị protocol hard-code

Nhiều offset/ID được dùng trực tiếp:

- Bishop game notice tối thiểu 59 byte; result/token/IP/port ở offset cố định.
- Logic login `0x42`, sync ack `0x43`.
- Lock-code reply `0x4f`, ping reply `108`, game-code reply `183`.
- GS event IDs và fixed sizes nằm trong source thay vì schema/versioned table.

Mọi nâng version server cần capture/golden fixture mới.

### Thiếu source của key generator

`public_keys_generated.go` ghi là được sinh bởi `tools/keygen`, nhưng tool này không có trong source tree hiện tại. Không có quy trình tái sinh có thể audit ngay trong repo.

## 7. Giới hạn queue và checkpoint

- Duplicate cache chỉ giữ 4096 request ID trong RAM. Sau eviction hoặc restart, request ID tái sử dụng ở dòng mới có thể chạy lại.
- Checkpoint theo absolute path và byte offset, không theo file identity. Replace file mới cùng path có size >= offset có thể bỏ qua phần đầu.
- File truncate về size nhỏ hơn offset sẽ reset về 0 và có thể replay.
- Dòng cuối không có newline không bao giờ được xử lý cho đến khi hoàn chỉnh.
- Poll scan entries theo thứ tự `os.ReadDir` (sorted theo filename), không có fairness phức tạp giữa file lớn/nhỏ.
- Poller giữ mutex suốt scan và processing; `Poll` không chạy song song an toàn theo kiểu tăng throughput, mà được serialize.
- Durable checkpoint phụ thuộc DPAPI Windows; state hỏng làm báo lỗi, không có repair/quarantine tự động.

## 8. Giới hạn journal

- Journal version chỉ hỗ trợ `1`, không có migration framework.
- Purpose của journal gắn với danh tính catalog (username/role/gender). Đổi các trường này có thể khiến journal cũ không giải mã được; password override cần kế hoạch migration.
- `saveJournalLocked` dùng temp file + sync + `os.Rename`, nhưng không có helper replace riêng theo Windows như checkpoint store. Cần test kỹ hành vi replace file đã tồn tại trên Windows.
- Không có lock liên process; hai `loginprobe` dùng cùng journal có thể ghi đè state. Admin port thường ngăn chạy instance thứ hai hoàn chỉnh, nhưng tool/test khác vẫn có thể mở cùng file.

## 9. Checklist trước khi merge thay đổi

1. Không đọc hoặc phụ thuộc `old_src` cho behavior runtime mới nếu chưa port/test rõ ràng.
2. Chạy `gofmt` cho file Go sửa đổi.
3. Chạy `go test ./...` và thêm test mới tương xứng rủi ro.
4. Nếu đổi account format: test parser và chạy `accountpack` trên dữ liệu redacted trước.
5. Nếu đổi catalog schema/purpose/version: có kế hoạch cho generated binary và journal cũ.
6. Nếu đổi DB query: test race/idempotency và quyền DB tối thiểu.
7. Nếu đổi protocol: thêm golden packet/capture và test split/coalesced frames.
8. Nếu đổi queue: giữ contract checkpoint retry và backward compatibility `v1` hoặc tăng version.
9. Nếu đổi admin API: cập nhật error code, body limit/auth và tài liệu command API.
10. Chạy `build/build-loginprobe.bat` để kiểm tra hardening, plaintext scan và artifact allowlist.
11. Smoke test handshake-only.
12. Smoke test một account: Bishop login, role select, GS enter, ping và reconnect.
13. Kiểm tra `git diff` không chứa credential, binary/state ngoài chủ đích.
