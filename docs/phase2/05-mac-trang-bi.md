# Mặc trang bị

## 1. Chỉ có một cách: `c2s_switchitem`

Không có protocol "mặc đồ". Mặc = **đổi chỗ một ô túi với một ô trang bị**. Client thật chỉ mô phỏng thao tác kéo–thả của người chơi.

```
c2s_switchitem (85), 7 byte
  byPickRoom = 2 (emROOM_MAINBAG)   byPickX = x túi   byPickY = y túi
  byDropRoom = 0 (emROOM_EQUIP)     byDropX = ô trang bị   byDropY = 0
```

Bằng chứng: `KPlayerItem::AutoEquip` (`$OLDSRC\gameworld\coregroup\framework\kplayeritem.cpp:3625`) — hàm mặc đồ nội bộ của server — dựng đúng cặp toạ độ đó rồi gọi `SwitchItem`.

Bố cục byte và hai gói trả về: [02 §4](02-payload-protocol.md#4-c2s_switchitem--85--đổi-chỗ--mặc--cởi-đồ).

### Ô trang bị suy từ `DetailType`

`g_anEquipPos[]` (`$OLDSRC\gameworld\coregroup\framework\kplayeritem.cpp:130`) — bảng tra cứng, chỉ số là `DetailType`:

| `DetailType` | Tên (`KE_ITEM_EQUIP_DETAILTYPE`) | → `byDropX` | Ô |
|---:|---|---:|---|
| 1 | `equip_meleeweapon` | 3 | WEAPON |
| 2 | `equip_rangeweapon` | 3 | WEAPON |
| 3 | `equip_armor` | 1 | BODY |
| 4 | `equip_ring` | 7 | RING |
| 5 | `equip_necklace` | 8 | NECKLACE |
| 6 | `equip_amulet` | 6 | AMULET |
| 7 | `equip_boots` | 4 | FOOT |
| 8 | `equip_belt` | 2 | BELT |
| 9 | `equip_helm` | 0 | HEAD |
| 10 | `equip_cuff` | 5 | CUFF |
| 11 | `equip_pendant` | 9 | PENDANT |
| 12 | `equip_horse` | 10 | HORSE |
| 13 | `equip_mask` | 11 | MASK |
| 14 | `equip_book` | 12 | BOOK |
| 15 | `equip_zhen` | 13 | ZHEN |
| 16 | `equip_signet` | 14 | SIGNET |
| 17 | `equip_mantle` | 15 | MANTLE |
| 18 | `equip_chop` | 16 | CHOP |

`DetailType` đọc từ `s2c_syncitem` offset 19..20 — `Inventory` của bot đã lưu (`bot-runtime/gsitem/inventory.go:99`). **Không cần tra bảng setting nào**; ánh xạ này thuần từ số hiệu trên dây.

Cả 11 món của một bộ đều nằm trong `DetailType ∈ {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 14}` ⇒ 11 ô khác nhau, không đụng nhau.

---

## 2. Hàng rào server kiểm trước khi cho đổi chỗ

Ba tầng, theo thứ tự chạy.

### Tầng 1 — `KPlayerItem::c2sSwitchItem` (`kplayeritem.cpp:3307`)

| Kiểm | Hậu quả khi trượt |
|---|---|
| `m_bForbidMoveAndThrowItem` bật | `break` — **chỉ có gói 141, không có 126** |
| Món nguồn hoặc đích là `IsDupedItem()` | `break` — như trên |

### Tầng 2 — `KSwitchItem::Switch` (`$OLDSRC\gameworld\coregroup\framework\kswitchitem.cpp:108`)

| # | Kiểm | Ghi chú |
|---:|---|---|
| 1 | `eRoom ∈ [0, emROOM_NUM)`, `nX < GetWidth()`, `nY < GetHeight()` | Phòng `emROOM_EQUIP` rộng 17, cao 1 ⇒ **`byDropY` phải là 0** |
| 2 | Hai vị trí không được trùng nhau | |
| 3 | Không đang giao dịch | |
| 4 | Không được cả hai ô đều rỗng | Kéo từ ô rỗng ⇒ trượt |
| 5 | `ms_aabSwitchProc[left][right]` đã đăng ký | `EQUIP ↔ MAINBAG` **có** (`_REG_PROC_BAG(emROOM_EQUIP)`, `kswitchitem.cpp:94`) |
| 6 | Cả hai phòng có `GetCapability() > 0` | Túi mở rộng chưa gắn thì `capability = 0` |
| 7 | `CanUnequip()` — nếu một bên là EQUIP/EQUIPEX và bên kia có đồ | Chặn cởi đồ khi đang ở trạng thái cấm |
| 8 | `CheckEquip` cho phía EQUIP (tầng 3) | |
| 9 | `StackItem(nLeft, nRight)` gộp được ⇒ **trả FALSE** | Không áp dụng cho trang bị (không stack) |

### Tầng 3 — `KSwitchItem::CheckEquip` (`kswitchitem.cpp:209`)

```c
if (!CheckBase(rsPos, nPick, nDrop)) return FALSE;
if (nDrop > 0 && !m_rcPlayerItem.CanEquip(Item[nDrop], rsPos.nX)) return FALSE;
```

`nDrop` là món **sắp được đặt vào** ô trang bị. `CanEquip` (`kplayeritem.cpp:5398`):

```c
if (!KD_ISEQUIP(rcEquip.GetGenre())) return FALSE;   // genre phải trong [1..4]
if (!Fit(rcEquip, nEquipPos))        return FALSE;   // nEquipPos == g_anEquipPos[DetailType]
return !TestInvalid(rcEquip);
```

`KD_ISEQUIP(g)` = `g >= item_equip_general(1) && g <= item_equip_green(4)` (`kitemdatadef.h:30`). Đồ hỗ trợ có genre 2 (`item_equip_purple`), mật tịch genre 1 — cả hai qua.

`TestInvalid` (`kplayeritem.cpp:3789`):

```c
if (GetDurability() <= 0 || GetCount() <= 0) return TRUE;    // hỏng => coi như vô hiệu
for (j = 0; j < emITEM_COUNT_REQ; j++)
    if (!SatisfyRequire(m_aryReqAttrib[j].eRequire, m_aryReqAttrib[j].nValue)) return TRUE;
return FALSE;
```

---

## 3. Điều kiện mặc được

`SatisfyRequire` (`kplayeritem.cpp:1104`) — 5 loại điều kiện:

| Mã | Tên | So sánh |
|---:|---|---|
| 1 | `emEQUIP_REQ_ROUTE` | `GetRouteId() == nValue` |
| 5 | `emEQUIP_REQ_LEVEL` | `Npc[...].m_Level >= nValue` |
| 6 | `emEQUIP_REQ_FACTION` | `GetFactionId() == nValue` |
| 7 | `emEQUIP_REQ_SERIES` | `Npc[...].m_Series == nValue` |
| 8 | `emEQUIP_REQ_SEX` | `Npc[...].m_nSex == nValue` |

### Kết quả kiểm toàn bộ 964 món

Tra ngược mọi `me.AddItem` của cả hai túi vào `$GS\setting\item\001\equip\{general,purple,gold,green}\*.txt` (cột `ReqProp1..6Type/Value`, 8 761 dòng trang bị):

| Túi | Số dòng | Tập điều kiện gặp được |
|---|---:|---|
| Túi Tân Thủ `{18,1,351,1}` | 484 | `LEVEL ∈ [20, 50]`, `SEX ∈ {0, 1}` |
| Túi Quà Hỗ Trợ `{18,1,2082,1}` | 480 | `LEVEL ∈ [91, 100]`, `SEX ∈ {0, 1}` |

> **Không có món nào yêu cầu `FACTION`, `ROUTE` hay `SERIES`.**

Ba hệ quả:

1. **Bước mặc đồ độc lập với bước nhập môn.** Nhận nhầm bộ Cái Bang khi đang là Thiếu Lâm thì vẫn mặc được hết.
2. **Cấp độ là ràng buộc thật.** Nhân vật mới cấp 100 (`playerevent.lua:180`) qua sạch. Nhân vật cũ cấp thấp thì bộ 2082 mặc được từng phần — mỗi món một mốc cấp riêng.
3. **Giới tính phải khớp.** 6/10 món mỗi bộ có `SEX`. Chọn nhầm nhánh giới tính ⇒ nhận đồ không mặc được. Đọc `bySex` từ `s2c_synccurplayer` byte 34 bit 0–1 trước khi chọn.

Điều kiện từng món ở hai file CSV: cột `yeu_cau_mac`.

### `Series` không phải điều kiện

Cột `series_template` trong CSV là **ngũ hành của mẫu vật phẩm**, dùng cho cơ chế tương sinh kích hoạt thuộc tính ẩn — không phải điều kiện mặc. Ngoài ra `AddItem` truyền `nSeries = 1` cho **mọi** món của cả hai túi, đè lên giá trị mẫu (`AddItemByScript`, `$OLDSRC\gameworld\coregroup\api\kitemscript.cpp:777-785`). Bot không cần quan tâm.

---

## 4. Thuật toán cho bot

```
sau khi nhận đồ (11 gói s2c_syncitem tới):
  đọc bySex, m_Level từ trạng thái hiện tại
  với mỗi Item trong Inventory có Genre ∈ [1..4]:
      slot = g_anEquipPos[Item.Detail]
      nếu slot < 0: bỏ qua
      nếu Item.Room ∉ {2,5,6,7}: bỏ qua          -- phải đang ở ô túi
      gửi c2s_switchitem(Item.Room, Item.X, Item.Y, 0, slot, 0)
      đợi s2c_switchitem (126):
          bSuccess == 1  -> xong, Inventory sẽ được s2c_syncitem cập nhật
          bSuccess == 0  -> ghi log, KHÔNG thử lại cùng ô
      đợi s2c_switchitem_end (141) rồi mới gửi món kế
```

Bảy điểm phải làm đúng:

1. **Nối tiếp, không gửi song song.** Server trả `s2c_switchitem_end` cho từng lệnh; gửi chồng thì không ghép được gói trả về với lệnh nào.
2. **`byDropY` luôn 0.** Phòng trang bị rộng `emEQUIPPOS_NUM = 17`, **cao 1 ô** (`KD_ROOM_EQUIP_WIDTH/HEIGHT`, `$OLDSRC\gameworld\include\api\gamedatadef.h:171-172`). Khác 0 là trượt kiểm số 1 tầng 2. Túi chính là 5×8 = 40 ô (`:175-176`).
3. **Ô trang bị đã có đồ thì bị hoán đổi, không bị vứt.** `SwitchItem` là *đổi chỗ*: món cũ về đúng ô túi vừa trống. Không mất đồ, nhưng `Inventory` phải cập nhật cả hai ô — cứ đọc `s2c_syncitem` server gửi về là đủ.
4. **Đừng thử lại khi `bSuccess = 0`.** Nguyên nhân gần như luôn là `TestInvalid` (thiếu cấp / sai giới tính) — thử lại chỉ tốn packet. Ghi log kèm `Detail`/`Particular`/`Level` để tra ra điều kiện nào trượt.
5. **`Room` phải là ô túi.** Món vừa nhận nằm ở `emROOM_MAINBAG` hoặc túi mở rộng, tuỳ chỗ trống. Đọc từ `s2c_syncitem` chứ đừng đoán.
6. **Mật tịch (`Detail = 14`) mặc được như trang bị thường**, vào ô BOOK (12), điều kiện chỉ `LEVEL = 20`. Nó **không** được `.Bind(1)` — khác 10 món kia.
7. **Vũ khí là món khó nhất.** `LEVEL = 100` (bộ 2082) hoặc `LEVEL = 50` (bộ 351) — mốc cao nhất trong bộ. Mặc vũ khí sau cùng để một lần trượt không chặn 10 món còn lại.

### Nếu muốn giống người thật hơn

`SwitchItem` phát sinh `EVENT_ARRANGEITEM` + `EVENT_CHANGEEQUIP` phía server (`kplayeritem.cpp:3587-3588`) và ép nhân vật đứng dậy nếu đang ngồi (`:3603`). Rải các lệnh cách nhau vài trăm ms thay vì bắn 11 gói trong một tick.

---

## 5. Cởi đồ

Ngược lại: `byPickRoom = 0 (EQUIP)`, `byPickX = ô`, `byPickY = 0`; `byDropRoom = 2`, `byDropX/Y` = ô túi trống. Cùng gói, cùng hàng rào. Thêm kiểm số 7 tầng 2 (`CanUnequip()`).

**Không dùng `c2s_switchequip` (116)** — đó là đổi giữa hai bộ trang bị `EQUIP ↔ EQUIPEX`, có cooldown `KD_ITEM_SWITCH_TIMELIMIT` và trả thông báo hệ thống khi bấm sớm (`KPlayerItem::c2sSyncSwitchEquip`, `kplayeritem.cpp:3671`).
