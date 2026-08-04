# Tham chiếu giao thức, toạ độ và địa hình

Nguồn suy ra: `old_src` (xem [paths.md](paths.md#source-game-gốc-tham-khảo)).

## 1. `old_src` là tham khảo, không phải chân lý

`old_src` là source của bản game **cũ**. Server đang chạy (`GS1.exe`, build 2023) đã nâng cấp so với nó. Vì vậy quy trình bắt buộc là:

> **Thử packet dựng từ `old_src` trước. Chỉ khi không hoạt động mới mở Ghidra đối chiếu `GS1.exe` / `Game.exe`.**

Đừng đọc Ghidra trước — tốn thời gian mà phần lớn trường hợp `old_src` đúng.

### Mức độ tin cậy hiện có

Số hiệu protocol không nằm trong file — chúng là **thứ tự khai báo trong `enum`**, với `s2c_clientbegin = 64` và `c2s_gameserverbegin = 64`. Các comment `// = 80`, `// = 110` trong header là **cũ và sai**; phải đếm enum, đừng tin comment.

Đếm enum ra kết quả khớp chính xác với những gì bot đang dùng thật (những giá trị này đã chạy được với server thật, nên là bằng chứng thực nghiệm chứ không phải suy đoán):

| Suy ra từ `old_src` | Bot đang dùng | Khớp |
|---|---|---|
| `c2s_logiclogin` = 66 | `0x42` | ✔ |
| `c2s_lockcode` = 79 | `0x4f` | ✔ |
| `c2s_ping` = 108 | `108` | ✔ |
| `c2s_retgamecode` = 183 | `183` | ✔ |
| `s2c_lockcode` = 88, size 5 | `88: 5` | ✔ |
| `s2c_ping` = 130, size 5 | `130: 5` | ✔ |
| `s2c_playerloginend` = 165 | `165` | ✔ |

Kích thước cũng khớp — mọi struct protocol đều `#pragma pack(1)` (`kprotocol.h:16`), nên `sizeof` tính thẳng được:

| Protocol | Struct | Tính ra | Bảng của bot |
|---|---|---:|---:|
| 68 `s2c_synccurplayer` | `CURPLAYER_SYNC` | 50 | 50 |
| 73 `s2c_syncworld` | `WORLD_SYNC` | 34 | 34 |
| 79 `s2c_syncnpcmin` | `NPC_NORMAL_SYNC_MINI` | 17 | 17 |
| 84 `s2c_npcrun` | `NPC_RUN_SYNC` | 13 | 13 |
| 123 `s2c_syncnpcstate` | `NPC_SYNC_STATEINFO` | 17 | 17 |
| 178 `s2c_syncplayeralltaskvalue` | `PLAYER_ALL_TASKVALUE_SYNC` | 641 | 641 |
| 220 `s2c_accountlock` | `KACCOUNT_LOCK_SYNC` | 12 | 12 |
| 231 `s2c_npcdefensestate` | `KNPC_DEFENSE_STATE` | 6 | 6 |

**Kết luận: `old_src` là điểm khởi đầu tốt** — 15/15 điểm đối chiếu đã khớp. Nhưng đó là 15 protocol trong tổng số ~158, và toàn bộ nằm ở nhánh đăng nhập. Protocol tổ đội và di chuyển **chưa từng được chạy thử** với server này.

### Khi packet dựng từ `old_src` không hoạt động

Dấu hiệu: server bỏ im lặng, ngắt kết nối, hoặc trả kích thước khác dự kiến.

1. Bắt lại chính xác packet server gửi (hexdump nguyên frame đã giải mã) trước khi kết luận.
2. So `wLength` thực nhận với `sizeof(struct) - 1` tính từ `old_src`. Lệch bao nhiêu byte thường chỉ ra đúng số trường được thêm.
3. Chỉ đến bước này mới mở Ghidra: `GS.gpr` → `GS1.exe` cho phía server, `Game.exe` cho phía client (xem [paths.md](paths.md#ghidra)). Tìm theo hằng số ID protocol, không tìm theo tên hàm.
4. Ghi lại chênh lệch vào tài liệu này kèm nguồn (`old_src` hay Ghidra) để lần sau không phải dò lại.

Mọi mô tả trong tài liệu này mặc định là **suy ra từ `old_src`, chưa chạy thử**, trừ khi ghi rõ đã kiểm chứng.

## 2. Đóng khung

```text
TCP stream
 -> security frame: uint16 LE tổng độ dài (kể cả 2 byte header) + payload
      frame đầu: plaintext, payload 42 byte (handshake)
      frame sau: payload XOR theo send/recv key
        -> 1 packet Bishop, hoặc 0..n packet GameServer (có thể bị cắt ngang frame)
```

Ranh giới frame **không** trùng ranh giới packet GS → bắt buộc phải có buffer ghép (`gsprotocol.Stream`).

Mỗi packet GS:

- Byte 0 = protocol ID.
- Nếu ID nằm trong bảng kích thước cố định → dùng kích thước đó.
- Nếu bảng ghi `-1` (biến độ dài) → byte 1–3 là `uint16 LE wLength`, tổng kích thước = `1 + wLength`.
- Nếu ID **không có trong bảng** → không xác định được. Client thật coi đây là lỗi giao thức.

## 3. Bảng kích thước protocol

Bảng được **sinh tự động** bởi `tools/protocolgen` ra `bot-runtime/gsprotocol/sizes_generated.go`: **158 mục, 107 cố định + 51 biến độ dài, 0 mục không giải được**. Công cụ quy thứ tự khai báo `enum s2c_PROTOCOL` (gốc 64) thành id, rồi tính `sizeof` theo `#pragma pack(1)`.

Công cụ chạy **lúc build trên máy dev**: đọc `.h` trong `old_src`, xuất `.go`. Không file header nào vào binary hay lên server.

Ba mục server thật khác `old_src`, nằm trong `verifiedSizes` (`gsprotocol/table.go`) và luôn ghi đè bảng sinh:

| Id | Tên | `old_src` tính | Server thật |
|---:|---|---:|---:|
| 66 | `s2c_notifyplayerexchange` | 7 | **23** |
| 70 | `s2c_synccurplayernormal` | 9 | **11** |
| 170 | `s2c_playerfeaturesync` | 16 | **20** |

Ba giá trị này lấy từ bảng viết tay cũ, vốn dựng từ capture thật và đã chạy được qua toàn bộ luồng đăng nhập. Đây cũng là bằng chứng cụ thể cho thấy `old_src` đã lệch bản đang chạy ở vài chỗ — thêm dòng mới vào bảng ghi đè phải ghi rõ bằng chứng lấy từ đâu.

Gặp id không có trong bảng, `Stream.Feed` **bỏ phần buffer còn lại rồi đọc frame tiếp** và báo lên để ghi log (`GS_PROTOCOL_UNKNOWN` kèm 8 byte đầu, tiết chế 10 giây một lần). Giữ nguyên buffer như code cũ là lặp lỗi vô hạn và bot thành "điếc".

## 4. Protocol tổ đội (PT)

`s2c_team = 109`, `c2s_team = 83`. Cả hai **biến độ dài** → nhánh dự phòng hiện tại đã đóng khung đúng, không cần sửa bảng cho riêng phần này.

Header chung (`_STEAM_PROTOCOL_HEAD`):

| Offset | Kích thước | Trường |
|---:|---:|---|
| 0 | 1 | `ProtocolType` (109 hoặc 83) |
| 1 | 2 | `wLength` = `sizeof(struct) - 1` |
| 3 | 1 | `btMsgID` — mã lệnh con |
| 4.. | | payload |

`btMsgID` theo `enumTEAM_SYNC_*` (chiều s2c) và `enumTEAM_COMMAND_*` (chiều c2s):

| s2c `btMsgID` | Tên | c2s `btMsgID` | Tên |
|---:|---|---:|---|
| 1 | `TEAM_INFO` | 1 | `APPLY_INFO` |
| 2 | `SELF_INFO` | 2 | `CREATE` |
| 4 | `CREATE_SUCCESS` | 4 | `ADD` |
| 7 | `GET_APPLY` | 6 | `ACCEPT_MEMBER` |
| 8 | `ADD_MEMBER` | 7 | `LEAVE` |
| 9 | `SELF_ADD` | 11 | `INVITE_ADD` |
| 10 | `LEAVE` | 12 | `INVITE_ADD_BY_NAME` |
| 13 | `INVITE_ADD` | **13** | **`REPLY_INVITE`** |
| 18 | `MEMBER_STATE` | 14 | `ITEMSHARED` |

Hai packet cần cho việc tự nhận PT:

**Nhận: `S2C_TEAM_INVITE_ADD`** — có người mời bot vào nhóm. 40 byte, `wLength = 39`.

| Offset | Kích thước | Trường |
|---:|---:|---|
| 0 | 1 | `109` |
| 1 | 2 | `wLength = 39` |
| 3 | 1 | `btMsgID = 13` |
| 4 | 4 | `nIdx` — **playerID của người mời (đội trưởng)** |
| 8 | 32 | `szName` — tên người mời, chuỗi kết thúc `\0` |

**Gửi: `C2S_TEAM_REPLY_INVITE`** — trả lời. 9 byte, `wLength = 8`.

| Offset | Kích thước | Trường |
|---:|---:|---|
| 0 | 1 | `83` |
| 1 | 2 | `wLength = 8` |
| 3 | 1 | `btMsgID = 13` |
| 4 | 1 | `btResult` — `1` = đồng ý, `0` = từ chối |
| 5 | 4 | `nPlayerID` — chép nguyên `nIdx` nhận được |

Kèm theo, khi người chơi **xin vào nhóm** của bot (bot đang là đội trưởng):

**Nhận `S2C_TEAM_APPLY_ADD`** (`btMsgID = 7`), 40 byte: offset 4 = `dwTarPlayerID`, offset 8 = `szName[32]`.
**Gửi `C2S_ACCEPT_TEAM_MEMBER`** (`btMsgID = 6`), 12 byte, `wLength = 11`: offset 4 = `dwPlayerID` (4 byte), offset 8 = `bAccept` (**`BOOL` = 4 byte**, `1` = nhận).

Điều kiện server kiểm khi nhận `REPLY_INVITE` (`KTeamManagerAgent_GS::ProcReplyIvite`):

- Lời mời phải còn trong `m_setInvite`. Set này xoay vòng 2 bucket, đổi bucket mỗi **180 giây** → hiệu lực thực tế **180–360 giây**.
- Bot **chưa ở trong nhóm nào** (`GetTeamID() > 0` → dispatcher bỏ luôn packet).
- Người mời vẫn là đội trưởng, nhóm chưa đủ **`KD_MAX_TEAM_MEMBER = 6`**.
- Nếu bot đang `emKPLAYER_GF_INBATTLE`, hai bên phải cùng SubWorld và cùng camp.

Xác nhận thành công: server gửi `SELF_INFO` (`btMsgID = 2`) chứa `dwTeamID` và danh sách 6 thành viên, kèm `ADD_MEMBER`/`SELF_ADD`. Từ chối/thất bại: `s2c_msgshow = 134` (biến độ dài) mang `m_wMsgID` lý do.

Ghi chú: mời qua tên (`INVITE_ADD_BY_NAME`) và mời qua ID cho ra **cùng một** packet `S2C_TEAM_INVITE_ADD` phía bot — chỉ cần xử lý một đường.

## 5. Protocol di chuyển

| Chiều | ID | Struct | Kích thước |
|---|---:|---|---:|
| c2s | 75 `c2s_npcwalk` | `NPC_WALK_COMMAND` | 17 |
| c2s | 76 `c2s_npcrun` | `NPC_RUN_COMMAND` | 17 |
| c2s | 78 `c2s_npcjump` | `NPC_JUMP_COMMAND` | 13 |
| s2c | 83 `s2c_npcwalk` | `NPC_WALK_SYNC` | 21 |
| s2c | 84 `s2c_npcrun` | `NPC_RUN_SYNC` | 13 |
| s2c | 87 `s2c_npcjump` | `NPC_JUMP_SYNC` | 13 |

`NPC_WALK_COMMAND` / `NPC_RUN_COMMAND` (17 byte): `[0]` ID, `[1..4]` `nOrgX`, `[5..8]` `nOrgY`, `[9..12]` `nMpsX`, `[13..16]` `nMpsY` — tất cả `INT32 LE`.

Ngữ nghĩa `nOrg*` lấy từ `KNpc::ClientGotoPos` (client thật):

- Đang **đứng yên** rồi bắt đầu đi → gửi `nOrgX = nOrgY = 0`.
- Đang **đi dở** mà đổi đích → gửi `nOrgX/nOrgY = vị trí hiện tại`. Server dùng cặp này để `ReViseLastPos` — nối tiếp đường đi thay vì giật về.

Gửi sai quy ước này là dấu hiệu bot rõ nhất ở tầng protocol.

**Server tự lo va chạm.** `KProtocolMgr::NpcWalkCommand` chỉ clamp toạ độ âm về 0 rồi gọi `Npc[..].SendCommand(do_walk, X, Y)`. Mỗi frame, `KNpc::ServeMove` bước dần về đích:

- Đích cách xa quá `MAX_MOVE_DIS = 5000` → **huỷ lệnh**, chuyển sang đứng.
- Bước bị chặn → `m_PathFinder.GetDir` né cục bộ; né không được → **`DoStand()`**, dừng tại chỗ.

A* đường dài (`KJXPathFinder`, `kpathfinder.h`) nằm trong `#ifndef _SERVER` → **chỉ có ở client**. Server không tìm đường dài hộ. Vì vậy bot gửi một điểm đích xa, khuất sau tường sẽ **kẹt lại giữa đường** — chính là triệu chứng "chạy quanh một điểm neo".

Trong `KRegion::GetBarrierMin`, nhánh kiểm tra NPC chặn đường bị vô hiệu hoá bằng `KG_PROCESS_ERROR(FALSE)` đặt trước nó → **thân người/NPC không cản đường** trên bản build này; chỉ địa hình mới cản.

### 5.1 Một lệnh di chuyển tốn gì của GameServer

Xếp theo mức tốn, nặng nhất trước:

**1. Đánh thức region (nặng nhất).** `KRegion::AddPlayer` → `AddNearbyPlayer(1)` cộng vào region hiện tại **và cả 8 region kề** (`m_pConRegion[8]`). Region nào có `m_nNearbyPlayerCount > 0` chuyển sang `emACT_TYPE_ALL` và được `SubWorld::AddActiveRegion` — **toàn bộ NPC/obj/missile trong đó bắt đầu tick mỗi frame**. Rời đi thì `RemoveActiveRegion`.

Nghĩa là: một bot đi ngang một vùng vắng sẽ **đánh thức AI của 9 region** vốn đang ngủ. Chi phí này lớn hơn nhiều so với bản thân gói tin, và **tỉ lệ với số lần đổi region**, không tỉ lệ với quãng đường. Đây là con số cần khống chế.

Hệ quả ngược lại cũng đúng và rất hữu ích: **đi trong vùng đã có người chơi thật thì chi phí biên gần bằng 0**, vì region đó đang active sẵn.

**2. Broadcast.** Mỗi `c2s_npcwalk`/`c2s_npcrun` khiến `KNpc::Goto` gọi `SendDataToNearRegion` → gửi `83 s2c_npcwalk` cho mọi người chơi trong 9 region. Tốn theo *số người xung quanh*, nên đông người thì càng đắt.

**3. Sync định kỳ.** `NormalSync` phát `79 s2c_syncnpcmin` cho mọi đối tượng trong tầm. Đã chạy sẵn dù bot có di chuyển hay không — bot đọc ké **không tốn thêm gì**. Vì vậy theo dõi vị trí phải hoàn toàn thụ động.

**4. Dispatch gói tin.** Rẻ nhất. Một lần tra bảng hàm.

Rút ra cho thiết kế: giảm **số lần đổi region mỗi phút** và **số lệnh mỗi chặng**; tuyệt đối không dùng `c2s_requestnpc` / `c2s_requestplayer` / `c2s_requestworld` để hỏi thông tin — mọi thứ cần thiết đều đã được broadcast.

## 6. Theo dõi vị trí

Bot chưa lưu vị trí của chính nó. Nguồn dữ liệu có sẵn trong stream:

- `73 s2c_syncworld` (`WORLD_SYNC`, 34 byte): `nMapCopyID`, `SubWorld`, `Region`, `Weather`, `Frame`, `szName[16]` → biết đang ở map nào.
- `78 s2c_syncnpc` (`KNPC_SYNC`, biến độ dài): `dwMpsX` / `dwMpsY` (bitfield 26 bit) → vị trí ban đầu.
- `79 s2c_syncnpcmin` (`NPC_NORMAL_SYNC_MINI`, 17 byte): phát định kỳ cho mọi NPC/người chơi trong tầm, **kể cả bot**.

`NPC_NORMAL_SYNC_MINI` (pack 1):

| Offset | Bit | Trường |
|---:|---|---|
| 0 | | `ProtocolType = 79` |
| 1..4 | | `ID` (`DWORD`) |
| 5..8 | 0–3 / 4–31 | `Camp` / `MapX` |
| 9..12 | 0–4 / 5 / 6–31 | `byDoing` / `bySyncLevel` / `MapY` |
| 13..14 | | `wDx` — delta X tới đích (`SHORT` ép sang `WORD`) |
| 15..16 | | `wDy` — delta Y tới đích |

Cảnh báo tên gọi: `MapX`/`MapY` ở đây **là toạ độ MPS**, không phải chỉ số ô. `KNpc::NormalSync` gán thẳng `GetMpsPos()` vào chúng. `wDx`/`wDy` khác 0 nghĩa là đối tượng đang di chuyển; đọc lại phải ép về `int16` có dấu.

## 7. Hệ toạ độ

```text
MPS (world)  --/32-->  ô (cell)  --/16 theo X, /32 theo Y-->  region
```

- `defLOGIC_CELL_WIDTH = defLOGIC_CELL_HEIGHT = 32` MPS mỗi ô.
- `REGION_GRID_WIDTH = 16`, `REGION_GRID_HEIGHT = 32` ô mỗi region.
- ⇒ **1 region = 512 MPS ngang × 1024 MPS dọc.**

```text
regionX = mpsX / 512          cellX = (mpsX % 512) / 32
regionY = mpsY / 1024         cellY = (mpsY % 1024) / 32
subOffX = (mpsX % 32) << 10   // đơn vị 1/1024 ô, tầm 0..32767
subOffY = (mpsY % 32) << 10
```

Nguồn: `KSubWorld::Mps2Map` / `Map2Mps`.

## 8. Dữ liệu địa hình (va chạm)

Server đọc địa hình từ:

```text
$GS\map_publish\<MapRes>\v_<regionY:%03d>\<regionX:%03d>_region_s.dat
```

Mỗi file **2100 byte**:

| Offset | Kích thước | Nội dung |
|---:|---:|---|
| 0 | 4 | `UINT` số section (= 6) |
| 4 | 48 | `KCombinFileSection[6]` = `{UINT uOffset; UINT uLength;}` |
| 52 | 2048 | Section 0 (`REGION_OBSTACLE_FILE_INDEX`): `INT32 obstacle[16][32]`, chỉ số `[cellX][cellY]` |

`uOffset` tính **từ sau vùng header**, không phải từ đầu file (`KRegion::LoadObject`).

Section 1–5 (trap / npc / obj / ground / buildinobj) rỗng ở bản publish này — server nạp NPC từ `$GS\setting\map\map_info\<ResName>\info.txt` thay vì từ region file.

Ý nghĩa mỗi ô `INT32` (`obstacledef.h` + `KRegion::GetBarrierMin`):

- **bit 0–3** = `Obstacle_Kind`: `0` không cản, `1` cản thường, `2` cản-nhưng-bay-qua-được, `3` cản-nhưng-nhảy-qua-được, `4` nhảy hoặc bay đều qua.
- **bit 4–7** = `Obstacle_Type`: `0` trống, `1` cản cả ô, `2` cản nửa trên-trái, `3` cản nửa trên-phải, `4` cản nửa dưới-trái, `5` cản nửa dưới-phải.

Kiểm tra nửa ô dùng `subOffX`/`subOffY` (đơn vị 1/1024 ô, tổng mỗi cạnh `32 * 1024`):

| Type | Không bị cản khi |
|---|---|
| `1` Full | không bao giờ |
| `2` LT | `subOffX + subOffY > 32*1024` |
| `3` RT | `subOffX < subOffY` |
| `4` LB | `subOffX > subOffY` |
| `5` RB | `subOffX + subOffY < 32*1024` |

Giá trị `0` (không có trong map) = đi được.

Region **không có file** = không có vật cản (server gọi `LoadServerObstacle(NULL, 0)`), nhưng cũng thường là region nằm ngoài map. Ranh giới thật của map nằm ở `$GS\map_publish\<MapRes>.wor`, khoá `rect = left,top,right,bottom` theo **chỉ số region**.

Đã kiểm chứng: `longmenzhen` có NPC tại MPS `(58944, 116256)` → `regionX = 115`, `regionY = 113` → tồn tại đúng file `longmenzhen/v_113/115_region_s.dat`.

Phần lớn map nằm trong `$GS\pak\map_publish_s.pak` (kèm `.pak.txt` là bảng chỉ mục dạng text); chỉ vài map được giải nén sẵn ra `$GS\map_publish\`.

### 8.1 Định dạng pak và vấn đề nén UCL

Header `XPackFileHeader` 32 byte: `'PACK'`, số mục, offset bảng chỉ mục, offset dữ liệu, CRC, thời gian, 8 byte dự phòng. Bảng chỉ mục là các `XPackIndexInfo` 16 byte `{uId, uOffset, uSize, uCompressSizeFlag}`; byte cao của `uCompressSizeFlag` là phương thức nén, 27 bit thấp là kích thước sau nén.

Đã kiểm tra thực tế: **mọi file region trong pak đều có phương thức `0x20` = nén UCL**. Thử giải nén bằng nrv2b thì 109 byte đầu ra **đúng hoàn toàn** (`06 00 00 00` = 6 section, section 0 dài `0x800` = 2048) rồi lệch — đúng thuật toán nhưng sai ở nhánh mã hoá độ dài match. Đã dò 96 tổ hợp tham số của nrv2b/nrv2d mà chưa khớp.

Vì vậy `tools/mapdb` hiện **chỉ đọc file đã giải nén** trong `build/map-assets-extracted` (do `tools/mapextract/extract-map-paks.ps1` sinh ra). Map còn nằm trong pak phải giải nén sẵn một lần. Ai muốn hoàn thiện phần này thì bắt đầu từ chỗ "109 byte đầu đúng" ở trên. Bản client tương ứng là `$CLIENT\pak\map_publish_c.pak` (file `region_c.dat`, cùng khung header nhưng khác tập section).

## 9. Danh sách map

`$GS\setting\map\maplist.txt` (TSV): `MapName`, `TemplateId`, `ResName`, `InfoFile`, `MapType`, `MapLevel`, `Domain`, …

- `TemplateId` = map ID mà server dùng.
- `ResName` = tên thư mục trong `$GS\map_publish\`.
- `MapType` phân loại: `village` (8 map thành thị chính), `tasksafe` (109 map an toàn), `fight` / `taskfight` (khu chiến đấu), `battle`, `liansai`, `blank`, …

`$GS\setting\map\map_info\<ResName>\info.txt` liệt kê NPC kèm `XPos`/`YPos` **theo MPS**. Đây là nguồn điểm-đi-được (walkable) đã được xác nhận sẵn, hữu ích để chọn đích di chuyển.
