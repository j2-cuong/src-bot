# Kiểm chứng: cái gì chắc, cái gì chưa, khi nào mới mở Ghidra

Quy trình bắt buộc của dự án ([../protocol.md §1](../protocol.md#1-old_src-là-tham-khảo-không-phải-chân-lý)):

> **Thử packet dựng từ `old_src` trước. Chỉ khi không hoạt động mới mở Ghidra.**

Phase 2 **chưa cần Ghidra**. Toàn bộ payload dựng được từ `old_src`, và phần logic quyết định (điều kiện, cây hội thoại, bảng đồ) đọc thẳng từ Lua + setting của server **đang chạy** — nguồn này là chân lý, không phải suy đoán.

---

## 1. Vụ comment enum sai — đã khép lại

`$OLDSRC\gameworld\include\protocol\kprotocoldef.h` có các comment kiểu `// = 110`, `// = 120` **không khớp** thứ tự khai báo:

| Dòng | Ký hiệu | Comment ghi | Đếm enum ra |
|---:|---|---:|---:|
| 283 | `c2s_dialognpc` | 110 | **106** |
| 284 | `c2s_changeauraskill` | 111 | **107** |
| 285 | `c2s_ping` | 112 | **108** |
| 292 | `c2s_viewequip` | 120 | **115** |

Đã đọc nguyên khối enum 238→300 sau khi bóc comment: **không có dòng gán tường minh nào, không có `#ifdef`, không có khoảng trống**. Trình biên dịch chỉ có thể ra giá trị tuần tự. Các comment ở dòng 247, 257, 260, 261, 267, 277 (`= 70`, `= 80`, `= 83`, `= 84`, `= 90`, `= 100`) **đều khớp** với cách đếm tuần tự — chỉ từ `c2s_dialognpc` trở đi mới lệch. Kết luận: comment cũ, chưa cập nhật sau một lần xoá protocol.

**Bằng chứng thực nghiệm quyết định**: `c2s_ping` — đếm enum ra 108, comment ghi 112. Bot đang trả lời ping bằng **108** (`tools/loginprobe/session.go:29`) và giữ phiên chạy được với server thật. Nếu comment đúng thì phiên đã rớt.

⇒ **Đếm enum. Đừng tin comment.** Bảng `sizes_generated.go` do `tools/protocolgen` sinh ra làm đúng như vậy.

---

## 2. Hai điểm chưa chắc

### 2.1 `PLAYER_DIALOG_NPC_COMMAND.Reserved[2]` — chỉ ảnh hưởng đường dự phòng

Client điền hai trường này chỉ khi build bật `KSG_ANTI_PLUGIN` (`$OLDSRC\gameworld\coregroup\framework\kplayer.cpp:4143-4149`):

```c
DialogNpcCmd.Reserved[0] = g_pAntiBotClientData->GetBotFlag(uSeed);
DialogNpcCmd.Reserved[1] = uSeed;
```

Phía server, `KPlayer::DialogNpc` cũng chỉ đọc chúng dưới cùng macro (`kplayer.cpp:3910-3914`) rồi nạp vào `m_antiBotMan`. **Chưa biết `GS1.exe` build 2023 có bật macro đó không.** Nếu có, gửi `Reserved[] = 0` có thể bị hệ thống chống bot đánh dấu.

**Ảnh hưởng: không.** Đường chính của phase 2 dùng `c2s_playeruseitem` để mở Túi Tân Thủ, **không gửi `c2s_dialognpc`**. Điểm này chỉ thành vấn đề nếu sau này bỏ đường nhanh sang đường NPC.

### 2.2 `GetPlayerInfoForLadderGC` trên GameServer — **rủi ro thật, chặn G3**

Trong `old_src` hàm này chỉ được định nghĩa ở GameCenter (`$OLDSRC\gameworld\gc_core\kgc_scriptfuns.cpp:1063`); quét toàn bộ cây source không có bản đăng ký nào cho GS. Nhưng cả `newplayergift.lua:493` lẫn `HoTroTanThu9x.lua:27` — hai script **đang chạy trên GS** — đều gọi nó.

Chi tiết và triệu chứng: [04 §5](04-tui-tan-thu-do-ho-tro.md#5-rủi-ro-số-1-getplayerinfoforladdergc).

**Đây là thứ phải kiểm đầu tiên, bằng tay, trước khi viết một dòng code nào cho G3.** Cách kiểm mất 30 giây và không cần Ghidra: dùng Túi Tân Thủ bằng client thật, đi tới "Trang Bị 5x", xem menu 12 dòng có hiện không.

---

## 3. Bảng mức tin cậy

### Đã chạy thật với server này

| Điều | Bằng chứng |
|---|---|
| Khung packet, bảng kích thước 158 protocol | bot đăng nhập và giữ phiên được |
| `s2c_synccurplayer` = 68, dài 50 byte | nhận được từ server, khớp `sizeof(CURPLAYER_SYNC)` |
| Đánh số enum tuần tự (không theo comment) | `c2s_ping = 108` hoạt động |
| Ghép frame ↔ packet, protocol biến độ dài | luồng đăng nhập chạy trọn vẹn |

### Chân lý — đọc từ server đang chạy (`$GS`)

| Điều | Nguồn |
|---|---|
| Túi Tân Thủ có mục "Gia nhập môn phái (12 phái)" | `script\event\minievent\newplayergift.lua:31-33` |
| Toàn bộ cây hội thoại + thứ tự dòng | `newplayergift.lua`, `npc\faction\menpainpc.lua`, `lib\dialog.lua` |
| Điều kiện `Join2` (camp, giới tính, cấp 10, chưa có phái) | `menpainpc.lua:315-337` |
| `me.LeaveTeam()` khi nhập môn | `menpainpc.lua:339` |
| 12 phái × 2 hệ, `sexlimit`, skill từng hệ | `setting\faction\faction.xml` |
| `ReqLevel = 10` / `MaxLevel = 20` cho 24 skill đầu | `setting\fightskill\skill.txt` |
| 964 dòng cấp đồ và điều kiện mặc từng món | hai script Lua + `setting\item\001\equip\**` |
| **Không món nào đòi FACTION/ROUTE/SERIES** | quét 964 dòng, chỉ gặp LEVEL và SEX |
| Nhân vật mới: cấp 100, có Túi Tân Thủ, **không** có Túi Quà Hỗ Trợ | `script\player\playerevent.lua:172-186` |
| Vị trí 100 NPC môn phái | `setting\map\map_info\*\info.txt` |
| Không tồn tại Đệ tử tiếp dẫn Thiên Vương (template 3501) | quét toàn bộ `map_info`, 0 kết quả |
| `Item.tbClass` nạp được từ mọi thư mục con của `\script\` | `$OLDSRC\...\kscriptmgr.cpp:236` `LoadDir("\\script\\", NULL)` |

### Suy ra từ `old_src` — chưa chạy thử

| Điều | Rủi ro |
|---|---|
| `c2s_playeruseitem` = 89, 4 byte | Thấp — bot đã có sẵn hàm dựng |
| `c2s_playerselui` = 95, 17 byte, index từ 0 | Thấp |
| `s2c_playeruiscript` = 103, nội dung phân tách bằng `\|` | Thấp — `ParseUIScript` đã khớp struct |
| `c2s_switchitem` = 85, 7 byte | **Trung bình — chưa từng gửi** |
| `c2s_fightskill_extend` = 182 sub 101, 13 byte | **Trung bình — chưa từng gửi** |
| Bảng `g_anEquipPos` | Thấp — bảng hằng, ít khi đổi |
| Bố cục bitfield `byFactionId:4 / byRouteId:4` | Thấp — tổng struct 50 byte đã khớp thực tế |

> Một dấu hiệu nhỏ cho thấy `old_src` cũ hơn build đang chạy: `KSwitchItem::ms_asProc[emROOM_NUM]` khai báo 20 phần tử trong khi `emROOM_NUM = 23` (`kswitchitem.cpp:27` so với `gamedatadef.h:86-109`) — ba phòng `RECYCLE`, `AUCTION`, `IBSHOPCART` được thêm vào enum sau khi bảng này được viết. Không ảnh hưởng phase 2 vì `EQUIP` (0) và `MAINBAG` (2) đều nằm trong 20 phần tử đầu, nhưng đáng nhớ khi đọc các phần khác của file này.

---

## 4. Khi nào mở Ghidra, và mở thế nào

### Điều kiện dừng — chỉ mở Ghidra khi gặp một trong các dấu hiệu sau

| Triệu chứng | Nghi ngờ | Cần tra gì |
|---|---|---|
| Gửi `c2s_switchitem` (85) → **không có 126 lẫn 141** | Sai số hiệu protocol, hoặc GS drop vì kích thước | Bảng kích thước C2S trong `GS1.exe` |
| Có 141 nhưng **không bao giờ** có 126, với mọi món | Nhánh `m_bForbidMoveAndThrowItem` / duped luôn đúng | `KPlayerItem::c2sSwitchItem` |
| 126 luôn `bSuccess = 0` dù cấp và giới tính đều khớp | `TestInvalid` có điều kiện thứ 6 mà `old_src` chưa có | `SatisfyRequire`, enum `KE_ITEM_REQUIREMENT` |
| Gửi `c2s_fightskill_extend` (182) → im lặng, `nRouteId` không đổi | Sai `wProtocol`, hoặc `emFIGHTSKILL_C2S_ADDSKILLPOINT` đã đổi số | `KFightSkillUtility::ProtocolProcess` |
| `s2c_playeruiscript` có `m_bOptionNum` nhưng nội dung không tách được bằng `\|` | `LuaSelect` đã đổi định dạng | `KLuaPlayer::LuaSelect` |
| `s2c_synccurplayer` không còn 50 byte | Struct đã thêm trường | `CURPLAYER_SYNC` |

### Trước khi mở Ghidra — làm ba việc này trước

1. **Hexdump nguyên frame đã giải mã**, cả chiều gửi lẫn chiều nhận. Phần lớn "packet không hoạt động" là lỗi đóng khung phía bot, không phải lệch protocol.
2. **So `wLength` nhận được với `sizeof(struct) - 1` tính từ `old_src`.** Lệch bao nhiêu byte thường chỉ ra đúng số trường được thêm.
3. **Kiểm log GameServer** (`$GS\log`). Script Lua lỗi in ra console kèm traceback — rẻ hơn Ghidra rất nhiều, và với `GetPlayerInfoForLadderGC` thì đây là cách nhanh nhất.

### Nếu vẫn phải mở

`GS.gpr` → `GS1.exe` cho phía server, `Game.exe` cho phía client ([../paths.md](../paths.md#ghidra)).

**Tìm theo hằng số, không tìm theo tên hàm** — binary đã strip symbol.

| Cần tìm | Neo bám |
|---|---|
| Bảng phân phối protocol C2S | `gInitClientProtocolSize` dựng mảng `nProtocolSize[256]`; tìm chuỗi hằng số kích thước liên tiếp `4, 17, 7, 13` |
| `c2s_switchitem` | hằng `85` dùng làm chỉ số vào bảng `ProcessFunc`; hàm gọi tới nó nhận struct 7 byte |
| `emEQUIP_REQ_*` | hằng `1, 5, 6, 7, 8` trong một `switch` — chính là `SatisfyRequire` |
| `g_anEquipPos` | mảng 19 `INT` bắt đầu bằng `-1, 3, 3, 1, 7, 8, 6, 4, 2, 0, 5, 9, 10, 11, 12, 13, 14, 15, 16` |
| `KD_DIALOG_DISTANCE_SQUARE` | hằng `61504` (= 248²) hoặc `15376` (= 124²) |
| `emFIGHTSKILL_C2S_ADDSKILLPOINT` | hằng `101` trong `switch` trên trường `wProtocol` u16 |

Tìm được chênh lệch nào thì **ghi ngược vào tài liệu này**, mục §3, kèm nguồn — để lần sau không phải dò lại.

---

## 5. Kế hoạch kiểm thử — theo thứ tự, dừng ở lỗi đầu tiên

Làm trên **một tài khoản thử duy nhất**, không phải tài khoản bot đang chạy. G1 và G3 đều là cửa một chiều.

| # | Việc | Thành công khi | Hỏng thì |
|---:|---|---|---|
| 0 | Client thật: mở Túi Tân Thủ → "Hỗ Trợ Tân Thủ" → "Trang Bị 5x" | Menu 12 phái hiện ra | §2.2 thành hiện thực — dừng, xử lý GC trước |
| 1 | Bot: gửi `useitem` Túi Tân Thủ, log hex gói 103 | Đọc được câu hỏi + đủ dòng, `m_bOptionNum` khớp số dòng tách ra | Sửa `ParseUIScript` |
| 2 | Bot: `selui` vào một dòng vô hại ("Nhận Máu") | Nhận `s2c_syncitem` thuốc | Sai chỉ số hoặc sai `nSelectType` |
| 3 | Bot: `c2s_fightskill_extend` chốt route | Gói 68 có `byRouteId` mới | Đối chiếu `wLength`/`wProtocol`; §4 nếu vẫn im |
| 4 | Bot: chạy trọn G1 | Gói 68 có `byFactionId` mới | |
| 5 | Bot: chạy trọn G3 | 11 gói `s2c_syncitem` mới | |
| 6 | Bot: `c2s_switchitem` **một món** (nón — mốc cấp thấp) | 126 `bSuccess = 1`, rồi 141 | §4 |
| 7 | Bot: 10 món còn lại | 11/11 nằm ở `Room = 0` | |

Bước 2 là bước rẻ nhất để xác thực cả chuỗi `useitem` → `uiscript` → `selui` mà **không tiêu cửa một chiều nào**. Làm nó trước bước 3, 4, 5.
