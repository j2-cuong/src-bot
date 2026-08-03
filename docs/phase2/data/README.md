# Dữ liệu phase 2

Bốn file CSV **sinh tự động** từ dữ liệu của server đang chạy (`$GS`). Không có giá trị nào gõ tay.

```powershell
# từ thư mục src-bot
$env:PYTHONIOENCODING = "utf-8"
python docs/phase2/data/gen-data.py
```

Mặc định đọc `D:\Soucre\dev_kiemthe\Sever\Gameserver`; đổi bằng `--gs`. Chạy lại sau mỗi lần server đổi script hoặc setting rồi commit diff — **diff chính là danh sách thay đổi mà tài liệu phase 2 phải cập nhật theo**.

Kết quả mong đợi: `8761 dòng trang bị` / `24` / `100` / `480` / `484`.

---

## `mon-phai-he-phai.csv` — 24 dòng

12 phái × 2 hệ. Nguồn: `$GS\setting\faction\faction.xml` + `$GS\setting\fightskill\skill.txt`.

| Cột | Nghĩa |
|---|---|
| `faction_id` | 1–12, dùng cho `me.nFaction` và cho chỉ số menu nhập môn |
| `faction_name` | tên trong `faction.xml` (**có một khoảng trắng đầu chuỗi**) |
| `series` | ngũ hành của phái: 1 Kim, 2 Mộc, 3 Thuỷ, 4 Hoả, 5 Thổ |
| `sexlimit` | `-1` không giới hạn, `0` chỉ nam, `1` chỉ nữ |
| `route_id` | 1 hoặc 2 — giá trị gửi trong `c2s_fightskill_extend` |
| `route_name` | tên hệ trong `faction.xml` (**không trùng tên menu Túi Tân Thủ**) |
| `skill_dau_id` | skill đầu của hệ — dùng để chốt route |
| `skill_ReqLevel` / `skill_MaxLevel` | từ `skill.txt`; cả 24 hệ đều `10` / `20` |

## `npc-mon-phai.csv` — 100 dòng

Vị trí NPC môn phái. Nguồn: `$GS\setting\map\map_info\*\info.txt` + `maplist.txt`.

| Cột | Nghĩa |
|---|---|
| `vai_tro` | `zhangmenren` = Chưởng môn (cho nhập môn) · `jieyinren` = Đệ tử tiếp dẫn (chỉ truyền tống) |
| `npc_template_id` | khớp `wTemplateId` trong `KNPC_SYNC` offset 9..10 |
| `map_id` | `TemplateId` trong `maplist.txt` |
| `XPos_MPS`, `YPos_MPS` | toạ độ trong `info.txt`, đơn vị **MPS** |
| `cell_x`, `cell_y` | `MPS / 32` |

Phân bố: 12 `zhangmenren` (mỗi phái 1, trên bản đồ phái) + 88 `jieyinren` (11 phái × 8 Tân Thủ Thôn). **Thiên Vương không có `jieyinren`** — template 3501 khai báo trong Lua nhưng không được đặt ở bản đồ nào.

## `gear-tui-tan-thu-351.csv` — 484 dòng

Đồ hỗ trợ của **Túi Tân Thủ** `{18,1,351,1}`. Nguồn: `$GS\script\event\minievent\newplayergift.lua` (nhánh `trangbitanthu`), tên và điều kiện tra ngược từ `$GS\setting\item\001\equip\`.

44 nhóm × 11 món (10 trang bị + 1 mật tịch).

| Cột | Nghĩa |
|---|---|
| `ham_lua` | hàm lá trong `newplayergift.lua` |
| `menu_mon_phai`, `menu_he_phai` | **chuỗi hiển thị trong hộp thoại** — cái bot phải khớp |
| `sex` | `0` nam · `1` nữ · `ca-hai` (Thiếu Lâm, Nga My — không rẽ nhánh) |
| `AddItem_args` | tham số `me.AddItem` nguyên văn, phân tách bằng `\|` |
| `o_trang_bi` | ô trang bị suy từ `g_anEquipPos[DetailType]` — chính là `byDropX` |
| `yeu_cau_mac` | `ReqPropN` của mẫu vật phẩm |
| `series_template` | ngũ hành của **mẫu**; `AddItem` đè `nSeries = 1` nên không dùng được |
| `dong_lua` | số dòng trong `newplayergift.lua` |

> `menu_he_phai` **không** ánh xạ 1–1 sang `route_id`. Bảng ghép ở [../04-tui-tan-thu-do-ho-tro.md §4](../04-tui-tan-thu-do-ho-tro.md#4-đối-chiếu-tên-hệ-phái-menu--factionxml).

## `gear-tui-qua-ho-tro-2082.csv` — 480 dòng

Đồ hỗ trợ của **Túi Quà Hỗ Trợ** `{18,1,2082,1}`. Nguồn: `$GS\script\KiemThePhucHung\HoTroTanThu9x.lua`.

48 nhóm × 10 món, phủ đủ 12 phái × 2 hệ × 2 giới tính.

Khác file trên ở chỗ script này có **`nFaction` và `nRouteId` tường minh** trong điều kiện `if` — nên `faction_id`/`route_id` là dữ liệu thật, không phải ghép theo tên. `chu_thich_lua` là chú thích tiếng Việt của người viết script.

---

## Kiểm nhanh bằng lệnh

```powershell
# Điều kiện mặc — chỉ được thấy LEVEL và SEX, không được có FACTION/ROUTE/SERIES
python -c "import csv,io;print(sorted({r['yeu_cau_mac'] for r in csv.DictReader(io.open('docs/phase2/data/gear-tui-qua-ho-tro-2082.csv',encoding='utf-8'))}))"

# Phủ đủ 48 tổ hợp, mỗi tổ hợp 10 món
python -c "import csv,io,collections;c=collections.Counter((r['faction_id'],r['route_id'],r['sex']) for r in csv.DictReader(io.open('docs/phase2/data/gear-tui-qua-ho-tro-2082.csv',encoding='utf-8')));print(len(c),set(c.values()))"

# Không món nào tra không ra tên
python -c "import csv,io;print([r['AddItem_args'] for r in csv.DictReader(io.open('docs/phase2/data/gear-tui-tan-thu-351.csv',encoding='utf-8')) if r['ten_vat_pham'].startswith('KHONG-CO')])"
```

Kết quả đúng: chỉ có `LEVEL=…` và `SEX=…` · `48 {10}` · `[]`.
