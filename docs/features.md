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
| 15 | Khởi tạo nhân vật: nhập môn, chốt hệ phái, nhận + mặc đồ hỗ trợ | Đã code, chưa chạy thật | Ba cửa một chiều; phụ thuộc một hàm Lua chưa rõ có trên GS |
| 16 | Tự lập tộc và bang, mời thành viên, bổ nhiệm chức vụ | Đã code, chưa chạy thật | Tắt sẵn; cần cấp 50 + có phe + bản Lua cấp bạc mới. Xem [phase3/](phase3/README.md) |

**Chưa có**: chat, kỹ năng, đánh quái, nhặt đồ, nhiệm vụ, mua vật phẩm ở NPC.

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

### Tản đội hình khi vừa vào map

`botbehavior/spread.go`

Mọi nhân vật mới xuất hiện ở **đúng một toạ độ** (`$GS\script\player\playerevent.lua:172` gọi `me.NewWorld(24, 1767, 3540)`), và cả đội cùng dịch chuyển thì server cũng thả tất cả xuống một chỗ. Gọi 20 bot lên là 20 nhân vật chồng khít: nhìn log toạ độ không phân biệt được con nào, và cả nhóm dồn vào đúng một region.

Ngay sau khi biết mình đứng đâu, mỗi bot đi **một chặng ngắn** tới ô của riêng nó trong một đội hình lục giác quanh chỗ vừa xuất hiện:

| | |
|---|---|
| Đánh số chỗ | Theo **STT** trong bảng tài khoản (`SpreadSlot`) |
| Vòng 0 | 1 chỗ — ngay tâm, STT 1 không phải đi đâu cả |
| Vòng `r` | `6r` chỗ, bán kính `r × SpreadSpacing` |

Dùng STT thay cho toạ độ ngẫu nhiên là điểm mấu chốt: STT liên tục và duy nhất (`accounts.ValidateCatalog` bảo đảm) nên **hai bot không bao giờ chọn trúng cùng một chỗ**. Ngẫu nhiên thì với 20 bot trên một vòng tròn nhỏ, trùng chỗ là chuyện thường và chúng lại chồng lên nhau đúng như cũ.

Bán kính chỉ lớn theo **căn** của số bot nên nhóm vẫn là một cụm, không trải khắp map — với `SpreadSpacing = 150`: 6 bot gói trong 150 MPS, 20 bot trong 450 MPS, 300 bot trong 1.500 MPS, và khoảng cách nhỏ nhất giữa hai chỗ bất kỳ vẫn là ~150 MPS.

**Lưu ý**

- Chạy **một lần cho mỗi lần vào map**, và chỉ khi bot **không** bám theo đội trưởng — lúc bám theo thì Follower đã tự giãn hàng ngang.
- Chốt sổ trước khi gửi lệnh: đi được hay không cũng chỉ thử một lần. Thử lại một chỗ mà địa hình không cho đứng chỉ tạo vòng lặp, còn đứng lệch chỗ một chút thì không đáng để đánh đổi.
- Đích được nắn về ô đi được gần nhất như mọi lệnh đi khác, nên chỗ rơi vào tường vẫn dùng được.
- Bảng tài khoản không có cột `STT` thì lùi về offset ngẫu nhiên — vẫn hơn là đứng chồng.
- Cấu hình: `BOT_SPREAD`, `BOT_SPREAD_SPACING`. Log: `SPREAD_MOVE`, và `spread_moves` trong `BOT_STATS`.

## 13. Bám theo đội trưởng

`botbehavior/follow.go`

Trong đội thì bot bám đội trưởng thay vì đi lang thang. Hai đường hoàn toàn khác nhau và phân biệt đúng là điều quan trọng nhất ở đây.

### Cùng map — chế độ theo sau

Bot nhắm tới điểm **phía sau** đội trưởng chứ không nhắm vào người họ:

- Đội trưởng đang đi → hướng "phía sau" lấy ngược vector `wDx/wDy` của họ.
- Đội trưởng đứng yên → lấy hướng từ họ về phía bot, để bot dừng ở phía mình đang tới thay vì chạy vòng qua người.
- Mỗi bot cộng thêm một **độ lệch ngang riêng**, chia theo **vị trí trong tổ đội** (cột `Nhóm` của bảng tài khoản): sáu chỗ trải đều lên đoạn `[-FollowSpacing, +FollowSpacing]`. Chia theo vị trí chứ không bốc ngẫu nhiên vì hai bot bốc trúng hai số gần nhau — mà chúng còn dùng chung `FollowDistance` — là chồng khít lên nhau. Bảng không có cột `Nhóm` thì lùi về ngẫu nhiên.
- Điểm tính ra được nắn về ô đi được gần nhất trước khi tìm đường: toạ độ lượng giác rất dễ rơi vào tường, mà gửi lệnh đi vào tường thì server chỉ cho nhân vật đứng chết.

Ngưỡng tính lại đường **nới rộng theo khoảng cách còn lại** (`max(FollowRepath, gap/4)`) cộng khoảng cách tối thiểu 3 giây giữa hai lần. Ở xa 4.000 MPS thì đội trưởng nhích 300 MPS chẳng đổi được hướng đi; tính lại chỉ tốn A* và thêm một tràng lệnh chạy.

Đội trưởng ra khỏi tầm nhìn thì bot đi tới chỗ nhìn thấy lần cuối trong 45 giây — thường là đủ để họ hiện lại trong luồng đồng bộ.

### Hàng rào chống vòng lặp đốt phù

**Bot đang nhìn thấy đội trưởng và cách họ dưới `FollowRecallMinGap` (600 MPS) thì tuyệt đối không tiêu Càn Khôn Phù**, bất kể lý do gọi phù là gì. Nó chạy bộ.

Đây không phải tham số tinh chỉnh mà là hàng rào sửa một lỗi thật: phù thả bot xuống **cạnh** đội trưởng chứ không chồng khít lên toạ độ của họ, nên mọi điều kiện "phải gọi phù" mà không xét khoảng cách thật sẽ đúng lại ngay sau khi vừa dịch chuyển xong — bot gọi phù liên tục trong khi đang đứng sát người cần bám.

Điều kiện bị sai chính là `dwMapId` trong gói tổ đội, và lý do nằm ở chỗ hai gói mang trường đó lấy từ **hai nguồn khác nhau**:

| Gói | Nguồn `dwMapId` | Gửi khi nào |
|---|---|---|
| `S2C_TEAM_SELF_INFO` | `pGCPlayer->GetMapId()` — bản ghi bên GameCenter (`$OLDSRC kplayerteammanager_gs.cpp:358`, có nhánh điền thẳng `0` ở `:369`) | lúc vào đội |
| `S2C_TEAM_MEMBER_STATE` | `Npc[...].m_SubWorldIndex` sống (`$OLDSRC kplayerteam.cpp:676`) | **chỉ khi có thay đổi** |

Nghĩa là bot có thể ôm một `dwMapId` sai suốt cả phiên nếu đội trưởng không đổi map lần nào sau khi bot vào đội — và cứ thế gọi phù mãi dù hai bên đứng cạnh nhau.

Nhìn thấy được thực thể của đội trưởng là bằng chứng **mạnh hơn**: `gsworld` xoá sạch danh sách thực thể mỗi lần đổi map, và server chỉ gửi `s2c_syncnpcmin` của đồng đội **cùng SubWorld**. Nên khi mắt và gói tin mâu thuẫn, mắt thắng.

Hai chỗ liên quan cũng đã sửa theo:

- Gọi phù bất thành (hết đồ, còn cooldown, hoặc bị hàng rào chặn) **không còn làm bot đứng chết**: nó bám tiếp như cùng map. Nếu thật sự khác map thì bước sau không thấy đội trưởng và tự quay lại đường gọi phù.
- Kết luận "mất dấu đội trưởng" phải chờ đủ `LeaderLostRecall` **kể cả khi chưa từng nhìn thấy họ**. Liên kết `PlayerID ↔ npc id` chỉ tới theo `s2c_syncnpc` của region và bị xoá mỗi lần đổi map, nên vừa dịch chuyển xong mà kết luận ngay là mất dấu thì bot lại gọi phù tiếp trong khi đang đứng cạnh đội trưởng.

Log: `FOLLOW_RECALL_SKIP` (giữ nhịp 10 giây, kèm `gap` và `min_gap`). Cấu hình: `BOT_FOLLOW_RECALL_MIN_GAP`, đặt `0` để tắt hàng rào.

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

`bot-runtime/grantqueue` + `build/bot-platform/Sever/Gameserver/script/botai/bot_item_grant.lua`

Khi cần dịch chuyển tới đội trưởng ở map khác mà túi hết phù, bot ghi một dòng yêu cầu vào `$GS\bot-control\grants.tsv`. Script Lua trên GameServer quét file mỗi 3 giây rồi gọi `AddItem`. Mặc định xin **5 phù** mỗi lần.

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

---

## 15. Khởi tạo nhân vật: nhập môn, chốt hệ phái, nhận và mặc đồ hỗ trợ

`bot-runtime/botbehavior/onboard.go` + `gsfaction` + `gschar` + `gsskill` + `gsitem/equip.go`

Chạy **một lần duy nhất, ở chính phiên vừa tạo nhân vật** (`ROLE_CREATE_OK`). Đăng nhập lại nhân vật cũ thì không chạy: cả ba việc đều là cửa một chiều phía server — đổi môn phái phải qua Tẩy Tuỷ Đảo, hệ phái khoá tới cấp 60, và bộ đồ chốt bằng task `(3022,1)`.

Năm giai đoạn, đúng thứ tự thao tác của người chơi. Từ bước 2 trở đi tất cả đi qua **Túi Tân Thủ** `{18,1,351,1}` mà nhân vật mới được cấp sẵn — không cần đi tới NPC nào:

0. Gắn 3 túi mở rộng 15 ô có sẵn lên thanh gắn túi. Phải làm **trước**: bước nhận đồ đòi 20 ô trống cho 11 món, mà 3 túi đó lúc mới tạo còn nằm rời trong hành trang, chưa nới được chỗ nào.
1. Dùng túi → chọn "Gia nhập môn phái (12 phái)" → chọn phái → bái sư.
2. Gửi `c2s_fightskill_extend` cộng một điểm vào skill đầu của hệ phái. Đây là cách **duy nhất** chốt `nRouteId` — không có hộp thoại nào làm việc đó.
3. Dùng túi lần hai → "Hỗ Trợ Tân Thủ" → "Trang Bị 5x" → chọn phái → chọn hệ. Nhận 10 trang bị + 1 mật tịch.
4. Mặc từng món bằng `c2s_switchitem`, vũ khí để cuối cùng.

**Cấu hình nằm ở bảng tạo nhân vật**, không phải biến môi trường: thêm hai cột `Môn phái` và `Hệ phái` vào `data_account/data.txt` rồi chạy lại `tools/accountpack`. Bỏ trống thì bot bỏ qua toàn bộ phần này. Cấu hình sai (nữ + Thiếu Lâm, nam + Nga My, thiếu hệ phái) bị từ chối ngay lúc nạp bảng, vì server từ chối trong im lặng.

**Lưu ý**

- Tên nhân vật trong bảng **không được chứa chữ số** — chặn ngay lúc nạp bảng.
- Nhập môn gọi `me.LeaveTeam()` phía server ⇒ **đá bot khỏi tổ đội**. Vì vậy nó chạy trước khi bot vào PT, và bot đứng yên cho tới khi xong.
- Hai mốc quan trọng — đã nhập môn, đã chốt hệ — xác nhận bằng `s2c_synccurplayer` chứ không suy từ "đã bấm nút".
- Không hard-code chỉ số hộp thoại: menu gốc của túi đổi theo trạng thái nhân vật. Khớp bằng chuỗi, sau khi bóc tag màu.
- Sai một bước là **dừng hẳn** (`ONBOARD_ABORTED`), không tự thử lại.
- Công tắc dừng khẩn: `BOT_ONBOARD=0`.
- Tài liệu đầy đủ (giao thức, cây hội thoại, bảng đồ theo phái, rủi ro): [phase2/](phase2/README.md).
