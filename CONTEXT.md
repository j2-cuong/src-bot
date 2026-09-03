# CONTEXT.md — Bản đồ mã nguồn, dữ liệu và hệ thống

> Luật làm việc: [CLAUDE.md](CLAUDE.md). Tri thức engine: [MEMORY.md](MEMORY.md).

---

## 1. Cây thư mục cấp cao

| Đường dẫn | Là gì | Sửa được? |
|---|---|---|
| `D:\Soucre\dev_kiemthe\src-bot\bot-platform` | **Mã nguồn bot** (Go) | ✅ |
| `D:\Soucre\dev_kiemthe\src-bot\old_src` | **Engine C++ gốc** của game (client + server chung một cây) | ❌ chỉ đọc |
| `D:\Soucre\dev_kiemthe\src-bot\build\bot-platform-diagnostic` | Bản build đang chạy + `logs\` | build sinh ra |
| `D:\Soucre\dev_kiemthe\src-bot\gamedata` | Dữ liệu game để sinh bảng (skill.txt, faction lua…) | ❌ chỉ đọc |
| `D:\Soucre\dev_kiemthe\server` | **Server đang chạy**: Gameserver, Bishop, Gamecenter, Goddess, Logserver | Lua ✅ / binary ❌ |
| `D:\Soucre\dev_kiemthe\analyze` | Báo cáo, patch, script phân tích | ✅ |
| `D:\Soucre\dev_kiemthe\src-bot\phase10` | Tài liệu spec Phase 10 | ✅ |

---

## 2. `bot-platform` — kiến trúc bot

```
bot-platform/
  bot-runtime/          ← toàn bộ logic
  tools/loginprobe/     ← tiến trình chạy cả hạm đội (300 phiên trong 1 process)
  tools/*gen/           ← sinh bảng dữ liệu từ gamedata
  data_account/         ← danh sách account/vai
```

### 2.1 Các gói `gs*` — tầng protocol (giả lập client)

Mỗi gói bọc đúng một mảng protocol của engine. Chúng **chỉ dựng/parse gói**,
không quyết định hành vi.

| Gói | Phụ trách |
|---|---|
| `gsprotocol` | Bảng số hiệu gói + kích thước, **sinh tự động** (`sizes_generated.go`). Đếm enum bằng mắt sẽ lệch — luôn dùng bảng này. |
| `gsworld` | Ảnh chụp thế giới: thực thể, vị trí, máu, `Kind`, `FightMode`, `PKMode`. Nguồn của mọi quyết định chiến đấu. |
| `gscombat` | Gói thi triển chiêu, FSM cast, **chọn mục tiêu** (`target_selection.go`), bảng chi phí |
| `gsmove` | Đi/chạy, hàng đợi di chuyển |
| `gspk` | Đổi chế độ PK (gói cờ) |
| `gsteam` `gskin` `gstong` | Tổ đội / gia tộc / bang hội |
| `gsskill` `gsfightplan` | Kỹ năng: bảng thông số (`skilltable_generated.go` — SỰ THẬT của game) và quyết định vận hành (`data_generated.go` — cộng điểm, vòng chiêu) |
| `gsscript` | Cầu `c2s_scriptcall` — kênh đẩy lệnh thẳng vào Lua |
| `gsactivity` | Bộ điều khiển hoạt động (Phase 7): lịch, cửa sổ, pha, cổng |
| `gsitem` `gsequip` `gsshop` `gsrepair` `gsenhance` `gsforge`… | Vật phẩm, trang bị, chế tạo |

### 2.2 `botbehavior` — tầng hành vi

Trung tâm là **bộ lập lịch tác vụ** (`task_scheduler.go`) chạy các FSM
`reconcile` → `step`, tranh nhau **lease** (Action / Movement / Item).

Nhóm chính:

| Nhóm | File chính | Ghi chú |
|---|---|---|
| Chiến đấu | `phase6_*.go` | `_admission` (ai được đánh), `_targeting` (chọn mục tiêu), `_rotation` (chọn chiêu), `_cast` (bắn), `_freshness` (cổng ra đòn), `_survival` (máu/chạy), `_buff`, `_aura_visual`, `_regroup` |
| Tự vệ / phản kháng | `self_defense*.go` | `_retaliate` = đánh trả tại chỗ; `_rescue` = gọi cứu; `_revive_pill` |
| Luyện cấp | `training_controller.go`, `training_grounds.go`, `training_spot_board.go` | |
| Di chuyển | `mover.go`, `traveler.go`, `follow.go`, `formation.go` | |
| Hoạt động | `tongkim_*.go`, `bhd_controller.go`, `worldboss_controller.go`, `youlong_controller.go`, `rally*.go` | |
| Tổ chức | `organizer.go`, `org_*.go`, `team.go` | cầu tới gói `organization` |
| Vòng đời | `bot.go`, `onboard.go`, `phase7_*.go`, `phase8_*.go`, `task_*.go` | |

### 2.3 `organization` — bộ điều phối dùng chung

Một `Coordinator` cho **cả tiến trình**, thấy trạng thái của mọi phiên. Mỗi bot
gọi `Coordinator.Plan` trong `Tick` của mình rồi **tự gửi gói** — Coordinator
không bao giờ giữ socket.

| File | Phụ trách |
|---|---|
| `coordinator.go` | điểm vào `Plan`, ghép các FSM |
| `team_fsm.go` | tổ đội cấu hình: lập, mời, dời, giải tán |
| `kin_fsm.go` / `tong_fsm.go` | nghi lễ lập tộc / lập bang ở Dương Châu |
| `registry.go` `catalog.go` `config.go` | danh mục vai, hằng số |

**Cạm bẫy đã biết:** sự kiện `ORG_*` mang `bot_id` của tiến trình dùng chung →
lọc theo `kin=` / `tong=`, không lọc theo `char_id`.

### 2.4 `tools/loginprobe` — tiến trình hạm đội

Chạy tất cả phiên trong **một process**. Vì vậy mọi "khoá toàn cục" chỉ cần một
`mutex`, và mọi sổ dùng chung (`phase6HostilePlayers`, party registry) là
`sync.Map` trong bộ nhớ — không tốn gói mạng.

- `session.go` — vòng đọc/ghi socket của một phiên
- `packet_budget.go`, `combat_budget.go` — ngân sách gói theo làn
- `pprof.go` — đặt `BOT_PPROF_ADDR=127.0.0.1:6170` trong `loginprobe.env` để mở
  pprof (mặc định TẮT), rồi
  `go tool pprof http://127.0.0.1:6170/debug/pprof/profile?seconds=30`

---

## 3. `old_src` — engine gốc

```
old_src/gameworld/coregroup/
  framework/     kautoai.cpp  knpcai.cpp  knpc.cpp  kregion.cpp  kplayer.cpp
                 kfightpartner.cpp  fightskill/*.cpp
  logic/         knpcrelation.cpp  kplayerpk.cpp  kplayerpksetting.cpp
  protocol/      kprotocolmgr.cpp        ← toàn bộ handler c2s/s2c
  api/           kluaplayer.cpp  kluanpc.cpp  kglobalscript.cpp  libscriptfuns_ai.cpp
  include/       *.h  (kautoai.h  knpc.h  kregion.h  kplayerpksetting.h …)
  community/     kplayerteam.cpp
old_src/gameworld/include/protocol/kprotocoldef.h   ← enum số hiệu gói
```

**Quan trọng:** cùng một file build cho **cả client lẫn server**.
`#ifdef _SERVER` = chỉ server, `#ifndef _SERVER` = chỉ client. Khi hỏi "client
làm gì", phải đọc nhánh `#ifndef _SERVER`.

Comment trong file là tiếng Trung mã GBK → hiện ra như rác. Bỏ qua comment, đọc
code.

Bảng hàm/dòng đã kiểm chứng: xem [MEMORY.md](MEMORY.md).

---

## 4. Server đang chạy

```
server/
  Gameserver/
    script/                  ← LUA, sửa được
      botai/                 ← cầu nối riêng cho bot (bot_operations.lua, bot_tongkim.lua,
                               bot_baihutang.lua, bot_selfdefense.lua, bot_youlong.lua…)
      mission/battle/        ← Tống Kim: mission.lua, battle_trap.lua, define.lua, camp.lua,
                               npc/mubingxiaowei.lua (NPC báo danh)
      map/map.lua            ← luật PK theo map + khung giờ
      tong/  kin/            ← bang hội, gia tộc
      fightskill/faction/    ← bảng chiêu thức từng môn phái
    log/YYYY_MM_DD/          ← login_logout_*, money_*, net_event_*, script_*
    DataLog/Log_TongKim/     ← Log.txt: bảng điểm Tống Kim
  Bishop/logs/               ← relay; lỗi socket 10054 xuất hiện ở đây
  Gamecenter/log/
  Goddess/                   ← tạo nhân vật (WinCharCode phải = 65001)
```

`GS.exe` đóng gói Enigma Protector → **không** grep / hook / Ghidra được. Muốn
dò API lúc chạy thì duyệt `_G` bằng Lua.

### Bản đồ quan trọng

| Map ID | Tên | Ghi chú |
|---|---|---|
| 26 | Dương Châu | nơi lập tộc/bang; **phải phân tán sau nghi lễ** |
| 1638 | Gia Dụ Quan C | **chiến trường Tống Kim** (cả Hậu Doanh và Đại Doanh) |
| 60-75, 100-108, 114-121, 130 | các bãi luyện cấp | `map.lua` có khung giờ PK |
| 112 | (bãi luyện, xuất hiện nhiều trong log PK) | |

---

## 5. Log bot

`build\bot-platform-diagnostic\logs\`

- `bots.log` — file đang ghi
- `bots-<ts>-NNN.log` — file đã xoay (64 MB/file); **xoay rất nhanh khi tải cao**

Định dạng mỗi dòng:

```
ts=2026-09-03T20:51:23.943+07:00 EVENT_NAME key=value key=value ...
```

Trường chung: `bot_id` (lượt vào game), `char_id` (nhân vật), `group`, `level`,
`task_id`, `outbound`.

### Sự kiện hay dùng nhất khi chẩn đoán

| Sự kiện | Đọc để biết |
|---|---|
| `BOT_STATS` | ảnh chụp mỗi 60 s: map, tổ đội, pha hoạt động, chủ lease, mounted, steps |
| `PK_IDLE_NO_TARGET` / `PK_IDLE_WITH_TARGET` | **vì sao bot không đánh** — `block_reason`, `training_detail`, các `reject_*` |
| `COMBAT_CAST_SENT` / `COMBAT_CAST_TERMINAL` | đã bắn gì, server trả gì (`opcode_93` = ok, `opcode_89` = sai tầm, `target_invalid`) |
| `TONG_KIM_*` | báo danh, callback, cổng Hậu Doanh |
| `ORG_*`, `TEAM_*` | tổ chức và tổ đội |
| `MOVE_ARRIVED`, `MOVE_STUCK`, `MOVE_LEASE_STALLED` | di chuyển |
| `SELF_DEFENSE_*` | phản kháng |
| `PACKET_CIRCUIT_BREAKER_OPEN` | gói bị **vứt** vì hết ngân sách làn |

### Ý nghĩa các ô `reject_*` trong `PK_IDLE_NO_TARGET`

Đếm ứng viên bị gạch ở từng cổng của `gscombat.validTargetCandidate`:

| Ô | Nghĩa |
|---|---|
| `reject_identity` | id rỗng / là đội trưởng hoặc đồng đội / **`Denied`** / sai map / bị loại trừ. **`Denied` là ô hay gặp nhất**: người chơi bị cấm làm mục tiêu vì đang ở tuyến luyện cấp hoặc hoạt động chưa mở PK |
| `reject_stale_position` / `_camp` / `_vitals` / `_identity` | quan sát quá hạn tươi mới |
| `reject_dead_protected` | đã chết hoặc đang được bảo hộ |
| `reject_unattackable` | `m_FightMode` = 0 hoặc chưa biết máu |
| `reject_hostility` | bảng quan hệ nói không phải địch |
| `reject_relation` | cùng tộc/bang/liên minh/tổ đội, hoặc tân thủ |
| `reject_leash` | ngoài dây xích quanh mốc đội hình |
| `reject_approach` | quá xa tầm với + ngân sách tiến vào |

---

## 6. Đối chiếu tên nhân vật

`char_id = md5(lower("<user>") + "|" + lower("<role>"))[:12]` — **phải hạ chữ
thường cả hai vế** (`tools/loginprobe/session.go:340`); bỏ `lower()` là khớp
0/960. Băm lại từ
`build\bot-platform-diagnostic\data_account.txt`. **Đừng tin
`char_id_mapping.csv`** — nó lỗi thời.

`data_account.txt` là bảng markdown: STT | PT | tên PT | đội trưởng | phe | bang
| tộc | user | pass | **tên nhân vật** | giới tính | **môn phái** | **tuyến** |
… | map nhà.

---

## 7. Hoạt động theo lịch

`build\bot-platform-diagnostic\activity-schedule.json` và
`world-boss-schedule.json` định nghĩa cửa sổ. `gsactivity.Director` là bộ giảm
thuần: **lịch chỉ chọn ứng viên**, chỉ **bằng chứng từ server** (callback Lua)
mới đặt được pha `EVENT_ADMISSION` / `EVENT_ACTIVE`.

Chuỗi pha: `IDLE → PRE_EVENT_DRAIN → EVENT_RESERVED → EVENT_ADMISSION →
EVENT_ACTIVE → EVENT_CLOSING → POST_EVENT_SETTLE`.

**Bài học 03/09/2026:** pha chỉ tiến khi có callback. Nếu không có nhánh nào
HỎI LẠI server trong một pha, pha đó đứng vĩnh viễn. Mọi pha chờ phải có nhịp
tim.

### Tống Kim — mốc thời gian của server

| Mốc | Nguồn |
|---|---|
| Mở báo danh → `nState = 1` | `mission.lua:OnOpen` |
| Chờ báo danh **10 phút** | `Battle.TIMER_SIGNUP = GAME_FPS*60*10` (`define.lua:10`) |
| Hết giờ → `nState = 2`, **dịch chuyển toàn bộ ra Đại Doanh** + `SetFightState(1)` | `mission.lua:OnTimer_SignupEnd` (471-...) |
| Đánh **45 phút** | `Battle.TIMER_GAME = GAME_FPS*60*45` (`define.lua:12`) |
| Kết thúc → `nState = 3` | `mission.lua:OnClose` |
| Số người tối thiểu mỗi phe | `Battle.tbBTPLNUM_LOWBOUND = {0,0,0}` → **không chặn** |
| Lệch quân số cho phép | `Battle.BTPLNUM_NUMDIF = 6` |
| Nghỉ sau khi chết | `Battle.TIME_DEATHWAIT = 5` giây |

Bot đọc `nState` qua `bot_tongkim.lua:Snapshot` → `szPhase`:
`nState==3` → `CLOSING`; `nGroup>=1 && nState==2` → `ACTIVE`; `nGroup>=1` →
`ADMISSION`; còn lại → `SELECTED`.

**Cổng Hậu Doanh → Đại Doanh** (`battle_trap.lua:_BaseToOuter`) đòi:
1. `me.GetTeamMemberList()` **khác rỗng** — phải có tổ đội;
2. trong tổ đội **không có 2 người trùng cả môn phái lẫn tuyến**;
3. đã nghỉ đủ `TIME_DEATHWAIT` = 5 giây.

---

## 8. Thư mục scratch / báo cáo

- Báo cáo giao owner: `D:\Soucre\dev_kiemthe\analyze\BAO-CAO-*.md` + một trang
  HTML publish thành Artifact.
- `analyze\collect-logs.bat` gom log.
- File tạm: dùng thư mục scratchpad của phiên, không ghi vào repo.
