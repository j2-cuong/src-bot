# Chức năng bot hiện có

| # | Chức năng | Trạng thái | Rủi ro chính |
|---|---|---|---|
| 1 | Catalog tài khoản mã hoá nhúng executable | Xong | State gắn theo máy, chỉ Windows |
| 2 | Đồng bộ tài khoản vào MySQL | Xong | Fail-fast khi hash lệch |
| 3 | Đổi mật khẩu có journal 2 pha | Xong | Pending cố ý giữ lại khi lỗi mơ hồ |
| 4 | Admin HTTP API | Xong (3 route) | Basic Auth dùng chính DB credential |
| 5 | Hàng đợi lệnh từ GameServer Lua | Xong | Chống trùng chỉ trong RAM |
| 6 | Đăng nhập Bishop + tạo/chọn nhân vật | Xong | Retry vô hạn, không backoff |
| 7 | Vào GameServer + giữ phiên | Xong | — |
| 8 | Nhiều bot song song | Xong | Không giới hạn số worker |
| 9 | Bảng protocol sinh tự động (158 mục) | Xong | 3 giá trị phải ghi đè tay |
| 10 | Theo dõi vị trí + map, thụ động | Xong | Chưa chạy thử với server thật |
| 11 | Tự động nhận PT | Xong | Chưa chạy thử với server thật |
| 12 | Di chuyển toàn map + lên/xuống ngựa | Xong | Cần `mapdata.db`; ngựa phải mặc sẵn |
| 13 | Bám theo đội trưởng | Xong | Càn Khôn Phù chưa chọn được đồng đội |
| 14 | Tự xin cấp Càn Khôn Phù | Xong | Cần cài script Lua phía GameServer |

**Chưa có**: chat, kỹ năng, đánh quái, nhặt đồ, nhiệm vụ, mua vật phẩm ở NPC. Không có file `*_test.go` nào — log là công cụ kiểm chứng.

---

## 1. Catalog tài khoản mã hoá

`bot-runtime/{accounts,accountvault,machineprotect}` + `tools/accountpack`

`data_account/data.txt` (bảng phân cách `|`) → `accountpack` parse + validate + mã hoá → `embedded_data_generated.go` nhúng vào `loginprobe.exe`. Runtime `accountvault.Open` giải mã trong RAM. Chỉ giữ 4 trường: `Username`, `Password`, `RoleName`, `Gender`.

Validate: username chỉ `[A-Za-z0-9_]+`; trùng username/role (không phân biệt hoa thường) → fail build; dòng phải bắt đầu bằng `|`; nhận header Anh/Việt, không header thì fallback layout 9 cột.

**Lưu ý**

- Mã hoá bằng **DPAPI cờ `LocalMachine`** → gắn với *máy*, không gắn user Windows. Copy `loginprobe.credentials` sang máy khác không giải mã được. Non-Windows trả `ErrUnsupported` → không chạy được chế độ đầy đủ.
- Catalog / journal mật khẩu / checkpoint queue dùng **purpose + entropy khác nhau**. Đừng gộp khi refactor.
- Build script quét binary tìm plaintext credential và fail nếu thấy.

## 2. Đồng bộ tài khoản vào MySQL

`bot-runtime/registration`, gọi từ `application.go:ensureAccountCatalog`

Tính SHA-256 fingerprint catalog, so với `bot_runtime_state.account_catalog_sha256`. Khớp → bỏ qua. Khác → `Ensure(username, password)` từng account rồi upsert fingerprint.

**Lưu ý**

- `Ensure` **không tự sửa mật khẩu** account đã tồn tại. Hash lệch → khởi động **thất bại**. Cố ý: chỉ API đổi mật khẩu mới được update, và phải kiểm hash cũ.
- Password DB dùng **MD5** — ràng buộc tương thích game cũ, không phải lựa chọn bảo mật. Đổi thuật toán phải đổi cả Bishop.
- Fingerprint chỉ tính trên 4 trường. Sửa cột khác trong `data.txt` không kích hoạt đồng bộ lại.

## 3. Đổi mật khẩu có journal hai pha

`bot-runtime/accountvault` + `controller.go:ChangeAccountPassword`

1. `Vault.Begin` → ghi pending đã mã hoá ra đĩa.
2. `Registrar.ChangePassword` update DB với điều kiện `username + hash hiện tại`.
3. DB OK → `Vault.Commit`.
4. Lỗi rõ ràng (không tồn tại / sai hash cũ) → `Vault.Rollback`.
5. Lỗi mơ hồ (timeout) → query lại: đã hiệu lực thì commit (`status=reconciled`), chưa xác minh được thì **giữ pending**.
6. Khởi động sau: `reconcilePasswordChanges` đối chiếu từng pending với DB → commit hoặc rollback.

**Lưu ý**

- Giữ pending ở bước 5 là **có chủ ý** — đó là dữ liệu duy nhất để phục hồi. Đừng dọn.
- Bước 6 lỗi DB → bot **không khởi động**. Fail-fast, không phải bug.
- Một account chỉ một pending (`ErrPendingExists` → 409).

## 4. Admin HTTP API

`bot-runtime/adminapi`, bind cứng `127.0.0.1:18080`. Basic Auth = `BOT_DB_USER`/`BOT_DB_PASSWORD`, so sánh qua SHA-256 + `subtle.ConstantTimeCompare`.

| Method | Path | Body |
|---|---|---|
| `GET` | `/healthz` | — |
| `GET` | `/v1/accounts` | trả username, role, gender, state `idle`/`active` |
| `POST` | `/v1/bots/login` | `{"role": "..."}` |
| `PUT` | `/v1/accounts/password` | `{"username": "...", "new_password": "..."}` |

Body ≤ 16 KiB, từ chối field lạ và nhiều JSON value.

**Lưu ý**

- Không bao giờ trả plaintext password.
- Controller đã có `LoginAccount`, `LoginTarget`, `StartBatch(10|20)` nhưng **chưa có route HTTP** — hiện chỉ queue Lua gọi được. Thêm route thì phải mở rộng interface `Backend`.

## 5. Hàng đợi lệnh từ GameServer Lua

`bot-runtime/controlqueue`. Lua append TSV vào `Sever/Gameserver/bot-control/commands_gs_<id>.tsv`; poller quét mỗi **500 ms**.

```text
v1 <requestID> <ACTION> <target> <adminAccount> <adminRole> <serverID> <issuedAtUnix>
```

Action: `LOGIN` | `LOGIN_ACCOUNT` | `LOGIN_ROLE` | `LOGIN_BATCH` (target `10` hoặc `20`).

Chỉ nhận regular file đúng tên (bỏ directory/symlink); đọc từ offset checkpoint; chỉ xử lý dòng có newline; loại request ID trùng (nhớ 4096 ID gần nhất); `AdminRole` phải là `Administrator` hoặc `GameMaster`; timestamp trong **± 5 phút**. Advance checkpoint chỉ khi dòng đã reject hợp lệ / trùng / xử lý xong; lỗi hạ tầng thì giữ nguyên để retry.

**Lưu ý**

- Lệnh **không chứa password** — controller resolve credential từ vault. Đừng thêm password vào TSV.
- Checkpoint mã hoá DPAPI, ghi temp-file + sync + atomic replace. Xoá file = đọc lại queue từ đầu, chỉ còn cửa sổ ±5 phút và 4096 request ID chặn chạy lại.
- Chống trùng nằm trong RAM → restart là mất.
- Tên thư mục `Sever` (thiếu `r`) là **đúng theo triển khai thật**, hard-code có chủ ý. Tìm bằng cách đi ngược tối đa 8 cấp từ executable và cwd.

## 6. Đăng nhập Bishop, tạo và chọn nhân vật

`bot-runtime/bishop` + `main.go:runBot`

```text
TCP 127.0.0.1:3517 -> handshake 42B -> old login 203B (0x20)
  <- login result + role list (0x21)
  -> [nếu chưa có role] create role (0x21) <- result (0x22)
  -> select role (0x23) <- IP + port GS + token 16B + result
```

Mật khẩu gửi Bishop là MD5 hex. Account đã có role: chỉ chấp nhận role **trùng đúng tên** trong catalog, không có → lỗi `role_select` (bảo vệ chống tạo nhân vật rác). Chưa có role nào → tạo mới với `RoleName` + `Gender` + `BOT_NATIVE_PLACE`.

**Lưu ý**

- Timeout: connect 5 s, handshake read 3 s, write 3 s, response 5 s; vòng đọc login tối đa 16 packet.
- Package `bishop` chỉ build/parse packet, **không mở socket**. Giữ nguyên ranh giới này khi thêm packet.

## 7. Vào GameServer và giữ phiên

`tools/loginprobe/session.go` + `bot-runtime/gsprotocol` + `secure.go`

Sau khi Bishop trả endpoint: TCP → handshake → logic login 19 byte (protocol `0x42` = `c2s_logiclogin`, token 16B + version) → vòng lặp đọc stream.

Vòng lặp xử lý đúng 4 sự kiện:

| Nhận | Trả lời | Ý nghĩa |
|---|---|---|
| `88` s2c_lockcode | `79` c2s_lockcode, echo code | Chống bot |
| `130` s2c_ping | `108` c2s_ping, echo server time + uptime ms | Giữ kết nối |
| `219` s2c_askgamecode | `183` c2s_retgamecode, giá trị tính từ tên account | Chống bot |
| `67` s2c_syncplayerend | sync-ack kèm playerID + hardware ID | Xác nhận vào game |

`playerID` lấy từ `68` s2c_synccurplayer. Vào game xong khi thấy sync-ack hoặc `165` s2c_playerloginend.

Vòng lặp nằm ở `tools/loginprobe/session.go`; phần còn lại của gói được đẩy sang `bot-runtime/botbehavior`.

**Lưu ý**

- Hết thời gian chờ đọc là **bình thường** — server chỉ gửi khi có việc. Phiên dùng đúng nhịp đó để chạy các quyết định theo thời gian, nên không cần timer riêng.
- Gói protocol lạ được log tiết chế 10 giây một lần kèm 8 byte đầu (`GS_PROTOCOL_UNKNOWN`). Đây chính là danh sách cần tra Ghidra khi nghi bảng sinh từ `old_src` đã lệch.

## 8. Nhiều bot song song

`controller.go`. Mỗi lệnh login khởi một goroutine; map `active` chặn trùng username (**không phân biệt hoa thường**) → `ErrConflict`/409. `StartBatch(10|20)` lấy N account đầu tiên theo thứ tự catalog.

**Lưu ý**

- Retry **vô hạn**, cố định 5 giây, không backoff. Account bị khoá/sai mật khẩu sẽ spam Bishop mỗi 5 giây cho tới khi tắt bot.
- Không giới hạn tổng số worker.
- `controller.Close()` huỷ context nhưng **không cắt kết nối đang mở**; worker chỉ thoát sau khi `runBot` hiện tại trả về.

## 9. Bảng kích thước protocol sinh tự động

`tools/protocolgen` → `bot-runtime/gsprotocol/sizes_generated.go`

Bảng cũ viết tay có 35/158 mục nên gặp protocol lạ là mất đồng bộ luồng vĩnh viễn. Nay bảng được **sinh ra** lúc build: công cụ đọc header trong `old_src`, quy thứ tự khai báo `enum` thành id và tính `sizeof` theo `#pragma pack(1)`. Kết quả: **158/158 mục, 107 cố định + 51 biến độ dài, 0 mục không giải được**.

**Lưu ý**

- Công cụ chạy **trên máy dev lúc build**, chỉ đọc `.h` rồi xuất `.go`. Không file header nào vào binary hay lên server.
- 3 mục server thật khác `old_src` nằm trong `verifiedSizes` (`table.go`) và luôn ghi đè bảng sinh: `66` (7→23), `70` (9→11), `170` (16→20). Thêm dòng mới phải ghi rõ bằng chứng.
- Gặp id không có trong bảng, `Stream.Feed` **bỏ phần buffer còn lại rồi đọc tiếp** thay vì giữ nguyên. Giữ nguyên là lặp lỗi vô hạn và bot thành "điếc".

## 10. Theo dõi vị trí và thế giới

`bot-runtime/gsworld`

Đọc `73 s2c_syncworld` (map hiện tại), `78 s2c_syncnpc` (vị trí đầu) và `79 s2c_syncnpcmin` (cập nhật định kỳ cho mọi đối tượng trong tầm, kể cả bot).

**Lưu ý**

- Hoàn toàn **thụ động**. Package này không được sinh gói hỏi thông tin (`c2s_requestnpc` / `requestplayer` / `requestworld`) — dữ liệu đã broadcast sẵn, hỏi thêm chỉ tốn việc của GameServer.
- `MapX`/`MapY` trong `NPC_NORMAL_SYNC_MINI` **là toạ độ MPS**, không phải chỉ số ô, dù tên gọi gợi ý ngược lại.
- `wDx`/`wDy` phải đọc như `int16` có dấu; cả hai bằng 0 nghĩa là đối tượng đã dừng.

## 11. Tự động nhận PT

`bot-runtime/gsteam` + `botbehavior/team.go`

Nhận `109` sub `13` → trả `83` sub `13` với `btResult=1`. Cũng xử lý chiều ngược lại: người chơi xin vào đội của bot (`sub 7` → `sub 6`).

**Lưu ý**

- **Không tự suy ra là đã vào đội.** Server bỏ gói im lặng ở nhiều nhánh; chỉ `SELF_INFO` (sub 2) hoặc `SELF_ADD` (sub 9) mới là bằng chứng. Gửi xong mà im lặng là bình thường.
- Trễ ngẫu nhiên 0,5–2 giây trước khi trả lời. Không gửi lại lời mời đã trả lời trong 30 giây.
- Đã ở trong đội thì không trả lời nữa — server bỏ gói, gửi chỉ tạo dấu hiệu bot.
- Cấu hình: `BOT_TEAM_AUTO_ACCEPT`, `BOT_TEAM_WHITELIST`.

## 12. Di chuyển toàn map và cưỡi ngựa

`bot-runtime/mapdata` + `botbehavior/mover.go` + `tools/mapdb`

Bot dùng **đúng dữ liệu tìm đường của client**, không tự dựng đồ thị waypoint. `tools/mapdb` đóng gói lúc build vào **`mapdata.db` (SQLite, ~28 MB)**:

| Bảng | Nội dung | Khoá |
|---|---|---|
| `resources` | `path.txt` gốc (lưới ô + trạm + bảng next-hop) và dữ liệu vật cản `region_s.dat`, đều nén zlib | tên tài nguyên |
| `maps` | 667 map id được phép, kèm `InfoFile` và `MapType` | map id |
| `traps` | 32.234 ô bẫy dịch chuyển sang map khác | `InfoFile` |

Hai bảng đầu tách nhau có chủ đích: 171 tài nguyên vật lý phục vụ 667 map id, nhưng **khử trùng lặp theo tài nguyên không được nới rộng tập map id**. Ví dụ `linanfu` bị 11 id tham chiếu mà chỉ id 29 được cấp phép.

Tìm đường lúc chạy bám theo `KPathFinder::SearchNextPath` của client:

1. Quy hai đầu về ô lưới, nắn vào ô đi được gần nhất nếu rơi vào vật cản.
2. Tra **bảng next-hop** để có dãy trạm phải đi qua — định tuyến thô chạy trên vài trăm trạm chứ không phải hàng triệu ô.
3. A* cục bộ giữa từng cặp trạm liền kề, chi phí theo `factor` (ô càng sát tường càng đắt) và **cấm cắt góc vật cản**.
4. Rút gọn bằng kiểm tra tầm nhìn thẳng, cắt chặng ngắn hơn `MAX_MOVE_DIS`.

Đo trên dữ liệu thật: 0,5–7 ms mỗi lần tìm đường, kể cả map lớn nhất (1,9 triệu ô, 1.095 trạm).

Chu trình: chọn đích → tìm đường → **lên ngựa** → đi từng chặng → tới đích → **xuống ngựa** → nghỉ 15–60 giây.

**Lưu ý**

- **Ngựa phải được mặc sẵn ở ô trang bị.** `KPlayer::DoRideHorse` thoát im lặng khi ô trống, nên bot coi việc không nhận `s2c_itemride` là "chưa có ngựa", log `MOUNT_UNAVAILABLE` rồi đi bộ tiếp chứ không đứng chờ.
- Quy ước `nOrg`: đang đứng gửi `0,0`, đang đi dở mà nối chặng thì gửi vị trí hiện tại. Sai quy ước này là dấu hiệu bot rõ nhất ở tầng protocol.
- **Va chạm địa hình xét hai lớp.** Lưới `path.txt` có độ phân giải một ô; dữ liệu `region_s.dat` bổ sung ô cản **hình tam giác** (LT/RT/LB/RB) tới độ chính xác 1/1024 pixel, sao đúng `KRegion::GetBarrierMin`. Ô tam giác **không** tương đương ô cản cả ô — nửa còn lại vẫn đi được và nhiều lối hẹp dựa hẳn vào đó.
- **Né giao điểm giữa các map.** Ô bẫy trong `setting/map/map_info/<InfoFile>/trap/*.txt` bị loại khỏi đường đi, nới thêm một ô mỗi phía. Đi ngang một ô như vậy là đổi map ngoài ý muốn và mất dấu đội trưởng.
- Ngân sách tải mặc định: **≤ 2 region mới/phút**, nghỉ 15–60 giây. Ngân sách này **chỉ áp cho chế độ đi lang thang**; bám theo đội trưởng không bị chặn, vì region đó dù sao cũng đã bị người chơi thật đánh thức. Xem [protocol.md §5.1](protocol.md#51-một-lệnh-di-chuyển-tốn-gì-của-gameserver).
- Thiếu `mapdata.db` **không phải lỗi chết**: bot vẫn đăng nhập, giữ phiên, nhận PT và vẫn bám đội trưởng bằng cách đi thẳng — chỉ là không né được vật cản. Log ghi `MOVE_DIRECT` kèm lý do.
- Cấu hình: `BOT_MOVEMENT`, `BOT_MOUNT`, `BOT_MAX_NEW_REGIONS_PER_MINUTE`, `BOT_IDLE_MIN_SECONDS`, `BOT_IDLE_MAX_SECONDS`, `BOT_MAPDATA_PATH`, `BOT_MAP_CACHE`, `BOT_VERBOSE_LOG`.

## 13. Bám theo đội trưởng

`botbehavior/follow.go`

Trong đội thì bot bám đội trưởng thay vì đi lang thang. Hai đường hoàn toàn khác nhau và phân biệt đúng là điều quan trọng nhất ở đây.

### Cùng map — chế độ theo sau

Bot nhắm tới điểm **phía sau** đội trưởng chứ không nhắm vào người họ:

- Đội trưởng đang đi → hướng "phía sau" lấy ngược vector `wDx/wDy` của họ.
- Đội trưởng đứng yên → lấy hướng từ họ về phía bot, để bot dừng ở phía mình đang tới thay vì chạy vòng qua người.
- Mỗi bot cộng thêm một **độ lệch ngang riêng** sinh từ seed tài khoản, nên nhiều bot cùng đội không xếp chồng lên một điểm.
- Điểm tính ra được nắn về ô đi được gần nhất trước khi tìm đường: toạ độ lượng giác rất dễ rơi vào tường, mà gửi lệnh đi vào tường thì server chỉ cho nhân vật đứng chết.

Ngưỡng tính lại đường **nới rộng theo khoảng cách còn lại** (`max(FollowRepath, gap/4)`) cộng khoảng cách tối thiểu 3 giây giữa hai lần. Ở xa 4.000 MPS thì đội trưởng nhích 300 MPS chẳng đổi được hướng đi; tính lại chỉ tốn A* và thêm một tràng lệnh chạy.

Đội trưởng ra khỏi tầm nhìn thì bot đi tới chỗ nhìn thấy lần cuối trong 45 giây — thường là đủ để họ hiện lại trong luồng đồng bộ.

### Khác map — Càn Khôn Phù

Đây là trường hợp **duy nhất** được tiêu vật phẩm (`{18,1,85,1}` loại 10 lần hoặc `{18,1,91,1}` loại 100 lần). Máy trạng thái có bốn bước, mỗi bước một thời gian chờ riêng:

```text
idle ──(túi hết phù)──> wait_item ──(phù vào túi)──┐
  │                                                │
  └──(có phù)──> used_item ──(hộp thoại)──> dialog_answered ──(73 s2c_syncworld)──> idle
```

Ngay khi `73 s2c_syncworld` báo map mới:

1. Xoá sạch mọi thứ nhớ về map cũ — kể cả toạ độ đội trưởng và danh sách đối tượng nhìn thấy.
2. **Lên ngựa ngay**, không đợi hết chu kỳ xem xét.
3. Đọc lại toạ độ **hiện tại** của đội trưởng rồi bám tiếp.

Bước 1 và 3 là bắt buộc: cú dịch chuyển mất vài giây và đội trưởng hoàn toàn có thể đã đi chỗ khác trong lúc chờ.

**Lưu ý**

- Vật phẩm được server định danh bằng **vị trí ô trong túi**, nên phải theo dõi túi (`98 s2c_syncitem`) trước khi dùng được.
- Hộp thoại chọn đồng đội chỉ được trả lời khi bot **đang chờ đúng hộp thoại đó** (bước `used_item`, trong 15 giây). Chọn bừa vào một hộp thoại khác của script còn tệ hơn không chọn.
- So sánh map dùng **SubWorldID** (`73 s2c_syncworld` offset 5), khớp với `dwMapId` trong gói tổ đội vì `KNpc::GetMapID` trả về `m_SubWorldID`. Tra dữ liệu địa hình thì dùng **MapTemplateID** (offset 1). Với map thường hai giá trị bằng nhau nhưng phó bản thì khác — dùng nhầm là nạp sai địa hình hoặc tưởng đội trưởng ở map khác trong khi đang đứng cạnh nhau.
- `dwMapId = 0` nghĩa là server chưa báo map của đội trưởng: bot chỉ bám nếu nhìn thấy họ và **tuyệt đối không tiêu phù**.
- Hết phù thì bot tự xin cấp (mục 14) thay vì mua ở NPC.
- Thời gian chờ giữa hai lần dùng phù mặc định 30 giây, tránh tiêu sạch khi có gì đó sai.
- Cấu hình: `BOT_FOLLOW_LEADER`, `BOT_FOLLOW_DISTANCE`, `BOT_FOLLOW_SPACING`, `BOT_FOLLOW_REPATH`, `BOT_FOLLOW_RECHECK_SECONDS`, `BOT_TELEPORT_ITEM`, `BOT_TELEPORT_COOLDOWN_SECONDS`.

## 14. Tự xin GameServer cấp Càn Khôn Phù

`bot-runtime/grantqueue` + `build/gameserver-script/bot_item_grant.lua`

Khi cần dịch chuyển tới đội trưởng ở map khác mà túi hết phù, bot ghi một dòng yêu cầu vào `$GSot-control\grants.tsv`. Script Lua trên GameServer quét file mỗi 3 giây rồi gọi `AddItem`. Mặc định xin **5 phù** mỗi lần.

**Kênh này một chiều và người chơi thật không dùng được**, vì:

- Yêu cầu là **file trên máy server**, không phải gói tin. Client không có đường nào gửi được — script Lua không đăng ký lệnh, NPC hay vật phẩm nào trỏ tới nó.
- Tiến trình Go là **người ghi duy nhất** của file yêu cầu; Lua chỉ đọc.

Bốn lớp chặn phía Lua, phòng khi file bị sai hoặc còn sót từ lần chạy trước:

1. **Danh sách trắng vật phẩm** — chỉ `{18,1,85,1}` và `{18,1,91,1}`.
2. **Danh bạ bot** — Go ghi `bot_roster.tsv` lúc khởi động; chỉ tên trong đó mới được cấp, nên không thể cấp nhầm cho người chơi thật.
3. **Chặn số lượng và nhịp** — tối đa 5 mỗi lần, mỗi nhân vật cách nhau ≥ 60 giây.
4. **Bỏ yêu cầu cũ hơn 5 phút và yêu cầu trùng id.**

**Lưu ý**

- **Phải cài script thủ công** — các bước và toàn bộ thay đổi Lua trên server nằm ở [gameserver-scripts.md](gameserver-scripts.md). Cây script của server đang chạy không bị sửa tự động.
- Xác nhận lấy từ **gói đồng bộ túi đồ của game** (phù xuất hiện trong túi), không phải từ file ack — không cần bắt tay qua lại.
- Nhiều GameServer cùng đọc một file: máy nào không có nhân vật đó online thì bỏ qua, không đánh dấu, để máy đúng xử lý.
- Cấu hình: `BOT_ITEM_GRANT`, `BOT_GRANT_COUNT`.
