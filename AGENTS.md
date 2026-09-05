# AGENTS.md — Quy tắc làm việc cho AI agent trong repo này

Cập nhật 2026-09-05. Luật core nằm ở `Agent.md`; bản đồ kỹ thuật nằm ở
`context.md`; log sửa Lua nằm ở `Lua.md`. File này là QUY TẮC CÁCH LÀM.

## 1. Đọc trước khi sửa

- Sửa hành vi nhân vật / luồng sự kiện → đọc `context.md` §2 (vòng Tick) và
  §5 (flows) trước.
- Sửa state / tiến độ → đọc `context.md` §3 (gamestate + persistence queue).
  ĐỪNG giữ state quan trọng chỉ trong RAM nữa.
- Sửa server Lua → bắt buộc đọc `Lua.md` trước để biết đã sửa những gì và
  porque; xong phải cập nhật `Lua.md`.

## 2. Ràng buộc vận hành đã chốt (giữ lại từ quy trình cũ)

1. **Không build/bật tiến trình khi vận hành đang test in game** và đã nói rõ
   "chỉ sửa code". Việc build để kiểm chứng biên dịch trong phiên agent thì
   được phép và nên làm (`go build ./...`).
2. **Không tạo file `test.go` rác** trong cây source. Test viết đúng chuẩn
   `*_test.go` bên trong package nó kiểm tra.
3. Worktree có thể dirty — **tuyệt đối không reset/revert** thay đổi đang có.
   Thư mục `server/` không phải git repo: sửa Lua/PowerShell ở đó phải lưu
   thủ công và đóng gói qua build script.
4. Mật khẩu/credential không bao giờ in vào log (một dòng log lộ mật khẩu DB
   là sự cố).

## 3. Phong cách code

- Comment bằng tiếng Việt, viết cho người đọc tiếp theo, giải thích TẠI SAO
  chứ không phải LÀM GÌ. Mỗi thay đổi có ý đánh dấu: `[FIX_* yyyy-mm-dd]`,
  `[GAMESTATE yyyy-mm-dd]`, `[FLOW_* yyyy-mm-dd]`, `[BOT_LUA_EDIT yyyy-mm-dd]`.
- Log event: tên in hoa snake case, thêm cột vào dòng log ĐÃ CÓ thay vì tạo
  dòng mới; log định kỳ phải tiết chế (một dòng/phút hoặc theo thay đổi).
  Một dòng log × 300 bot = lụt.
- Mọi API state DB phải idempotent (upsert theo dedup key). Retry không được
  sinh dữ liệu trùng.
- Không viết lại logic đã ổn định khi "tách luồng" — bọc lại, giữ nguyên ruột
  (aura, tự vệ, buff thời hạn là ba cái đang ngon).

## 4. Checklist kết thúc task

1. `gofmt -w` các file đã sửa.
2. `go build ./...` sạch.
3. `go vet ./...` sạch.
4. `go test` các package chạm tới.
5. Nếu sửa Lua server → cập nhật `Lua.md` (file, nội dung, mục đích).
6. Nếu thêm config/env mới → cập nhật allowlist `tools/loginprobe/main.go`
   và `build/loginprobe.env.example`, ghi vào `context.md` §6.
7. Báo cáo: đã làm gì, chưa làm gì, cái gì còn bỏ ngỏ — trung thực, không
   nói "xong" cho thứ chưa chạy được trong game.

## 5. Khi nghi ngờ

- Nghi ngờ về packet/luồng client → tra `old_src` trước, hỏi sau.
- Nghi ngờ về server (NPC, nhiệm vụ, Lua) → tra `server/Gameserver/script`.
- Nghi ngờ về state nên lưu kiểu gì → mặc định nghiêng về DB + idempotent,
  và note vào `context.md` §7 (các mục còn bỏ ngỏ) để vận hành chốt sau.
