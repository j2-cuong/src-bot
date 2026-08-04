# Phase 4 — Chịu tải 300 bot: đứt gãy logic, quá tải GC/GS, và refactor

Phase này **không thêm tính năng game**. Nó trả lời đúng ba câu hỏi:

1. Code hiện tại có chỗ nào **đứt gãy logic** — tức là chạy được ở 10–20 bot nhưng sai ở 300?
2. Gọi **300 bot** thì **GameCenter** và **GameServer** có quá tải không, quá tải ở đâu, ở con số nào?
3. Sửa thế nào, và cấu trúc code phải đổi ra sao để lần sau không lặp lại?

| Tài liệu | Nội dung |
|---|---|
| [01-kiem-tra-du-an.md](01-kiem-tra-du-an.md) | Kiểm tra hiện trạng: build, invariant nào đang giữ được, bản đồ các đường nóng |
| [02-diem-dut-gay-logic.md](02-diem-dut-gay-logic.md) | **15 điểm đứt gãy**, mỗi điểm kèm file:dòng, cơ chế hỏng, ngưỡng bắt đầu hỏng |
| [03-tai-300-bot.md](03-tai-300-bot.md) | **Phân tích tải 300 bot**: mô hình chi phí GS/GC lấy từ `old_src`, số liệu tính ra, kết luận |
| [04-phuong-an-khac-phuc.md](04-phuong-an-khac-phuc.md) | Khắc phục theo thứ tự P0/P1/P2, kèm chỗ sửa cụ thể |
| [05-phuong-an-refactor.md](05-phuong-an-refactor.md) | Refactor: 6 thay đổi cấu trúc, thứ tự làm, ranh giới package mới |
| [06-do-luong-va-kiem-thu.md](06-do-luong-va-kiem-thu.md) | Đo trước/sau: chỉ số nào, lấy ở đâu, ngưỡng nào là đạt |

## Kết luận ngắn

**Có quá tải, nhưng không phải ở chỗ thường bị nghi.** Băng thông và số gói tin **không** phải nút thắt. Ba thứ mới là:

| # | Nút thắt | Nằm ở | Ngưỡng bắt đầu hỏng |
|---|---|---|---|
| 1 | **Đói gói đồng bộ vị trí** — `KRegion::Activate` chỉ cấp 1 `NormalSync` cho mỗi 2 khung hình trên mỗi region, nên chu kỳ cập nhật vị trí của MỘT đối tượng là `2N/18` giây với N là số đối tượng trong region | GameServer, và kéo theo logic `Mover` của bot | **N ≈ 40** đối tượng/region (chu kỳ 4,4 s = đúng bằng cửa sổ phát hiện kẹt của bot) |
| 2 | **Gói bot tự hỏi thêm** — `c2s_requestnpc` tối đa 4 gói/giây/bot, không có ngân sách chung cho cả đàn | GameServer | **≈ 80 bot** (bắt đầu vượt lưu lượng lệnh di chuyển của cả đàn) |
| 3 | **`grants.tsv` / `grants_done.tsv` không bao giờ bị cắt lúc chạy**, mà script Lua đọc lại TOÀN BỘ hai file đó mỗi 3 giây trên luồng chính GameServer | GameServer, luồng Lua 18 FPS | tăng theo **số bot × thời gian chạy**, không có trần |

Cộng thêm ba nút thắt nằm **trong chính tiến trình bot** (không phải server): bộ lọc console dùng `os.Pipe` có thể **treo toàn đàn**, `mapdata.Library` dùng một mutex toàn cục cho mọi lần tìm đường, và A\* chạy thẳng trên goroutine của phiên với ngân sách 60 000 ô.

**GameCenter** không quá tải ở phần đăng nhập (nhịp hiện tại là 2 phiên/giây, an toàn). Nó chỉ quá tải khi bật `BOT_ORGANIZATION=1`: phần hảo hữu sinh **~100 giao dịch quan hệ/giây liên tục trong ~6 phút** cho 300 bot.

## Phương pháp

Mọi con số về phía server đều đọc từ `old_src` và script Lua đang triển khai, theo đúng nguyên tắc ở [../protocol.md §1](../protocol.md#1-old_src-là-tham-khảo-không-phải-chân-lý). Không mở Ghidra: phần này nói về **tần suất và số lượng**, không phải về bố cục byte, nên `old_src` là nguồn đủ.

Nguồn đã đọc lại trực tiếp:

| Khẳng định | Nguồn |
|---|---|
| Nhịp NormalSync theo region | `$OLDSRC\gameworld\coregroup\framework\kregion.cpp:517-536` (`KRegion::Activate`) |
| 18 khung hình/giây | `$OLDSRC\gameworld\coregroup\extension\antibot\antibotsigncode.cpp:26` (`_GAMEWORLD_FRAME = 18`) |
| Region 512×1024 MPS | `$OLDSRC\gameworld\coregroup\include\kregion.h:16-17` + `defLOGIC_CELL_WIDTH = 32` |
| Trần 100 người nhận cho broadcast di chuyển | `$OLDSRC\gameworld\coregroup\include\knpcdef.h:18` (`MAX_BROADCAST_COUNT 100`), dùng ở `knpc.cpp:3238` |
| NormalSync KHÔNG bị trần đó | `knpc.cpp:5556-5558` truyền `MAX_PLAYER` |
| NormalSync gửi thẳng cho đồng đội cùng SubWorld bất kể khoảng cách | `knpc.cpp:5518-5555` |
| `s2c_npcrun` không có nhánh gửi cho đồng đội | `knpc.cpp:3232-3238` |
| Đánh thức 9 region | `kregion.cpp:1384-1457` (`AddNearbyPlayer` → `AddActiveRegion`) |
| Lua quét file mỗi 3 giây | `$BOT\build\bot-platform\Sever\Gameserver\script\botai\bot_item_grant.lua:44,84,171-188` |

## Trạng thái

**Chưa sửa gì.** Toàn bộ phase này là phân tích + kế hoạch. `go build ./...` và `go vet ./...` đều sạch trên cây hiện tại (đã chạy lại khi viết tài liệu này).

Việc phải làm trước lần chạy 300 bot đầu tiên nằm ở [04 §1 (P0)](04-phuong-an-khac-phuc.md#1-p0--phải-làm-trước-khi-gọi-300-bot).
