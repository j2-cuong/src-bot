# Phase 2 — Gia nhập môn phái, nhận đồ hỗ trợ, mặc trang bị

Tài liệu cho ba chức năng mới của bot:

1. **Gia nhập môn phái** (chọn 1 trong 12 phái).
2. **Chọn hệ phái** (route) — bắt buộc, vì nếu không có route thì Túi Quà Hỗ Trợ từ chối mở.
3. **Mở Túi Tân Thủ để nhận đồ hỗ trợ theo môn phái, rồi mặc lên người.**

| Tài liệu | Nội dung |
|---|---|
| [01-luong-tong-quan.md](01-luong-tong-quan.md) | Máy trạng thái đầy đủ từ lúc vào game tới lúc mặc xong đồ |
| [02-payload-protocol.md](02-payload-protocol.md) | Bố cục byte từng gói, suy ra từ `old_src`, kèm dòng nguồn |
| [03-gia-nhap-mon-phai.md](03-gia-nhap-mon-phai.md) | Cây hội thoại nhập môn + chọn hệ phái, mọi điều kiện phía server |
| [04-tui-tan-thu-do-ho-tro.md](04-tui-tan-thu-do-ho-tro.md) | Hai loại túi, cây hội thoại, bảng đồ theo phái |
| [05-mac-trang-bi.md](05-mac-trang-bi.md) | Ô trang bị, quy tắc đổi chỗ, điều kiện mặc |
| [06-kiem-chung-va-ghidra.md](06-kiem-chung-va-ghidra.md) | Cái gì đã chắc, cái gì chưa, và khi nào mới mở Ghidra |
| [07-hien-thuc-trong-bot.md](07-hien-thuc-trong-bot.md) | **Code đã viết** — chạy khi nào, cấu hình ở đâu, đọc log thế nào |
| [data/](data/) | 4 file CSV sinh tự động từ dữ liệu server thật |

**Trạng thái**: tài liệu 01–06 đã verify xong; code đã viết và có test, **chưa chạy thử với server thật**. Chạy khi nào và bật ra sao: [07](07-hien-thuc-trong-bot.md).

Đường dẫn viết tắt (`$GS`, `$OLDSRC`, `$BOT`) theo [../paths.md](../paths.md). Quy ước protocol chung theo [../protocol.md](../protocol.md).

---

## Kết quả kiểm chứng — tóm tắt

Tài liệu này **không đoán**. Mỗi khẳng định đều trỏ về một trong ba nguồn:

| Nguồn | Ký hiệu trong tài liệu | Mức tin cậy |
|---|---|---|
| Lua + setting của server đang chạy (`$GS`) | `$GS\...:dòng` | **Chân lý** — đây chính là code đang chạy |
| Source game gốc (`$OLDSRC`) | `$OLDSRC\...:dòng` | Tham khảo — đúng cho 15/15 điểm đã đối chiếu, nhưng là bản cũ |
| Đã chạy thật với server | ghi rõ "đã chạy thật" | Chân lý |

**Ghidra chưa được dùng, và chưa cần dùng.** Toàn bộ payload dựng được từ `old_src`; điều kiện dừng để mở Ghidra ghi ở [06](06-kiem-chung-va-ghidra.md).

## Bốn phát hiện quan trọng nhất

**1. Không cần đi tới NPC nào cả.** `newplayergift.lua:32` gắn thẳng mục *"Gia nhập môn phái (12 phái)"* vào hộp thoại của **Túi Tân Thủ**, gọi đúng `Npc.tbMenPaiNpc:FactionDialog` mà Chưởng môn dùng. Bot mở túi trong túi đồ là nhập môn được, không cần `c2s_dialognpc`, không cần đi bộ, không cần đứng cạnh NPC. Chi tiết: [03 §2](03-gia-nhap-mon-phai.md#2-đường-nhanh-qua-túi-tân-thủ-không-cần-npc).

**2. Đồ hỗ trợ KHÔNG yêu cầu môn phái để mặc.** Kiểm 964 dòng `AddItem` của cả hai túi: điều kiện mặc duy nhất là **cấp độ** và **giới tính** (`emEQUIP_REQ_LEVEL`, `emEQUIP_REQ_SEX`). Không món nào có `emEQUIP_REQ_FACTION` hay `emEQUIP_REQ_ROUTE`. Nghĩa là bước mặc đồ không phụ thuộc bước nhập môn — nhưng bước **nhận** đồ thì có. Chi tiết: [05 §3](05-mac-trang-bi.md#3-điều-kiện-mặc-được).

**3. Hai túi khác nhau, đừng nhầm.**

| | Túi Tân Thủ | Túi Quà Hỗ Trợ |
|---|---|---|
| Template | `{18, 1, 351, 1}` | `{18, 1, 2082, 1}` |
| `ClassName` | `newplayergift` | `tuiquahotrotanthu9x` |
| Script | `$GS\script\event\minievent\newplayergift.lua` | `$GS\script\KiemThePhucHung\HoTroTanThu9x.lua` |
| Nhân vật mới có sẵn? | **Có** (`playerevent.lua:173`) | **Không** — dòng cấp bị comment (`playerevent.lua:184`) |
| Đòi đã nhập môn? | Không | **Có** — chặn cả `nFaction == 0` lẫn `nRouteId == 0` |
| Bộ đồ | 10 trang bị (yêu cầu cấp 41–50) + 1 mật tịch (cấp 20) | 10 trang bị (yêu cầu cấp 91–100) |
| Chống nhận lại | Task `(3022, 1)` | Xoá chính cái túi |

Bot dùng **Túi Tân Thủ** vì đó là thứ nhân vật thật sự có trong túi. Túi Quà Hỗ Trợ chỉ dùng được nếu ai đó cấp bằng tay.

> Cả ba việc chỉ chạy **một lần, ở phiên vừa tạo nhân vật**. Môn phái và hệ phái lấy từ bảng tạo nhân vật (`data_account/data.txt`), không phải cấu hình tiến trình. Chi tiết: [07 §1, §2](07-hien-thuc-trong-bot.md#1-chạy-khi-nào--chỉ-một-lần-ngay-sau-khi-tạo-nhân-vật).

**4. Route không chọn bằng hội thoại.** Không có NPC hay menu nào set `nRouteId`. Nó được set **lần đầu tiên tiêu một điểm kỹ năng** vào một skill thuộc route đó (`$OLDSRC\...\knpcskill.cpp:1259`). Bot phải gửi `c2s_fightskill_extend` subprotocol `emFIGHTSKILL_C2S_ADDSKILLPOINT`. Chi tiết: [03 §4](03-gia-nhap-mon-phai.md#4-chọn-hệ-phái-route).

## Protocol dùng tới

| ID | Tên | Chiều | Đã có trong bot? |
|---:|---|---|---|
| 89 | `c2s_playeruseitem` | → GS | Có (`gsitem.BuildUseItem`) |
| 95 | `c2s_playerselui` | → GS | Có (`gsitem.BuildSelectUI`) |
| 103 | `s2c_playeruiscript` | ← GS | Có (`gsitem.ParseUIScript`) |
| 140 | `s2c_useitem_result` | ← GS | Hằng số có, chưa xử lý |
| 85 | `c2s_switchitem` | → GS | **Chưa** — cần thêm |
| 126 | `s2c_switchitem` | ← GS | **Chưa** |
| 141 | `s2c_switchitem_end` | ← GS | **Chưa** |
| 182 | `c2s_fightskill_extend` | → GS | **Chưa** — cần thêm |
| 217 | `s2c_fightskill_extend` | ← GS | **Chưa** |
| 106 | `c2s_dialognpc` | → GS | **Chưa** — chỉ cần nếu bỏ đường nhanh |
| 68 | `s2c_synccurplayer` | ← GS | Bảng kích thước có, chưa giải mã trường |
| 124 | `s2c_playerfactiondata` | ← GS | **Chưa** — gói xác nhận nhập môn / chốt hệ phái |

Bố cục byte đầy đủ: [02-payload-protocol.md](02-payload-protocol.md).
