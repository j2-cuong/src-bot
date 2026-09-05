# Agent.md — Luật core của dự án bot Kiếm Thế

Phiên bản: **2.0 — viết lại toàn bộ ngày 2026-09-05**. Bản luật cũ (AGENTS.md,
CLAUDE.md, CONTEXT.md, MEMORY.md) đã bị XÓA SẠCH theo quyết định thay đổi luật
core của vận hành. File này, cùng `claude.md`, `context.md`, `Lua.md`, là toàn
bộ tài liệu điều hành từ đây.

## 1. Đây là gì

Bot giả lập 100% thao tác client Kiếm Thế để vận hành dàn nhân vật (fleet tới
hàng trăm session), tham gia hoạt động (Tống Kim, Săn Boss, Bạch Hổ Đường), đi
train, tổ chức tộc/bang — với state lâu dài lưu MySQL chung cụm DB với server.

- Nguồn bot: `src-bot/bot-platform` (Go, module `kiemthe/bot-platform`)
- Điểm vào: `tools/loginprobe` (tiến trình fleet)
- Nguồn tham chiếu logic game client: `src-bot/old_src` (C++ client gốc)
- Server runtime + script Lua: `server/` (KHÔNG phải git repo)

## 2. Bảy luật core (thay thế toàn bộ luật cũ)

1. **Nguồn sự thật duy nhất là code + log + game thật.** Không suy diễn hành vi
   từ tên hàm hay từ tài liệu cũ. Mỗi khẳng định phải chứng minh bằng
   file:line, log, hoặc phép đo trong game.

2. **Giả lập 100% thao tác client.** Mọi packet/luồng phải đối chiếu với
   logic client gốc trong `old_src`. Trường hợp client không có hướng xử lý
   mới được tính đến việc sửa Lua server (`server/Gameserver/script`).

3. **Sửa Lua server chỉ comment + thêm, không bao giờ xóa logic.** Mọi chỗ sửa
   đánh dấu `[BOT_LUA_EDIT ngày]` kèm lý do, và BẮT BUỘC ghi vào `Lua.md` để
   còn điểm backup.

4. **State lâu dài nằm trong MySQL `wsjx_botstate`**, connection đọc từ
   `GS1servercfg.ini` (key `[WebjxDatabase]` — cùng port/user/pass với DB
   server). RAM chỉ là cache đọc nhanh. Mọi ghi đi qua persistence queue:
   không drop, retry khi MySQL lỗi, idempotent theo dedup key. App tắt bình
   thường phải flush queue trước khi đóng connection.

5. **Vòng đời state một lần: PENDING → ACK → COMPLETED.** Trước khi gửi hành
   động không được lặp, ghi hàng rào PENDING (đồng bộ). Server ACK rồi mới
   COMPLETED. Crash giữa chừng: lần chạy sau đối soát bằng bằng chứng hồ sơ
   từ game server — TUYỆT ĐỐI không tự chạy lại từ đầu.

6. **Luồng (flows) tách rời, gắn theo hoạt động, được phép multiple.** Aura,
   PT+FollowLeader, Giải tán PT, Quét đối thủ, PK Team, PK đơn, Tự vệ, Buff
   có thời hạn — mỗi luồng một hợp đồng rõ (xem `context.md` §5). Tách các
   logic ĐÃ ỔN ĐỊNH (aura, tự vệ, buff thời hạn) phải giữ nguyên logic bên
   trong — chỉ bọc lại thành danh sách gắn theo sự kiện.

7. **PK là làn chạy trước mỗi nhịp, không điều kiện.** Làn chiến đấu
   (`TaskScheduler.RunCombatLane`) chạy TRƯỚC mọi việc vặt — đây là bài học
   đã chứng minh, không được phá khi refactor. Quét thấy đối thủ trong phạm vi
   phải đánh NGAY không delay; đánh 5 lần không mất máu thì chuyển mục tiêu
   (witness ở `phase6_no_effect.go`).

## 3. Trình tự kiểm tra khi một nhân vật online (bất biến, không đảo)

1. **State vĩnh viễn** (`state_permanent`): thiếu gì làm cái đó. Hồ sơ info
   login đã có sẵn bằng chứng (nhập môn, đồ tân thủ, ngũ hành ấn…).
2. **Tộc**: tộc trưởng chưa có tộc → lập; xong update DB bảng `tong` (nếu có
   cấu hình bang) rồi bảng `kin`. Thành viên chưa có tên trong tộc → xin vào
   (kèm hảo hữu); vào rồi thì update DB.
3. **Bang**: chỉ tộc trưởng check (vào bang / bổ nhiệm).
4. **Dữ liệu NGÀY** (`state_daily`): quyết định state nào kích hoạt hôm nay.
   Chế đồ / đổi hồn thạch / du long / chúc phúc / mua lại / mốc nạp — chỉ
   update DB SAU KHI hoàn thành.
5. **Dữ liệu GIỜ** (`state_hourly`): chu kỳ 3 tiếng kể từ lần ghi đầu trong
   ngày; KHÔNG check trong thời gian sự kiện.

**Chuỗi theo giờ bất biến (mục 16, chốt 2026-09-05):**

```
ĐI DU LONG XONG  →  CHECK HÀNH TRANG  →  CƯỜNG HÓA
```

- Check hành trang chỉ chạy sau khi Du Long của ngày XONG; cường hóa KHÔNG
  được bắt đầu trước khi Du Long xong và KHÔNG được chạy trước một lượt check
  hành trang còn hạn (3 tiếng). Không đảo. Cổng ở `botbehavior/hourly_chain.go`
  (`Bot.hourlyChainBlocked`), gắn tại `observeHourly` (check hành trang) và
  `tryStartForge` (cường hóa). Đây là rào chống đúng lỗi "hành trang bị spam →
  CPU tăng vọt" từng xảy ra.
- Lượt cường hóa ĐANG DỞ không bị đá giữa chừng (một món đã đập là làm cho
  xong); Du Long bị từ chối lì quá 8 giờ/ngày thì chuỗi mở có log lớn
  (`HOURLY_CHAIN_YOULONG_WAIT_TIMEOUT`) để điều tra.

## 4. Dữ liệu lưu gì, lưu ở đâu

| Loại | Bảng | Ghi khi nào |
|---|---|---|
| Config một lần | `bot_config` | import lịch, fingerprint |
| Tộc (vĩnh viễn) | `kin`, `kin_member`, `kin_friend` | lập tộc, vào tộc, hảo hữu, bổ nhiệm |
| Bang (vĩnh viễn) | `tong`, `tong_kin` | lập bang, tộc vào bang, bổ nhiệm |
| State một lần | `state_permanent` | server ACK bước tương ứng |
| Theo tháng | `state_monthly` | mua trận pháp/phi phong, ngọc trúc mai hoa (30 ngày) |
| Theo ngày | `state_daily` | SAU khi hoàn thành việc trong ngày |
| Theo giờ | `state_hourly` | cường hóa, sửa đồ, tẩy pk, check hành trang, level |
| Nhật ký op | `pending_op` | hàng rào PENDING/COMPLETED của queue |
| Lịch sự kiện | `activity_schedule` | import từ activity-schedule.json + cột luật di chuyển |

DB tự tạo (`CREATE DATABASE/TABLE IF NOT EXISTS`) lúc khởi động. Nhân vật bị
client xóa sẽ được dọn state bằng đối soát với `wsjx_nameserver` (shard 0,
lúc start). Xem `context.md` §3.

## 5. Biến môi trường triển khai

| Khoá | Ý nghĩa |
|---|---|
| `BOT_GS_INI` | **Đường dẫn GS1servercfg.ini** — nguồn connection MySQL state (`[WebjxDatabase]`). Thiếu thì bot tự quét thư mục Gameserver. |
| `BOT_DB_*` | DB đăng ký account (cơ chế cũ, giữ nguyên). |
| `BOT_GAMESERVER_DIR` | Thư mục Gameserver (nơi nhận lệnh Lua). |
| Còn lại | Xem `loginprobe.env.example` — chỉ các khoá trong allowlist `main.go` mới có hiệu lực. |

## 6. Trước khi kết thúc mọi thay đổi code

```
gofmt -w <file vừa sửa>
go build ./...
go vet ./...
go test ./bot-runtime/gamestate/ ./bot-runtime/gsactivity/   (và các package chạm tới)
```

Build được chạy trong phiên làm việc của agent (không cấm); quy tắc "đang test
in game thì không build" nằm ở `claude.md` §2 — ai sửa code tự chịu trách nhiệm
hỏi vận hành trước khi build lên máy đang chạy.
