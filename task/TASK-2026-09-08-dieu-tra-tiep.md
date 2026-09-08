# PROMPT CHO PHIÊN SAU — điều tra tiếp lỗi soak 2026-09-07 (19:32 → 21:47)

Dán nguyên file này (hoặc trỏ agent đọc nó) để tiếp tục. Viết ngày 2026-09-08.

---

## 0. Bối cảnh một đoạn

Đêm 2026-09-07 chạy soak ~300 bot trên một tiến trình duy nhất `p22592`, từ
`19:32:58` tới `21:47:03`. Trận Tống Kim tối diễn ra trong khoảng `20:50 → 21:45`
(`occurrence_id=TONG_KIM:20260907:evening`). Vận hành ngồi xem trong game và đọc
ra 21 triệu chứng. Phiên trước đã tìm ra và sửa 4 lỗi gốc; **phần còn lại chưa có
bằng chứng và là việc của phiên này.**

Luật bắt buộc, đọc `claude.md` + `Agent.md` + `context.md` trước khi sửa:

- **Không viết file test Go.** Đây là test thật trong game.
- Comment tiếng Việt, giải thích TẠI SAO, đánh dấu `[FIX_* yyyy-mm-dd]`.
- Không reset/revert worktree đang dirty.
- Kết thúc: `gofmt` (chỉ file mình sửa), `cd bot-platform && go build ./... && go vet ./bot-runtime/botbehavior/...`.
- Bằng chứng phải là **dòng log thật kèm `ts=`** hoặc `file:line`, không phải comment trong repo.
  Nhiều comment trong repo mô tả số đo của các lượt CŨ — dùng để định hướng, không dùng để kết luận.

---

## 1. Dữ liệu sẵn có — dựng lại trong 2 phút

### 1.1 Log bot (đã đông lạnh, tiến trình đã tắt)

`D:/Soucre/dev_kiemthe/src-bot/build/bot-platform-diagnostic/logs/`
22 tệp, mỗi tệp ~67MB, tổng ~1,4GB. **Luôn grep đúng tệp của cửa sổ đang xét.**

| tệp | từ | đến |
|---|---|---|
| bots-20260907-194727.042-001.log | 19:32:58 | 19:47:27 |
| bots-20260907-195459.604-002.log | 19:47:27 | 19:54:59 |
| bots-20260907-200209.786-003.log | 19:54:59 | 20:02:09 |
| bots-20260907-200837.897-004.log | 20:02:09 | 20:08:37 |
| bots-20260907-201356.752-005.log | 20:08:37 | 20:13:56 |
| bots-20260907-201849.358-006.log | 20:13:56 | 20:18:49 |
| bots-20260907-202330.929-007.log | 20:18:49 | 20:23:30 |
| bots-20260907-202811.305-008.log | 20:23:30 | 20:28:11 |
| bots-20260907-203248.207-009.log | 20:28:11 | 20:32:48 |
| bots-20260907-203725.276-010.log | 20:32:48 | 20:37:25 |
| bots-20260907-204202.738-011.log | 20:37:25 | 20:42:02 |
| bots-20260907-204642.305-012.log | 20:42:02 | 20:46:42 |
| bots-20260907-205129.729-013.log | 20:46:42 | 20:51:29 |
| bots-20260907-210056.761-014.log | 20:51:29 | 21:00:56 |
| bots-20260907-210716.318-015.log | 21:00:56 | 21:07:16 |
| bots-20260907-211321.636-016.log | 21:07:16 | 21:13:21 |
| bots-20260907-211942.265-017.log | 21:13:21 | 21:19:42 |
| bots-20260907-212611.157-018.log | 21:19:42 | 21:26:11 |
| bots-20260907-213242.721-019.log | 21:26:11 | 21:32:42 |
| bots-20260907-213919.204-020.log | 21:32:42 | 21:39:19 |
| bots-20260907-214559.935-021.log | 21:39:19 | 21:45:59 |
| bots.log                          | 21:45:59 | 21:47:03 |

**NẾU đã có lượt soak MỚI sau 2026-09-08**: dùng log mới làm chính (nó chứa 4 bản
vá của phiên trước), và dùng bảng trên làm ĐƯỜNG CƠ SỞ để so trước/sau.
Nhớ `ls -la` trước để thấy đủ tệp đã xoay vòng.

Định dạng dòng:
`ts=<rfc3339> EVENT_NAME bot_id=p<pid>-s<phiên> char_id=<12 hex> group=… level=… k=v …`

### 1.2 Bảng tra `char_id → tên` (log che tên: `role=redacted`)

`char_id = hex(md5(lower(username) + "|" + lower(tên_nhân_vật))[:6])`
(`bot-platform/tools/loginprobe/session.go:340-341`)

Dựng lại bằng một lệnh (Python 3.14 có sẵn, `python`, KHÔNG phải `python3`):

```python
import hashlib, io, sys
src = r"D:/Soucre/dev_kiemthe/src-bot/bot-platform/data_account/data.txt"
rows = []
with io.open(src, encoding="utf-8") as fh:
    for line in fh:
        line = line.strip()
        if not line.startswith("|"): continue
        c = [x.strip() for x in line.strip("|").split("|")]
        if len(c) < 22 or c[0] == "STT": continue
        h = hashlib.md5((c[9].lower() + "|" + c[11].lower()).encode("utf-8")).hexdigest()[:12]
        rows.append((h, c[11], c[0], c[2], c[3], c[4], c[5], c[7], c[8], c[13], c[14], c[21], c[9]))
with io.open(sys.argv[1], "w", encoding="utf-8") as fh:
    fh.write("char_id\tname\tstt\tteam\tleader\tslot\tpt_role\tfaction\tguild\tsect\tbranch\thome\tusername\n")
    for r in rows: fh.write("\t".join(r) + "\n")
```

960 vai trong catalog, phiên chỉ chạy ~300. **Tên vận hành nhắc mà không có trong
catalog thì không có nghĩa là bot đó không tồn tại** — 2026-09-07 "TiểuMễMễ"
không tra được.

### 1.3 char_id đã tra sẵn (đỡ phải làm lại)

| tên | char_id | PT | vai | đội trưởng | phe | môn/hệ phái |
|---|---|---|---|---|---|---|
| Shinnok | `38279c620b0b` | PT044 | thành viên | ShaoKahn | Kim | Đường Môn / Tụ Tiễn |
| ShaoKahn | `d3e6adc60094` | PT044 | **đội trưởng** | — | Kim | Thiên Nhẫn / Ma Nhẫn |
| TiểuNgưNhi | `fbddce991a31` | PT009 | **đội trưởng** | — | Tống | Thiên Nhẫn / Ma Nhẫn |
| Gothmog | `d19ffcbab0c6` | PT052 | thành viên | Sauron | Kim | Thiếu Lâm / Đao Thiếu |
| YusukeUrameshi | `fed2f03545e1` | PT091 | **đội trưởng** | — | Tống | Đường Môn / Tụ Tiễn |
| Kitana | `3ec62f8435cd` | PT043 | thành viên | LiuKang | Tống | Đường Môn / Tụ Tiễn |
| Zamasu | `9682e2d3cf9e` | PT020 | thành viên | Frieza | Kim | Thiên Nhẫn / Ma Nhẫn |
| MasterYoda | `d1fd12e604df` | PT055 | thành viên | LeiaOrgana | Tống | Ngũ Độc / Đao Độc |
| DioBrando | `78ed763c77e8` | PT086 | **đội trưởng** | — | Kim | Côn Lôn / Kiếm Côn |
| DiênKhánh | `24bc8bdbfc9b` | PT004 | thành viên | MộDungPhục | Kim | Thiên Nhẫn / Ma Nhẫn |
| AChâu | `2c72b5f06a0b` | PT003 | thành viên | TiêuPhong | Tống | Thiên Nhẫn / Ma Nhẫn |
| KhangMẫn | `c036947bb7d9` | PT004 | thành viên | MộDungPhục | Kim | Nga My / Phụ Trợ |
| Vegeta | `81614944910e` | PT019 | thành viên | NgộKhôngR | Tống | Thiên Nhẫn / Ma Nhẫn |
| TrishDemon | `2c9a4908b69b` | PT129 | thành viên | DanteSparda | Tống | Ngũ Độc / Đao Độc |
| UdaiTaxim | `35b853210770` | PT100 | thành viên | Vicious | Kim | Đường Môn / Tụ Tiễn |
| TiểuMễMễ | KHÔNG CÓ trong data_account.txt | | | | | |

### 1.4 Đường cơ sở đã đếm trên toàn phiên 2026-09-07 (dùng để so sánh)

```
COMBAT_CAST_SENT                 294.820
TONG_KIM_LANE_ADVANCE            233.205
TONG_KIM_REQUEST_SENT             16.976
TONG_KIM_CALLBACK                 15.031
TASK_BUSINESS_STUCK                3.883
FORGE_ENHANCE_START                2.734   FORGE_ENHANCE_OK   2.672
BOT_MANTLE_TERMINAL                1.162
PK_ROTATION_PLAN                   1.089
SELF_DEFENSE_FIGHT_STATE_SENT        406
TONG_KIM_PK_MODE_SENT                238
TONG_KIM_REAR_CAMP_INVITE_SENT         3
TONG_KIM_LEAVE_REAR_CAMP               0   <- khối cổng Hậu Doanh chưa từng chạy
TONG_KIM_REAR_CAMP_GATE_BLOCKED        0
COMBAT_FIGHT_STATE_SENT                0   <- luôn thoát sớm (cờ tự đã bật khi sắp ra đòn)

TASK_BUSINESS_STUCK theo (task_id, reason), top 5:
  1.138  DAILY_BLESSING_PRAY    daily_boon_pray
    910  REFRESH_NPC_SNAPSHOT   npc_full_snapshot_required
    603  FUTURE_AURA_SELECT     aura_receipt_pending
    245  DAILY_BLESSING_PRAY    daily_boon_grant_requested
    196  FOLLOW_LEADER          remote_team_leader
```

### 1.5 Log server

`D:/Soucre/dev_kiemthe/server/Gameserver/log/2026_09_07/`
`D:/Soucre/dev_kiemthe/server/Gamecenter/log/gamecenter/2026_09_07/`
`D:/Soucre/dev_kiemthe/server/Bishop/logs/KG_Bishop/2026_09_07/`
Script Lua: `D:/Soucre/dev_kiemthe/server/Gameserver/script/`
Nguồn client: `D:/Soucre/dev_kiemthe/src-bot/old_src/`

### 1.6 DB

`C:\Program Files (x86)\MySQL\MySQL Server 5.5\bin\mysql.exe` (không có trong PATH).
Credential ở `[WebjxDatabase]` của `server/Gameserver/GS1servercfg.ini`; ghi ra
`my.cnf` tạm rồi `--defaults-extra-file` (cấm để mật khẩu lọt vào log lệnh).
**Bẫy charset:** `wsjx_nameserver` khai latin1 nhưng chứa byte UTF-8, `wsjx_botstate`
là utf8mb4 — KHÔNG so tên hai schema bằng một cờ `--default-character-set`.
Server chạy MySQL **5.5**, cú pháp phải theo 5.5.

---

## 2. ĐÃ SỬA ở phiên trước — chỉ KIỂM CHỨNG, đừng làm lại

Bốn bản vá nằm trong worktree (chưa commit), tìm bằng `git diff`:

1. `[FIX_TK_CAMP_PK_NO_CAP / FIX_TK_CAMP_PK_MAP_AUTHORITY 2026-09-08]`
   `tongkim_movement.go` — cờ PK Doanh Trại: đứng trên map 1638 là bằng chứng đủ
   (không chờ callback nói ACTIVE), và bỏ trần 5 lần khi còn trên map đó, chuyển
   sang nhịp chậm 30 s.
   *Kiểm chứng lượt sau:* `TONG_KIM_PK_MODE_SENT` phải tăng từ 238 lên cỡ **số bot
   vào trận**, và `enemy_pk=` trên `TONG_KIM_LANE_ADVANCE` phải xuất hiện giá trị
   `1` (StateCamp) chứ không chỉ `0` (Luyện Công).

2. `[FIX_LEADER_FIGHTS_ON_ARRIVAL 2026-09-08]`
   `training_controller.go` `stepMoveRoute` — đội trưởng tới chỗ là `ready`, không
   chờ `configuredRosterWithinLeaderLeash`.
   *Kiểm chứng:* `training_detail=training_roster_not_within_leash` phải về gần 0.

3. `[FIX_ROTATION_TIER_SCOPE 2026-09-08]`
   `phase6_rotation.go` — khoá lưới đỡ chiêu theo đúng bậc Priority thay vì khoá
   cả bảng.
   *Kiểm chứng:* nhóm Chùy Minh (11:1) phải có `COMBAT_CAST_SENT` skill 194.

4. `[FIX_TK_SELF_SNAPSHOT_SILENT 2026-09-08]`
   `tongkim_movement.go` — `world.Self()` chưa biết thì tự xin lại
   (`repairMissingSelfSnapshot`) và ghi một dòng `TONG_KIM_REAR_CAMP_GATE_BLOCKED
   reason=tong_kim_self_position_unknown`.
   *Kiểm chứng:* hai sự kiện `TONG_KIM_LEAVE_REAR_CAMP` /
   `TONG_KIM_REAR_CAMP_GATE_BLOCKED` phải khác 0.

**KHÔNG đụng vào đường PK luyện công** (chọn mục tiêu `phase6_targeting.go`, vòng
chiêu, cổng ra đòn) trừ khi có số đo chứng minh lỗi. Vận hành chốt: *"PK đã cực
mượt, cấm động vào nó nữa; nếu làm tốt hơn được thì sửa, nhưng phải có phương án
backup nếu đo lần sau tệ hơn lần trước."* Nếu sửa, ghi rõ lệnh hoàn tác.

---

## 3. VIỆC CỦA PHIÊN NÀY — 9 mục, xếp theo giá trị

Mỗi mục: **triệu chứng vận hành nguyên văn + thời điểm** → **câu hỏi phải trả
lời** → **manh mối đã có**.

### M1. Cổng "info" bỏ bước cường hoá + phi phong (Kitana, Zamasu)

> *"Check cổng info nhân vật Kitana đã hoàn thành chưa mà nó đã đi train rồi. Nó
> đã chế đồ, đã đi du long, miss cổng cường hóa + phi phong rồi. chưa cường hóa 1
> chút nào luôn."*
> *"Zamasu cũng như Kitana, k hoàn thành cổng info. đã chế đồ, du long, có đồ 4%
> chế được mà k thấy thay."*

Cửa sổ: từ `19:33` (đăng nhập) tới lúc chúng ra bãi — bắt đầu ở tệp 001→004.

Phải trả lời:
- Truy vết ĐẦY ĐỦ `3ec62f8435cd` (Kitana) và `9682e2d3cf9e` (Zamasu) theo thứ tự
  thời gian, mọi sự kiện nhóm craft/equip/forge/mantle/youlong/context_gate.
  Nó chạy tới bước nào, bước nào bị nhảy, sự kiện nào tuyên bố "info xong"?
- Hai con này có `FORGE_ENHANCE_START` lần nào không? `BOT_MANTLE_*` lần nào không?
- Đồ 4% đã chế ra: có sự kiện quyết định KHÔNG mặc không, trường lý do là gì?

Manh mối: cơ chế toàn hạm đội **có chạy** (`FORGE_ENHANCE_OK` 2.672,
`BOT_MANTLE_TERMINAL` 1.162) → đây là lỗi theo từng nhân vật, không phải lỗi cơ chế.
Đọc `context_gate.go`, `item_workflow_scheduler.go`, `item_arbiter.go`,
`forge_controller.go`, `forge_enhance.go`, `mantle_controller.go`, `mantle_auto.go`,
`equipper.go`. Chuỗi bắt buộc ghi ở `training_controller.go:personalProgressionBlock`:
nhập môn → chế đồ → mặc đồ → cường hoá → phi phong → Du Long → mới ra bãi.
Cổng thật là `botPersonalItemWorkActionable` (`activity_readiness.go:1025`) và
`personalItemWorkActionable` (`:997`), trả các lý do `enhancement_plan_ready`,
`crystal_exchange_ready`, `enhancement_transfer_ready`, `equipment_upgrade_in_bag`,
`mantle_upgrade_ready`.
**Nghi ngờ chính:** `softGatesLatched` (`training_controller.go:507`, đặt trong
`setPhase`) tắt hẳn cụm cổng mềm khi pha đã sang traveling/following/active — tức
nhân vật lỡ chốt được pha traveling TRƯỚC khi làm xong việc cá nhân thì cổng
không bao giờ hỏi lại. Kiểm bằng thứ tự thời gian giữa `FSM training` chuyển pha
và các sự kiện forge/mantle.

### M2. Bot đứng im ở thành / thôn dù "đã xong info"

> *"MasterYoda và rất nhiều nhân vật đứng không ở thành và các thôn, có vẻ nó đã
> hoàn thành info nhưng không làm gì."*

Cửa sổ đề nghị: `20:30 → 21:00` (tệp 009→014).

Phải trả lời:
- `d1fd12e604df` (MasterYoda) trong cửa sổ đó ở map nào, task nào RUNNING,
  `TASK_BUSINESS_STUCK` với `reason=` gì?
- Đếm bao nhiêu char_id DUY NHẤT đứng trên map thành/thôn (1..8, 23..29) suốt
  ≥5 phút mà không có `COMBAT_CAST_SENT` và không có `MOVE_*`.
- Phân bố `TASK_BUSINESS_STUCK` theo `(task_id, reason)` trong cửa sổ đó — so với
  đường cơ sở toàn phiên ở §1.4.

Manh mối: `DAILY_BLESSING_PRAY / daily_boon_pray` 1.138 lần là mục stuck lớn
nhất toàn phiên — đọc `daily_boon.go` xem nó có giữ lease làm nghẽn cả lịch không.

### M3. Đang train lại chạy về thành đứng im rồi phù lên

> *"Đôi khi có nhân vật đang train lại chạy về thành đứng im rồi lại phù lên,
> không rõ là bị làm sao."*

Phải trả lời: tìm 2 ví dụ có TÊN và chuỗi `ts=` đầy đủ: train → về thành → đứng →
teleport. Ai ra lệnh về (`movement_owner=` / `movement_lease_held_by=`)?

Manh mối: `home_return.go` (`RETURN_TO_HOME_MAP`), `homeReturnMapSettle` 45 s,
`homeReturnThrashLimit` 4 lần / 10 phút. Đường sinh ra là
`personalProgressionBlock` → `reconcileHomeReturn` "đưa nhân vật về chỗ làm được
việc". Nếu về tới nơi mà KHÔNG làm được việc thì thành vòng lặp — nối thẳng với M1.
Grep `HOME_RETURN*`, `SETTLE_PARK`, `TELEPORT_ITEM_USED`, `TELEPORT_TIMEOUT`,
`MOVE_HARD_DEADLINE`.

### M4. Bốn ca ít đánh khi luyện công — theo đúng giờ vận hành đọc

| nhân vật | char_id | cửa sổ | tệp log |
|---|---|---|---|
| Shinnok | `38279c620b0b` | **20:00:00 → 20:04:00** | 003, 004 |
| Team TiểuNgưNhi | `fbddce991a31` + cả PT009 | **20:06:20 → 20:06:30** (mở rộng 20:05→20:08) | 004 |
| Gothmog | `d19ffcbab0c6` | **20:09:40 → 20:12:40** | 005 |
| YusukeUrameshi | `fed2f03545e1` | **20:14:00 → 20:15:30** | 006 |

Ghi chú riêng Gothmog: **20:11:34** vận hành reset bảng xếp hạng, nhân vật lên
"ngự không"; **20:12:32** nó phù về Long Tuyền và không làm gì cả. Liệt kê TOÀN BỘ
sự kiện của char này 20:11:00→20:14:00 theo thứ tự (bỏ `WORLD_ENEMY_SCAN` trùng,
giữ 1 dòng/30 s) để thấy nó kẹt ở state nào.

Ghi chú riêng TiểuNgưNhi: nó là **đội trưởng**, tới toạ độ train mà không sinh đòn
— đúng triệu chứng bản vá 2 đã nhắm. Kiểm xem bản vá có đủ không, hay còn cổng khác.

Phải trả lời cho mỗi ca: đếm `COMBAT_CAST_SENT` / `PK_IDLE_NO_TARGET` /
`WORLD_ENEMY_SCAN`; phân bố ĐẦY ĐỦ `block_reason=` và `training_detail=`; tổng các
`reject_*` (identity, stale, unattackable, hostility, relation, leash, approach) để
phân biệt "không thấy mục tiêu" với "thấy nhưng loại hết vì X".

Đã thấy trước một mẫu ở Shinnok lúc `20:02:12.402`:
`PK_IDLE_NO_TARGET … block_reason=rotation_target_unavailable
training_detail=training_admission_invalid:personal_item_work_actionable:enhancement…`
→ nối thẳng với M1: **việc cá nhân chưa xong thì cổng luyện cấp đóng, và cổng đó
tắt luôn quyền đánh.**

### M5. Đứng im sau khi giết NPC; đánh người rất muộn

> *"Nhiều bot đánh NPC xong đứng im như Diên Khánh, AChâu. Đến lúc này mới thấy nó
> đánh người 1 chút. Như AChâu lúc **21h39p35** đánh KhangMẫn thì phải."*

Cửa sổ: `21:35 → 21:42` (tệp 020, 021). `24bc8bdbfc9b` (DiênKhánh),
`2c72b5f06a0b` (AChâu), mục tiêu `c036947bb7d9` (KhangMẫn).

Phải trả lời: khoảng lặng giữa hai `COMBAT_CAST_SENT` liên tiếp của AChâu quanh
21:39:35 là bao lâu, và trong khoảng lặng đó `PK_IDLE_NO_TARGET` nói gì?
Có `PK_TARGET_TRACE` / `PK_TRACE_STATE` cho cặp AChâu → KhangMẫn không?

### M6. Không bám đội trưởng — rất nhiều con lạc đường

> *"Bot không di chuyển theo đội trưởng, vẫn có khá nhiều con lạc đường."*
> *"Cực nhiều bot không đi theo đội trưởng như Vegeta, TrishDemon…"*

`81614944910e` (Vegeta, PT019, đội trưởng NgộKhôngR), `2c9a4908b69b` (TrishDemon,
PT129, đội trưởng DanteSparda). Cửa sổ: cả phiên, nhấn `21:00 → 21:45`.

Phải trả lời:
- `FLOW_FOLLOW_PHASE` cho 2 char đó: `phase=` / `from=` / `reason=` theo thời gian.
- Toàn hạm đội: bao nhiêu char_id phát `FLOW_FOLLOW_PHASE`, phân bố `reason=`.
- `TASK_BUSINESS_STUCK task_id=FOLLOW_LEADER reason=remote_team_leader` có **196**
  lần toàn phiên — nghĩa là gì trong code, và ai bị? (`follow.go`, tìm
  `phaseWaitItem/phaseUsedItem/phaseDialogAnswered`, và
  `USE_QIANKUN_TALISMAN reason=team_leader_on_different_map` 67 lần.)

### M7. Tống Kim: báo danh thiếu, và kiểm chứng cụm bản vá

> *"bot báo danh không đủ. 136 - 136. mỗi bên thiếu 19 con bot. TiểuMễMễ, UdaiTaxim."*
> *"Bot trong tống kim vẫn đi xuyên qua nhau. không thấy có PK."*
> *"Thấy có 1 số nhân vật mãi tới phút thứ 7 mới giết đc 2 mạng như DioBrando,
> TiểuNgưNhi… Cái này không phải nó đánh người, nó đánh npc hệ thống, có người đi
> qua bị vạ lây thôi — đừng nhầm mà học theo."*

Cửa sổ báo danh: `20:50 → 21:00` (tệp 013, 014). Trận: `21:00 → 21:45`.

Phải trả lời:
- Bao nhiêu char_id DUY NHẤT phát `TONG_KIM_REQUEST_SENT`, tách theo phe (join
  cột `faction` của charmap)? Bao nhiêu có `TONG_KIM_CALLBACK` thành công (trường
  nào là kết quả)?
- **Danh sách TÊN** các bot có mặt trong hạm đội (có `BOT_STATS`/`WORLD_ENEMY_SCAN`
  trong 20:50–21:10) mà KHÔNG báo danh được. `35b853210770` (UdaiTaxim) chắc chắn
  nằm trong đó — truy vết nó làm gì trong cửa sổ báo danh.
- `78ed763c77e8` (DioBrando) và `fbddce991a31` (TiểuNgưNhi): đếm
  `COMBAT_CAST_SENT` theo `plan.Target.Kind` — bao nhiêu đòn vào NGƯỜI (Kind=1),
  bao nhiêu vào NPC (Kind=0)? Đây là câu hỏi vận hành nhấn mạnh.

Nền tảng đã biết: bản đồ chiến trường `map_id=1638`; điểm báo danh
`{181,184},{182,185},{183,186},{257..262},{282,283}`; ô trap cổng Hậu Doanh trong
`tongkim_battlefield.go:tongKimGateTrap`; cổng server là
`server/Gameserver/script/mission/battle/battle_trap.lua:68-104` `_BaseToOuter`,
đòi (a) có tổ đội, (b) không hai thành viên trùng cả `nFaction` lẫn `nRouteId`,
(c) đủ 5 giây `TIME_DEATHWAIT`; qua được thì server gọi `TransTo` +
`SetFightState(1)` + `AddSkillState(786, …, 6 giây)`.

### M8. 300 bot chạy không mượt bằng 60

> *"Có vẻ 300 nhân vật thì FSM điều phối PK không được mượt lắm nhỉ. thấy không
> được như 60 nhân vật. Có cách nào tối ưu không."*

Phải ĐO, không suy đoán (luật dự án: cơ chế đúng ≠ nút thắt):
- So hai lát cắt: (a) `19:33 → 19:50` (bot đang vào dần) và (b) `21:30 → 21:45`
  (đủ 300). Với mỗi lát: `COMBAT_CAST_SENT` / char_id / phút,
  `PK_IDLE_NO_TARGET` / char_id / phút, số `PACKET_CIRCUIT_BREAKER_OPEN`.
- Số char_id online theo từng 5 phút (dùng `WORLD_ENEMY_SCAN` hoặc `BOT_STATS`).
- `PACKET_CIRCUIT_BREAKER_OPEN` theo phút, theo `lane=`, theo `protocol=`, và bao
  nhiêu char_id duy nhất bị chặn.

Manh mối mạnh nhất: **đói ảnh chụp**, không phải đói CPU.
`REFRESH_NPC_SNAPSHOT reason=npc_full_snapshot_required` 910 lần, và
`fight_mode=-1 pk_mode=-1` (tức bot KHÔNG BIẾT cờ của chính mình) trên gần như
mọi dòng trace. Vòng đồng bộ npc của server là round-robin mỗi khung hình một npc
mỗi region — 300 người trong vài region thì vòng đó rất chậm.
Đọc `governed_sender.go`, `governors.go`, `packet_limiter.go`, `weighted_limiter.go`,
`operation_limiter.go`, và trong `tools/loginprobe/session.go` tìm
`runtimePacketLimiter`, `gsPacketBudget`, `secureSender`, `sendThrottleLogInterval`
(`PACKET_CIRCUIT_BREAKER_OPEN` sinh ở `session.go:658`, **đã bị rate-limit 1
dòng/phiên/khoảng**, nên số thật cao hơn nhiều).
Câu hỏi chốt: ngân sách gói là TOÀN CỤC hay theo từng bot? Nếu là hằng số toàn
cục thì với 300 bot mỗi bot còn bao nhiêu?

### M9. GS9 treo lúc kết thúc trận

> *"Check log GS9 lúc kết thúc trận tống kim. 21h45 bị treo rồi."*

`D:/Soucre/dev_kiemthe/server/Gameserver/log/2026_09_07/` — tìm tệp của GS9, đọc
`21:40 → 21:55`, tìm crash / deadlock / exception / timeout / tick chậm. Đối chiếu
`Gamecenter/log/gamecenter/2026_09_07/`. Log bot cũng dừng đúng `21:47:03` — kiểm
xem bot mất kết nối trước hay sau khi GS treo (`SOAK_SESSION_END`,
`GS_GAMECODE_SESSION_SUMMARY`, `BOT_SESSION_RECOVERY_*`). Báo cáo nguyên văn 10–20
dòng nghi vấn.

---

## 4. Cách làm được phép

- **Được dùng tối đa 5 subagent ** để đọc log / query DB / ghép ma trận
  log × DB × thời gian × nhân vật. Chúng chỉ TRẢ SỐ LIỆU; Agent chính tự phân tích
  và tự sửa code.
- Giao mỗi subagent một brief có: bảng chỉ mục log §1.1, đường dẫn `charmap.tsv`,
  char_id cụ thể, cửa sổ thời gian cụ thể, và định dạng báo cáo bắt buộc
  (Kết luận / Bằng chứng là dòng log thật / file:line đã đọc / Số liệu).
  Cấm subagent đề xuất bản vá.
- Bắt subagent luôn giới hạn output: `grep -h 'ts=…T20:0[2-8]' <tệp> | grep EVENT | head -50`.
  Cấm `cat` cả tệp, cấm dùng Read tool trên log.
- Chia việc gợi ý: (1) M1+M3, (2) M2+M5, (3) M4, (4) M6+M7, (5) M8+M9.

## 5. Đầu ra mong đợi

1. Với mỗi mục M1–M9: kết luận có số liệu, hoặc câu "không đủ bằng chứng" —
   **không đoán**.
2. Bản vá cho những mục đã đủ bằng chứng, kèm dấu `[FIX_* 2026-09-…]` và comment
   tiếng Việt nói TẠI SAO + số đo.
3. `go build ./...` và `go vet ./bot-runtime/botbehavior/...` sạch.
4. Báo cáo trung thực: làm gì, chưa làm gì, cái gì còn bỏ ngỏ. Không nói "xong"
   cho thứ chưa chạy được trong game.
5. Nếu sửa Lua server → cập nhật `Lua.md`. Nếu thêm config/env → cập nhật
   `tools/loginprobe/main.go` allowlist + `build/loginprobe.env.example` +
   `context.md` §6.
