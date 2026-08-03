# Payload protocol — bố cục byte

Mọi struct protocol nằm trong vùng `#pragma pack(push, 1)` (`$OLDSRC\gameworld\include\protocol\kprotocol.h:16`), nên `sizeof` cộng thẳng, không có padding.

`ProtocolHeader` = **1 byte** duy nhất (`$OLDSRC\base\include\protocolbasic.h:21-34`):

```c
#define PROTOCOL_MSG_TYPE unsigned char
typedef struct tagProtocolHeader { union { PROTOCOL_MSG_TYPE cProtocol; PROTOCOL_MSG_TYPE ProtocolType; }; } ProtocolHeader;
```

Số hiệu protocol lấy từ **thứ tự khai báo enum**, gốc `c2s_gameserverbegin = 64` / `s2c_clientbegin = 64`. Các comment `// = 110`, `// = 120` trong `kprotocoldef.h` **sai** — xem [06 §1](06-kiem-chung-va-ghidra.md#1-vụ-comment-enum-sai--đã-khép-lại). Giá trị dưới đây khớp với `bot-runtime/gsprotocol/sizes_generated.go`, file do `tools/protocolgen` sinh ra từ chính header đó.

---

## 1. `c2s_playeruseitem` = 89 — dùng vật phẩm

```c
// $OLDSRC\gameworld\include\protocol\kprotocol.h:2387
struct KPLAYER_USEITEM : ProtocolHeader
{
    BYTE byRoom;   // ô chứa
    BYTE byX;
    BYTE byY;
};
```

**4 byte:**

| Offset | Kiểu | Giá trị |
|---:|---|---|
| 0 | u8 | `89` |
| 1 | u8 | `byRoom` — `emROOM_MAINBAG = 2` (xem §7) |
| 2 | u8 | `byX` |
| 3 | u8 | `byY` |

Bot đã có: `gsitem.BuildUseItem(room, x, y)` (`bot-runtime/gsitem/inventory.go:144`).

### Server làm gì

`$OLDSRC\gameworld\coregroup\framework\kplayeritem.cpp:3988` `KPlayerItem::c2sUseItem`:

1. `GetItemByPos(byRoom, byX, byY)` — không có đồ ở ô đó thì **im lặng bỏ**, không trả gói nào.
2. `IsBagRoom(byRoom)` — **chỉ ô túi mới dùng được**. Ô trang bị, kho, sàn giao dịch đều bị từ chối.
3. `CheckItemUsable(nItemIdx)` (`kplayeritem.cpp:3804`) — chặn khi đang bày sạp, đang giao dịch, hoặc lần dùng trước vừa thất bại trong `g_nUseFailedFrameInterval` frame.
4. Gọi `UseItem` → Lua `Item:OnUse(szClassName)`.
5. Trả `s2c_useitem_result` (**luôn trả**, kể cả thất bại — trừ trường hợp 1).

### `s2c_useitem_result` = 140 — 6 byte

```c
// kprotocol.h:2399
struct KPLAYER_USEITEM_RESULT : ProtocolHeader { DWORD dwID; BYTE bResult; };
```

| Offset | Kiểu | Giá trị |
|---:|---|---|
| 0 | u8 | `140` |
| 1..4 | u32 LE | `dwID` — id vật phẩm |
| 5 | u8 | `bResult` — 1 thành công, 0 thất bại |

**Cảnh báo**: `bResult = 1` chỉ nghĩa là *`Item:OnUse` đã chạy*. Script Lua trả về `Dialog:Say("Chưa gia nhập môn phái...")` vẫn cho `bResult = 1`. Phải đọc nội dung `s2c_playeruiscript` mới biết kết quả thật.

---

## 2. `s2c_playeruiscript` = 103 — hộp thoại script mở ra

```c
// kprotocol.h:1033
struct PLAYER_UISCRIPT_SYNC : KLENGTHPROTOCOL   // KLENGTHPROTOCOL = ProtocolHeader + WORD wProtocolSize
{
    BYTE  m_bUIId;
    BYTE  m_bOptionNum;
    BYTE  m_bParam1;
    BYTE  m_bParam2;
    INT   m_nParam;
    WORD  m_nBufferLen;
    CHAR  m_pContent[KD_UISCIRPT_BUFFER_MAX];   // KD_UISCIRPT_BUFFER_MAX = 8000
};
```

Biến độ dài. `$OLDSRC\gameworld\coregroup\logic\kplayeruiscript.cpp:49`:

```c
wProtocolSize = sizeof(PLAYER_UISCRIPT_SYNC) - KD_UISCIRPT_BUFFER_MAX + m_nBufferLen - 1;
SendData(..., wProtocolSize + 1);
```

`sizeof = 8013` ⇒ `wProtocolSize = 12 + m_nBufferLen`, tổng gói `= 13 + m_nBufferLen`. Khớp quy ước "tổng = 1 + wLength" của [../protocol.md §2](../protocol.md).

| Offset | Kiểu | Giá trị |
|---:|---|---|
| 0 | u8 | `103` |
| 1..2 | u16 LE | `wProtocolSize` = `12 + m_nBufferLen` |
| 3 | u8 | `m_bUIId` — `UI_SELECTDIALOG = 0` cho `Dialog:Say` |
| 4 | u8 | `m_bOptionNum` — **số lựa chọn** |
| 5 | u8 | `m_bParam1` = 0 |
| 6 | u8 | `m_bParam2` = **1** khi do server sinh |
| 7..10 | i32 LE | `m_nParam` |
| 11..12 | u16 LE | `m_nBufferLen` — độ dài nội dung, **không kể NUL cuối** |
| 13.. | bytes | nội dung |

### Định dạng nội dung — dấu `|`

`$OLDSRC\gameworld\coregroup\api\kluaplayer.cpp:1331` `KLuaPlayer::LuaSelect` (chính là `me.Select` mà `Dialog:Say` gọi ở `$GS\script\lib\dialog.lua:109`):

```c
g_StrCpyLen(szContent, pszMain, KD_UISCIRPT_BUFFER_MAX - 200);   // câu hỏi, không có dấu | phía trước
pContent = szContent + g_StrLen(szContent);
for (INT i = 0; i < nOptionNum; i++) {
    *(pContent++) = '|';                                          // mỗi lựa chọn mở đầu bằng '|'
    g_StrCpyLen(pContent, pszString, 100);                        // CẮT CÒN 100 BYTE
    pContent += g_StrLen(pContent);
}
```

⇒ nội dung = `câu hỏi` + `"|"` + `lựa chọn 1` + `"|"` + `lựa chọn 2` + …

Ba điều dễ vấp:

- **Mỗi lựa chọn bị cắt còn 100 byte.** Chuỗi UTF-8 tiếng Việt tốn 2–3 byte mỗi chữ có dấu, nên lựa chọn dài bị cụt. Khớp chuỗi bằng **tiền tố**, đừng khớp bằng `==`.
- Nội dung vẫn còn nguyên tag màu `<color=yellow>…<color>`. Phải bóc tag trước khi so.
- `nOptionNum` bị chặn trên bởi `MAX_ANSWERNUM = 20` (`$OLDSRC\gameworld\coregroup\include\kplayeruiscript.h:13`). Mọi menu trong phase 2 đều ≤ 13 nên không đụng trần.

Bot đã có: `gsitem.ParseUIScript` (`bot-runtime/gsitem/inventory.go:169`) — tách đúng theo `|` khi `UIID == 0 && Param1 == 0`. Bố cục offset trong hàm đó khớp 100% với struct trên.

---

## 3. `c2s_playerselui` = 95 — chọn một dòng

```c
// kprotocol.h:1112
struct PLAYER_SELECTUI_COMMAND : tagProtocolHeader
{
    INT nSelectIndex;
    INT nSelectType;
    INT nParam1;
    INT nParam2;
};
```

**17 byte:**

| Offset | Kiểu | Giá trị |
|---:|---|---|
| 0 | u8 | `95` |
| 1..4 | i32 LE | `nSelectIndex` — **đếm từ 0** |
| 5..8 | i32 LE | `nSelectType` = `select_sayortalk` = **0** |
| 9..12 | i32 LE | `nParam1` = 0 |
| 13..16 | i32 LE | `nParam2` = 0 |

`select_sayortalk = 0`, `select_dicegame = 1` (`$OLDSRC\gameworld\coregroup\include\kplayer.h:115-119`).

Bot đã có: `gsitem.BuildSelectUI(index, 0, 0, 0)`.

### Server xử lý — chỗ dễ sai nhất

`$OLDSRC\gameworld\coregroup\framework\kplayer.cpp:3689` `KPlayer::ProcessPlayerSelectFromUI`:

```c
if (m_cPlayerTrade.IsTrading()) return;
m_bWaitingPlayerFeedBack = false;
if (pSelUI->nSelectIndex < 0) m_nAvailableAnswerNum = 0;     // index âm = huỷ hộp thoại
switch (pSelUI->nSelectType) {
case select_sayortalk:
    if (m_nAvailableAnswerNum > pSelUI->nSelectIndex) {
        if (m_nIndex) {
            ClearScriptAnswers();
            CallMainScript("Dialog", "OnSelect", 0, "d", pSelUI->nSelectIndex + 1);   // +1
        }
    }
    break;
}
```

> **`nSelectIndex` gửi lên đếm từ 0. Lua `Dialog:OnSelect(nSelect)` nhận `nSelectIndex + 1`, tức đếm từ 1.**
>
> Lựa chọn thứ `k` (`k` bắt đầu từ 1) trong danh sách `Dialog:Say` ⇒ gửi `nSelectIndex = k - 1`.

`ClearScriptAnswers()` đặt `m_nAvailableAnswerNum = 0` **trước khi** gọi Lua. Hệ quả:

- Gửi **hai lần** cùng một `nSelectIndex` thì lần thứ hai rơi vào `m_nAvailableAnswerNum > nSelectIndex` = `0 > k` = sai ⇒ bị bỏ im lặng. Không thể "bấm lại".
- Gửi `nSelectIndex >= m_bOptionNum` ⇒ bỏ im lặng, hộp thoại kẹt. Luôn kiểm `index < OptionNum` của gói 103 vừa nhận.
- Muốn đóng hộp thoại sạch sẽ thì gửi `nSelectIndex = -1`.

`$GS\script\lib\dialog.lua:239` `Dialog:OnSelect` lấy `tbCallBacks[nSelect]` — bảng dựng đúng thứ tự tham số của `Dialog:Say`, **kể cả các dòng không có callback** (dòng chỉ có text như "Đóng" vẫn chiếm một chỉ số). Đếm chỉ số theo danh sách hiển thị, không theo danh sách "dòng bấm được".

---

## 4. `c2s_switchitem` = 85 — đổi chỗ / mặc / cởi đồ

```c
// kprotocol.h:2482
struct KITEM_C2S_SWITCH_SYNC : ProtocolHeader
{
    BYTE byPickRoom; BYTE byPickX; BYTE byPickY;
    BYTE byDropRoom; BYTE byDropX; BYTE byDropY;
};
```

**7 byte:**

| Offset | Kiểu | Giá trị |
|---:|---|---|
| 0 | u8 | `85` |
| 1 | u8 | `byPickRoom` — nguồn, `emROOM_MAINBAG = 2` |
| 2 | u8 | `byPickX` |
| 3 | u8 | `byPickY` |
| 4 | u8 | `byDropRoom` — đích, `emROOM_EQUIP = 0` |
| 5 | u8 | `byDropX` — **số hiệu ô trang bị** (`KE_EQUIP_POSITION`) |
| 6 | u8 | `byDropY` — **luôn 0**, phòng trang bị cao 1 ô |

Đây là gói **duy nhất** để mặc đồ. Không có protocol "mặc" riêng — client chỉ mô phỏng thao tác kéo–thả. Bằng chứng: `KPlayerItem::AutoEquip` (`$OLDSRC\gameworld\coregroup\framework\kplayeritem.cpp:3625`) cũng đi qua đúng đường này:

```c
INT nEquipPos = GetEquipPos(Item[nItemIdx].GetDetailType());
if (!CanEquip(Item[nItemIdx], nEquipPos)) return FALSE;
sDropPos.eRoom = emROOM_EQUIP;  sDropPos.nX = nEquipPos;  sDropPos.nY = 0;
SwitchItem(sPickPos, sDropPos);
```

> `c2s_switchequip` = 116 **không phải** lệnh mặc đồ. Nó đổi giữa hai bộ `emROOM_EQUIP` ↔ `emROOM_EQUIPEX` và có cooldown `KD_ITEM_SWITCH_TIMELIMIT` (`KPlayerItem::c2sSyncSwitchEquip`, `kplayeritem.cpp:3671`). Đừng dùng.

### Hai gói trả về

`KProtocolMgr::c2sSwitchItem` (`$OLDSRC\gameworld\coregroup\protocol\kprotocolmgr.cpp:4286`) luôn trả **`s2c_switchitem_end` = 141, 1 byte** — kể cả khi thất bại. Đây là "đã xử lý xong", không phải "đã thành công".

`KPlayerItem::SwitchItem` (`kplayeritem.cpp:3576`) trả thêm **`s2c_switchitem` = 126, 8 byte**:

| Offset | Kiểu | Giá trị |
|---:|---|---|
| 0 | u8 | `126` |
| 1 | u8 | `bSuccess` — **đây mới là kết quả thật** |
| 2..4 | u8×3 | `byPickRoom`, `byPickX`, `byPickY` |
| 5..7 | u8×3 | `byDropRoom`, `byDropX`, `byDropY` |

Thứ tự trên dây: `s2c_switchitem` (126) trước, rồi `s2c_switchitem_end` (141). Bot đợi 141 để biết "xong", đọc 126 để biết "được hay không".

**Có hai nhánh chỉ trả 141 mà không có 126** (`KPlayerItem::c2sSwitchItem`, `kplayeritem.cpp:3307-3336`): nhân vật đang bị `m_bForbidMoveAndThrowItem`, hoặc một trong hai món là `IsDupedItem()`. Cả hai đều `break` trước khi gọi `SwitchItem`. ⇒ **nhận 141 mà không có 126 đi trước = thất bại**, đừng coi là thành công ngầm.

Điều kiện phía server: [05 §2](05-mac-trang-bi.md#2-hàng-rào-server-kiểm-trước-khi-cho-đổi-chỗ).

---

## 5. `c2s_fightskill_extend` = 182 / sub `101` — cộng điểm kỹ năng (và chốt hệ phái)

```c
// $OLDSRC\gameworld\coregroup\include\fightskill\kfightskillutility.h:33-38, 76-80
#pragma pack(push, 1)
struct KFIGHTSKILL_PROTOCOL_BASE : tagProtocolHeader { WORD wLength; WORD wProtocol; };
struct KFIGHTSKILL_ADDSKILLPOINT : KFIGHTSKILL_PROTOCOL_BASE { INT nRouteId; INT nSkillId; };
```

`emFIGHTSKILL_S2C_END = 100`, kế đó `emFIGHTSKILL_C2S_ADDSKILLPOINT` ⇒ **101** (`kfightskillutility.h:28-29`).

**13 byte:**

| Offset | Kiểu | Giá trị |
|---:|---|---|
| 0 | u8 | `182` |
| 1..2 | u16 LE | `wLength` = **12** |
| 3..4 | u16 LE | `wProtocol` = **101** |
| 5..8 | i32 LE | `nRouteId` — 1 hoặc 2 |
| 9..12 | i32 LE | `nSkillId` |

`wLength` tính theo `sizeof(KFIGHTSKILL_ADDSKILLPOINT) - sizeof(tagProtocolHeader)` = `13 - 1` = `12` (`$OLDSRC\...\kfightskillutility.cpp:413`). Tổng gói `1 + wLength` = 13 ✓.

Dispatch phía server: `KFightSkillUtility::ProtocolProcess` (`kfightskillutility.cpp:62`) chỉ nhận đúng `wProtocol == 101`, mọi giá trị khác rơi vào `default` và bị bỏ.

Điều kiện của `AddSkillPoint`: [03 §4](03-gia-nhap-mon-phai.md#4-chọn-hệ-phái-route).

---

## 6. `c2s_dialognpc` = 106 — nói chuyện NPC (đường dự phòng)

```c
// kprotocol.h:403
struct PLAYER_DIALOG_NPC_COMMAND : ProtocolHeader { INT nNpcId; DWORD Reserved[2]; };
```

**13 byte:**

| Offset | Kiểu | Giá trị |
|---:|---|---|
| 0 | u8 | `106` |
| 1..4 | i32 LE | `nNpcId` — id **runtime** của NPC, lấy từ `s2c_syncnpc` |
| 5..8 | u32 LE | `Reserved[0]` — cờ anti-bot |
| 9..12 | u32 LE | `Reserved[1]` — seed anti-bot |

Client thật điền `Reserved[]` chỉ khi build có `KSG_ANTI_PLUGIN` (`$OLDSRC\gameworld\coregroup\framework\kplayer.cpp:4143-4149`). Phía server, `KPlayer::DialogNpc` (`kplayer.cpp:3903`) cũng chỉ đọc hai trường đó dưới cùng macro (`:3910-3914`). **Chưa biết `GS1.exe` đang chạy có bật macro đó không** — đây là một trong hai điểm chưa chắc của phase 2, xem [06 §2](06-kiem-chung-va-ghidra.md#2-hai-điểm-chưa-chắc).

**Đường nhanh qua Túi Tân Thủ không đụng tới gói này** ([03 §2](03-gia-nhap-mon-phai.md#2-đường-nhanh-qua-túi-tân-thủ-không-cần-npc)) — lý do chính để chọn đường đó.

Điều kiện server chấp nhận (`kplayer.cpp:3905-3930`):

| Điều kiện | Nguồn |
|---|---|
| Không đang giao dịch | `m_cPlayerTrade.IsTrading()` |
| `nNpcId >= 0` | |
| NPC nằm trong danh sách quanh mình | `FindAroundNpc` → `SearchAroundID` |
| `Npc[nIdx].m_Kind == kind_dialoger` | `kind_dialoger = 3` (`$OLDSRC\gameworld\include\api\gamedatadef.h:1285`) |
| Khoảng cách² ≤ `248²` **MPS²** | `KD_DIALOG_DISTANCE_SQUARE` bản `_SERVER` (`$OLDSRC\gameworld\coregroup\include\knpcdef.h:40`) |

248 MPS = **7,75 ô**. Bản client dùng `124²` — chặt gấp đôi. Bot nên bám mốc client (≈3,8 ô) cho giống người thật.

---

## 7. Hằng số dùng chung

### `KE_ITEM_ROOM` — `$OLDSRC\gameworld\include\api\gamedatadef.h:86`

| Giá trị | Tên | Ghi chú |
|---:|---|---|
| −1 | `emROOM_NONE` | |
| 0 | `emROOM_EQUIP` | Trang bị đang mặc |
| 1 | `emROOM_EQUIPEX` | Bộ trang bị thứ hai |
| 2 | `emROOM_MAINBAG` | **Túi chính** |
| 3 | `emROOM_REPOSITORY` | Kho |
| 4 | `emROOM_EXTBAGBAR` | Thanh gắn túi mở rộng |
| 5, 6, 7 | `emROOM_EXTBAG1..3` | Túi mở rộng |
| 8..12 | `emROOM_EXTREP1..5` | Kho mở rộng |
| 13..21 | `MAIL, TRADE, TRADECLIENT, GIFT, ENHANCE_EQUIP, ENHANCE_ITEM, BREAKUP, RECYCLE, AUCTION` | |
| 22 | `emROOM_IBSHOPCART` | |

`IsBagRoom` = `{MAINBAG, EXTBAG1, EXTBAG2, EXTBAG3}` (`g_aeBagRoom`, `$OLDSRC\...\kplayeritem.cpp:183`).

### `KE_EQUIP_POSITION` — `gamedatadef.h:115`

| Giá trị | Tên |
|---:|---|
| 0 | `emEQUIPPOS_HEAD` |
| 1 | `emEQUIPPOS_BODY` |
| 2 | `emEQUIPPOS_BELT` |
| 3 | `emEQUIPPOS_WEAPON` |
| 4 | `emEQUIPPOS_FOOT` |
| 5 | `emEQUIPPOS_CUFF` |
| 6 | `emEQUIPPOS_AMULET` |
| 7 | `emEQUIPPOS_RING` |
| 8 | `emEQUIPPOS_NECKLACE` |
| 9 | `emEQUIPPOS_PENDANT` |
| 10 | `emEQUIPPOS_HORSE` |
| 11 | `emEQUIPPOS_MASK` |
| 12 | `emEQUIPPOS_BOOK` |
| 13 | `emEQUIPPOS_ZHEN` |
| 14 | `emEQUIPPOS_SIGNET` |
| 15 | `emEQUIPPOS_MANTLE` |
| 16 | `emEQUIPPOS_CHOP` |

### `KE_ITEM_REQUIREMENT` — `$OLDSRC\gameworld\coregroup\include\kitemdatadef.h:118`

| Giá trị | Tên | So với |
|---:|---|---|
| 1 | `emEQUIP_REQ_ROUTE` | `m_cPlayerFaction.GetRouteId()` — phải **bằng** |
| 5 | `emEQUIP_REQ_LEVEL` | cấp nhân vật — phải **≥** |
| 6 | `emEQUIP_REQ_FACTION` | `GetFactionId()` — phải **bằng** |
| 7 | `emEQUIP_REQ_SERIES` | ngũ hành nhân vật — phải **bằng** |
| 8 | `emEQUIP_REQ_SEX` | giới tính — phải **bằng** |

Cột `ReqPropNType` / `ReqPropNValue` trong `$GS\setting\item\001\equip\*\*.txt` dùng đúng bộ số này.

### `KE_SERIES_TYPE` — `gamedatadef.h:476`

`0` vô hệ · `1` Kim · `2` Mộc · `3` Thuỷ · `4` Hoả · `5` Thổ

---

## 8. `s2c_synccurplayer` = 68 — đọc trạng thái môn phái của chính mình

50 byte, cố định. Bot cần gói này để biết `nFaction`, `nRouteId` và **số điểm kỹ năng còn lại**.

```c
// kprotocol.h:901
struct CURPLAYER_SYNC : ProtocolHeader {
    DWORD dwID;
    WORD  wRemainPotential;  WORD wRemainFightSkillPoint;
    WORD  wStrength; WORD wDexterity; WORD wVitality; WORD wEnergy;
    INT64 nExp;  DWORD dwGatherPoint;  DWORD dwMakePoint;
    BYTE  byPortrait;
    BYTE  bySex:2;        BYTE byExtRepState:6;
    BYTE  byFactionId:4;  BYTE byRouteId:4;
    WORD  wSectStat; WORD wWorldStat;
    INT   nCashMoney; INT nSaveMoney;
    WORD  nPrestige;
};
```

| Offset | Kiểu | Trường |
|---:|---|---|
| 0 | u8 | `68` |
| 1..4 | u32 LE | `dwID` |
| 5..6 | u16 LE | `wRemainPotential` |
| 7..8 | u16 LE | **`wRemainFightSkillPoint`** |
| 9..16 | u16×4 | `wStrength`, `wDexterity`, `wVitality`, `wEnergy` |
| 17..24 | i64 LE | `nExp` |
| 25..28 | u32 LE | `dwGatherPoint` |
| 29..32 | u32 LE | `dwMakePoint` |
| 33 | u8 | `byPortrait` |
| 34 | u8 | bit 0–1 = **`bySex`**, bit 2–7 = `byExtRepState` |
| 35 | u8 | bit 0–3 = **`byFactionId`**, bit 4–7 = **`byRouteId`** |
| 36..37 | u16 LE | `wSectStat` |
| 38..39 | u16 LE | `wWorldStat` |
| 40..43 | i32 LE | `nCashMoney` |
| 44..47 | i32 LE | `nSaveMoney` |
| 48..49 | u16 LE | `nPrestige` |

Bitfield `BYTE` liên tiếp trong MSVC gói vào cùng byte, **bit thấp trước**. Dùng `gsprotocol.Bits`.

Cộng lại đúng 50, khớp `sizes_generated.go:16` (`68: 50`) — và 50 là con số **bot đã nhận được từ server thật**, nên bố cục này coi như đã kiểm chứng.

> `CURPLAYER_SYNC` **không có cấp độ**. Cấp nhân vật nằm trong `KNPC_SYNC` (§9), ở entity NPC của chính mình.

> ⚠️ **Gói này chỉ tới lúc VÀO GAME.** `KPlayer::SendSyncData_BaseInfo_PlayerAttr` (`$OLDSRC kplayer.cpp:1688`) chỉ có ba nơi gọi: lúc đồng bộ vào game, `Watch()` và `DisWatch()` (chế độ xem trận). Nhập môn hay chốt hệ phái **không** gọi tới nó. Muốn biết hai trường đó đổi thì phải đọc `s2c_playerfactiondata` — §8.1.

### 8.1. `s2c_playerfactiondata` = 124 — báo ĐỔI môn phái / hệ phái

```c
// kprotocol.h:704
struct KPLAYER_FACTION_DATA : ProtocolHeader   // server gửi thông tin môn phái
{
    WORD byFactionId :4;
    WORD byRouteId   :4;
    WORD byCamp      :4;
    WORD byReserved  :4;
};
```

**3 byte:**

| Offset | Bit | Trường |
|---:|---|---|
| 0 | | `124` |
| 1..2 | u16 LE, bit 0–3 | **`byFactionId`** |
| 1..2 | bit 4–7 | **`byRouteId`** |
| 1..2 | bit 8–11 | `byCamp` |
| 1..2 | bit 12–15 | `byReserved` |

Server gửi ngay trong `KPlayerFaction::ChangeFactionRoute` (`$OLDSRC gameworld\coregroup\community\kplayerfaction.cpp:90-94`), tức là **cả `JoinFaction` lẫn `SelectRoute` đều đi qua đây**. Hàm đó thoát sớm khi cả hai giá trị y như cũ, nên không có gói thừa.

> **Đây là gói xác nhận DUY NHẤT cho bước nhập môn và bước chốt hệ phái.** Chờ `s2c_synccurplayer` là chờ mãi.

## 9. Cấp độ nhân vật — `KNPC_SYNC`

```c
// kprotocol.h:115
struct KNPC_SYNC : ProtocolHeader {
    WORD wLength; DWORD dwId;
    WORD wNpcEnchant; WORD wTemplateId;
    WORD byKind:4; WORD byLevel:8; WORD bySeries:3; WORD byIgnoreBarrier:1;
    BYTE byDoing:5; BYTE byChangeColorScheme:3;
    ...
};
```

| Offset | Bit | Trường |
|---:|---|---|
| 0 | | protocol |
| 1..2 | | `wLength` |
| 3..6 | | `dwId` |
| 7..8 | | `wNpcEnchant` |
| 9..10 | | **`wTemplateId`** — nhận dạng NPC theo bảng ở [data/npc-mon-phai.csv](data/npc-mon-phai.csv) |
| 11..12 | u16 LE, bit 0–3 | **`byKind`** — `3` = `kind_dialoger`, điều kiện để `c2s_dialognpc` được nhận |
| 11..12 | bit 4–11 | **`byLevel`** |
| 11..12 | bit 12–14 | `bySeries` |
| 11..12 | bit 15 | `byIgnoreBarrier` |

---

## 10. `s2c_syncitem` = 98 — theo dõi ô túi

Bot đã đọc gói này (`bot-runtime/gsitem/inventory.go:84`). Vật phẩm được server định danh bằng **vị trí ô**, không phải id, nên không theo dõi túi thì không dùng và không mặc được gì.

Ba trường phase 2 cần thêm mà `Inventory` hiện chưa lưu:

| Offset | Trường | Dùng để |
|---:|---|---|
| 3 | `byRoom` | đã lưu |
| 4 | `byY` | đã lưu — **chú ý thứ tự khai báo là Room, Y, X** |
| 5 | `byX` | đã lưu |
| 18 | `byGenre` | đã lưu |
| 19..20 | `wDetail` | đã lưu — **đây là thứ suy ra ô trang bị** |
| 21..22 | `wParticular` | đã lưu |
| 23 | `byLevel` | đã lưu |

Đủ dùng. Không cần sửa `applySync`.
