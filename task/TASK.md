# 📋 TASK TỔNG — Phiên làm việc verify & sửa FSM + GameState

> File này là **state chung giữa các phiên**. Hết quota → phiên sau đọc file này
> để biết đang làm tới đâu. Cập nhật NGAY sau khi xong mỗi task con.
>
> Cập nhật lần cuối: 2026-09-06 (phiên 1 — ĐÃ XONG 7/7 task chính)
>
> ✅ `go build ./...` sạch · `go vet ./...` sạch · `go test` gamestate+botbehavior PASS
> · 5/5 test đối soát MySQL 5.5.15 THẬT PASS

## 🎯 Bối cảnh

Commit `78f3544` (GPT làm) thêm toàn bộ tầng lưu state MySQL (`gamestate`),
persistence queue, đối soát `wsjx_nameserver`, và nối vào FSM botbehavior.
Cần verify lại, sửa lỗi, và mở rộng theo yêu cầu vận hành.

## 📊 Trạng thái tổng

| # | Task | Trạng thái |
|---|---|---|
| 1 | 🔎 Verify FSM ↔ DB (gamestate + botbehavior) | ✅ XONG — tìm & sửa 11 lỗi |
| 2 | 🐛 Fix loginprobe.exe tắt ngay khi khởi động | ✅ CODE ĐÃ SỬA (còn 1 việc vận hành: tạo user MySQL) |
| 3 | 🔬 Verify E:\tesst\KiemTheMonitor (KHÔNG BUILD — có virus) | ⬜ CHƯA |
| 4 | 📄 Verify lại analyze.md (do GLM viết — không tin tưởng) | ✅ XONG — trích dẫn ĐÚNG, kết luận SAI |
| 5 | 🔧 Sửa logic có vấn đề / lỗ hổng | ⏳ ĐANG LÀM (đã sửa B2,B3,B4,B6,B7,B8,B9) |
| 6 | 📝 Duy trì file task này | ✅ ĐANG DUY TRÌ |
| 7 | 🧠 Tra session cũ + memory để biết ý đồ dự án | ⚠️ KHÔNG CÒN SESSION CŨ (xem ghi chú) |

## 📌 Ghi chú / phát hiện

### 🔥 Task 2 — Nguyên nhân loginprobe.exe tắt ngay (ĐÃ XÁC MINH BẰNG THỰC NGHIỆM)

Chạy thật `buildot-platform-diagnostic\loginprobe.exe` → thoát ngay, stderr:

```
STARTUP_ERROR error="connect account database: Error 1045 (28000):
Access denied for user 'bot_writer'@'localhost' (using password: YES)"
```

Môi trường server thật (đã đo trực tiếp qua MySQL, chỉ đọc):

| Mục | Giá trị đo được |
|---|---|
| MySQL version | **5.5.15** ⚠️ |
| User trong `mysql.user` | **CHỈ có `root@localhost`** — KHÔNG có `bot_writer` |
| `wsjx_nameserver.rolename` | 1 dòng (`Administrator`) — server mới |
| `wsjx_nameserver.tongname` | 0 dòng |
| `jxaccount.account` | 2 dòng |
| `wsjx_botstate` | **CHƯA TỒN TẠI** (chết trước khi kịp tạo) |

**Kết luận: KHÔNG phải do nameserver trống.** Bot chết ở bước kết nối DB tài
khoản (`bot_writer`) — xảy ra TRƯỚC cả `openGameStateStore`, nên `wsjx_botstate`
không bao giờ được tạo. Nhưng khi sửa xong credential thì sẽ đâm ngay vào 3 lỗi
bên dưới.

### 🐛 Bug list đã xác minh

| ID | Mức | Mô tả | Bằng chứng |
|---|---|---|---|
| **B1** | 🔴 Fatal | User MySQL `bot_writer` không tồn tại → `STARTUP_ERROR` rồi thoát; double-click thì cửa sổ đóng luôn nên không đọc được lỗi | log chạy thật |
| **B2** | 🔴 Fatal | 5 bảng (`kin`, `kin_member`, `tong`, `tong_kin`, `pending_op`) khai báo **2 cột TIMESTAMP có CURRENT_TIMESTAMP** → MySQL 5.5 **Error 1293** | chạy thử DDL trên schema tạm |
| **B3** | 🔴 Fatal | `state_daily`.`extra` **JSON** → MySQL 5.5 chưa có kiểu JSON → **Error 1064** | chạy thử DDL |
| **B4** | 🔴 Fatal | `loadHourly` dùng `COALESCE(ts,'1970-01-01')` → MySQL trả VARCHAR → `Scan error ... []uint8 into *time.Time` | chạy thử query |
| **B5** | 🟠 Thiết kế | `openGameStateStore` lỗi ⇒ **giết cả tiến trình fleet**. Sai: DB state hỏng thì nên chạy suy giảm, không được chết | `application.go:119` |
| **B6** | 🟠 Logic | Purge nameserver: DB bot rỗng vẫn đi dò nameserver rồi log WARN. Đúng ra: **2 DB đều trắng ⇒ bắt đầu từ 0, im lặng** | `nameserver.go` |

> Kết quả chạy thử DDL trên MySQL 5.5.15 (schema tạm đã DROP sau khi đo):
> OK: `bot_config`, `kin_friend`, `state_permanent`, `state_monthly`,
> `state_hourly`, `activity_schedule` — FAIL: `kin`, `kin_member`, `tong`,
> `tong_kin`, `state_daily`, `pending_op`.

## 📏 Phạm vi đã verify (nói thật, không nói quá)

- ✅ **Tầng `gamestate` verify KỸ**: đối soát trực tiếp trên MySQL 5.5.15 thật —
  DDL, ghi/đọc mọi loại state, persistence queue, hàng rào PENDING, purge nameserver.
- ✅ **Biên FSM ↔ DB verify KỸ**: `state_store.go`, `login_sequence.go`,
  `hourly_chain.go`, `daily_memory.go`, `activity_traffic.go`, `party_session.go`,
  `onboard.go` (fence), `organizer.go` (fence).
- ⚠️ **CHƯA audit hết ~100 file trong `botbehavior/`** — mới soi các file commit
  `78f3544` chạm vào và các file liên quan trực tiếp tới DB. Các luồng chiến đấu
  (`phase6_*`, `self_defense_*`, `tongkim_*`, `bhd_*`) mới đọc để ĐỐI CHIẾU với
  KiemTheMonitor, chưa audit từng dòng.

## ⚠️ Ràng buộc bắt buộc

- ❌ **KHÔNG build/chạy gì trong `E:\tesst\KiemTheMonitor`** — có virus. Chỉ đọc.
- ❌ Không reset/revert worktree đang dirty.
- ✅ `gofmt -w` + `go build ./...` + `go vet ./...` trước khi kết thúc.


---

## ✅ ĐÃ SỬA TRONG PHIÊN 1

| Bug | File | Nội dung sửa |
|---|---|---|
| B2 | `gamestate/schema.go` + `store.go` + `queue.go` | `created_at`/`joined_at` của `kin`,`kin_member`,`tong`,`tong_kin`,`pending_op` đổi `TIMESTAMP DEFAULT CURRENT_TIMESTAMP` → `DATETIME NULL`, INSERT tự ghi `NOW()` (ON DUPLICATE không đụng ⇒ vẫn idempotent) |
| B3 | `gamestate/schema.go` | `state_daily`.`extra`: `JSON` → `TEXT` |
| B4 | `gamestate/store.go` `loadHourly` | Bỏ `COALESCE(ts,'1970-01-01')`, đọc NULL bằng `sql.NullTime` + `nullTimeValue()` |
| B7 | `gamestate/store.go` `SetDailyExtra` | Bỏ `JSON_SET()` (chỉ có từ MySQL 5.7) — merge map trong Go rồi ghi trọn cột |
| B6 | `gamestate/nameserver.go` | `PurgeDeletedRoles` đọc TRACKED trước; DB bot rỗng ⇒ **về ngay, không chạm nameserver** (đúng ý "2 DB trắng thì bắt đầu từ 0"). Thêm ưu tiên dò đúng `rolename.RoleName`, và chặn tập đọc bị cắt cụt (`nameserverReadCap`) |
| B8 | `botbehavior/onboard.go`, `organizer.go`, `state_store.go`, `gamestate/queue.go` | **Lỗ hổng liveness**: fence `COMPLETED`/`PENDING` cũ trong DB làm FSM onboarding kẹt VĨNH VIỄN. Nay tách "DB có bản ghi cũ" khỏi "MySQL hỏng" (`OpBlockedByRecord`); bản ghi cũ nhường cho bằng chứng server, MySQL hỏng thì chặn tối đa `fenceBlockTimeout=5m` rồi đi tiếp kèm log lớn |
| B10 | `gamestate/store.go` | 🔴 **MySQL 5.5 KHÔNG nhận phần lẻ giây** (`.7278502`) → `Error 1292` cho MỌI lượt ghi `state_hourly` + `state_monthly`; queue retry 8 lần rồi park ⇒ cường hóa/sửa đồ/tẩy pk/check hành trang/trận pháp/phi phong **KHÔNG BAO GIỜ được lưu**. Thêm `sqlSecond()` cắt về giây nguyên ở cả cache lẫn DB |
| B11 | `gamestate/nameserver.go` | Rào 50% chặn cả khi đã dò đúng bảng chuẩn `rolename.RoleName` ⇒ fleet nhỏ xóa vài nhân vật là state kẹt lại vĩnh viễn. Nay chỉ áp rào cho tập dò heuristic (`trusted` flag) |
| B9 | `botbehavior/organizer.go` | Bỏ lượt gọi `BeginOp` bị lặp 2 lần (2 round-trip MySQL đồng bộ trên đường phát gói) |
| B1 | `loginprobe/startup_hint.go` (mới), `main.go` | `STARTUP_ERROR_HINT`: dịch lỗi khởi động thành hướng dẫn hành động (double-click đóng cửa sổ thì ít nhất log có câu trả lời) |
| B5 | `loginprobe/application.go`, `gamestate.go`, `main.go` | Thêm `BOT_GS_STATE_OPTIONAL=true` — đường thoát chạy suy giảm khi DB state hỏng (mặc định VẪN chết, đúng luật core §4) |

### ⚠️ VIỆC VẬN HÀNH PHẢI LÀM (không sửa bằng code được)

MySQL của server **chưa có user `bot_writer`**. Phải tạo trước khi loginprobe chạy được:

```sql
CREATE USER 'bot_writer'@'localhost' IDENTIFIED BY '<mật khẩu trong loginprobe.env>';
GRANT SELECT, INSERT, UPDATE ON `jxaccount`.* TO 'bot_writer'@'localhost';
FLUSH PRIVILEGES;
```

(hoặc đổi `BOT_DB_USER`/`BOT_DB_PASSWORD` trong `loginprobe.env` sang user đã có).

Ngoài ra `BOT_GS_INI` đang bị **comment** trong `buildot-platform-diagnostic\loginprobe.env` —
hiện vẫn dò ra vì gói nằm trong cây `D:\Soucre\dev_kiemthe\`, nhưng copy gói đi máy khác là hỏng.
Nên bỏ comment và trỏ đường dẫn tuyệt đối.


---

## 🧪 KIỂM CHỨNG TRÊN DB THẬT (MySQL 5.5.15 của server)

Chạy end-to-end tầng `gamestate` trên schema tạm `wsjx_botstate_e2e` (đã DROP sau khi đo).

**Trước khi sửa:**
```
FLUSH ok=false retries=6 parked=3
  last_error=Error 1292 Incorrect datetime value '2026-09-06 03:21:31.7278502'
REOPEN hourly.enhance=0001-01-01  level_seen=0   ← MẤT SẠCH
REOPEN monthly_valid=false                        ← MẤT SẠCH
```

**Sau khi sửa:**
```
OPEN_OK schema=wsjx_botstate_e2e
PURGE_EMPTY purged=0 checked=true err=<nil>        ← 2 DB trắng ⇒ im lặng, bắt đầu từ 0 ✅
BEGIN_OP ok / BEGIN_OP_REPEAT ok (idempotent)      ✅
FLUSH ok=true retries=0 parked=0 last_error=<nil>  ✅
REOPEN permanent.faction=true                      ✅
REOPEN hourly.enhance=2026-09-06T03:27:12Z level_seen=42 ✅
REOPEN monthly_valid=true                          ✅
REOPEN kin members=1 friends=1 / tong kins=1       ✅
HYDRATE craft=true youlong=3 extra=map[boon.blessing:7 youlong.credited:12] ✅
BEGIN_AFTER_COMPLETE blocked_by_record=true        ✅ (phân loại đúng)
PURGE_WITH_DATA purged=1 checked=true err=<nil>    ✅ (role không có trong nameserver ⇒ dọn)
```

`go build ./...` sạch, `go vet` sạch, `go test ./bot-runtime/gamestate/` PASS.

---

## 🔬 TASK 3 — KiemTheMonitor: áp dụng được gì?

> Chỉ ĐỌC. Không build, không chạy, không mở file nhị phân. Đã tuân thủ.

### Kiến trúc của nó vs. của mình — khác BẢN CHẤT

| | KiemTheMonitor (KT2) | Bot của mình (KT1) |
|---|---|---|
| Cách tác động | Inject DLL vào **game client thật**, gọi hàm native, hook WNDPROC | **Không có client**. Go gửi thẳng gói `c2s_npcskill` 17 byte tới GameServer |
| Nguồn "nhìn thấy" | `ReadProcessMemory` mảng NPC của client, làm mới 50–180ms | Gói đồng bộ server đẩy về (`gsworld`) |
| Pathfinding | Client tự lo (`me.AutoPath`) | **Mình phải tự tính** (`mapdata`, `mover.go`) |
| Quy mô | 1–vài client trên 1 máy | ~300 phiên trong MỘT tiến trình |

⇒ **Toàn bộ phần cơ chế KHÔNG áp dụng được**: không có process game để inject,
không có hàm native để gọi, shared memory / WNDPROC hook vô nghĩa.
Chỉ **luật ra quyết định** là đáng soi.

### Đối chiếu từng luật ra quyết định

| Luật của họ | Mình đã có chưa | Kết luận |
|---|---|---|
| Đòn không ăn → đổi mục tiêu (`LagTargetTracker`: máu không đổi 1200ms → cấm 5s) | ✅ `phase6_no_effect.go` — **5 đòn** không mất máu → cấm 15s | Của mình ĐÚNG SPEC hơn (vận hành yêu cầu "5 lần"), và có gating bằng vitals của server. Giữ nguyên |
| Xoay bãi train nhiều tọa độ | ✅ `training_controller.go` (2940 dòng) + `training_spot_board.go` (678 dòng) — chia theo **chỗ đứng**, có ranking theo chức vụ bang | Của mình phức tạp hơn hẳn (họ chỉ `(i+1) % n`). Không có gì để học |
| Giữ mục tiêu (goal tracker), nhả khi server báo mã lỗi | ✅ `phase6_targeting.go` + `phase6_banned` | Đã có |
| Bỏ qua quái phản đòn (`ReflectMonsterCatalog`, buff id 3170/3208/3282/3370/3673/4521) | ❓ **CHƯA KIỂM TRA HẾT** | 🔎 **Đáng xem** — xem "Việc còn bỏ ngỏ" |
| Chạy trốn khi máu thấp theo **vector ngược trọng tâm bầy quái** | ✅ `phase6_survival.go` có sinh tồn; hướng chạy thì chưa đối chiếu | 🔎 Đáng xem — ý tưởng hình học này rẻ và hay |
| Buff theo **interval cố định** | ✅ Của mình theo **thời hạn thật của buff** (`phase6_buff.go`) | Của mình ĐÚNG hơn. Vận hành đã chốt: buff lại khi HẾT HẠN, không phải theo hồi chiêu |
| Tự vệ / phản kháng khi bị đánh | ❌ **HỌ KHÔNG CÓ** (đã grep `Retaliat/UnderAttack/AttackedBy/DamageTaken` → 0 kết quả) | Của mình có `self_defense.go` (1672 dòng) + `self_defense_retaliate.go` (929 dòng). **Không học được gì ở đây cả** |

### Kết luận task 3

Project đó là **bot tấn công một chiều**, không biết mình đang bị đánh.
Phần "PK mượt" của nó đến từ **cơ chế** (gọi hàm native của client, để engine
game tự lặp đòn) chứ không phải từ **logic** — và cơ chế đó mình không dùng được.

Về logic ra quyết định, bot của mình **đã đi trước** ở hầu hết mọi mục.

---

## 📄 TASK 4 — Verify analyze.md (GLM viết)

### Phần TRÍCH DẪN: đã đối chiếu, ĐÚNG

Đã tự mở file gốc kiểm 5 khẳng định quan trọng nhất — **khớp nguyên văn**:

| Khẳng định trong analyze.md | Kết quả đối chiếu |
|---|---|
| `TrainingRouteSettings(Enabled, Radius=600, EmptyMonsterDelayMilliseconds=1500, Points)` | ✅ đúng nguyên văn |
| 5 intent `Wait/MoveToPoint/FightAtPoint/HoldEmptyPoint/AdvancePoint` | ✅ đúng |
| `LagTargetTracker` quan sát 1200ms → skip 5s | ✅ đúng (`AutoCombatService.cs:102-103`) |
| `ReflectMonsterCatalog` buff id 3170/3208/3282/3370/3673/4521 | ✅ đúng nguyên văn |
| `CombatTargetPolicyResolver` bật PvP ⇒ tắt quái/boss | ✅ đúng |

### Phần KẾT LUẬN (§8.3 "Bot KT1 của bạn đang CHẬM"): ❌ SAI TIỀN ĐỀ

§8.3 khuyên 5 điều. **4/5 dựa trên giả định sai rằng bot của mình inject vào
game client** — trong khi mình là bot gói tin headless:

| Lời khuyên | Vấn đề |
|---|---|
| #1 "Hãy gọi **hàm cast native** thay vì mô phỏng thao tác" | ❌ Mình **đã** gửi đúng gói `c2s_npcskill` 17 byte mà client gốc gửi — đó CHÍNH LÀ định dạng dây. Không có "hàm native" nào để gọi vì không có process client |
| #2 "Pipe chậm, dùng **shared memory + WNDPROC hook**" | ❌ Vô nghĩa. Đường lệnh của mình là **socket TCP tới GameServer** |
| #3 "Đọc thẳng NPC array 50–180ms, **cache snapshot 1.5s**" | ❌ **NGUY HIỂM**. `phase6_freshness.go` đã ĐO được: GameServer đồng bộ NPC theo round-robin, `GAME_FPS=18`, mỗi NPC chỉ được làm mới **mỗi 5–10 giây**. Áp hạn 1.5s là gạch sạch ứng viên → "chạy tới tọa độ rồi đứng im". Đây đúng là lỗi đã sửa ở `[FIX_FRESHNESS_SINGLE_SOURCE 2026-09-04]` — **làm theo là tái sinh lại bug cũ** |
| #4 "progress watchdog + lag skip" | ⚠️ Ý đúng, **mình đã có** (`phase6_no_effect.go`) |
| #5 "Bật kênh **native auto-fight** (`AutoAi`) để game tự lặp đòn" | ❌ `AutoAi` là Lua phía CLIENT. Không có client. Làm phía server thì phải sửa Lua — trái luật core §2 (chỉ sửa Lua khi client không có đường) |

Bảng tham số §7 (poll 50ms, radar 50–180ms) cũng **không dùng được**: đó là số
của 1 client trên 1 máy. Mình chạy ~300 phiên trong một tiến trình
(`taskPollInterval = 500ms`), copy số của họ là tự đốt CPU.

**Kết luận: dùng analyze.md như BẢN ĐỒ tra cứu code KiemTheMonitor thì được
(trích dẫn chính xác). Đừng dùng §7 và §8.3 làm chỉ đạo kỹ thuật.**

---

## 🧠 TASK 7 — Session cũ

`C:\Users\-ANONYMOUS-\.claude\projects\` chỉ còn **DUY NHẤT session hiện tại**.
Thư mục `memory/` trống trơn. Session cũ đã mất theo lần cài lại Windows.

Session share qua claude.ai thì phía Claude Code local không đọc được — nếu cần,
phải copy nội dung vào một file trong repo.

**Ý đồ dự án hiện tại vẫn tra được từ:** `Agent.md` (7 luật core), `context.md`
(bản đồ kỹ thuật), `Lua.md` (log sửa Lua), `phase10/`, và PROMPT của GPT nằm
trong đề bài phiên này.

**Đã ghi lại 4 memory** cho phiên sau (`memory/` + `MEMORY.md`):
`mysql-55-server-constraint`, `gamestate-empty-db-startup`,
`kiemthemonitor-virus-readonly`, `analyze-md-provenance`.

---

## 🧪 TEST ĐỐI SOÁT DB THẬT (mới thêm)

`bot-platform/bot-runtime/gamestate/mysql_live_test.go` — **chỉ test tầng DB
state, không test FSM** (đúng ý vận hành).

Mặc định `t.Skip` nên `go test ./...` trên máy không có server vẫn xanh. Chạy:

```
cd bot-platform
BOT_GS_STATE_TEST_INI="D:\Soucre\dev_kiemthe\server\Gameserver\GS1servercfg.ini" \
  go test ./bot-runtime/gamestate/ -run TestLive -v
```

Test tự tạo schema tạm `wsjx_botstate_t<PID>` và `DROP` ở cuối —
**không bao giờ chạm `wsjx_botstate` của vận hành.**

| Test | Bắt được lỗi gì |
|---|---|
| `TestLiveSchemaAppliesOnServerMySQL` | Error 1293 / 1064 — bảng không tạo được trên MySQL 5.5 |
| `TestLiveTimeWritesSurviveRoundTrip` | Error 1292 phần lẻ giây + lỗi Scan `COALESCE` — state giờ/tháng bị mất |
| `TestLiveFenceLifecycle` | Hàng rào PENDING→COMPLETED + phân loại `OpBlockedByRecord` |
| `TestLiveEmptyDatabasesStartFromZero` | DB trắng phải đi qua im lặng |
| `TestLivePurgeRemovesRolesMissingFromNameserver` | Nhân vật client đã xóa phải bị dọn |

Kết quả chạy thật 2026-09-06: **5/5 PASS** trên MySQL 5.5.15.

---

## ⏭️ VIỆC CÒN BỎ NGỎ (phiên sau làm tiếp)

1. 🟡 **Quái phản đòn** — KiemTheMonitor có `ReflectMonsterCatalog` bỏ qua quái
   có buff phản sát thương. Bot mình **CHƯA có** (đã grep, không thấy).
   KT1 có tồn tại khái niệm này: `gsfightplan/skilltable_generated.go:2460`
   → skill ID 802 "Kháng phản đòn" class `npc_dmgrt_recieve_p`.
   ⇒ Cần tra `old_src` tìm class `npc_dmgrt*` phía quái để biết ID buff phản
   đòn của KT1 (ID 3170/3208/... của họ là của KT2, KHÔNG dùng lại được).
   Hiện tại `phase6_no_effect.go` (5 đòn không mất máu → đổi mục tiêu) đã che
   được phần lớn tác hại, nên đây là tối ưu chứ không phải lỗi.

2. 🟡 **Hướng chạy trốn khi máu thấp** — họ tính vector ngược trọng tâm bầy
   quái (`TeleportEscapeGeometry`). Chưa đối chiếu `phase6_survival.go` xem
   mình chọn hướng thế nào. Ý tưởng rẻ và hay, đáng xem.

3. 🟡 **Backstop theo THỜI GIAN cho "đòn không ăn"** — `phase6_no_effect.go`
   chỉ đếm theo SỐ ĐÒN ĐÃ GỬI. Nếu vì lý do gì đó bot ngừng gửi đòn (hết mana,
   bị khoá lane) thì witness không tiến, mục tiêu không bao giờ bị cấm.
   Chưa thấy xảy ra trong log, nên chỉ ghi nhận.

4. 🟠 **`BOT_GS_INI` đang bị comment** trong `build\bot-platform-diagnostic\loginprobe.env`.
   Hiện vẫn dò ra vì gói nằm trong cây `D:\Soucre\dev_kiemthe\`, nhưng copy gói
   sang máy khác là hỏng ngay. Nên bỏ comment, ghi đường dẫn tuyệt đối.

5. 🔴 **Phải tạo user MySQL `bot_writer`** — xem mục "VIỆC VẬN HÀNH" ở trên.
   Chưa làm thì loginprobe vẫn tắt ngay khi mở, không liên quan gì tới code.

---

## 📊 ĐÁNH GIÁ THIẾT KẾ: state vĩnh viễn vào DB — ưu/nhược + hiệu suất

### Số đo THẬT trên MySQL 5.5.15 của server (schema tạm, đã DROP)

| Đường | Chi phí đo được | Chặn bot? |
|---|---|---|
| `store.Permanent()` đọc cache | **48 ns**/lượt | không |
| `store.HourlyState()` đọc cache | **61 ns**/lượt | không |
| `MarkHourly()` enqueue ghi nền | **997 ns**/lượt | không |
| Throughput writer đơn | **~3.780 ghi/giây** | — |
| `HydrateRole` (1 lần/role/ngày) | 194 µs tb · p95 622 µs | có, không đáng kể |
| **`BeginOp` (ĐỒNG BỘ trên đường FSM)** | **1,55 ms** tb · p95 2,2 ms | **CÓ** |
| **300 bot `BeginOp` đồng thời** | tổng 91 ms — **mỗi bot chờ tb 47 ms, p95 86 ms** | **CÓ** |
| `Open` lần đầu (tạo DB + 12 bảng) | 103 ms | 1 lần |
| `Open` lại khi DB có ~500 role | 16 ms | 1 lần |

### 🔎 Phát hiện: bảng `state_permanent` hiện là **GHI-MỘT-CHIỀU**

`grep '\.Permanent('` toàn repo → **không có caller nào ngoài package `gamestate`**.
9 cột được GHI ở 10 chỗ (`onboard.go`, `organizer.go`, `login_sequence.go`)
nhưng **không FSM nào ĐỌC lại để bỏ qua bước**.

⇒ Yêu cầu II.3 "nhân vật đã làm rồi thì không bao giờ kích hoạt state này nữa"
**chưa được thực thi bởi bảng này**. Cái đang thực sự chặn lặp là:
1. **Bằng chứng server** (snapshot nói `nFaction == 0` thì mới vào bước nhập môn);
2. **Hàng rào `pending_op`** (PENDING/COMPLETED).

Ngược lại, `state_daily` và `state_hourly` **CÓ** được đọc làm cổng:
- `state_daily` → `gameStateHydrateDaily` nạp ngược vào `dailyRoleMemory` cũ →
  `dailyRoleDone()` gate (`daily_boon.go:323`). **Đây là cách làm ĐÚNG**: không
  dựng cổng mới, chỉ khiến cổng CŨ sống sót qua restart.
- `state_hourly` → `gameStateHourlyMaintenanceDue()` đọc trực tiếp.

**Khuyến nghị:** GIỮ `state_permanent` ở dạng ghi-một-chiều (nhật ký + đầu vào
purge). Biến nó thành cổng chặn là tự rước rủi ro: một dòng DB sai sẽ khoá
vĩnh viễn một bước mà bằng chứng server nói là CHƯA làm — đúng lớp lỗi đã phải
sửa ở B8. Bằng chứng server luôn mạnh hơn một dòng DB.

### 🟡 Chi phí mới trên đường nóng mà bản cũ KHÔNG có

`ActivityTrafficActive()` + `ActivityTrafficImminent()` mỗi hàm **copy toàn bộ
slice entries** (`activity_traffic.go:83, 118`). Chúng được gọi:
- `bot.go:1933` → `loginSeq.Observe` → `activityWindowNear` → **2 copy**
- `bot.go:1942` → `partySessionTick` → **2 copy**

⇒ **4 copy slice / bot / tick**. Ở 300 bot × 2 tick/giây ≈ **2.400 copy/giây**
(~1 MB/s rác cho GC). Không chết ai, nhưng sửa gần như miễn phí: lọc ngay trong
vùng khoá thay vì copy rồi mới lọc. **Chưa sửa** — ghi vào việc bỏ ngỏ.

---

# 🧾 MA TRẬN VERIFY 13 MỤC PROMPT CỦA GPT (đợt 2 — soát có hệ thống)

> Đợt 1 tôi chỉ soi tầng DB + biên FSM↔DB rồi báo cáo — **báo cáo đó hẹp hơn
> đề bài**. Đây là đợt soát đủ 13 mục, mỗi dòng kèm bằng chứng file:line.

| Mục | Nội dung | Trạng thái | Bằng chứng |
|---|---|---|---|
| **I** | Xóa sạch luật core cũ | ✅ | `git show 78f3544 --stat`: `MEMORY.md −359`, `CLAUDE.md −318`; `Agent.md` mới 124 dòng |
| **II** | Thiết kế DB MySQL | ✅ **+ sửa 7 lỗi** | Đo trực tiếp trên MySQL 5.5.15; xem bug list B2/B3/B4/B7/B10 |
| **III** | Trình tự khi nhân vật online (1→5) | ✅ | `login_sequence.go:39-79` chạy đúng thứ tự vĩnh viễn→tộc/bang→ngày→giờ |
| **IV** | 8 luồng tách rời, multiple | ✅ | `party_session.go:36-64` khai 8 `partyFlowID`; `partyDissolveTick` (:511) là luồng giải tán riêng |
| **V.1** | Tống Kim | ✅ | báo danh 10′ (`tongKimSignupDuration`); reconnect **3 vòng × 30s** (`tongKimRearCampInviteRounds/Grace`, `[FIX_TK_RECONNECT_INVITE]`); **nghỉ 5s hậu doanh** (`tongKimGateRestReady`, movement:247); **cổng giờ mở PK** (`phase() != "ACTIVE"`, :276); **cấm phù** (`pk_transport.go:22`) |
| **V.2** | Săn boss | ✅ | `worldboss_controller.go` + `world-boss.tsv` ledger có `worldBossDefeated/Exhausted/Discovered` (:1036-1047); chia boss `assignedLevel` (:940); **càn khôn phù ĐƯỢC PHÉP** — world boss đã bị gỡ khỏi chốt cấm (`[FIX_TALISMAN_VLCT_ALLOWED 2026-09-04]`) |
| **V.3** | Bạch Hổ Đường | ✅ | boss thủ lĩnh từng tầng (`baihutang_def.lua:395-413`); **"hoàn tất hai vòng quét"** (:99, :163); leader chết → thử qua cửa **10s/lần** (:20); travel chỉ `AllowCarriage` = xa phu |
| **V.4** | Train | ✅ | `idlePartyPlan()` = aura+follow+**pk_single**+self_defense+scan+timed_buff; **20 cục Cửu chuyển** (`self_defense_revive_pill.go:62`, `errRevivePillExhausted` :132) |
| **VI** | Giả lập 100% client | ⚠️ **spot-check** | Đúng gói gốc: `gscombat/protocol.go:53` `c2s_npcskill` 17 byte, `:362` `c2s_playerrevive`; đối chiếu `qiankunfu.lua:80-83` ở `follow.go:980`. **Chưa audit hệ thống toàn bộ packet** |
| **VII** | Sửa Lua server | ✅ **kiểm trên file THẬT** | `server/.../battle/mission.lua:235-240,260-265`: `TeamApplyLeave()` **bị comment chứ không xóa**, có `[BOT_LUA_EDIT 2026-09-05]`. BHD: grep `baihutang_*.lua` → **không có** logic mất tổ đội ⇒ Lua.md nói đúng |
| **IIX** | Cập nhật Agent/claude/context/Lua.md | ✅ | 4 file đủ; tôi bổ sung `context.md §2.0` (ràng buộc MySQL 5.5) + `§6 BOT_GS_STATE_OPTIONAL` |
| **IX** | Persistence queue | ✅ **+ sửa 3 lỗi** | không drop (park + retry 30s), idempotent, PENDING→COMPLETED, flush khi tắt. Đo: ~3.780 ghi/giây |
| **X** | Hiệu năng | ✅ **đã đo** | xem bảng số đo phía trên |
| **XI** | Tự tạo DB + table | ✅ **sau khi sửa** | trước khi sửa: 6/13 bảng KHÔNG tạo được trên 5.5 |
| **XII** | Nối vào FSM | ✅ **+ sửa lỗ hổng kẹt** | B8 — fence cũ khoá FSM vĩnh viễn |
| **XIII** | Log cực chi tiết từng FSM | ✅ | `TASK_STATE_CHANGE` **24 cột** (trigger/block reason, lease, activity binding, receipt, result) + **20 sự kiện `FLOW_*`**: `FLOW_SCAN_ENGAGE` (khoảng cách, loại mục tiêu), `FLOW_SCAN_NO_EFFECT_SWITCH` (số đòn, ban_ms), `FLOW_SELF_DEFENSE_ATTACKED` (attacker id, identity_proven), `FLOW_DEATH`, `FLOW_PLAN_SWITCH` (flows/travel/party_required) |

## 🆕 B12 — Cột `allow_*` trong DB là CẤU HÌNH CHẾT

`grep` toàn repo: trong 5 cột travel policy, **chỉ `AllowMountCombat` được đọc**
(`bot.go:1982`, `task_adapters.go:1850`).
`AllowQiankun` / `AllowTeleport` / `AllowCarriage` / `AllowMount` được ghi vào DB,
đọc lại từ DB, gán vào `plan.Travel`… rồi **không ai dùng**.

Luật vẫn ĐÚNG vì đường cũ `pk_transport.go:20-61` mới là chỗ thực thi thật.
Nhưng đây là **núm điều khiển giả**: vận hành sửa `allow_qiankun` trong DB sẽ
thấy giá trị đổi trong log `ACTIVITY_TRAFFIC_NEXT` mà hành vi không đổi chút nào.

**Đề xuất:** hoặc nối `plan.Travel` vào `pkTransportRestricted`, hoặc bỏ 4 cột
đó khỏi bảng và ghi rõ luật nằm trong code. **CHƯA SỬA** — đụng vào đường vận
chuyển của sự kiện là việc phải có vận hành xác nhận trước.

---

## 📅 PHIÊN 2026-09-06 (chiều) — DB là nguồn duy nhất + AutoStart

### Đã làm (tất cả đã `go build` / `go vet` / `go test` sạch, chạy thật xác minh)

| # | Việc | Bằng chứng |
|---|---|---|
| 1 | **Nguyên nhân loginprobe tắt ngay** = MySQL từ chối `bot_writer` (Error 1045) | chạy thật, `STARTUP_ERROR` |
| 2 | **Bỏ hẳn `BOT_DB_*` khỏi env** — connection lấy từ `[WebjxDatabase]` của `GS<n>servercfg.ini` | `ACCOUNT_DB_SOURCE source="server_ini"` khi env trống |
| 3 | **Tự tạo user MySQL của bot** khi env khai user riêng mà chưa tồn tại (`db_bootstrap.go`) | đã tạo thật `bot_writer` ở lần chạy đầu |
| 4 | **Cờ `--gs-ini`** cho loginprobe; AutoStart tự truyền đường dẫn config server | `PHASE7_SCHEDULE_OK`, `GAMESTATE_DB_SOURCE` |
| 5 | **Lỗi 1406 `travel_mode`** (VARCHAR(16) < "onfoot_or_mount_no_combat") → VARCHAR(32) + migration | chạy thật qua được bước import |
| 6 | **Lịch hoạt động: DB là nguồn chính**, JSON chỉ là hạt giống NHÚNG trong exe; gói build không còn `activity-schedule.json` | `PHASE7_SCHEDULE_OK source="db:activity_schedule" revision=13 activities=6` |
| 7 | Cột mới `dates`/`drain_lead`/`reserve_lead` (không mất mát so với JSON) + test round-trip | `TestScheduleRoundTripThroughRows` PASS |
| 8 | Cột `joined_date`/`joined_at` = dấu "đã báo danh HÔM NAY", tự reset theo ngày | `ACTIVITY_JOIN_MARK` |
| 9 | Poller 30s **ngủ trong lúc sự kiện**, hỏi lại ngay khi kết thúc | `ACTIVITY_TRAFFIC_PAUSED/RESUMED` |
| 10 | **Đối soát khóa thời gian server** lúc khởi động (tasklist.ini + define.lua) | `SERVER_TIMER_OK signup=10m battle=45m` |
| 11 | **AutoStart**: menu `LỊCH HOẠT ĐỘNG` (xem/sửa bảng, cột tiếng Việt) + `KIỂM TRA`/`KHÔI PHỤC SCRIPT SERVER` | chạy thật: đọc 12 mốc, 0 điểm lệch |
| 12 | **AutoStart**: cấu hình RAM ảo (commit) `system.pagefile`, tự đặt pagefile qua UAC | đo thật: 23.7 GB → mục tiêu 25.2 GB |

### Còn bỏ ngỏ

- `KHÔI PHỤC SCRIPT SERVER` mới chạy nhánh "không có gì lệch" (server đang
  khớp). Nhánh GHI (sửa define.lua + chèn TaskTime) **chưa chạy thật** — cần một
  lần thử có chủ đích khi server đang tắt.
- Nút KHÔI PHỤC chỉ sửa `TIMER_SIGNUP`/`TIMER_GAME` và bổ sung mốc thiếu; không
  xóa mốc thừa trong `tasklist.ini` (cố ý: BHD có hàng chục mốc theo giờ).
- Chưa chạy `build-loginprobe.bat` sau khi sửa manifest (bỏ
  `activity-schedule.json`) — cần một lần build đầy đủ để chắc chắn.
