# CLAUDE.md — Luật làm việc trên repo bot Kiếm Thế

> File này là **bắt buộc**. Đọc hết trước khi sửa một dòng code.
> Bản đồ mã nguồn và dữ liệu: [CONTEXT.md](CONTEXT.md).
> Tri thức engine đã kiểm chứng (hàm, dòng, hằng số): [MEMORY.md](MEMORY.md).
> Bản cho agent không phải Claude Code: [AGENTS.md](AGENTS.md).

---

## 0. Một câu tóm tắt

Đây là **bot thương mại** giả lập client Kiếm Thế cho ~300 nhân vật chạy trong
một tiến trình. Mọi hành vi phải **tái lập đúng những gì client gốc làm**. Khi
không chắc, câu trả lời nằm trong `old_src/` — không nằm trong suy luận.

---

## 1. Thứ tự kiểm chứng — KHÔNG được đảo

Khi trả lời bất kỳ câu hỏi nào về hành vi trong game, đi theo đúng thứ tự này:

| # | Nguồn | Trả lời câu hỏi gì | Đường dẫn |
|---|---|---|---|
| 1 | **Engine C++** (`old_src`) | *"Luật thật là gì?"* — cổng, hằng số, công thức | `old_src/gameworld/coregroup/` |
| 2 | **Script Lua server** | *"Server này cấu hình luật đó ra sao?"* | `server/Gameserver/script/` |
| 3 | **Log server** | *"Server đã thấy gì?"* | `server/Gameserver/log/`, `DataLog/` |
| 4 | **Log bot** | *"Bot đã làm gì?"* | `build/bot-platform-diagnostic/logs/` |
| 5 | Mô tả của người vận hành | *"Người dùng thấy gì?"* — luôn đúng về HIỆN TƯỢNG | — |

**Log nói CÁI GÌ xảy ra. Chỉ engine nói TẠI SAO.** Một kết luận chỉ dựa trên log
là một giả thuyết, và phải viết rõ là giả thuyết.

**Tài liệu (kể cả file này) KHÔNG phải bằng chứng.** Mọi con số phải kiểm lại từ
`old_src` + script server. Nếu ghi chú cũ mâu thuẫn với engine thì engine đúng,
và phải sửa ghi chú.

### Cách trích dẫn engine

Luôn ghi `file:dòng` + tên hàm + điều kiện nguyên văn. Ví dụ đúng:

```
// knpcskill.cpp:1628 __CheckLimit:
//   spFightSkill->GetFactionLimited() == rcPlayer.m_cPlayerFaction.GetFactionId()
```

Không được viết "theo engine thì..." mà không có số dòng.

---

## 2. Luật sửa code

1. **KHÔNG vá đè, KHÔNG override function.** Sửa thẳng vào logic gốc. Không tạo
   `*_fix.go`, `*_patch.go`, `*_v2.go`, không bọc hàm cũ bằng hàm mới.
2. **KHÔNG để lại code chết.** Không `if false {`, không hàm mồ côi, không hằng
   số không ai đọc. Xoá là xoá hẳn.
3. **KHÔNG viết `*_test.go`.** Người vận hành test thẳng trên game server. Yêu
   cầu duy nhất với mã: `go build ./...` và `go vet ./...` sạch.
4. **Mọi hành vi phải giả lập qua client.** Dùng gói protocol thật như client
   gửi. Không "đi hỏi server bằng đường tắt".
5. **Comment phải giải thích TẠI SAO, kèm bằng chứng.** Mỗi chỗ sửa có nhãn
   `[FIX_<TÊN> YYYY-MM-DD]`, dẫn nguồn engine và/hoặc con số đo được từ log.
6. **Không chắc thì HỎI OWNER**, kèm gợi ý chi tiết và mô tả đủ để owner quyết.

---

## 3. Lua: dùng khi nào, và trần chi phí

`GS.exe` là binary 32-bit, **không sửa được**, đóng gói Enigma Protector (không
grep/hook/Ghidra được). Script Lua thì **sửa được**.

**Thứ tự ưu tiên khi cần một hành vi:**

1. Gói protocol native (như client) — luôn ưu tiên.
2. Logic thuần Go trong bot.
3. Lua — **phương án cuối**, chỉ khi engine KHÔNG có đường nào khác.

**Ngoại lệ được phép dùng Lua ngay:** tránh spam NPC (mua/xin đồ hàng loạt), và
những trạng thái mà engine không có protocol C2S — điển hình là `SetFightState`
(xem MEMORY.md §m_FightMode).

**Trần chi phí Lua — bắt buộc tuân thủ:**

- Lua chạy **trong luồng chính của GameServer** (18 FPS, đơn luồng). Một đợt
  scriptcall dồn cùng vài khung hình là nguy cơ sập.
- Cầu nối ops cũ: **8 lệnh / 3 giây cho toàn hạm đội**. Kiểm `bot_ops.tsv`
  trước khi kết luận một FSM "bị kẹt".
- Mọi luồng Lua mới phải có: rate-limit theo người, dedup theo lượt, và một
  cổng toàn tiến trình (mẫu: `botbehavior/fight_state_gate.go`, 200 ms/gói).
- **Không polling Lua.** Event-driven, hoặc nhịp rải theo hash vai.

---

## 4. Tránh spam server — checklist trước khi merge

Mỗi lần thêm một đường gửi gói / gọi Lua, tự trả lời:

- [ ] 300 bot cùng gặp điều kiện này thì bao nhiêu gói/giây? Nhân với 300, không
      nhân với 1.
- [ ] Có nhịp rải theo vai (hash tên/role) để không dồn cùng một khung hình?
- [ ] Có nhịp lùi nhân đôi khi bị từ chối, và có TRẦN không?
- [ ] Có dedup: cùng một sự việc chỉ gửi một lần?
- [ ] Nếu server im lặng, đường này có tự dừng, hay quay vòng mãi?
- [ ] Sự kiện log mới: 300 bot × tần suất = bao nhiêu dòng/phút?

Tham chiếu thật: `SKILL_ALLOC_GUARD_SUMMARY` từng đạt **182.503 dòng / 45 phút**
(nhiều hơn cả `COMBAT_CAST_SENT`) vì tiết chế theo "lý do có đổi không" trong
khi hai lý do thay nhau nhấp nháy mỗi nhịp. Tiết chế **theo thời gian**, và đính
kèm bộ đếm số lần đổi để không mất tín hiệu.

---

## 5. Bẫy kiến trúc đã gặp — đọc trước khi thiết kế FSM

Toàn bộ đều đã xảy ra thật trên repo này.

1. **Điều kiện thoát tự phủ định điều kiện vào.**
   *"Muốn dừng chân thì phải có kế hoạch chiêu READY; kế hoạch chiêu chỉ READY
   khi chân đã dừng."* → nhân vật đứng nhìn địch vĩnh viễn.
   **Dò bằng:** một sự kiện đáng lẽ phải có mà đếm được **0** lần.

2. **Hai thước đo lệch nhau cho cùng một sự thật.**
   `reconcile` bảo "có việc", `step` bảo "không làm được" → task quay vòng mãi.
   Một sự thật = một hàm, gọi ở mọi tầng.

3. **Vòng chờ kín, không có đáy.**
   Cổng đóng vì thiếu gói tin, mà thiếu gói tin thì không có mốc nào mở nó ra.
   **Luật:** mọi cổng chờ dữ liệu phải có đáy thời gian HOẶC một đường tự xin
   lại dữ liệu.

4. **Điều kiện MỨC dùng thay điều kiện SƯỜN.**
   *"Đội trưởng đang ở Dương Châu và đã có bang"* đúng vĩnh viễn sau khi lập
   bang → mỗi nhịp lại kích hoạt lại một việc PHỤC HỒI đáng lẽ chạy một lần.
   Đây là gốc của vòng lập/rã tổ đội vô hạn ngày 03/09/2026 (443 lần dời + 488
   lần lập đội trong 45 phút, 0/300 nhân vật có tổ đội lúc Tống Kim mở).

5. **Dependencies cứng gây deadlock.**
   Task chỉ mở khi phụ thuộc DONE/NOT_APPLICABLE. Xếp thứ tự bằng `priority`,
   đừng bằng `Dependencies`.

6. **Cổng đo bằng đồng hồ luôn thủng.**
   Hạn 120 s / 15 phút trở thành hành vi mặc định. Dùng cổng không đồng hồ, hoặc
   đo "không có tiến triển" thay vì "đã quá bao lâu".

7. **Trạng thái bỏ cuộc không được khoá tiến độ.**
   `onboardFailed` vẫn tính là "đang chặn" → 1 bang chủ hỏng khoá chết 4 tộc.

8. **Một việc BỀN không được sống trong một bản ghi NGẮN HẠN.**
   Việc trả chế độ PK về Luyện Công phải sống tới khi server nhận (có thể vài
   phút vì mốc 180 giây), nhưng nó từng nằm trong bản ghi đánh trả 45 giây và bị
   `clearRetaliation()` xoá → nhân vật mang PK Bang tới hết phiên.

---

## 6. Luật nghiệp vụ đã chốt (owner) — KHÔNG tự đổi

1. **Aura** là luồng không thể tắt trong mọi trường hợp, không có giãn cách thi
   triển, tồn tại mãi trừ khi chưa cộng điểm hoặc đổi môn phái.
   Engine: vòng đắp lại `GAME_NORMALAURA_UPDATE_TIME = GAME_FPS * 2` (2 giây,
   `knpc.cpp:99` + `knpc.cpp:1348`), thời lượng tối thiểu 45 khung
   (`kfightskill.cpp:242`).
2. **Buff có thời lượng** (Thanh Phong Phù, Thiên Vương Chiến Ý…) chỉ đắp lại
   **sau khi hết thời lượng**, KHÔNG phải hết hồi chiêu. Hai con số khác nhau:
   `skill_statetime` (thời lượng) vs `skill_mintimepercast_v` (hồi chiêu).
3. **Thiên Vương Thương luôn đi TRƯỚC đội trưởng** trong chiến đấu (tanker).
4. **Đội trưởng phải là phái đánh xa**, tầm chiêu chính ≥ 520 MPS, không được
   Nga My.
5. **Săn boss tự động:** hệ thống chuyển sang PK Đồ Sát → bot phải tự chuyển
   sang **PK Bang** để khỏi mất thể lực di chuyển.
6. **Tham gia hoạt động (săn boss, Tống Kim):** trên đường gặp địch thì **dừng
   tuyến, PK ngay**.
7. **Bạch Hổ Đường:** đi vòng map tìm và diệt địch (bot AI khác bang) → hết địch
   thì lên đài diệt boss tầng → lên tầng → lặp tới hết boss tầng 3 → **ra ngoài
   ngay** bằng xa phu để kịp đi săn Võ Lâm Cao Thủ.
8. **Reconnect và LostFPS phải kiểm soát cực chặt.** Bot mất kết nối trong sự
   kiện mà không báo danh / tham gia lại được là lỗi nghiêm trọng.
9. **Bang hội và gia tộc kiểm soát cực chặt chẽ.**
10. **Cơ chế phản kháng đang chạy — đừng sửa hỏng.** Chỉ làm mượt hơn.
11. **Bot không đứng chồng nhau.** Nới chốt phía Lua theo
    `KD_DIALOG_DISTANCE_SQUARE`, đừng kéo vành đứng vào.
12. **Bot không tương tác NPC bằng hộp thoại** khi không cần: chỉ cần đứng gần
    rồi call server.
13. **GS lệch và bậc cấp KHÔNG phải lỗi** — vận hành đã chốt. Sập là do spam gói.
14. **Càn Khôn Phù chỉ được dùng cho hai luồng: luyện cấp và săn boss Võ Lâm
    Cao Thủ.** Cấm tuyệt đối ở Tống Kim, Bạch Hổ Đường và mọi hoạt động khác
    (chốt owner 04/09/2026). Thành viên chết ở bãi boss: hồi sinh ở thành →
    Càn Khôn Phù hồi đội trưởng. Cấm mã hoá tại `pkTransportRestricted`
    (`pk_transport.go`); Truyền Tống Phù vô hạn của Traveler là đường khác,
    không thuộc lệnh cấm này.
15. **Chế độ PK do server tự đặt khi vào sự kiện** (đã xác minh script):
    vào Tống Kim → `JoinPlayer` ép CAMP + cấm đổi (`mission/mission.lua:308-309`);
    trận BHD bắt đầu → `ProcessFightStart` ép TONG/UNION cho cả map
    (`pvp/baihutang_gs.lua:130-140`); lên map luyện trong giờ boss → script ép
    TONG (bản repo) hoặc Đồ Sát (bản live theo owner). Việc của bot: đảm bảo
    cuối cùng mình ở đúng mode — Tống Kim đã có CAMP sẵn, BHD đã có TONG sẵn,
    giờ boss phải tự gửi `StateTong` nếu chưa confirmed
    (`ensureBossPKMode`), và trả về Luyện Công sau khi sự kiện đóng (mốc 180 s
    của engine, `kplayerpk.cpp:476`).

---

## 7. Quy trình cho một lượt sửa lỗi

1. **Đọc mô tả của owner** — đó là hiện tượng, luôn đúng.
2. **Đo trên log bot**: đếm sự kiện, lập histogram `block_reason`, dựng dòng
   thời gian cho một `char_id` cụ thể. Ghi lại con số.
3. **Tra engine** cho luật liên quan. Ghi `file:dòng`.
4. **Đối chiếu**: bot đang làm khác client ở đâu? Đó là lỗi.
5. **Sửa thẳng logic gốc**, kèm comment `[FIX_...]` + bằng chứng.
6. `go build ./...` + `go vet ./...`.
7. **Viết báo cáo** vào `D:\Soucre\dev_kiemthe\analyze\` — xem §8.
8. **Cập nhật MEMORY.md** với tri thức engine mới kiểm được.

### Đếm log cho đúng

- `bots.log` xoay mỗi ~18 giây khi tải cao → kiểm khoảng phủ thời gian trước khi
  tin bất kỳ con số nào lấy từ nó. Luôn đếm trên **cả 4 file**.
- `bot_id` là **lượt vào game**, không phải nhân vật. Đếm nhân vật bằng
  `char_id`.
- `char_id = md5(lower("<user>") + "|" + lower("<role>"))[:12]` — **phải hạ chữ
  thường cả hai vế** (`tools/loginprobe/session.go:340`). Bỏ `lower()` thì khớp
  0/960. Băm lại từ `data_account.txt`.
- Sự kiện `detail` bị lấy mẫu — đếm được 0 KHÔNG có nghĩa là không xảy ra.
- Sự kiện `ORG_*` gắn `bot_id` của tiến trình Coordinator dùng chung → lọc theo
  `kin=` / `tong=`, đừng lọc theo `char_id`.
- `grep -P` KHÔNG chạy trong môi trường này (lỗi locale). Dùng
  `grep -o 'key=[^ ]*'`.
- `stdout` bị `consolefilter` lọc: thiếu một dòng `Printf` KHÔNG chứng minh code
  path không chạy. `stderr` thì không bị lọc.

---

## 8. Báo cáo giao việc

- Owner **không đọc Markdown dài**. Mỗi lượt sửa phải kèm **một trang HTML tĩnh**
  tóm tắt, publish thành Artifact.
- Bản chi tiết (danh sách file Lua đã sửa, cách khôi phục) đặt tại
  `D:\Soucre\dev_kiemthe\analyze\BAO-CAO-<chủ đề>-<YYYY-MM-DD>.md`, theo khuôn
  của `BAO-CAO-SUA-LUA-2026-09-03.md`.
- **Mọi file Lua server bị sửa phải liệt kê**: đường dẫn, hàm, lý do, và **cách
  khôi phục từng dòng**.
- File Lua mới phải thêm vào manifest của `build\build-loginprobe.bat` (4 vị
  trí), nếu không lần build sau sẽ fail *"Staged server package does not match
  the manifest"*.

---

## 9. Build

```
cd D:\Soucre\dev_kiemthe\src-bot\bot-platform
go build ./...
go vet ./...
```

Bản `bot-platform-diagnostic` bỏ qua license (`LICENSE_BYPASS_OK`) là **cố ý**
khi test local, không phải lỗ hổng.

Lưu ý: script build **xoá thư mục `logs\` của phiên trước** và **ghi đè
`loginprobe.env`** (từng làm `BOT_FLEET_MAX_ACTIVE_BOTS` tụt 300 → 20). Sao lưu
log trước khi build lại.
