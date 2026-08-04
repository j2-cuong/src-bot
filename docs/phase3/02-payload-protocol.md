# Payload và cấu trúc gói

Tất cả số hiệu protocol lấy từ `bot-runtime/gsprotocol/sizes_generated.go` (sinh từ `$OLDSRC`).

| Chiều | Tên | Id |
|---|---|---:|
| C2S | `c2s_team` | 83 |
| C2S | `c2s_dialognpc` | 106 |
| C2S | `c2s_scriptcall` | 169 |
| C2S | `c2s_kin` | 173 |
| C2S | `c2s_tong` | 174 |
| S2C | `s2c_syncmoney` | 100 |
| S2C | `s2c_playeruiscript` | 103 |
| S2C | `s2c_team` | 109 |
| S2C | `s2c_scriptcall` | 204 |
| S2C | `s2c_kin` | 208 |
| S2C | `s2c_tong` | 209 |

Khung chung của gói biến độ dài: `[0]` id, `[1..2]` `wProtocolSize` little-endian, tổng kích thước = `wProtocolSize + 1`.

---

## 1. Lua value codec (`bot-runtime/gsscript`)

Đây là dạng nhị phân mà `SaveValue2Buffer` sinh ra. Bot chỉ **mã hoá** chuỗi, số nguyên và table dạng mảng; **giải mã** thì cover đủ bảng.

| Giá trị | Mã hoá |
|---|---|
| nil | `'N'` |
| false / true | `'F'` / `'T'` |
| số nguyên 0..9 | một byte ASCII `'0'`..`'9'` |
| số nguyên 0..255 | `'b'` + uint8 |
| số nguyên 0..65535 | `'w'` + uint16 LE |
| số nguyên khác | `'d'` + int32 LE |
| số thực | `'n'` + float64 LE |
| chuỗi | `'s'` + uint16 LE độ dài + đúng số byte đó (**không NUL**) |
| table mảng | `'{'` + các giá trị + `'}'` |
| table hỗn hợp | `'{'` + phần mảng + `';'` + từng cặp khoá/giá trị + `'}'` |

Mức độ chắc chắn: `'s'` và `'{'` đã chứng minh từ `$OLDSRC\gameworld\coregroup\protocol\kprotocolmgr.cpp:5285`; phần còn lại chờ log lần chạy thật xác nhận — xem [01 §5](01-kiem-chung.md#5-lua-codec--mức-độ-chắc-chắn).

Bộ mã hoá **luôn chọn dạng ngắn nhất** cho một số nguyên (0..9 → ASCII, ≤255 → `b`, ≤65535 → `w`, còn lại → `d`); số âm luôn dùng `d`.

Giới hạn an toàn khi giải mã: 10240 byte, độ sâu 16, 256 phần tử/table, chuỗi 4 KiB, từ chối byte thừa và tag lạ.

### 1.1. Khung `c2s_scriptcall`

```text
[0]      169
[1..2]   uint16 = len(buffer) + 2
[3..]    buffer (giá trị Lua đã mã hoá)
tổng     len(buffer) + 3
```

Server giải mã đúng `wProtocolSize - 2` byte (`kprotocolmgr.cpp:5274`).

### 1.2. Khung `s2c_scriptcall`

Y hệt với id 204. Đây là đường về của `cPlayer.CallClientScript{...}`.

### 1.3. Khung client-execute trong `s2c_kin`

```text
[0]      208
[1..2]   uint16 wProtocolSize
[3]      2   (emKKIN_MSG_CLIENTEXCUTE)
[4..]    buffer, dài wProtocolSize - 3
```

---

## 2. Bảng lệnh cho phép (allowlist compile-time)

Không có API nào cho phép gửi tên hàm hoặc tham số tuỳ ý. Mỗi lệnh là một hàm dựng riêng:

```lua
{"KinCmd",  "CreateKin",      kinName,  camp}                 -- camp 1..3
{"KinCmd",  "InviteAdd",      targetPlayerID}                 -- PlayerID thật
{"KinCmd",  "InviteAddReply", kinID, inviterKinMemberID, 1}
{"KinCmd",  "Member2Regular", kinID, memberID}
{"KinCmd",  "SetAssistant",   memberID}
{"KinCmd",  "FireAssistant",  memberID}                       -- chỉ khi policy cho phép thay người

{"TongCmd", "CreateTong",     tongName, camp}
{"TongCmd", "InviteAdd",      targetKinLeaderPlayerID}
{"TongCmd", "InviteAddReply", inviterPlayerID, 1}
{"TongCmd", "ApointAssistant", 2, targetKinID, targetCaptainMemberID}
```

`ApointAssistant` giữ nguyên lỗi chính tả một chữ `p`. Tham số đầu là **server figure**, hard-code 2 (Phó bang chủ) trong hàm dựng, không nhận số từ cấu hình.

---

## 3. Năm loại ID không được dùng lẫn

| ID | Lấy từ | Dùng cho |
|---|---|---|
| Self NPC `dwID` | `s2c_synccurplayer` offset 1 | `gsteam.BuildApplyInfo`, `c2s_dialognpc` (là dwID của NPC đích, không phải của mình) |
| PlayerID thật | `KNPC_SYNC` của chính mình, `dwOwnerId` | mời PT / mời tộc / mời bang, `InviteAddReply` của bang |
| NPC TemplateID | `KNPC_SYNC` offset 9 | tìm Xa Phu 2597, Đặc sứ 2606 |
| KinID | `KINSTATE` / `BASEINFO` | `Member2Regular`, `ApointAssistant` |
| Kin MemberID | `KPtcKinMemberInfo.nMemberId` | `InviteAddReply` của tộc, `Member2Regular`, `SetAssistant`, target của `ApointAssistant` |

Package `gsscript` nhận các kiểu Go riêng biệt (`KinID`, `KinMemberID`, `PlayerID`) nên trình biên dịch chặn việc truyền nhầm.

---

## 4. `s2c_kin` (208)

| msg | Tên | Dùng |
|---:|---|---|
| 0 | `BASEINFO` | danh sách thành viên đầy đủ — **nguồn sự thật** |
| 2 | `CLIENTEXCUTE` | callback Lua, chỉ để đánh thức FSM |
| 4 | `KINSTATE` | KinID / MemberID / TongID / figure của chính mình |

### 4.1. `BASEINFO` (msg 0)

```text
[0]       208
[1..2]    wProtocolSize
[3]       0
[4..5]    wDataVer            (WORD)
[6..9]    dwKinId
[10..41]  szKin[32]
[42..45]  nTotalRepute
[46..49]  nSelfRepute
[50]      btCamp
[51]      btMemberCount
[52]      btQuitVote
[53..56]  dwApplyQuitTime
[57..]    btMemberCount bản ghi thành viên, rồi chuỗi thông báo tộc (NUL)
```

Bản ghi thành viên (**dài thay đổi**):

```text
+0   nMemberId    INT
+4   nPlayerId    INT
+8   btOnline
+9   btFigure      1 trưởng | 2 phó | 3 chính thức | 4 ký danh | 5 danh dự
+10  btFaction
+11  btSex
+12  btLevel
+13  wHonorRank   WORD
+15  dwHonor      DWORD
+19  szName       chuỗi kết thúc NUL
```

### 4.2. `KINSTATE` (msg 4) — đúng 26 byte

```text
[4..7]    KinId
[8..11]   KinMemberId
[12..15]  TongId
[16..19]  UnionId
[20..23]  ApplyQuitTime
[24]      KinFigure
[25]      QuitVote
```

`KinId == 0` nghĩa là đã rời/chưa có tộc.

### 4.3. Xin lại đầy đủ — `c2s_kin`, 8 byte

```text
[0] 173   [1..2] 7   [3] 0   [4..7] int32 = -1
```

`-1` là bắt buộc sau `Member2Regular`: nhánh đó không tăng `KinDataVer`, gửi version hiện tại chỉ nhận `MININFO`.

---

## 5. `s2c_tong` (209)

| msg | Tên | Dùng |
|---:|---|---|
| 0 | `BASEINFO` | TongID, tên bang, tộc bang chủ, phe |
| 3 | `ALL_KIN_INFO` | danh sách tộc + `btTongFigure` — **nguồn sự thật của chức vụ bang** |

### 5.1. `BASEINFO` (msg 0), 125 byte

```text
[4..7]     nTotalRepute        [8..11]   nSelfRepute
[12..15]   nBuildFun           [16..19]  nTotalStock
[20..21]   wEnergy             [22..25]  nSelfStock
[26]       bySelfStockFigure   [27..30]  nGreatBonus
[31..34]   nDataVar            [35..38]  dwTongId
[39..70]   szTong[32]          [71..102] szUnion[32]
[103..106] nPresidentKinId     [107..110] nPresidentMemberId
[111..114] nMasterKinId        [115]     btCamp
[116..119] nTongFun            [120..123] nWage
[124]      byGreatBonusPercent
```

### 5.2. `ALL_KIN_INFO` (msg 3)

```text
[4]      btSortDataType
[5]      btKinCount
[6..9]   nSelfPow
[10..13] dwTotalStock
[14..]   btKinCount bản ghi OneKinInfo
```

`OneKinInfo`:

```text
+0   dwKinId        DWORD
+4   szKin[32]
+36  btTongFigure   0 trưởng lão | 1 bang chủ | 2 phó bang chủ | 3..15 chuyên trách
+37  btMemberCount
+38  btUpdateType   0 = MIN, 1 = BASE
+39  nKinDataVar    INT   (-1 = tộc đã bị xoá khỏi bang)
+43  btMemberCount bản ghi thành viên
```

Thành viên khi `btUpdateType == BASE` (**dài thay đổi**):

```text
+0  nMemberId INT | +4 btOnline | +5 nData INT
+9  byFigure  | +10 byEnvoyFigure | +11 byStockFigure | +12 byFaction
+13 nTongFlag INT | +17 bySex | +18 byLevel | +19 wHonorRank WORD
+21 dwHonor DWORD | +25 szName (NUL)
```

Khi `btUpdateType == MIN`: chỉ 9 byte (`nMemberId`, `btOnline`, `nData`), không có tên.

Bản ghi có `nKinDataVar == -1` chiếm trọn `sizeof(OneKinInfo)` = **69 byte** (43 + 26) và không mang thành viên. Đường xin đầy đủ không sinh loại này.

**Captain MemberID** của một tộc = bản ghi có `byFigure == 1` trong tộc đó. Đây chính là tham số thứ ba của `ApointAssistant`.

### 5.3. Gói xin

```text
Tong BASEINFO đầy đủ : [0] 174  [1..2] 7  [3] 0  [4..7] int32 = -1     (8 byte)
Toàn bộ danh sách tộc: [0] 174  [1..2] 5  [3] 4  [4] 0  [5] 0          (6 byte)
```

`btKinCount = 0` buộc server trả `UPDATE_BASE` cho mọi tộc.

---

## 6. Tổ đội (`c2s_team` = 83)

Bổ sung vào `gsteam` đã có:

| Việc | Tổng | msg | Dữ liệu |
|---|---:|---:|---|
| Tạo đội | 8 | 2 | `[4..7] = 0` |
| Mời theo PlayerID | 8 | 11 | `[4..7]` PlayerID |
| Mời theo tên | 36 | 12 | `[4..35]` chuỗi 32 byte đệm NUL |
| Giải tán | 8 | 10 | `[4..7] = 0` |

Đã có sẵn: `1` xin thông tin, `6` đồng ý, `7` rời đội, `13` trả lời lời mời.

Mời theo **tên** là đường chính của phase này: coordinator biết tên nhân vật từ catalog nhưng chưa chắc đã biết PlayerID của người ở GameServer khác.

`S2C_TEAM_CREATE_OK` (msg 4) **không** đủ để coi PT sẵn sàng. Chỉ `SELF_INFO` (msg 2) với danh sách khớp **chính xác** ý định mới được đi tiếp.

---

## 7. Hộp thoại NPC (`c2s_dialognpc` = 106) — 13 byte

```text
[0]      106
[1..4]   dwID của NPC sống (little-endian)
[5..12]  Reserved = 0
```

Server chỉ nhận NPC loại đối thoại trong bán kính 248 MPS; bot dùng ngưỡng 220 làm biên an toàn. Hộp thoại về bằng `s2c_playeruiscript` (103), đã có parser trong `gsitem`.

---

## 8. Tiền

```text
s2c_syncmoney (100), 9 byte: [1..4] dwCash, [5..8] dwSave
CURPLAYER_SYNC (68), 50 byte: [40..43] nCashMoney, [44..47] nSaveMoney
```

`CURPLAYER_SYNC` chỉ đến lúc vào game; mọi thay đổi sau đó đi bằng gói 100.
