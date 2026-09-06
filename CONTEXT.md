# context.md — Bản đồ kiến trúc bot-platform

Cập nhật 2026-09-05 sau đợt refactor "luật core 2.0". Luật ở `Agent.md`, cách
làm ở `claude.md`, log Lua ở `Lua.md`.

## 1. Bản đồ package (`src-bot/bot-platform`)

| Package | Vai trò |
|---|---|
| `tools/loginprobe` | Tiến trình fleet (entry point). `application.go` = vòng đời; `gamestate.go` = DB state + poller lịch 30s (MỚI) |
| `botbehavior` | Bộ não: `bot.go Tick` → scheduler → controllers. Các file MỚI: `state_store.go`, `login_sequence.go`, `party_session.go`, `party_flow_log.go`, `activity_traffic.go`, `phase6_no_effect.go` |
| `gamestate` (MỚI) | State MySQL: ini parser, schema, RAM cache, persistence queue, nameserver purge, calendar |
| `gsactivity` | Director pha sự kiện (IDLE→RESERVED→ADMISSION→ACTIVE→CLOSING→SETTLE), build window từ JSON |
| `gscombat`/`gspk`/`gsteam`/`gskin`/`gstong`/`gsfriend` | Giải mã protocol: chiến đấu, PK, tổ đội, tộc, bang, hảo hữu |
| `organization` | Coordinator fleet: lập tộc/bang, mời, bổ nhiệm, ghép PT theo catalog |
| `registration`, `accountvault`, `controlqueue`, `adminapi`… | Hạ tầng: DB account, catalog mã hoá, hàng đợi lệnh GM/Lua, API quản trị |

Vòng Tick chính: `botbehavior/bot.go Tick` — chạy mỗi ≥150ms:
lifecycle → trace PK → `refreshPhase7Activity` → **`loginSeq.Observe` (MỚI:
trình tự check online)** → **`partySessionTick` (MỚI: session luồng THEO TỪNG
PT)** → snapshot → progression → scheduler.Reconcile → làn chiến đấu
(`RunCombatLane`, TRƯỚC mọi việc vặt) → `RunOnePrepared` → chat → stats 60s.

## 2. gamestate — state MySQL lâu dài (MỚI)

**Nguồn connection:** `GS1servercfg.ini → [WebjxDatabase]` (Server/Port/
UserName/Password/Database) — cùng port, cùng user/pass với DB server.
Env `BOT_GS_INI` khai báo đường dẫn ini (thiếu thì tự quét thư mục Gameserver).

**DB tự tạo:** `wsjx_botstate` (utf8mb4) + 12 bảng, idempotent:
`bot_config`, `kin`, `kin_member`, `kin_friend`, `tong`, `tong_kin`,
`state_permanent`, `state_monthly`, `state_daily`, `state_hourly`,
`pending_op`, `activity_schedule`.

### ⚠️ 2.0 MySQL của server là 5.5.15 — bốn ràng buộc BẮT BUỘC

Đo trực tiếp trên DB server ngày 2026-09-06 (`SELECT VERSION()` → `5.5.15`).
Cả bốn điều dưới đây đã LÀM CHẾT code thật, không phải lo xa:

| Ràng buộc | Hậu quả nếu vi phạm | Cách làm đúng |
|---|---|---|
| Mỗi bảng chỉ **MỘT** cột `TIMESTAMP` có `DEFAULT CURRENT_TIMESTAMP` / `ON UPDATE CURRENT_TIMESTAMP` | `Error 1293` → `CREATE TABLE` fail → `Open` fail → **cả tiến trình fleet chết lúc khởi động** | Cột thời gian thứ hai là `DATETIME NULL`, INSERT tự ghi `NOW()`. `ON DUPLICATE KEY UPDATE` không đụng vào ⇒ vẫn idempotent |
| **Không có kiểu `JSON`** (từ 5.7.8) | `Error 1064` khi tạo `state_daily` | Dùng `TEXT`, encode/decode bằng `encoding/json` trong Go |
| **Không có `JSON_SET()`** | Mọi ghi `state_daily.extra` lỗi vĩnh viễn, queue park op | Merge map trong Go (`SetDailyExtra`) rồi ghi trọn cột |
| **Không nhận phần lẻ giây** (fractional seconds từ 5.6.4) | `Error 1292 Incorrect datetime value` cho MỌI ghi `state_hourly`/`state_monthly` ⇒ cường hóa / sửa đồ / tẩy pk / check hành trang / trận pháp / phi phong **không bao giờ được lưu**, chu kỳ 3 tiếng đếm lại từ đầu sau mỗi restart | `sqlSecond()` (`store.go`) cắt `Truncate(time.Second)` trước khi ghi, cắt cả ở cache RAM để hai bên khớp |

**Cách kiểm chứng trước khi tin:** chạy toàn bộ `schemaDDL` vào một schema tạm
trên DB THẬT rồi `DROP DATABASE`. Đừng suy luận "SQL chuẩn thì chạy được".

**Nguyên tắc vận hành:**
- ĐỌC luôn đi qua RAM cache nạp lúc `Open` (permanent/monthly/hourly/kin/tong/
  activity/config toàn bộ; daily theo role hydrate lúc login). Đường nóng của
  Tick không chạm MySQL.
- GHI cập nhật cache NGAY rồi đẩy `writeQueue` (một goroutine, FIFO, retry
  backoff, KHÔNG drop). Mọi câu lệnh là upsert theo khóa chính/dedup key →
  retry không trùng.
- **[FIX 2026-09-05] Op lỗi CỐ ĐỊNH không khóa writer nữa**: quá 8 lần thử
  liên tiếp op được PARK sang danh sách riêng, writer phục vụ op mới; op đã
  park vẫn được retry xoay vòng mỗi 30s (không drop). Log
  `GAMESTATE_QUEUE_OP_PARKED`; stats có cột `parked` trong
  `GAMESTATE_QUEUE_STATS`.
- State không được kích hoạt lại trong session hiện tại khi bản ghi còn chờ:
  cache đã cập nhật tức thì nên các gate nhìn thấy "done" ngay.
- Hàng rào một lần: `Store.BeginOp` ghi PENDING **đồng bộ** trước khi gửi hành
  động; `CompleteOp` đánh dấu COMPLETED khi server ACK. **[FIX 2026-09-05]
  BeginOp đã được wire thật** (bản trước là dead code — CompleteOp luôn UPDATE
  0 dòng): onboarding begin khi BƯỚC VÀO state gửi hành động
  (`onboardJoinOpen→perm.faction`, `onboardGearOpen→perm.gear`,
  `onboardSignet→perm.signet`, `onboardHorseStart→perm.horse`) — log
  `ONBOARD_FENCE_BEGIN`; organizer begin trước gói ĐẦU TIÊN của plan
  lập-tộc/vào-bang — log `ORG_FENCE_BEGIN`; complete tại callback
  `Kin:CreateKin_C2`/`Tong:CreateTong_C2` và tại mirror snapshot 5 phút
  (đường đóng thứ hai cho thành viên được mời). Crash → `PendingOps()` được
  đọc lúc start, đối soát bằng bằng chứng hồ sơ (`login_sequence.
  reconcilePermanent`) — không chạy lại từ đầu.
- Tắt app: `Store.Flush(ctx)` trong defer của `runApplication` chạy TRƯỚC
  `Close()` (queue cạn mới ngắt connection).
- Đối soát nhân vật đã xóa: shard 0 gọi `PurgeDeletedRoles` — dò
  `information_schema` của `wsjx_nameserver`, tìm bảng/cột tên nhân vật,
  role nào không còn thì xóa state mọi bảng. Dò không được → bỏ qua an toàn
  (không bao giờ xóa nhầm). **[FIX 2026-09-05] Thêm ratio guard**: orphan quá
  50% danh sách tracked = dò NHẦM bảng/cột (vd bắt nhầm `accName`) → ABORT,
  không xóa gì, trả WARN — chống xóa sạch state cả hạm đội trong một lần chạy.

**Định dạng ngày:** DB + cache store dùng `2006-01-02`; bộ nhớ daily cũ của
controller dùng `20060102`. Chuẩn hóa một lần ở biên giới botbehavior
(`gameStateNormalizeDay` / `compactDay` trong `state_store.go`).
**[FIX 2026-09-05]** `gameStatePersistDailyValue` (đường mirror của
daily_memory) trước đây KHÔNG normalize → RAM cache bị hai entry cùng ngày
("20060102" vs "2006-01-02") và hydration không thấy counter vừa ghi. Đã
normalize tại hook.

## 3. Trình tự check khi online (MỚI — `botbehavior/login_sequence.go`)

`loginSeq.Observe` chạy mỗi nhịp sau khi snapshot Known, chỉ đọc bằng chứng +
ghi DB + log, không gửi gói game:

1. Hydrate daily của role từ DB đúng 1 lần mỗi ngày (`gameStateHydrateDaily`).
2. Đối soát state vĩnh viễn vs hồ sơ (faction≠0 → `faction_done`; thiếu đồ
   combat → chưa xong gear) + hoàn tất fence PENDING khi có bằng chứng, còn
   lại để onboarder/organizer tự xử (không chạy lại từ đầu). Log
   `LOGIN_SEQUENCE_FENCE_PENDING` khi còn nợ.
3. Phản chiếu tộc/bang/hảo hữu vào DB mỗi 5 phút
   (`gameStateSyncOrganizationFromSnapshot`): `kin`/`kin_member`/`kin_friend`,
   `tong`/`tong_kin`, cờ `kin_created_done`/`tong_joined_done`.
4. Dữ liệu ngày: gate bởi cột `state_daily` — chỉ ghi tại điểm HOÀN THÀNH
   (hook ở §4).
5. Dữ liệu giờ: level seen (`LOGIN_SEQUENCE_LEVEL_UP` khi lên cấp) +
   `last_inventory_check_at` theo chu kỳ 3h, tự nhường khi gần/đang sự kiện
   (`Bot.activityWindowNear`).

## 4. Điểm ghi state (hook hoàn thành)

| Việc | Bảng/cột | Điểm ghi (file) |
|---|---|---|
| Túi mở rộng / nhập môn / cộng điểm / ngũ hành ấn / ngựa / đồ tân thủ | `state_permanent.*` + fence | `onboard.go advance→notePermanentStage` |
| Lập tộc / vào tộc / hảo hữu / bang | `kin*`, `tong*` | `login_sequence.go` (sync từ snapshot) |
| Chế đồ xong | `state_daily.craft_done` | `craft_controller.go finish(true)` — **[FIX 2026-09-05]** finish nhận cờ `completed`; abort/CRAFT_NO_CANDIDATE gọi `finish(false)` KHÔNG ghi (bản trước latches cả ngày cho việc chưa xong) |
| Đổi ngũ hành hồn thạch xong | `state_daily.shell_swapped` | `craft_controller.go finish(true)` (goal kind shell, cùng cờ completed) |
| Chúc phúc | `state_daily.blessing_done` | `daily_memory.go` hook (key `boon.blessing`) |
| Ngọc trúc mai hoa | `state_monthly.jade` (30 ngày) | `daily_boon.go finishDay` |
| Mua lại hoạt động | `state_daily.buyback_done` | `activity_buyback_controller.go beginRelease(success)` |
| Du long (số lượt hôm nay) | `state_daily.youlong_done` | `daily_memory.go` hook (key `youlong.credited`) |
| Du long (lượt tích còn lại) | `state_daily.youlong_carry` | `youlong_controller.go` sau INSPECT — **[REQ16 2026-09-05]** carry = remaining − runs hôm nay |
| Cường hóa | `state_hourly.last_enhance_at` | `forge_enhance.go FORGE_ENHANCE_OK` |
| Sửa đồ | `state_hourly.last_repair_at` | `repair_controller.go completeCurrent(repaired)` |
| Tẩy pk | `state_hourly.last_pkreset_at` | `self_defense.go SELF_DEFENSE_PK_RESET_OK` |
| Check hành trang / lên cấp | `state_hourly.last_inventory_check_at`, `last_level_seen` | `login_sequence.go observeHourly` |

## 5. Luồng theo TỪNG PT (party session) — MỚI 2026-09-05 (viết lại lần 2)

**Nguyên tắc chốt:** luồng là SESSION CỦA TỪNG PT, không phải công tắc cho cả
fleet. PT nào tham gia sự kiện gì thì session của PT đó tự mở bộ luồng của sự
kiện đó; các PT khác (đang train, đang đi boss khác) giữ plan riêng của mình.
Định danh PT = `Config.TeamNumber` (cột PT trong bảng tài khoản); PT không cấu
hình chạy session key 0 (solo).

### 5.1 Kiến trúc

- `botbehavior/party_session.go` (MỚI, thay `activity_flows.go` cũ):
  - `partySession` registry toàn tiến trình, key = TeamNumber; mỗi nhịp Tick,
    bot đại diện PT của mình cập nhật session (leader, roster, activity,
    plan). Session không ai cập nhật 20 phút thì đóng. **[FIX
    FLOW_SESSION_WIRING 2026-09-05]** `partySessionTick` trước đây là DEAD CODE
    — không được gọi ở đâu trong `Bot.Tick`, nên flowPlan mãi là plan idle:
    cổng cấm phù Tống Kim/BHD thành trang trí, giải tán PT không bao giờ chạy,
    không PT nào được miễn sự kiện đúng luật. Nay được gọi mỗi nhịp NGAY SAU
    `loginSeq.Observe`, TRƯỚC mọi lane (đúng thứ tự đã mô tả ở §1). Dọn
    session quá hạn được tiết chế 30s/lần (trước đây quét map mỗi nhịp × 300
    bot).
  - **LUẬT THAM GIA (chốt 2026-09-05): đến giờ sự kiện thì TOÀN BỘ PT online
    PHẢI tham gia — không có PT nào được đi train trong giờ Tống Kim.** Ngoại
    lệ duy nhất: PT chưa hoàn thành info theo bước 3. Chọn plan: DB traffic
    đang chạy → DB sắp tới (≤10 phút) → director → idle/train; event plan áp
    cho mọi PT đủ điều kiện, PT thiếu info được miễn (`FLOW_EVENT_EXEMPT`)
    và tiếp tục hoàn thiện hồ sơ. "Đủ điều kiện" đo bằng đúng state machine
    cũ: `onboardingProgressionBlocked()` và
    `progressionWavePersonalWorkSettled()` (cùng mốc mà activity_readiness
    dùng để chặn claim từ trước). Đây là logic GẮN KÈM các luồng PT/PK và đi
    liền sự kiện.
  - **Session KHÔNG tự lái nhân vật**: chỉ chọn plan + mở cổng chính sách mà
    code cũ hỏi (`flowTeleportAllowed`, `flowQiankunAllowed`,
    `flowCarriageAllowed`, `flowHas`, `SetMountedCombatAllowed` AND
    `AllowMountCombat`) + ghi log. Lái vẫn thuộc FSM cũ: organization/team_fsm
    (lập PT, mời), Follower (bám leader), selfDefenseController (tự vệ),
    phase6 (quét/đánh), phase6 buff (buff thời hạn), scheduler (lease).
  - **[FIX PK_SINGLE_VS_TEAM 2026-09-05] PK đơn vs PK team là LUỒNG của
    session**: khoá theo mục tiêu đội trưởng (`LeaderLockNpcID = leaderHit`)
    chỉ áp khi plan PT đang gắn luồng `pk_team` (Tống Kim, Săn Boss, BHD) hoặc
    rally đang làm chủ (`rallyOwnsMovement` — rally không nằm trong lịch nên
    plan vẫn idle). Đi train/idle plan gắn `pk_single` — từng thành viên TỰ
    chọn mục tiêu, vẫn trong đội và vẫn bám leader (đúng mục 4/15 của luật).
    Kẻ đang tấn công mình/đồng đội thì luôn thắng cả hai.
  - **Giải tán PT (per-PT)** `partyDissolveTick`: khi session ở sự kiện CẤM PT
    (`PartyRequired=false`), TOÀN BỘ thành viên TỰ gửi
    `gsteam.BuildLeave()` (C2S_APPLY_LEAVE_TEAM — đúng thao tác client),
    thành viên rời trước, leader rời CUỐI (key không tự chuyển); throttle 5s,
    tối đa 12 lần, xác nhận qua TEAM state (`FLOW_PARTY_DISSOLVED`), log từng
    bước. **[FIX 2026-09-05] Thêm guard**: session recovery / checkpoint
    phase8 đang giữ bot thì dissolve CHỜ nhịp sau — một chủ tại một thời
    điểm. Mechanism sẵn sàng cho Thi đấu loạn phái/môn phái.

### 5.2 Catalogue luồng + bộ luồng theo hoạt động

| Luồng | ID | Base (không viết lại ruột) |
|---|---|---|
| Aura | `aura` | TaskIDFutureAuraSelect + SkillPlanner |
| PT + Follow leader | `follow_leader` | organization team FSM + Follower |
| Giải tán PT | `dissolve_party` | party_session (một luồng tự gửi gói) |
| Quét đối thủ | `scan_enemies` | gscombat target selection + witness 5 đòn |
| PK Team | `pk_team` | LeaderLockNpcID (ưu tiên mục tiêu leader PT) |
| PK đơn | `pk_single` | target selection độc lập mỗi bot |
| Tự vệ | `self_defense` | selfDefenseController |
| Buff thời hạn | `timed_buff` | phase6 buff (refresh theo ExpiresAt) |

Bộ luồng theo hoạt động: Tống Kim = aura+follow+pk_team+scan+timed_buff,
KHÔNG phù nào, cấm đánh trên ngựa. Săn Boss = bộ trên + càn khôn phù lên cùng
leader, đi tới boss không PK, tới nơi ưu tiên người rồi boss. BHD = bộ trên,
cấm truyền tống/càn khôn, chỉ xa phu về thôn. Train/idle = aura+follow+
pk_single+self_defense+scan+timed_buff, thoáng mọi loại di chuyển.

### 5.3 Log flow — debug được toàn bộ bằng log

Mọi dòng FLOW_*/PARTY_SESSION_* tự mang bối cảnh: `party` (số PT), `role`,
`leader` (leader trực tiếp của PT), `activity`, `occurrence`. Logger:
`botbehavior/party_flow_log.go`.

| Event | Ý nghĩa |
|---|---|
| `PARTY_SESSION_OPEN` | PT mở session (đủ leader/members/flows/travel/source) |
| `FLOW_PLAN_SWITCH` | PT đổi plan (from/to/flows/travel/source/notes) |
| `FLOW_PARTY_MEMBER_JOINED/LEFT` | roster PT thay đổi (từng người) |
| `FLOW_PARTY_DISSOLVE_START/SENT/SEND_FAIL/STUCK/CANCEL/DISSOLVED` | vòng đời giải tán PT |
| `FLOW_SCAN_ENGAGE` | nhắm mục tiêu MỚI sau quét: target/kind (player/npc)/skill/distance/**seen_to_engage_ms** (quét thấy → đánh)/leader_lock |
| `FLOW_SCAN_BLOCKED` | đang MUỐN đánh mà bị chặn (status/reason, throttle 5s, lọc idle thuần) |
| `FLOW_SCAN_NO_EFFECT_SWITCH` | 5 đòn không mất máu → cấm 15s chuyển mục tiêu |
| `FLOW_FOLLOW_PHASE` | chuyển pha bám leader của Follower (phase/from/reason) |
| `FLOW_BUFF_SENT` | gửi buff (skill/team_buff) — đọc cặp với `BUFF_CAST_SENT` |
| `FLOW_AURA_SENT` | bật aura — đọc cặp với `AURA_SELECT_SENT` |
| `FLOW_SELF_DEFENSE_ATTACKED` | kẻ tấn công MỚI nhắm vào bot/đồng đội PT |
| `FLOW_DEATH` | nhân vật chết trong session |
| `FLOW_EVENT_EXEMPT` | PT được MIỄN khỏi sự kiện + lý do (onboarding_active:<phase> / profile_work_pending:<stage>), throttle 60s |

Các log nền của engine (COMBAT_CAST_SENT kèm `sighted_ms`/`in_range_latency_ms`,
TELEPORT_*, TEAM_*, SELF_DEFENSE_*) vẫn giữ nguyên — lọc theo `role`/charID để
nối với dòng FLOW_*.

## 5.5 Chuỗi theo giờ bất biến — mục 16 (MỚI 2026-09-05, `botbehavior/hourly_chain.go`)

**ĐI DU LONG XONG → CHECK HÀNH TRANG → CƯỜNG HÓA.** Luật bất biến, không được
đảo; đây là cổng chống lại đúng lỗi "hành trang bị spam → CPU tăng vọt" từng
xảy ra ở các commit trước (check hành trang + cường hóa chen ngang Du Long,
mỗi thay đổi hành trang sinh thêm vòng xin ảnh chụp).

- `Bot.hourlyChainBlocked(now)` trả lý do chuỗi chưa mở: `youlong_active:<pha>`
  (đang có lượt dở), `youlong_day_pending` (hôm nay chưa đi/chưa INSPECT),
  `server_clock_unknown` (giờ server chưa tin được — rơi về cổng mức phiên),
  `inventory_check_stale` (chưa có lượt check hành trang trong chu kỳ 3h).
- Điểm gắn cổng:
  - **Check hành trang** — `login_sequence.go observeHourly`: bị chặn thì
    KHÔNG ghi `last_inventory_check_at`, log tiết chế
    `LOGIN_SEQUENCE_HOURLY_CHAIN_BLOCKED` (5 phút/lần).
  - **Cường hóa** — `bot.go tryStartForge`: bị chặn trả `taskDefer` với lý do
    `hourly_chain_blocked:<lý do>` — lượt được thử lại ngay khi chuỗi mở
    (không trôi sang chu kỳ 3 tiếng kế), không spam log (deferTask tự tiết
    chế theo cặp kind+reason). Lượt cường hóa ĐANG DỞ không bị đá (một món đã
    đập là phải làm cho xong).
- Thứ tự trong chu kỳ được đảm bảo CẤU TRÚC: `loginSeq.Observe` chạy trước
  lane item workflow trong cùng một nhịp Tick, nên lượt check hành trang đến
  hạn luôn ghi mốc TRƯỚC khi forge đọc `inventoryCheckFresh`.
- Van an toàn: Du Long retry vô hạn không có nhánh bỏ cuộc — nếu bị từ chối
  lì quá 8 giờ trong cùng một ngày server thì chuỗi MỞ có chủ đích kèm log
  `HOURLY_CHAIN_YOULONG_WAIT_TIMEOUT` (một dòng/ngày) để vận hành điều tra Du
  Long, thay vì đông cứng hành trang + cường hóa của bot đó cả ngày.
- Không có DB: cổng state không tồn tại → chuỗi không khoá (đồng bộ với mọi
  cổng state khác — chất lượng giảm nhưng không vỡ).

## 6. Env triển khai

- `BOT_GS_INI` — đường dẫn `GS1servercfg.ini` (MỚI, đã vào allowlist
  `main.go` + `loginprobe.env.example`).
- `BOT_GS_STATE_OPTIONAL` — **[FIX_GAMESTATE_OPTIONAL 2026-09-06]** mặc định
  `false`. `true` cho phép chạy KHI DB state hỏng (log `GAMESTATE_DEGRADED`,
  tiến độ KHÔNG được lưu). Chỉ dùng lúc sự cố, không phải cấu hình thường trực.
  Lỗi khởi động nay đi kèm `STARTUP_ERROR_HINT` nói rõ phải sửa gì
  (`tools/loginprobe/startup_hint.go`) — vì mở bằng double-click thì cửa sổ
  đóng ngay, không ai đọc kịp lỗi driver MySQL nguyên văn.
- **`BOT_DB_*` ĐÃ BỎ KHỎI ENV** — **[FIX_DB_AUTOPROVISION 2026-09-06]**.
  Connection DB tài khoản nay lấy từ chính config server (`[WebjxDatabase]` của
  `GS<n>servercfg.ini`) — cùng nguồn với DB state, không còn mật khẩu DB nào
  trong gói phát hành. Thứ tự phân giải (`tools/loginprobe/db_bootstrap.go`):
  1. env `BOT_DB_*` nếu ai đó vẫn đặt qua biến môi trường tiến trình;
  2. env khai user riêng mà MySQL từ chối (1045) ⇒ **tự tạo user + GRANT** bằng
     credential quản trị trong ini rồi thử lại (không đụng root/user quản trị,
     chỉ chạy khi DB nội bộ và cùng một MySQL với ini);
  3. dùng thẳng tài khoản trong config server.
  Log: `ACCOUNT_DB_SOURCE source="env"|"server_ini"`, `DB_AUTOPROVISION_OK`,
  `DB_AUTOPROVISION_SKIPPED` + `DB_AUTOPROVISION_HINT`.
- **Cờ dòng lệnh `--gs-ini <đường dẫn>`** (alias `--server-config`) — ưu tiên
  CAO NHẤT cho nguồn ini, trên cả `BOT_GS_INI`. AutoStart tự truyền
  `GS<serverId>servercfg.ini` khi khởi động bot.
- Các khoá shard/fleet cũ giữ nguyên; chỉ khoá trong allowlist
  `localEnvironmentKeyAllowed` mới có hiệu lực từ `loginprobe.env`.

### 6.1 Lịch hoạt động — DB là nguồn chính (2026-09-06)

**[FIX_SCHEDULE_FROM_DB]** `activity-schedule.json` KHÔNG còn nằm trong gói
build. Bảng `activity_schedule` (DB `wsjx_botstate`) là nguồn chính:

- bảng trống ⇒ gieo hạt từ lịch mặc định **nhúng trong exe**
  (`tools/loginprobe/activity-schedule.default.json`, `//go:embed`) — hoặc từ
  `activity-schedule.json` nếu ai đó cố tình đặt cạnh exe (đường dev);
- bảng có dữ liệu ⇒ đọc thẳng, **không ghi đè** (trước đây revision đổi là
  DELETE sạch bảng — mọi chỉnh sửa của vận hành bị mất);
- lịch dựng từ DB vẫn qua đúng bộ kiểm tra fail-closed (timezone, đủ 3 hoạt
  động bắt buộc, `gsactivity.Validate`): sửa hỏng trong DB ⇒ bot TỪ CHỐI chạy;
- cột thêm để không mất mát so với JSON: `dates`, `drain_lead`, `reserve_lead`;
  cột `joined_date`/`joined_at` là dấu "đã báo danh HÔM NAY" (lưu ngày nên tự
  reset sang ngày mới, không cần job nửa đêm);
- DB state phải mở TRƯỚC `initRuntime` (application.go) vì lịch nạp trong đó.
- Sửa lịch bằng **AutoStart > LỊCH HOẠT ĐỘNG** (đọc/ghi MySQL qua `mysql.exe`).

**[FIX_SERVER_TIMER_CHECK]** Lúc khởi động, bot đối chiếu lịch trong DB với
script server: mốc gọi `ScheduleSongJin`/`PKStart` trong
`Gamecenter\setting\scheduletask\tasklist.ini` và `Battle.TIMER_SIGNUP` (10p) /
`Battle.TIMER_GAME` (45p) trong `Gameserver\script\mission\battle\define.lua`.
Lệch ⇒ `SERVER_TIMER_MISMATCH` + `SERVER_TIMER_MISMATCH_ITEM` (không chặn khởi
động — server là của vận hành). AutoStart có nút **KHÔI PHỤC SCRIPT SERVER** sửa
đúng mấy khoá đó (backup `.bak-<thời gian>` trước khi ghi).

**[FIX_POLLER_PAUSE_IN_EVENT]** Poller 30s ngủ trong lúc sự kiện đang diễn ra
(`ACTIVITY_TRAFFIC_PAUSED`) và hỏi lại ngay khi sự kiện kết thúc
(`ACTIVITY_TRAFFIC_RESUMED`).

Log liên quan: `GAMESTATE_DB_SOURCE`, `GAMESTATE_SCHEDULE_SEED_OK`, `PHASE7_SCHEDULE_OK`,
`ACCOUNT_DB_SOURCE`, `SERVER_TIMER_OK|MISMATCH`, `ACTIVITY_JOIN_MARK`,
`ACTIVITY_TRAFFIC_PAUSED|RESUMED`,
`GAMESTATE_NAMESERVER_SYNC_OK|WARN`, `GAMESTATE_PENDING_RECOVERED`,
`GAMESTATE_QUEUE_STATS`, `GAMESTATE_QUEUE_OP_PARKED`,
`GAMESTATE_FLUSH_INCOMPLETE`,
`LOGIN_SEQUENCE_*`, `LOGIN_SEQUENCE_HOURLY_CHAIN_BLOCKED`,
`HOURLY_CHAIN_YOULONG_WAIT_TIMEOUT`, `ONBOARD_FENCE_BEGIN`, `ORG_FENCE_BEGIN`,
`FLOW_PLAN_SWITCH`, `ACTIVITY_TRAFFIC_NEXT`,
`COMBAT_TARGET_NO_EFFECT_SWITCH`.

## 7. Các mục còn bỏ ngỏ — CẦN VẬN HÀNH CHỐT SAU (note theo yêu cầu)

1. **Mốc nạp**: cột DB có sẵn (`milestone_claimed`, `milestone_value`) nhưng
   CHƯA có luồng nhận — đề bài "để mô tả sau". Khi có mô tả: thêm gate trong
   login_sequence + task riêng.
2. **Thi đấu loạn phái / Thi đấu môn phái** (sự kiện CẤM PT trong tương lai):
   chưa làm sự kiện. `flow_dissolve` đã định nghĩa VÀ đã được wire (gọi mỗi
   nhịp từ `partySessionTick`); bảng `activity_schedule.party_required` sẵn
   sàng; server Lua `factionbattle_base.lua:600,631` ĐÃ cấm PT sẵn. Khi làm:
   chỉ cần thêm nhánh `PartyRequired=false` vào `partyPlanForActivity` + gate
   trong admission.
3. **SIEGE / TERRITORY / QIN**: chưa có kế hoạch luồng riêng —
   `DefaultActivityTravelRules` trả về "mixed, có PT" tạm thời.
4. **`youlong_carry`**: ĐÃ wire (informational = remaining − runs hôm nay, ghi
   sau INSPECT); bộ đếm chính thức vẫn là counter server `2106:14` (cơ chế cộng
   dồn cũ giữ nguyên).
5. **Bạch Hổ Đường "kết thúc mất tổ đội"**: đã grep TOÀN BỘ script Lua —
   KHÔNG có lệnh out đội nào cho BHD (chi tiết ở `Lua.md`). Nếu vẫn thấy mất
   đội sau sự kiện thì nguyên nhân ở bot-side, cần log điều tra thêm.
6. **Đối soát `wsjx_nameserver`**: dò heuristic bảng/cột tên (schema Goddess
   nội bộ, không có .sql). Nếu server khác schema hoàn toàn, dọn state sẽ
   WARN và bỏ qua — không bao giờ xóa nhầm. **[FIX 2026-09-05]** Thêm ratio
   guard 50%: dò nhầm bảng (vd cột `accName`) trước đây có thể xóa sạch state
   mọi role trong một lần chạy — nay ABORT + WARN khi orphan vượt nửa danh
   sách tracked.
7. **Fence signet/horse sau crash**: đã wire begin (`ONBOARD_FENCE_BEGIN` khi
   bước vào state gửi hành động) + complete khi server xác nhận; crash giữa
   chừng thì PENDING nằm lại, lần chạy sau đối soát bằng bước kế tiếp hoàn tất
   — onboarding vẫn chạy lại ĐÚNG bước đang dở (không từ đầu).
8. **Giờ chiến trường Tống Kim**: đề bài nêu 11h/21h/23h = mốc RỜI HẬU DOANH,
   khớp lịch `activity-schedule.json` 10:50/20:50/22:50 + admission 10–13
   phút. Server đổi giờ thì sửa JSON (revision mới sẽ tự import lại DB).
   **[FIX 2026-09-05]** Poller 30s trước đây cắt ranh giới NGÀY theo giờ máy —
   nay dùng đúng timezone của `activity-schedule.json`
   (`GAMESTATE_POLLER_TZ_WARN` nếu load location lỗi, fallback giờ máy).
9. **"Không PT" cho Tống Kim sau khi bỏ out đội**: luật server cũ cấm PT bằng
   `TeamApplyLeave` đã được comment — nếu vận hành muốn GIỮ luật cấm cho một
   số khung giờ thì bật lại khối `TeamDisable(1)` đang comment sẵn tại chỗ.
10. **Luồng PK đơn theo plan**: khoá mục tiêu đội trưởng giờ CHỈ áp khi plan
    gắn `pk_team` (sự kiện) hoặc rally làm chủ. Khi thêm sự kiện mới muốn PK
    team: nhớ gắn `partyFlowPKTeam` vào plan của sự kiện đó trong
    `partyPlanForActivity`, nếu không cả PT sẽ đánh rải rác theo pk_single.
11. **[FIX_CAST_RECURSION 2026-09-05]** FSM combat không còn tự gọi lại
    `phase6SelfAtRest` khi snapshot cũ còn cờ đang chạy; Mover cục bộ là nguồn
    quyết định chân đã rảnh. Điều này giảm trễ quét → đòn và loại nguy cơ đệ
    quy vô hạn trong vòng đồng bộ chậm.
12. **[FIX_TK_COMBAT_PREEMPT 2026-09-05]** Tống Kim kiểm tra mục tiêu thêm một
    lần ngay trước `GoToWithin`. Nếu NPC/người chơi vừa lọt vào tầm giữa
    reconcile và step, lane di chuyển nhường ngay cho `phase6` thay vì gửi
    MOVE xuyên qua mục tiêu.
13. **[FIX_PURGE_TRACKED_ROLES 2026-09-05]** Nameserver purge lấy role từ
    toàn bộ bảng state và `pending_op`, không chỉ `state_permanent`; nhân vật
    chỉ mới có state ngày/giờ/tháng cũng được dọn đồng bộ khi bị xóa.
14. **Lịch đa shard**: shard mở trước lần import của shard 0 có thể cache lịch
    rỗng. Poller 30s tự reload `activity_schedule` khi cache rỗng; cần kiểm tra
    log `GAMESTATE_SCHEDULE_RELOAD_WARN` nếu DB không đồng bộ.

15. [FIX_TK_MOUNT_COMBAT_GUARD 2026-09-05]: FollowLeader now applies activity_schedule.allow_mount_combat after route capability, so Tong Kim cannot re-enable mounted combat.
16. [FIX_PENDING_COMPLETED_GUARD 2026-09-05]: BeginOp rejects a fence already marked COMPLETED; recovery must reconcile server evidence before any one-shot action.
17. [GAMESTATE_KIN_FRIEND_CACHE 2026-09-05]: Kin cache hydrates kin_friend rows and Kin returns defensive copies, preserving friendship state across restart without map races.
18. [FIX_PURGE_KIN_FRIEND 2026-09-05]: Nameserver purge removes deleted roles from both kin_friend.role_name and kin_friend.friend_role, including the in-memory friend sets.

## 2026-09-05 - Follow-up verification after GLM core rewrite

- **[FIX_BHD_TWO_SWEEPS 2026-09-05]** `patrolTarget` hunts a boss only after `patrolLaps >= 2`; an early boss spawn no longer skips the two required floor sweeps.
- **[FIX_TK_RECONNECT_INVITE 2026-09-05]** The configured team leader invites the roster by name for at most 3 rounds, 30 seconds apart, and stops when the party reaches 6 members. This is static verification; reconnect UAT on GameServer is still pending.
- **[FIX_PARTY_SESSION_ROSTER 2026-09-05]** Party sessions retain the previous roster before upsert so JOINED/LEFT transitions are logged correctly; session counters update under the registry lock.
- **[FIX_BHD_LEADER_DEATH_REGROUP 2026-09-05]** When a BHD member sees the party leader dead/reviving, it heads to the existing floor-exit coordinate used by `MOVE_EXIT`, retries on a 10-second cadence, and lets `reconcileFloor` issue `ADVANCE` once `ExitOpen` is confirmed. In-game UAT must still confirm that this coordinate is the intended final door on every floor.
- **Open gap:** no direct UAT yet covers Tong Kim reconnect, per-guild boss allocation, or selecting the next live boss after a kill; current verification is static against Go, Lua, and `old_src`.
- **[FIX_DB_CREDENTIAL_LOG 2026-09-05]** `GAMESTATE_DB_SOURCE` logs only the ini path and destination schema; it does not log host, user, database, or password.
- **[FIX_HOURLY_EVENT_GATE 2026-09-06]** `gameStateHourlyMaintenanceDue` checks the activity window before both the DB lookup and the first-run zero timestamp, so inventory/repair/enhance maintenance cannot enter an event lane even when the state store is unavailable.
- **[FIX_HOURLY_CHAIN_NIL 2026-09-06]** The hourly chain tolerates a missing/disabled Youlong controller; this is required for safe initialization and non-Youlong profiles.
- **[FIX_PENDING_RECOVERY_GUARD 2026-09-06]** `gamestate.Store` tracks PENDING fences loaded at startup separately from fences created in the current session. `BeginOp` rejects recovered PENDING operations until server evidence calls `CompleteOp`, while same-session send retries remain possible.
