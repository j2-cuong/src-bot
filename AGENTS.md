# AGENTS.md

Repo: bot thương mại giả lập client **Kiếm Thế (JX1)**, ~300 nhân vật trong một
tiến trình Go.

## Đọc theo đúng thứ tự này trước khi làm bất cứ việc gì

1. **[CLAUDE.md](CLAUDE.md)** — luật làm việc. Bắt buộc, không được bỏ qua.
2. **[CONTEXT.md](CONTEXT.md)** — bản đồ thư mục, kiến trúc bot, cấu trúc log.
3. **[MEMORY.md](MEMORY.md)** — tri thức engine đã kiểm chứng (hàm, số dòng,
   hằng số). Tra ở đây **trước** khi đi grep lại `old_src`.

Toàn bộ nội dung của `CLAUDE.md` áp dụng cho mọi agent, không riêng Claude Code.

---

## Năm luật rút gọn (bản đầy đủ trong CLAUDE.md)

1. **Engine trước, log sau.** `old_src/` trả lời "tại sao"; log chỉ trả lời "cái
   gì". Mọi trích dẫn engine phải có `file:dòng`.
2. **Không vá đè, không override, không code chết, không `*_test.go`.** Sửa
   thẳng logic gốc, kèm nhãn `[FIX_<TÊN> YYYY-MM-DD]` và bằng chứng.
3. **Lua là phương án cuối.** GS chạy Lua trong luồng chính 18 FPS đơn luồng.
   Ngoại lệ: tránh spam NPC, và những trạng thái engine không có C2S
   (`SetFightState`).
4. **Nhân mọi thứ với 300.** Một gói mỗi giây cho một bot là 300 gói/giây cho
   hạm đội. Mọi đường gửi phải có nhịp rải, nhịp lùi, dedup và trần.
5. **Không chắc thì hỏi owner**, kèm gợi ý cụ thể để owner quyết.

---

## Lệnh hay dùng

```bash
# Build (yêu cầu duy nhất — không có test)
cd D:/Soucre/dev_kiemthe/src-bot/bot-platform && go build ./... && go vet ./...

# Đếm sự kiện trên toàn bộ log (grep -P KHÔNG chạy — lỗi locale)
cd D:/Soucre/dev_kiemthe/src-bot/build/bot-platform-diagnostic/logs
awk '{print $2}' *.log | sort | uniq -c | sort -rn | head -40

# Histogram một trường
grep -h "PK_IDLE_NO_TARGET" *.log | grep -o 'block_reason=[^ ]*' | sort | uniq -c | sort -rn

# Dòng thời gian của một nhân vật
grep -h "char_id=<12 hex>" *.log | cut -c1-240
```

---

## Ranh giới

- `old_src/`, `gamedata/`: **chỉ đọc**.
- `server/**/*.lua`: sửa được, nhưng phải liệt kê trong báo cáo kèm **cách khôi
  phục từng dòng**, và thêm file mới vào manifest `build\build-loginprobe.bat`
  (4 vị trí).
- `GS.exe` và mọi binary server: **không sửa được** (Enigma Protector).
- Không commit/push khi owner chưa yêu cầu.

---

## Giao việc

Owner **không đọc Markdown dài**. Kết thúc mỗi lượt:

1. Báo cáo chi tiết → `D:\Soucre\dev_kiemthe\analyze\BAO-CAO-<chủ đề>-<ngày>.md`
2. Một **trang HTML tĩnh** tóm tắt → publish thành Artifact, gửi link.
3. Cập nhật `MEMORY.md` nếu kiểm chứng được tri thức engine mới.
