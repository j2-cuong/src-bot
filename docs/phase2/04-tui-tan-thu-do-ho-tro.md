# Túi Tân Thủ và đồ hỗ trợ theo môn phái

Hai vật phẩm khác nhau, tên gần giống nhau. **Bot dùng cái thứ nhất.**

| | Túi Tân Thủ | Túi Quà Hỗ Trợ |
|---|---|---|
| Template `{Genre, Detail, Particular, Level}` | `{18, 1, 351, 1}` | `{18, 1, 2082, 1}` |
| `ClassName` | `newplayergift` | `tuiquahotrotanthu9x` |
| Dòng trong `$GS\setting\item\001\other\scriptitem.txt` | 599 | 1807 |
| Script xử lý | `$GS\script\event\minievent\newplayergift.lua` | `$GS\script\KiemThePhucHung\HoTroTanThu9x.lua` |
| `BindType` | 1 | 4 |
| Nhân vật mới có sẵn | **Có** | **Không** |
| Bộ đồ | 10 trang bị cấp 41–50 + 1 mật tịch | 10 trang bị cấp 91–100 |
| Bảng dữ liệu | [data/gear-tui-tan-thu-351.csv](data/gear-tui-tan-thu-351.csv) (484 dòng) | [data/gear-tui-qua-ho-tro-2082.csv](data/gear-tui-qua-ho-tro-2082.csv) (480 dòng) |

> Script class nằm ngoài `script\item\class\` vẫn chạy: GameServer nạp **toàn bộ** `.lua` dưới `\script\` lúc khởi động — `LoadDir("\\script\\", NULL)` (`$OLDSRC\gameworld\coregroup\api\kscriptmgr.cpp:236`). `Item:GetClass(szClassName)` ở đầu mỗi file tự đăng ký vào `Item.tbClass`.

---

## 1. Nhân vật mới nhận được gì

`$GS\script\player\playerevent.lua:157` `PlayerEvent:OnFirstLogin()`:

| Dòng | Lệnh | Ý nghĩa |
|---:|---|---|
| 172 | `me.NewWorld(24, 1767, 3540)` | Sinh ra ở map 24 **Phượng Tường Phủ** (`city`), không phải Tân Thủ Thôn |
| **173** | `me.AddItem(18,1,351,1)` | **Túi Tân Thủ** — không `Bind` |
| 180 | `me.AddLevel(100-me.nLevel)` | **Nhảy thẳng lên cấp 100** |
| 182 | `me.AddStackItem(21,6,1,1,{bForceBind=1},3)` | 3 túi mở rộng 15 ô |
| 183 | `me.AddItem(1,12,33,4).Bind(1)` | Ngựa |
| **184** | `-- me.AddItem(18,1,2082,1).Bind(1)` | **Túi Quà Hỗ Trợ — đã bị comment** |
| 185 | `me.AddItem(18,1,235,1).Bind(1)` | |
| 186 | `me.AddItem(19,3,1,7).Bind(1)` | |

Hai hệ quả trực tiếp cho bot:

- **Cấp 100 sẵn.** Đủ mọi `emEQUIP_REQ_LEVEL` của bộ Túi Tân Thủ (tối đa 50) và gần đủ bộ 2082 (tối đa 100 — vừa khít).
- **Chỉ có Túi Tân Thủ trong túi.** Túi Quà Hỗ Trợ không tồn tại trừ khi GM cấp tay. Bot **không** được thiết kế quanh nó.

Toàn bộ khối này chỉ chạy **một lần**, chốt bằng task `(2122, 2)` (`playerevent.lua:174-187`). Nhân vật bot tạo trước khi dòng 173 tồn tại thì **không có túi** — phải kiểm `s2c_syncitem` chứ đừng giả định.

---

## 2. Túi Tân Thủ `{18,1,351,1}` — cây hội thoại

```
c2s_playeruseitem (89)  room=2 (MAINBAG), x, y
        |
        v
s2c_playeruiscript (103)  -- menu gốc, xem 03 §2 để biết vì sao chỉ số thay đổi
  ...
  [k] "Hỗ Trợ Tân Thủ"                      -> tbGift:TanThuKiemThe   (newplayergift.lua:50,131)
  ...
        |  c2s_playerselui  nSelectIndex = k-1
        v
s2c_playeruiscript (103)  -- 3 dòng, cố định
  [1] "Nhận thưởng thăng cấp"               -> MenuQuaThangCap
  [2] "Trang Bị 5x"                         -> trangbitanthu          (:140)
  [3] "Để ta suy nghĩ đã!"
        |  nSelectIndex = 1
        v
   tbGift:trangbitanthu()                                             (:479)
   - GetTask(3022,1) >= 1        -> "Bạn đã nhận trang bị rồi"   [DỪNG]
   - CountFreeBagCell() < 20     -> "Hành trang yêu cầu 20 ô trống"  [DỪNG]
   - tbInfo = GetPlayerInfoForLadderGC(me.szName)   <-- xem §5, rủi ro số 1
        |
        v
s2c_playeruiscript (103)  -- 12 dòng, DANH SÁCH KHÁC NHAU THEO GIỚI TÍNH
        |  nSelectIndex = vị trí phái - 1
        v
s2c_playeruiscript (103)  -- 3 dòng: hệ phái 1 / hệ phái 2 / "Hiện tại ta chưa muốn"
        |  nSelectIndex = 0 hoặc 1
        v
   Cấp 10 trang bị (Bind) + 1 mật tịch (KHÔNG Bind) + SetTask(3022,1,1)
   -> 11 gói s2c_syncitem (98)
```

### Menu chọn phái — hai danh sách khác nhau

`newplayergift.lua:494-531`. Câu hỏi có kèm giới tính, dùng để kiểm chéo:

**`nSex == 0` (nam)** — `"Bộ Trang Bị 5x (4%)… Giới tính: Nam. Xin mời bạn lựa chọn hệ phái"`

| # | Dòng | Hàm |
|---:|---|---|
| 1 | Thiếu Lâm | `tl` |
| 2 | Thiên Vương | `tv` |
| 3 | Đường Môn | `dm` |
| 4 | Ngũ Độc | `nd` |
| 5 | Minh Giáo | `mg` |
| 6 | Cái Bang | `cb` |
| 7 | Thiên Nhẫn | `tn` |
| 8 | Đoàn Thị | `dt` |
| 9 | Thúy Yên | `ty` |
| 10 | Võ Đang | `vd` |
| 11 | Côn Lôn | `cl` |
| 12 | Hiện tại ta chưa muốn | — |

**`nSex == 1` (nữ)** — cùng cấu trúc, **`Thiếu Lâm` bị thay bằng `Nga My` và đứng ở vị trí 8**:

| # | Dòng | Hàm |
|---:|---|---|
| 1 | Thiên Vương | `tv` |
| 2 | Đường Môn | `dm` |
| 3 | Ngũ Độc | `nd` |
| 4 | Minh Giáo | `mg` |
| 5 | Cái Bang | `cb` |
| 6 | Thiên Nhẫn | `tn` |
| 7 | Đoàn Thị | `dt` |
| 8 | **Nga My** | `nm` |
| 9 | Thúy Yên | `ty` |
| 10 | Võ Đang | `vd` |
| 11 | Côn Lôn | `cl` |
| 12 | Hiện tại ta chưa muốn | — |

Danh sách khớp `sexlimit` trong `faction.xml`: Thiếu Lâm `0` (chỉ nam), Nga My `1` (chỉ nữ).

> **Thứ tự này KHÔNG phải thứ tự `faction_id`.** Menu nhập môn ở [03 §2](03-gia-nhap-mon-phai.md#2-đường-nhanh-qua-túi-tân-thủ-không-cần-npc) đi theo id 1→12; menu này đi theo thứ tự tự viết. Hai menu khác nhau — khớp theo **tên**, không theo vị trí.

### Menu hệ phái — 12 hàm, mỗi hàm 3 dòng

`newplayergift.lua:533-653`, câu hỏi luôn là `"Chọn tiếp hệ phái"`:

| Phái | Dòng 1 | Dòng 2 | Dòng 3 |
|---|---|---|---|
| Thiếu Lâm (`tl`) | Thiếu Lâm Đao | Thiếu Lâm Bỗng | Hiện tại ta chưa muốn |
| Thiên Vương (`tv`) | Thiên Vương Thương | Thiên vương Chùy | ⟂ |
| Đường Môn (`dm`) | Đường Môn Tụ Tiễn | Đường Môn Hạm Tĩnh | ⟂ |
| Ngũ Độc (`nd`) | Ngũ Độc Đao | Ngũ Độc Chưởng | ⟂ |
| Minh Giáo (`mg`) | Minh Giáo Kiếm | Minh Giáo Chùy | ⟂ |
| Đoàn Thị (`dt`) | Đoàn Thị Kiếm | Đoàn Thị Chỉ | ⟂ |
| Nga My (`nm`) | Nga My Chưởng | Nga My Kiếm | ⟂ |
| Thúy Yên (`ty`) | Thúy Yên Đao | Thúy Yên Kiếm | ⟂ |
| Cái Bang (`cb`) | Cái Bang Rồng | Cái Bang Bỗng | ⟂ |
| Thiên Nhẫn (`tn`) | Ma Nhẫn | Chiến Nhẫn | ⟂ |
| Võ Đang (`vd`) | Võ Đang Khí | Võ Đang Kiếm | ⟂ |
| Côn Lôn (`cl`) | Côn Lôn Kiếm | Côn Lôn Đao | ⟂ |

> ⚠️ **Tên hệ phái ở đây không trùng tên trong `faction.xml`,** và **thứ tự cũng không phải thứ tự `route_id`**. Ví dụ `dm` cho "Tụ Tiễn" ở dòng 1 nhưng `faction.xml` ghi Tụ Tiễn là `route_id = 2`. Bảng đối chiếu ở §4.

### Nhận được gì — mẫu Thiên Vương Thương, nam

Sinh từ `newplayergift.lua:655-712`; tên và điều kiện tra ngược từ `$GS\setting\item\001\equip\`:

| `AddItem` | Ô | Tên | Điều kiện mặc | Series |
|---|---|---|---|---:|
| `2,5,155,5,1,4` | 8 NECKLACE | Ngũ Sắc Hạng Liên | LEVEL=48 | 5 |
| `2,11,305,5,1,4` | 9 PENDANT | Long Ngư Bội | LEVEL=44; SEX=0 | 2 |
| `2,4,155,5,1,4` | 7 RING | Phá Quân Giới | LEVEL=46 | 4 |
| `2,6,206,5,1,4` | 6 AMULET | Xuất Vân Phù | LEVEL=42 | 3 |
| `2,3,807,5,1,4` | 1 BODY | Tế Lân Giáp | LEVEL=47; SEX=0 | 5 |
| `2,8,405,5,1,4` | 2 BELT | Băng Trần Yêu Đái | LEVEL=45; SEX=0 | 4 |
| `2,7,407,5,1,4` | 4 FOOT | Thần Hành Ngoa | LEVEL=41; SEX=0 | 3 |
| `2,10,407,5,1,4` | 5 CUFF | Hắc Tê Hộ Uyển | LEVEL=43; SEX=0 | 2 |
| `2,9,825,5,1,4` | 0 HEAD | Phi Vân Thúc Đái | LEVEL=49; SEX=0 | 1 |
| `2,1,566,5,1,4` | 3 WEAPON | Kim Câu Thương | LEVEL=50 | 1 |
| `1,14,3,1` | 12 BOOK | Mật tịch Thương Thiên Vương (sơ) | LEVEL=20 | 0 |

Tham số `AddItem` theo `AddItemByScript` (`$OLDSRC\gameworld\coregroup\api\kitemscript.cpp:757`):

```
me.AddItem(nGenre, nDetailType, nParticularType, nLevel, nSeries, nEnhTimes, nLucky, tbGenInfo, tbRandomInfo, nVersion, uRandSeed, nBind, bIsTimeOut, bMsg2Player, nWay)
```

⇒ `2,9,825,5,1,4` = genre 2 (`EQUIP_PURPLE`), detail 9 (nón), particular 825, cấp 5, **ngũ hành 1 (Kim)**, **cường hoá 4 lần**.

> Chuỗi hiển thị ghi `"Cường hóa: + 0"` (`newplayergift.lua:495`) nhưng code truyền `nEnhTimes = 4`. Chuỗi sai, code đúng. Không ảnh hưởng bot.

10 trang bị được `.Bind(1)`; **mật tịch thì không**.

### Bốn cái bẫy trong `trangbitanthu`

1. **Task `(3022, 1)` là một lần duy nhất cho cả nhân vật.** Nhận Thiên Vương rồi thì không đổi được. Chọn sai là hết.
2. **Cần 20 ô trống** nhưng chỉ cấp 11 món. Kiểm ở `trangbitanthu:486` *và* lặp lại trong từng hàm lá.
3. **`tbGift:nmk()` (Nga My Kiếm) KHÔNG kiểm ô trống** (`newplayergift.lua:1339-1362`) — hàm duy nhất thiếu. Túi đầy thì `AddItem` trả nil, `item.Bind(1)` ném lỗi Lua, script dừng giữa chừng, mất một phần đồ nhưng task `3022` vẫn có thể đã set. Bot phải tự bảo đảm ≥20 ô trước khi vào.
4. **Không kiểm `me.nFaction`.** Chọn được bộ đồ của phái khác phái mình. Không sao cho việc mặc (§3 của [05](05-mac-trang-bi.md)) nhưng mất cơ hội duy nhất.

---

## 3. Túi Quà Hỗ Trợ `{18,1,2082,1}` — để tham khảo

`$GS\script\KiemThePhucHung\HoTroTanThu9x.lua`. Chỉ dùng được nếu ai đó cấp tay.

```
c2s_playeruseitem (89)
        v
s2c_playeruiscript (103)  -- 1 dòng duy nhất
  [1] "Nhận"    -> tbHoTro90:NhanHoTro9x    (:7, :13)
        |  nSelectIndex = 0
        v
   - CountFreeBagCell() < 20 -> "Phải Có 20 Ô Trống Trong Túi Hành Trang!"  [DỪNG]
   - me.nFaction  == 0      -> "Chưa gia nhập môn phái không thể mở"        [DỪNG]
   - me.nRouteId  == 0      -> "Chưa chọn hệ phái"                          [DỪNG]
   - tbInfo = GetPlayerInfoForLadderGC(me.szName)
   - 48 nhánh if (nSex, nFaction, nRouteId) -> 10 trang bị, đều .Bind(1)
   - Task:DelItem(me, {18,1,2082,1,0,0}, 1)     -- xoá túi, KHÔNG ĐIỀU KIỆN
```

Khác Túi Tân Thủ ở ba điểm:

- **Bắt buộc đã nhập môn VÀ đã chọn hệ phái.** Đây là chỗ duy nhất trong phase 2 mà `nRouteId` là bắt buộc cứng.
- Chọn theo `me.nFaction` / `me.nRouteId` thật, **không hỏi**. Nhận đúng đồ của phái mình.
- Đồ cấp 91–100, cường hoá **12**, không có mật tịch.

Đã kiểm đủ **48/48 tổ hợp (phái × hệ × giới tính), mỗi tổ hợp đúng 10 món** — không có lỗ hổng khiến `Task:DelItem` xoá túi mà chẳng cấp gì. (Có cả nhánh Thiếu Lâm nữ và Nga My nam, tuy `sexlimit` không cho tồn tại.)

Mẫu Thiên Vương Thương, nam (`HoTroTanThu9x.lua:28-49`):

| `AddItem` | Ô | Tên | Điều kiện mặc | Series |
|---|---|---|---|---:|
| `2,9,810,10,1,12` | 0 HEAD | Yểm Nhật Khôi | LEVEL=99; SEX=0 | 1 |
| `2,3,812,10,1,12` | 1 BODY | Kính Hoa Khải | LEVEL=97; SEX=0 | 5 |
| `2,8,410,10,1,12` | 2 BELT | Võ Hầu Thúc Đái | LEVEL=95; SEX=0 | 4 |
| `2,10,312,10,1,12` | 5 CUFF | Thiên Tàm Hộ Uyển | LEVEL=93; SEX=0 | 2 |
| `2,7,412,10,1,12` | 4 FOOT | Thiên Tàm Ngoa | LEVEL=91; SEX=0 | 3 |
| `2,5,316,10,1,12` | 8 NECKLACE | Triều Lộ Liên | LEVEL=98 | 5 |
| `2,4,210,10,1,12` | 7 RING | Ứng Long Giới | LEVEL=96 | 4 |
| `2,11,410,10,1,12` | 9 PENDANT | Bắc Minh Bội | LEVEL=94; SEX=0 | 2 |
| `2,6,211,10,1,12` | 6 AMULET | Tiên Duyên Phù | LEVEL=92 | 3 |
| `2,1,751,10,1,12` | 3 WEAPON | Phá Thiên Kích | **LEVEL=100** | 1 |

Vũ khí đòi **đúng cấp 100** — nhân vật mới vừa đủ.

---

## 4. Đối chiếu tên hệ phái: menu ↔ `faction.xml`

Menu của Túi Tân Thủ dùng tên tự đặt. `faction.xml` (và `nRouteId` thật) dùng tên khác. Bảng dưới ghép hai bên **theo tên vũ khí / lối đánh**, không phải theo code — code của `newplayergift` **không hề đụng tới `nRouteId`**.

| Menu Túi Tân Thủ | Hàm | Phái (id) | `faction.xml` route | `route_id` |
|---|---|---:|---|---:|
| Thiếu Lâm Đao | `tld` | 1 | Đao Thiếu | 1 |
| Thiếu Lâm Bỗng | `tlb` | 1 | Côn Thiếu | 2 |
| Thiên Vương Thương | `tvt` | 2 | Thương Thiên | 1 |
| Thiên vương Chùy | `tvc` | 2 | Chùy Thiên | 2 |
| Đường Môn Hạm Tĩnh | `dmht` | 3 | Hãm Tĩnh | 1 |
| Đường Môn Tụ Tiễn | `dmtt` | 3 | Tụ Tiễn | 2 |
| Ngũ Độc Đao | `ndd` | 4 | Đao Độc | 1 |
| Ngũ Độc Chưởng | `ndc` | 4 | Chưởng Độc | 2 |
| Nga My Chưởng | `nmc` | 5 | Chưởng Nga | 1 |
| Nga My Kiếm | `nmk` | 5 | Phụ Trợ | 2 |
| Thúy Yên Kiếm | `tyk` | 6 | Kiếm Thúy | 1 |
| Thúy Yên Đao | `tyd` | 6 | Đao Thúy | 2 |
| Cái Bang Rồng | `cbr` | 7 | Chưởng Cái | 1 |
| Cái Bang Bỗng | `cbb` | 7 | Côn Cái | 2 |
| Chiến Nhẫn | `tnt` | 8 | Chiến Nhẫn | 1 |
| Ma Nhẫn | `tnd` | 8 | Ma Nhẫn | 2 |
| Võ Đang Khí | `vdkhi` | 9 | Khí Võ | 1 |
| Võ Đang Kiếm | `vdkiem` | 9 | Kiếm Võ | 2 |
| Côn Lôn Đao | `cld` | 10 | Đao Côn | 1 |
| Côn Lôn Kiếm | `clk` | 10 | Kiếm Côn | 2 |
| Minh Giáo Chùy | `mgc` | 11 | Chùy Minh | 1 |
| Minh Giáo Kiếm | `mgk` | 11 | Kiếm Minh | 2 |
| Đoàn Thị Chỉ | `dtc` | 12 | Chỉ Đoàn | 1 |
| Đoàn Thị Kiếm | `dtk` | 12 | Khí Đoàn | 2 |

**Cách kiểm ghép này bằng code, không cần tin bảng**: `HoTroTanThu9x.lua` có `nFaction`/`nRouteId` **tường minh** trong điều kiện `if`, kèm chú thích tiếng Việt. Bốn dòng cuối bảng đối chiếu được xác nhận từ đó: `nFaction==12 and nRouteId==2` chú thích `"ĐTK"` (Đoàn Thị Kiếm), `nRouteId==1` chú thích `"ĐTC"` (Đoàn Thị Chỉ) — `HoTroTanThu9x.lua:470, 514`. Tương tự cho Minh Giáo (`:382` MGK route 2, `:426` MGC route 1) và Thiên Nhẫn (`:822` Ma Nhẫn route 2, `:866` Thiên Nhẫn Thương route 1).

Dùng bảng này để **chọn `nRouteId` cộng điểm kỹ năng** ([03 §4](03-gia-nhap-mon-phai.md#4-chọn-hệ-phái-route)) sao cho khớp bộ đồ đã nhận. Bộ đồ không đòi route để mặc, nhưng để nhân vật đánh được thì skill phải cùng loại vũ khí.

---

## 5. Rủi ro số 1: `GetPlayerInfoForLadderGC`

Cả `trangbitanthu` (`newplayergift.lua:493`) lẫn `NhanHoTro9x` (`HoTroTanThu9x.lua:27`) đều gọi:

```lua
local tbInfo = GetPlayerInfoForLadderGC(me.szName);
if tbInfo.nSex == 0 then ...
```

Trong `old_src`, hàm này **chỉ được định nghĩa ở GameCenter**, không ở GameServer — `$OLDSRC\gameworld\gc_core\kgc_scriptfuns.cpp:1063`, và không có bản đăng ký nào khác trong toàn bộ cây source.

Hai khả năng:

| | Nếu GS build 2023 **có** đăng ký hàm này | Nếu **không** |
|---|---|---|
| Hành vi | Chạy bình thường | `tbInfo` = nil ⇒ `tbInfo.nSex` ném lỗi Lua ⇒ script dừng |
| Triệu chứng quan sát được | Menu chọn phái hiện ra | **Bấm "Trang Bị 5x" xong không có gói `s2c_playeruiscript` nào về** |

Cách này cũng hỏng nếu GC mất kết nối, vì `g_pPlayerManager->GetPlayerIDByName` bên GC trả 0 ⇒ hàm trả nil.

**Cách kiểm — 30 giây, không cần Ghidra**: đăng nhập một nhân vật thật, mở Túi Tân Thủ → "Hỗ Trợ Tân Thủ" → "Trang Bị 5x". Menu 12 dòng hiện ra là xong chuyện. Không hiện thì phải xử lý và bot cũng không đi tiếp được.

> Lưu ý: `me.nSex` (dùng ở `Join2`, `menpainpc.lua:321`) là API GS bình thường, không có vấn đề này. Chỉ nhánh cấp đồ mới phụ thuộc GC.

**Bước nhập môn không đụng `GetPlayerInfoForLadderGC`** — nên kể cả khi rủi ro này thành hiện thực, phần 1 và 2 của phase 2 vẫn chạy, chỉ phần 3 (nhận đồ) là kẹt.
