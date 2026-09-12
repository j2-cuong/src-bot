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

**DB tự tạo:** `wsjx_botstate` (utf8mb4) + 13 bảng, idempotent:
`bot_config`, `kin`, `kin_member`, `kin_friend`, `tong`, `tong_kin`,
`state_permanent`, `state_monthly`, `state_daily`, `state_hourly`,
`pending_op`, `activity_schedule`, `state_party_activity`.
`state_party_activity` được thêm trong source09/09 cho tín hiệu PT liên shard;
chưa apply/kiểm chứng migration này trên DB vận hành trong phiên agent.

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
KHÔNG phù nào, đánh trên ngựa theo bốn hệ đã chốt09/09. Săn Boss = bộ trên + càn khôn phù lên cùng
leader, đi tới boss không PK, tới nơi ưu tiên người rồi boss. BHD = bộ trên,
cấm truyền tống/càn khôn, chỉ xa phu về thôn. Train/idle = aura+follow+
pk_single+self_defense+scan+timed_buff, thoáng mọi loại di chuyển.

**Luật mới09/09:** TK/BHD radar luôn chạy trên đường; có đòn khả thi thì
giao chiến, hết địch tiếp luồng di chuyển của hoạt động. Train/boss tới điểm
mới đánh; leader không chờ tập hợp để mở combat. Member luôn Follow. Chỉ
1:1 Đao Thiếu,3:2 Tụ Tiễn,5:2 Nga My Kiếm,11:1 Chùy Minh được giữ ngựa khi
đánh; HorseLimit của từng chiêu vẫn là rào riêng. Mask ngựa cũ của DB traffic
TK/BHD được chuẩn hóa theo luật này, không sửa DB vận hành bằng tay.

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
- `BOT_LOG_ROLE_NAMES` — **[FIX_LOG_ROLE_PRIVACY 2026-09-09]** mặc định bật
  TÊN NHÂN VẬT (`role_name` cạnh `char_id`). `false` ẩn tên khi chia sẻ log.
  Account và các trường credential luôn che, độc lập cờ tên role. Đã có trong
  allowlist `tools/loginprobe/main.go` nhờ tiền tố `BOT_LOG_`; không thêm env.
- **Cờ dòng lệnh `--gs-ini <đường dẫn>`** (alias `--server-config`) — ưu tiên
  CAO NHẤT cho nguồn ini, trên cả `BOT_GS_INI`. AutoStart tự truyền
  `GS<serverId>servercfg.ini` khi khởi động bot.
- Các khoá shard/fleet cũ giữ nguyên; chỉ khoá trong allowlist
  `localEnvironmentKeyAllowed` mới có hiệu lực từ `loginprobe.env`.
- **`BOT_LICENSE_BYPASS_KEY` — [FIX_DIAGNOSTIC_BYPASS 2026-09-12]** chỉ có tác
  dụng trong binary diagnostic (`!release`) khi đúng giá trị dev nội bộ; bản
  release biên dịch stub luôn trả về false. Không đưa biến này vào gói prod;
  kế hoạch phát hành chính thức phải xóa cả khóa và các file bypass diagnostic.
- **Checkpoint license phân tán — [FIX_LICENSE_CHECKPOINT 2026-09-12]** chỉ nằm
  trong monitor license, dùng site-id/jitter và payload hash/quota; không gắn
  thêm vào FSM hay đổi thứ tự luồng bot. Nếu phát hiện lỗi thì chặn cấp slot
  mới, không đá session đang chạy.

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

0. **License asset-material v5** (`newLogic` §A) chưa bật: KTLIC2/X25519 hiện
  mới bọc envelope license theo installation; v4 vẫn dùng khóa tài sản theo
  build. Muốn chuyển khóa account/map vào license cần chốt registry cấp
  `S_build` và pipeline đóng gói frame; không được thêm trường giả rồi coi là
  đã chống patch.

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

19. [GAMESTATE_PARTY_ACTIVITY 2026-09-09]: Tín hiệu rút BHD/chết-hồi sinh/đã
    tới boss lưu cache + queue MySQL theo PT/native run, merge monotone. Poll
    1s/shard có thêm độ trễ queue/DB; không phải đồng bộ tức thì. Migration
    MySQL5.5 và khôi phục khi kill-process cần kiểm game/DB thật; chưa triển
    khai trong phiên agent. Fence thưởng UNKNOWN cần đối soát, không replay.
20. [FIX_REPORT_SCOPE 2026-09-09]: Nhánh dự phòng thưởng khi đổi GS trước
    kết trận chưa chứng minh positive-finalized của native run ở GS khác.
    Không lấy “không có mission ACTIVE trên GS hiện tại” làm bằng chứng toàn
    trận đã xong. Luồng OnClose bình thường có mốc finalize; ngoại lệ liên GS
    còn mở, xem báo cáo GPT-report mục giới hạn. Chưa sửa thêm gameplay trong
    lượt chỉ dọn file/hoàn thiện báo cáo.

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

## 2026-09-06 — Đợt sửa theo log phiên 20:56–21:33 (300 bot)

Nguồn bằng chứng: `build/bot-platform-diagnostic/logs/bots-20260906-*.log`
(5×64MB + tail) và DB thật `wsjx_botstate` (MySQL 5.5.15, đọc qua
`[WebjxDatabase]` của `GS1servercfg.ini`).

### FIX_SKILL_ALLOC_SPIN — `skillplanner.go enterFormationEnsure`

Nhánh "trận pháp còn hạn 30 ngày" trả `finishCycle` mà KHÔNG chốt
`formationLevel`/`formationRetryLevel`, trong khi cổng gọi vào nó
(`tickStandaloneProgression`) hỏi đúng hai biến đó. Kết quả: mỗi nhịp Tick một
vòng `SolveSkillPlan` đầy đủ + một lần nhả/khoá allocation admission + 2 dòng
log. **Đây là gốc của "nhân vật treo mãi".**

Bằng chứng: một tệp log 64MB có 26.449 dòng `SKILL_ALLOC_RESULT status=completed
plan_hash= steps=0` và **0** dòng `SKILL_FORMATION_FINISH` / `SKILL_BOOK_FINISH`
/ `SKILL_ALLOC_DIGEST_OK` — tức 100% số vòng đi qua đúng nhánh này. DB có
299/300 dòng `state_monthly` item='formation' còn hạn tới 06/10/2026. Riêng
DươngQuá (`p13620-s000208`) sinh 8.847 dòng trong 32 phút = 93% toàn bộ log của
nhân vật đó.

Hệ quả dây chuyền đã sửa cùng lúc: vòng quay này gọi
`latchStandaloneIdentity` → `resolvedKey = ""` mỗi nhịp, nên
`MandatoryPending`/`BlocksNewItemWork` true VĨNH VIỄN. Theo đúng chú thích sẵn
có ở nhánh `route_unsupported`, điều đó làm `runOneReconciled` bỏ qua MỌI tác vụ
READY khai báo `LeaseItem` — giải thích `AUTO_ACCEPT_NORMAL_TEAM` không chạy
(follow_phase=idle 100%, "không thấy tổ đội nào") và `tickItemWorkflowCycle`
không mở vòng nào (0 dòng `ITEM_WORKFLOW_CYCLE_STARTED`/`_SKIPPED`/`_DEFERRED`
trên toàn bộ log) — tức phi phong cũng không bao giờ tới lượt.

### FIX_HOURLY_CHAIN_SELF_LOCK — `hourly_chain.go` + `login_sequence.go`

`observeHourly` gọi `hourlyChainBlocked`, mà vế thứ hai của hàm đó là
`inventoryCheckFresh` — CHÍNH mốc do khối này sinh ra. Vòng khoá tự nuôi: chưa
có mốc ⇒ "inventory_check_stale" ⇒ return, không ghi mốc ⇒ mãi mãi không có mốc.

Bằng chứng: `state_hourly` có **300/300** dòng `last_inventory_check_at` NULL
trong khi 288/300 dòng có `last_enhance_at`; log có 739 dòng
`LOGIN_SEQUENCE_HOURLY_CHAIN_BLOCKED reason=inventory_check_stale`.

Tách thành `hourlyChainYoulongBlocked` (cổng của mắt xích GIỮA — chỉ hỏi Du
Long, dùng cho lượt check hành trang) và `hourlyChainBlocked` (cổng của mắt xích
CUỐI — Du Long + mốc hành trang, dùng cho `tryStartForge`). Luật mục 16 giữ
nguyên: mỗi mắt xích hỏi mắt xích ĐỨNG TRƯỚC nó, không hỏi cả chuỗi kể cả chính
mình.

### FIX_MANTLE_MONTHLY_LATCH — `mantle_auto.go reconcileBuyMantle`

Chốt `state_monthly` item='mantle' (30 ngày) đứng TRƯỚC `mantleUpgradeDue`, nên
sau chuyến phi phong đầu tiên của mỗi nhân vật thì mọi lượt kiểm lại tài phú bị
trả `NOT_APPLICABLE` suốt một tháng — đúng lỗi "Du Long → Cường Hóa không đổi
lại phi phong". Nay hỏi `mantleUpgradeDue`/`forcedSecond` TRƯỚC; chốt tháng chỉ
còn là LÝ DO khi không có gì để nâng.

Bằng chứng: 292/300 dòng `state_monthly` item='mantle' hạn tới 06/10/2026;
~293 lượt `BOT_MANTLE_*` (đúng một lượt/nhân vật) đối lại 2.756 dòng
`FORGE_ENHANCE_OK`.

### FIX_AURA_LIFECYCLE — `server_snapshot.go buildCharacterSnapshot`

`LifecycleGeneration` của thực thể self chỉ khác 0 sau
`applyVitalsLifecycleLocked`, mà hàm đó đòi máu của CHÍNH MÌNH trong gói 78
(chỉ tới khi vào region) hoặc gói 80 (chỉ gửi cho người chơi đang chiến đấu).
Nhân vật sống, đứng trong thành, không đánh nhau thì thế hệ nằm ở 0 vĩnh viễn và
aura trả `WAITING_DATA aura_lifecycle_generation_unknown`. Nay: sống ⇒ sàn 1
(bằng đúng giá trị thật đầu tiên, nên không sinh chu kỳ aura thừa).

Bằng chứng: 2.501/9.532 mẫu `BOT_STATS` (26,2%) mang lý do đó; bot
`p13620-s000003` nằm ở trạng thái này trọn 37 phút không tự thoát.

### FIX_PARTY_ROSTER_STORM — `party_session.go`

Registry session dùng chung theo `TeamNumber` bị MỌI thành viên ghi đè roster
bằng cách nhìn riêng, mà các cách nhìn lệch nhau từng nhịp. Nay chỉ MỘT chủ
roster được ghi (`partySessionClaimRosterLocked`): đội trưởng ưu tiên; roster
rỗng không bao giờ giành quyền; chủ rời đội thì NHẢ quyền chứ không xoá trắng;
chủ im quá 30s thì nhường.

Bằng chứng: 173.828 `FLOW_PARTY_MEMBER_JOINED` + 173.625 `FLOW_PARTY_MEMBER_LEFT`
= 47% toàn bộ log. PT 9 có 48 bot cùng ghi; `p13620-s000115` ghi size=0 1.289
lần trong 60 giây. Roster phía server thì ổn định (505 `TEAM_MEMBER_ADDED`, 0
`TEAM_MEMBER_REMOVED`/`TEAM_LEFT`) — dao động nằm trọn ở tầng session.

### FIX_ORG_ZERO_SINCE — `kin_fsm.go dropIntentsFor`

Hàm nhận thêm tham số `now`; trước đây truyền `time.Time{}` vào
`setKinState`/`setTongState`, làm `kin.since`/`tong.since` = mốc zero và mọi hạn
giờ nghi thức (`PartyAssembleTimeout`, `TravelTimeout`, `CashTimeout`) tính bằng
`now.Sub(since)` thành hơn hai nghìn năm.

### Còn bỏ ngỏ sau đợt này (cần một phiên chạy mới để chốt)

1. **7/24 tộc kẹt FSM `travel`, lý do nhịp cuối `solo_party_ready`, và 0 dòng
   `travel_timeout` trên toàn bộ log** — `stepKin` không được gọi lại sau khi
   vào `kinTravel`. Giả thuyết đang mạnh nhất: làn tổ chức bị đói vì
   FIX_SKILL_ALLOC_SPIN (BlocksNewItemWork true vĩnh viễn). Chạy lại sau đợt sửa
   này rồi đối chiếu: nếu vẫn 0 dòng `travel_timeout` thì phải thêm watchdog
   độc lập cho `kinTravel`/`kinReturnTravel`.
2. **8/24 tộc `blocked: leader_not_in_fleet:<tên>`** (Naraku, Gilgamesh,
   EzioAuditore, Inuyasha, HồngTuyết, ThượngPhi, CesareBorgia, ShirouEmiya) —
   KHÔNG phải lỗi code. `sweepAbsentKinLeaders` cố ý không đôn người khác lên
   làm tộc trưởng (server ghi người gửi CreateKin làm tộc trưởng thật, và chức
   vụ bang buộc theo tộc trưởng cấu hình). Việc cần làm là mở rộng lô account
   để phủ hết 24 tộc trưởng.
3. **`aura_skill_unallocated`** (473 mẫu: skill 61, 109, 25, 78, 201, 228, 116,
   164) — kỹ năng aura có trong bảng cộng điểm, nhân vật đủ cấp, mà bảng vẫn
   trả `steps=0`. Cần soát dữ liệu `gsfightplan` cho các nhánh đó.
   `route_has_no_aura` (2.660 mẫu) và `aura_below_skill_level/manual_level`
   (338 mẫu) là ĐÚNG theo dữ liệu server — xem chú thích
   `phase6AuraUnavailableReason`.
4. **`kin_friend` 0 dòng dù có 530 `ORG_FRIEND_ADD_CONFIRMED`** — không phải mất
   state: `gameStateSyncOrganizationFromSnapshot` chỉ ghi hảo hữu TRONG khối
   `kin.HasKin` (khoá chính của bảng gồm `kin_name`). Có tộc rồi thì mirror 5
   phút tự ghi lại đủ. Nếu vận hành muốn lưu hảo hữu độc lập với tộc thì phải
   đổi schema — chờ chốt.
5. **`LongVân` có trên game (kin_id=1615870905) nhưng thiếu trong
   `wsjx_botstate.kin`** — cần kiểm lại ở phiên sau khi tộc trưởng TiêuPhong có
   `Kin.HasKin` trong snapshot.
6. **`state_hourly.last_enhance_at` ghi theo UTC còn `updated_at` theo giờ máy**
   (14:32:54 vs 21:32:54 cùng một hàng). Đọc/ghi nhất quán qua cache RAM nên
   chưa gây lỗi, nhưng mọi truy vấn tay phải nhớ lệch 7 tiếng.

## 2026-09-06 (khuya) — Đợt sửa theo log phiên 22:43–23:20 + DB thật

Nguồn bằng chứng: `build/bot-platform-diagnostic/logs/bots.log` (75.071 dòng,
36 nhân vật) và DB `wsjx_botstate` / `wsjx_nameserver` đọc trực tiếp.

### MỘT GỐC — bốn triệu chứng: state cũ của nhân vật ĐÃ XÓA bị nhân vật MỚI TRÙNG TÊN thừa kế

Vận hành xóa `wsjx_nameserver` rồi tạo lại 36 nhân vật, nhưng `wsjx_botstate`
khoá mọi bảng theo **tên nhân vật** — tên trùng là thừa kế nguyên state. Đo được:

| Bảng | Dữ liệu rác | Ghi lúc | Hậu quả |
|---|---|---|---|
| `state_monthly` item='formation' | 299 hàng, hạn 06/10 | ~13:58 (lứa cũ) | `enterFormationEnsure` cắt lượt → **0 nhân vật có trận pháp** |
| `state_daily.youlong_done` | 297 hàng = 50 (= trần ngày) | 21:13–21:19 (lứa cũ) | task Du Long trả DONE_FOR_PERIOD mà không đi |
| `pending_op perm.horse` | 300 hàng PENDING | 20:56–21:03 | fence sót (đã có `ONBOARD_FENCE_EVIDENCE_OVERRIDE` xử lý) |

Chuỗi dây chuyền đo được trong log: thiếu trận pháp →
`requiredEventEquipmentBlockReason = event_formation_missing` → **vừa** chặn
`training_admission` (2.433 dòng `PK_IDLE_NO_TARGET`) **vừa** chặn
`FOLLOW_LEADER` (0 dòng `FLOW_FOLLOW_PHASE` trên TOÀN BỘ log) → PT lập xong 6
người mà thành viên không bám được leader đi train.

### FIX_NAMESERVER_CHARSET — `gamestate/nameserver.go`

`wsjx_nameserver.rolename` khai CHARSET=latin1 nhưng chứa byte UTF-8. Client Go
nối utf8mb4 nên MySQL mã hoá lại hai lần: `CôngTônChỉ` (43 C3B4…) về tới Go
thành `CÃ´ngTÃ´nChá»‰` (43 C383C2B4…). Hậu quả **hai chiều**:
- 13 nhân vật tên tiếng Việt ĐANG SỐNG bị tính là orphan (276/300 thay vì
  264/300), mà nhánh `trusted` lại BỎ QUA rào tỉ lệ 50% ⇒ một lần chạy shard 0
  là xoá sạch state của chính nhân vật đang chơi;
- tên thuần ASCII (DioBrando, Kitana…) vẫn khớp nên lỗi ẩn kỹ.

Sửa: đọc `CAST(col AS BINARY)` → Go nhận đúng byte trên đĩa (đúng cho cả cột
utf8 thật). Thêm **rào chữ ký lệch bảng mã** (`nameserverNonASCIIMatch`): có tên
non-ASCII mà khớp ĐÚNG 0 trong khi ASCII vẫn khớp ⇒ ABORT, không xoá gì. Đối
soát lại trên DB thật sau khi sửa: orphan **264/300**, danh sách "xoá nhầm nhân
vật sống" **rỗng**.

### FIX_FORMATION_EVIDENCE_OVER_LATCH — `skillplanner.go enterFormationEnsure`

Chốt `state_monthly` chỉ được tin khi ô `SlotZhen` THẬT SỰ có món. Ô trống ⇒ chốt
là RÁC ⇒ đi xin lại (`SKILL_FORMATION_LATCH_STALE`). Chưa có ảnh chụp hành trang
(`inventoryKnown()` false) thì hoãn `skillPlannerFormationLatchProbeDelay` (5s)
chứ không kết luận — không tái sinh vòng quay của FIX_SKILL_ALLOC_SPIN. Cùng
nguyên tắc đã áp cho phi phong ở FIX_MANTLE_MONTHLY_LATCH; đây là hai chỗ DUY
NHẤT gọi `gameStateMonthlyValid`.

### FIX_YOULONG_DAY_LATCH — `youlong_controller.go`

Hai thước đo "Du Long xong chưa" lệch nhau và khoá chết nhân vật:
- task/làn sóng hỏi STATUS → hết ngân sách = xong;
- chuỗi mục 16 hỏi `doneFor` → vẫn `youlong_day_pending`.

Nhánh `youlong_daily_budget_spent` và `youlong_home_town_has_no_rooms` trả
DONE_FOR_PERIOD mà KHÔNG chốt `doneFor`, nên chuỗi Du Long → check hành trang →
cường hóa không bao giờ mở. Bằng chứng: 5 bot còn ở map 2 lúc cuối log đều mang
`active_tasks=0` + `LOGIN_SEQUENCE_HOURLY_CHAIN_BLOCKED reason=youlong_day_pending`,
và `PROGRESSION_STAGE` ghi `stage=youlong` với `stage=complete` TRÙNG mốc thời
gian tới từng phần triệu giây. Nay cả hai nhánh gọi `finishDay`.
`HourlyChainPendingReason` cũng trả "" khi Du Long tắt bằng cấu hình (trước đây
profile tắt Du Long là tự khoá cường hóa vĩnh viễn).

### FIX_TRAFFIC_PAUSE_STALENESS — `tools/loginprobe/gamestate.go`

`FIX_POLLER_PAUSE_IN_EVENT` cho poller ngủ TRỌN sự kiện (~50 phút), trong khi
`activityTrafficStaleAfter` = 1 phút coi dữ liệu là cũ. Hai cơ chế triệt tiêu
nhau: **cả hạm đội rơi khỏi kế hoạch sự kiện đúng 60 giây sau khi sự kiện bắt
đầu**. Bằng chứng: 36 dòng `FLOW_PLAN_SWITCH to=tong_kim/late source=db_traffic_active`
lúc 23:00:02, rồi 36 dòng `to=train_idle source=idle` lúc 23:01:02 — cách nhau
60,005 giây, trong khi cửa sổ Tống Kim còn tới 23:45.

Sửa bằng `republishWhilePaused`: vẫn ngủ, vẫn không hỏi DB và không ghi log lặp,
nhưng mỗi nhịp poll publish LẠI đúng tập entry cũ để gia hạn dấu thời gian. Van
"poller chết thì hết giữ lane" còn nguyên.

### FIX_EVENT_ELIGIBLE_DAILY_INFO — `party_session.go partyEventEligible`

Theo yêu cầu vận hành "chưa hoàn thành info ngày thì đừng vào PT". Mốc cũ
`progressionWavePersonalWorkSettled()` chỉ đòi `>= youlong`, tức vừa BƯỚC VÀO Du
Long đã bị kéo vào sự kiện. Nay thêm hai vế: làn sóng phải tới
`progressionWaveComplete` và `hourlyChainBlocked` phải MỞ (Du Long → check hành
trang → cường hóa/phi phong). Log lý do qua `FLOW_EVENT_EXEMPT`
(`daily_info_pending:*`, `hourly_chain_pending:*`) — phiên trước có **0** dòng
exempt trong khi 36/36 nhân vật nhảy vào Tống Kim mà không ai có trận pháp.

### FIX_HOURLY_CHAIN_VAN_LATCH — `hourly_chain.go`

Van 8 giờ trước đây xoá `hourlyChainWaitSince` rồi return "" ⇒ lượt hỏi kế tiếp
lại khoá thêm 8 giờ; van gần như vô dụng, và từ khi có người gọi thứ hai
(`partyEventEligible`) thì hai lượt trong cùng một nhịp chia nhau một lần mở. Nay
chốt theo ngày server bằng `hourlyChainTimeoutLoggedFor`.

### FIX_PACKAGE_DROP_SUPERVISOR — `build/build-loginprobe.bat`

`loginprobe-supervisor.ps1` (102 KB) KHÔNG còn được đóng gói: AutoStart chạy
thẳng `loginprobe.exe` qua `BotController.StartDirectExe` (`AutoStart/src/AppConfig.cs`
ghi rõ "khong con supervisor script"), không còn đường nào gọi file đó. Đã bỏ ở
cả 4 chỗ: biến template, bước kiểm cú pháp, lệnh copy, và HAI danh sách artifact
(stage + published). Các file còn lại trong gói đều CÓ người đọc:
`data_account.txt` (`account_catalog_diagnostic.go`, chỉ profile diagnostic),
`mapdata.db`, `world-boss-schedule.json` (`worldboss_controller.go`),
`loginprobe.env`, `Sever/` (`config.go` appendCandidate), `release-manifest.json`
(bản ghi toàn vẹn lúc build, không đọc lúc chạy). Bản gốc
`build/loginprobe-supervisor.ps1` đã `git rm`.

### FIX_PURGE_VISIBILITY — `gamestate/store.go` + `nameserver.go` + `loginprobe/gamestate.go`

Cơ chế vận hành dựa vào: MỖI LẦN chạy bot phải trả lời được "chạy lại từ đầu hay
chạy tiếp, nhân vật nào đã bị xóa thì state có dọn theo không". `PurgeDeletedRoles`
nay ghi `PurgeSummary` (Tracked/Known/Purged/Trusted/Checked), đọc qua
`Store.LastPurge()`, và shard 0 in MỘT dòng đủ ý:

    GAMESTATE_NAMESERVER_SYNC_OK mode=fresh_start|continue tracked_roles=N
      nameserver_roles=N purged_roles=N kept_roles=N trusted_probe=true|false

`mode=fresh_start` = DB state trắng (bắt đầu từ số 0, không chạm nameserver);
`mode=continue` = có state cũ, đã đối soát. Bản trước chỉ in `purged_roles` nên
lượt đối soát gần như vô hình — không ai biết nó có so khớp được gì hay không.

### Còn bỏ ngỏ sau đợt này

1. **Nhân vật xóa rồi tạo lại TRÙNG TÊN vẫn thừa kế state ngày/tháng.** Purge chỉ
   dọn được tên KHÔNG còn trong nameserver. `char_id` trong log là
   `md5(account|role)` nên không phân biệt được hai lần tạo. Muốn chặn tận gốc
   phải lấy role id thật của server và ghim vào `state_permanent` — cần soát
   protocol trước. Hiện tại đường chống đỡ là "bằng chứng server thắng chốt DB"
   (đã áp cho trận pháp + phi phong) và purge đã chạy đúng.
2. **`FORGE_STATION_WAIT evidence=snapshot_outside_band travelling=true` đứng
   yên 75 giây cùng một toạ độ** (npc_distance=362, band=256). Mover báo Busy mà
   chân không đi; controller không có watchdog nên chờ vô hạn. Cần một phiên
   chạy nữa để xác nhận đây là pathing bị chặn hay Mover kẹt cờ.
3. **`TRAINING_SPOT_HOLD reason=roster_not_gathered_at_spot`** — sẽ tự đỡ khi
   FOLLOW_LEADER hết bị `event_formation_missing` chặn; cần đo lại sau đợt này.

## 2026-09-07 — Đợt sửa theo phiên log 00:26–01:00 (36 nhân vật)

Nguồn bằng chứng: `build/bot-platform-diagnostic/logs/bots.log` (100.078 dòng,
34 phút) + DB thật `wsjx_botstate` / `wsjx_nameserver` (MySQL 5.5.15), query
trực tiếp, không suy đoán.

### FIX_PURGE_STARTUP_RACE — đối soát nameserver chạy sai THỜI ĐIỂM

**Đây là nguyên nhân thật của "xóa nameserver, tạo lại 36 nhân vật mà
wsjx_botstate vẫn còn 300 role cũ" — KHÔNG phải rào charset, không phải rào tỉ
lệ.** Ba dữ kiện đo trực tiếp:

| Đo được | Giá trị |
|---|---|
| `information_schema.TABLES.CREATE_TIME` của `wsjx_nameserver.rolename` | `2026-09-07 00:23:23` |
| Dòng log đầu tiên của tiến trình bot | `2026-09-07 00:26:15` |
| Mọi dòng `ONBOARD_ARMED` | `role_created=true` |

Nghĩa là: vận hành tạo lại DB (bảng RỖNG) → bot khởi động → `PurgeDeletedRoles`
chạy MỘT LẦN trong `openGameStateStore`, lúc đó `rolename` chưa có dòng nào →
`knownRoleNames` trả lỗi → fail-open (đúng: tập rỗng thì cấm xóa) → **không dọn
gì** → chính bot mới tạo lại 36 nhân vật sau đó → không có lượt đối soát thứ hai
nào trong cả đời tiến trình.

Sửa (`tools/loginprobe/nameserver_reconcile.go`, MỚI): lượt đối soát được thử
lại từ poller 30 giây cho tới khi KẾT LUẬN được đúng một lần rồi dừng. Ba điều
kiện cho lượt hoãn (fleet đang online nên phải chặt hơn lúc khởi động): tập dò
không rỗng, tập dò TIN CẬY (`rolename`.`RoleName`), và kích thước tập dò ĐỨNG
YÊN qua hai lần đo liên tiếp (fleet còn tạo nhân vật thì con số còn nhảy).

**Kiểm chứng:** chạy chính `gamestate.PurgeDeletedRoles` trên một bản sao
`wsjx_botstate_dryrun` của DB thật → `tracked=300 known=37 purged=264
trusted=true`; bảng sau khi dọn: `state_permanent` 300→36, `state_hourly`
300→36, `state_daily` 333→72, `state_monthly` 892→108, `pending_op` 1210→152,
`kin` 7→6, `kin_member` 54→36. Schema thử đã DROP.

### FIX_PURGE_CHARSET_FALSE_POSITIVE — rào bảng mã kiểm sai thứ

Rào cũ hỏi "tên có dấu bên bot state có khớp cái nào trong tập dò không"; không
có thì kết luận đọc sai bảng mã và ABORT. Câu đó trộn hai chuyện khác hẳn nhau —
đọc sai byte, và hạm đội đã thay lứa nhân vật — nên nó sẽ chặn đúng đợt dọn hợp
lệ khi lứa mới không giao tên với lứa cũ. Nay kiểm CHÍNH TẬP ĐỌC ĐƯỢC:
`nameserverProbeDoubleEncoded` gỡ ngược cp1252 rồi hỏi "có ra UTF-8 hợp lệ
không" (chữ ký của mã hoá hai lần), cộng `nameserverProbeInvalidUTF8`. Hai phép
thử này không phụ thuộc bot state nên không thể nhầm.

### FIX_PURGE_ORPHAN_GROUPS — dọn cả vỏ tộc/bang

`kin_member` bị dọn mà `kin` để nguyên là còn lại cái vỏ (đo: 7 dòng `kin`, 54
thành viên toàn lứa cũ). Nay xoá `kin` không còn thành viên nào, `tong_kin` trỏ
tới kin đã mất, `tong` không còn kin nào — đo SAU khi xoá role mồ côi, trong
cùng transaction. Cache RAM trôi theo.

### FIX_PURGE_LOG_SINK — kết quả đối soát vào FILE LOG

Hai dòng `GAMESTATE_NAMESERVER_SYNC_OK|WARN` trước đây chỉ đi ra stdout/stderr.
Bot chạy qua AutoStart thì không ai giữ được cửa sổ đó, nên trong `bots.log`
KHÔNG có một dòng nào trả lời "sao state cũ vẫn còn" — đã mất trọn hai phiên
điều tra vì đúng chỗ này. Nay ghi qua `botlog` (cùng tệp với mọi dòng bot), kèm
`stage=startup|deferred_after_fleet_online`, `purged_sample` (12 tên đầu) và
`GAMESTATE_NAMESERVER_SYNC_WAIT` khi đang chờ nameserver có dữ liệu.

### FIX_PURGE_EMPTY_NAMESERVER — "rolename rỗng" là KẾT LUẬN, không phải lỗi

Vận hành báo lần thứ ba: xoá `wsjx_nameserver` tạo lại mà `wsjx_botstate` vẫn y
nguyên. Đo trên log phiên 12:34–12:47 ngày 07/09 thì cơ chế CÓ chạy, chỉ là chạy
MUỘN:

| Mốc | Dòng log |
|---|---|
| 12:34:06 khởi động | `GAMESTATE_NAMESERVER_SYNC_WARN stage=startup tracked_roles=300 nameserver_roles=0 error="no readable role names"` |
| 12:37:48 | `GAMESTATE_NAMESERVER_SYNC_WAIT reason="no readable role names"` |
| 12:43:18 | `GAMESTATE_NAMESERVER_SYNC_OK stage=deferred_after_fleet_online tracked_roles=300 nameserver_roles=37 purged_roles=264 kept_roles=36` |

DB thật lúc kiểm lại: `state_permanent` 36, `state_hourly` 36, `state_daily` 72,
`state_monthly` 108, `pending_op` 152, `kin` 6, `kin_member` 36 — đúng lứa mới.
Nghĩa là cửa sổ "nhìn vào DB thấy y nguyên" dài ~9 phút, và vận hành nhìn trong
cửa sổ đó.

Gốc: `knownRoleNames` gộp **"bảng rỗng"** với **"không đọc được"** thành cùng một
lỗi (`has no readable role names`), nên lượt khởi động — đúng lúc nameserver vừa
bị xoá sạch — luôn fail-open, phải chờ chính hạm đội tạo lại nhân vật rồi mới có
lượt hoãn dọn được. Nhưng "rolename rỗng" chính là câu trả lời vận hành cần:
không còn nhân vật nào ⇒ mọi role trong state là của lứa đã chết.

Sửa:
- `knownRoleNames` trả `(tập rỗng, trusted=true, nil)` khi câu lệnh trên bảng
  chuẩn `rolename`.`RoleName` CHẠY XONG mà không có dòng nào (`preferredQueried`).
  Rỗng từ bảng dò bằng heuristic vẫn là lỗi — ở đó "rỗng" có thể là dò nhầm bảng.
- `PurgeDeletedRoles` tách `err != nil` khỏi `len(known) == 0`; tập rỗng + trusted
  ⇒ mọi role tracked là mồ côi ⇒ dọn hết trong một transaction.
- `trackedRoleNames` gộp thêm `kin_member`: role chỉ còn dấu vết ở đó cũng phải
  bị dọn.
- Poller chỉ CHỜ khi chưa đọc được (`probe_empty_untrusted`, nhịp 1 phút thay vì
  5); rỗng-mà-đọc-được đi thẳng vào luật đứng-yên-hai-nhịp rồi dọn.
- Dòng log mới `mode=nameserver_empty` để phân biệt với `fresh_start`/`continue`.

**Kiểm chứng** (clone `wsjx_botstate` → `wsjx_botstate_dryrun`, chạy chính
`gamestate.PurgeDeletedRoles`, schema thử đã DROP):

| Ca | Kết quả |
|---|---|
| nameserver chỉ có bảng lạ `accountname`, rỗng | `purged=0 checked=false err="no readable role names"` — TỪ CHỐI, không xoá gì |
| `rolename` rỗng (đúng ca vận hành) | `purged=36 checked=true trusted=true`; cả 7 bảng về 0 |
| `rolename` còn 10 tên | `purged=27 kept=9 trusted=true` (tên thứ 10 không có trong state) |

Từ nay lượt KHỞI ĐỘNG tự kết luận được ngay ở ca "xoá sạch nameserver rồi chạy
lại bot" — không còn cửa sổ 9 phút.

### FIX_CAST_QUARANTINE_SCOPE — nguyên nhân "npc ngay chân mà 2–5 giây mới đánh"

`CombatCastQuarantine` (4 giây) là cách ly của MỘT chữ ký dây
(generation+chiêu+mục tiêu), để một biên nhận tới muộn không bị gán nhầm cho đòn
mới. Nó bị rò ra thành cổng CHUNG của cả nhân vật ở BA chỗ (rà theo luồng code,
không theo comment):

1. `finishPhase6CastTerminal` gán mốc cách ly vào `phase6CastNextAt` — cổng chung
   của làn ra đòn;
2. `stepPhase6Cast` trả `NextEligibleAt = hết hạn cách ly`;
3. **`reconcilePhase6Cast`** — bản sao thứ ba, bị bỏ sót ở lượt sửa đầu vì nó nằm
   ở đường reconcile chứ không phải đường step.

Cơ chế khoá, xác minh bằng code trong `task_scheduler.go`:
`applyTaskEvaluation` (:1797) gán thẳng `state.NextEligibleAt = evaluation.NextEligibleAt`;
`readyTasks` (:1373–1380) chỉ nhận `Ready`/`WaitingReceipt` và loại mọi state có
`now.Before(NextEligibleAt)`; còn `Reconcile` có nhánh
`oldState.Status == Cooldown && now.Before(oldState.NextEligibleAt)` với **THÂN RỖNG**
(:475–477) nên state được giữ nguyên và reconcile KHÔNG chạy lại. Tức hai khoá
4 giây chồng lên nhau, và trong suốt quãng đó `phase6NoteTargetInRange` cũng không
chạy — nên `in_range_latency_ms` TỰ GIẤU mất chính quãng này (sau ABORTED nó chỉ
p50 = 217 ms, nhìn như không có vấn đề gì).

**Số đo trên log 07/09/2026** (9.479 đòn) — khoảng cách từ TERMINAL tới đòn kế
tiếp của cùng nhân vật:

| TERMINAL trước đó | số lần | p50 | p90 |
|---|---|---|---|
| RECEIPT | 7.915 | **451 ms** | 2.219 ms |
| ABORTED (`target_invalid`) | 1.198 | **4.227 ms** | 6.226 ms |
| TIMEOUT (`receipt_timeout`) | 326 | **4.211 ms** | 6.256 ms |

1.524 lượt × ~3,8 giây đông cứng vô cớ ≈ 5.800 giây chết trong một log 34 phút.
`ABORTED/target_invalid` chiếm 12,8% số đòn — mục tiêu chết giữa lúc cast là
chuyện xảy ra liên tục khi cả PT tập trung hoả lực, nên đây là đường thường
xuyên chứ không phải ca hiếm. Chuỗi ShangTsung là bằng chứng trực tiếp:
`00:47:28.185 SENT` → `00:47:30.851 TIMEOUT` → `00:47:35.069 SENT` (+4,218 s),
lặp y hệt ở +4,002 s và +4,234 s.

Đây cũng là lý do vận hành thấy **phản kháng thì tức thì** còn đánh quái thì
chậm: `self_defense` không đi qua `phase6CastNextAt` (đo:
`FLOW_SELF_DEFENSE_ATTACKED` 00:49:09.108 → `SELF_DEFENSE_RETALIATION_PK_SENT`
00:49:09.109).

Sửa: (a) bỏ hẳn việc gán mốc cách ly vào `phase6CastNextAt` — sàn nhịp
`CombatCastFloor` là cổng chung duy nhất còn lại; (b) `phase6RotationPlan` tự
BỎ QUA luật có chữ ký đang bị cách ly để rơi xuống chiêu kế (chỉ ở `phase6PlanCast`,
không đụng halt/approach); (c) cả `stepPhase6Cast` lẫn `reconcilePhase6Cast` hẹn lại
đúng một nhịp lịch thay vì tới hết hạn cách ly. Cách ly vẫn nguyên hiệu lực trong
`CastFSM.Begin`.

**Đường buff KHÔNG sửa** dù `phase6_buff.go:719, 776, 897` có đúng ba bản sao của
cùng khiếm khuyết: chữ ký buff luôn `TargetNpcID = self` nên không có đường thoát
"đổi mục tiêu", và hoãn một lượt buff 4 giây không đổi hành vi đánh nhau. Ghi lại để
không ai tưởng là đã sót.

### FIX_ROTATION_TIER_FALLBACK — lỗ hổng trộn chiêu đúng lúc lên cấp 90

Bảng vòng chiêu thay chiêu theo cấp bằng một cặp CÙNG priority. Chùy Minh
(`11:1`): `194 Khai Thiên Thức` (cấp 10–89) và `202 Long Thôn Thức` (từ cấp 90),
cùng priority 30, `202` mang `StateGate=learned`. Đúng lúc nhân vật lên 90,
`194` bị trần cấp loại còn `202` CHƯA được cộng điểm (`baseline_one`,
SkillPlanner cấp điểm theo lượt riêng) ⇒ vòng chiêu mất hẳn chiêu cận chiến lấp
chỗ trống, nên trong lúc `198` (hồi 10 s) và `199` (hồi 3 s) đang hồi thì không
có gì để đánh. Nay luật bị trần cấp được giữ ở CUỐI danh sách làm lưới đỡ:
`202` luôn được thử trước, chỉ rơi xuống `194` khi `202` chưa học.

Thứ tự giải ra (kiểm chứng bằng `gsfightplan.Canonical()`):

| Cấp | Thứ tự vòng chiêu Chùy Minh |
|---|---|
| 50–89 | `198` (p10, 520 MPS, cd 10s) → `199` (p20, 520) → `194` (p30, 80) |
| ≥ 90 | `198` → `199` → `202` (p30, 80) → *(lưới đỡ)* `194` |

Đúng luật vận hành yêu cầu: Phách Địa Thế → chờ hồi → Khốn Hổ Vân Tiếu → chờ
hồi → trong lúc hai chiêu trên hồi thì Khai Thiên Thức (<90) / Long Thôn Thức
(≥90).

### PK_TRACE_FULL — log PK đầy đủ theo vòng đời từng mục tiêu

`botbehavior/pk_target_trace.go` (MỚI). Bốn dòng cũ (`WORLD_ENEMY_SCAN`,
`FLOW_SCAN_ENGAGE`, `COMBAT_CAST_SENT`, `COMBAT_CAST_TERMINAL`) nằm rải rác và
KHÔNG dòng nào biết mục tiêu chết lúc nào, nên mỗi lần điều tra phải viết script
nối tay theo `char_id` + npc.

- `PK_TARGET_TRACE` — MỘT dòng khi kết thúc giao chiến với một mục tiêu:
  `role`, `target_npc_id`, `target_kind`, `map_id`,
  `npc_first_seen_at` / `engaged_at` / `first_cast_at` / `ended_at` (mốc tuyệt
  đối), `seen_to_engage_ms` / `engage_to_first_cast_ms` /
  `seen_to_first_cast_ms` / `first_cast_to_end_ms`, `casts` / `receipts` /
  `timeouts` / `aborts` / `failures`, `skills` (dạng `198x3,199x2,194x5`),
  `life_permille_open|end`, `end_reason` (`killed` / `left_world` /
  `target_switched`).
- `PK_ROTATION_PLAN` — thứ tự trộn chiêu đã giải ra, một dòng mỗi lần đổi
  (route, cấp): `order=198@p10/r520/cd10s,199@p20/r520/cd3s,194@p30/r80/...`.
- `BOT_LOG_ROLE_NAMES=true` (MỚI, mặc định tắt, đã có sẵn trong allowlist tiền
  tố `BOT_LOG_`) mở khoá TÊN nhân vật trong log — `char_id` vẫn luôn có nên tắt
  cờ thì log vẫn lần được một nhân vật suốt phiên.

Khối lượng: `PK_TARGET_TRACE` là một dòng cho mỗi lần giao chiến CÓ ra đòn
(~5.000 dòng/34 phút ở phiên đo, ít hơn `WORLD_ENEMY_SCAN` 14.409), không phải
một dòng mỗi nhịp Tick.

### Cổng "sao chép client" — một cổng THẬT, hai cổng loại (2026-09-07)

Đường thi triển chiêu là **client gác cổng, server câm có chủ đích**. `coregroup`
biên dịch hai lần; bản client `KNpc::DoSkill(nFrameDelta, nX, nY)`
(`knpc.cpp:2750`) chạy TRỌN bộ kiểm rồi mới gọi `SendClientCmdSkill`, còn bản
server (`knpc.cpp:2651`) kiểm lại như anti-cheat và bỏ im lặng. Macro
`__PROCESS_USESKL_FAILED__` (`kfightskillsetting.h:16-33`) chỉ notify ở nhánh
`#ifndef _SERVER` vì nó bắn vào UI cục bộ, KHÔNG phải vào mạng.

⇒ **Không được vá GameServer để trả gói báo lỗi.** Đó là thêm một protocol mà
không client thật nào chờ. Việc phải làm nằm hết ở bot.

| Cổng client | Đo được | Kết luận |
|---|---|---|
| `CheckCastCost` (nội lực) | `skill_cost_v` trong script môn phái: Phách Địa Thế 100→**250** theo cấp chiêu, Khốn Hổ Vân Tiếu 10→50, Long Thôn Thức 27→54. 150 chiêu ở 12/13 môn phái có bảng này | **THẬT — đã làm**, xem FIX_CAST_MANA_GATE |
| `!m_FightMode && !PeaceCanUse()` | `fight_mode=0` (biết chắc TẮT) = 235/30.023 dòng toàn log, **0 lần** trên `COMBAT_CAST_TERMINAL` | Chưa đủ căn cứ; thêm vào còn tạo nguy cơ khoá 45 s vì `ensureCombatFightState` chỉ chạy SAU khi plan đã Ready |
| `HorseLimit` theo từng chiêu | 11 chiêu `HorseLimit=1` được tung thật (2.831 đòn), timeout **2,58%** so với **3,81%** của nhóm không ràng buộc | Ngược dấu với giả thuyết; cổng route-level hiện có đã gánh đủ |

**BẪY ĐÃ MẮC, ghi lại để không lặp:** lượt đầu tôi kết luận cổng nội lực "không
tồn tại" vì cột `CostValue` của `gamedata/setting/fightskill/skill.txt` bằng 0 ở
**cả 1.875 dòng**. Sai. Chi phí là ĐƯỜNG CONG THEO CẤP nằm trong
`script/fightskill/faction/*.lua`, đúng cùng cơ chế `GetLevelData` mà chính bot
đang dùng cho thời gian hồi chiêu (`skill_mintimepercast_v`). Bằng chứng bác bỏ
nằm ngay trong code của mình mà không đối chiếu. **Cột nền bằng 0 không có
nghĩa là giá trị bằng 0 — luôn hỏi có đường cong Lua không.**

### FIX_CAST_MANA_GATE — cổng nội lực (2026-09-07)

Đường im lặng, truy theo code chứ không suy đoán:

```
knpc.cpp:2677   if (CanCastOutSkill(...) && (m_Kind != kind_player ||
                    m_SkillList.CostForCast(m_ActiveSkillID)))
knpcskill.cpp:994  CostForCast -> m_rNpc.Cost(GetSkillCostType(), GetSkillCost())
```

`Cost()` trả FALSE khi thiếu ⇒ khối `if` hỏng ⇒ server `return`, KHÔNG gói 93 và
KHÔNG gói báo lỗi ⇒ bot chờ hết `CombatCastTimeout` 2,5 s rồi ghi
`receipt_timeout`. Client không bao giờ rơi vào đó vì gọi `CheckCastCost`
(`knpcskill.cpp:979`) TRƯỚC khi gửi rồi lặng lẽ đổi chiêu.

Bot **chưa từng đọc nội lực của chính nó**: `CurrentMana`/`MaxMana` chỉ xuất
hiện trong `gsworld/tracker.go` (giải mã gói), không có một chỗ nào trong
`botbehavior` dùng tới.

Đã làm:
- `tools/skilldatagen` bắt thêm `skill_cost_v` → `SkillLevels.CostByLevel` +
  `BaseCost`; sinh lại `skilltable_generated.go` (**176 dòng THÊM, 0 dòng đổi** —
  không đụng giá trị cũ nào).
- `SkillLevels.CostAt(level)` trả chi phí một lần thi triển ở cấp chiêu đó.
- `phase6SkillCostShort` gắn vào vòng duyệt luật của `phase6RotationPlan` (chỉ
  `phase6PlanCast`): biết chắc thiếu thì `continue` sang chiêu RẺ HƠN thay vì
  gửi rồi chờ 2,5 s. Chùy Minh cạn nội lực sẽ tự rơi 198 (250) → 199 (50) →
  194 (20). Chưa biết (không có ảnh chụp sinh lực / `MaxMana == 0` / bảng không
  có số) thì **cứ bắn như cũ** — fail-open, cùng lắm mất một lượt như hiện nay.
- `COMBAT_CAST_SENT` thêm `self_mana`, `self_mana_max`, `skill_cost`;
  `PK_TARGET_TRACE` thêm `self_mana_end`, `self_mana_max`. Không có cặp số đó
  thì "server nuốt gói" và "bot bắn lúc cạn nội lực" là cùng một dòng
  `receipt_timeout`.

**Chưa đo được trong game.** Cơ chế thì chắc chắn (truy code server), nhưng nội
lực có thật sự cạn trong lúc luyện công hay không thì phải nhìn `self_mana` của
lượt chạy sau. Nếu `self_mana` luôn cao thì cổng này là no-op và 326 lượt
`receipt_timeout` có nguyên nhân khác.

### FIX_COOLDOWN_ON_SEND — đồng hồ hồi chiêu khởi động sai mốc (2026-09-07)

**Vòng lặp tự nuôi, và là nguyên nhân của phần lớn 326 lượt `receipt_timeout`.**

`phase6RotationMarkCooldown` chỉ được gọi ở hai chỗ, cả hai nằm trong
`finishPhase6CastTerminal`: nhánh `CastTerminalReceipt` và nhánh
`CastTerminalFailure` + `SkillFailureCooldown`. **Không có chỗ nào trên đường
GỬI, và không có chỗ nào ở nhánh TIMEOUT.**

Hệ quả:

1. Bot gửi chiêu → không nhận được gói 93 → `receipt_timeout` sau 2,5 s.
2. Không ghi hồi chiêu ⇒ chiêu lập tức "sẵn sàng" trở lại.
3. Bot bắn lại khi server VẪN CÒN KHOÁ ⇒ `__CheckCDTime` (`knpcskill.cpp:1683`)
   hỏng ⇒ macro `__PROCESS_USESKL_FAILED__` bản `_SERVER` **im lặng bỏ**, không
   gói 93, không gói báo lỗi ⇒ bot timeout tiếp.
4. Quay lại bước 2. Vòng chỉ thoát khi khoá của server tự hết.

Bằng chứng đo trên log 07/09/2026, ShangTsung, Phách Địa Thế (198) — bảng khai
`skill_mintimepercast_v = {18*10}`, tức **180 khung = đúng 10 giây ở MỌI cấp**:

```
00:47:14.401 SENT 198 -> 00:47:17.068 TIMEOUT
00:47:21.070 SENT 198   (+6,7 s — còn trong khoá 10 s của server)
00:47:28.185 SENT 198 -> 00:47:30.851 TIMEOUT
00:47:35.069 SENT 198 -> 00:47:35.288 RECEIPT   (đã quá 10 s kể từ 14.401)
```

Nhịp 6,7 s đó KHÔNG phải hồi chiêu — nó là 4 s cách ly + 2,66 s chờ timeout.
**Nghĩa là FIX_CAST_QUARANTINE_SCOPE nếu đứng một mình sẽ làm lỗi NẶNG THÊM**:
bỏ 4 s cách ly thì bot bắn lại sau ~2,7 s, tức sâu hơn nữa vào vùng khoá. Hai
bản vá này phải đi cùng nhau.

Sửa: ghi hồi chiêu ngay sau khi `MarkSent` thành công, đúng như engine làm ở CẢ
hai phía — `KNpc::DoSkill` gọi `SetNextCastTime(m_ActiveSkillID, dwCurrentTime,
GetDelayPerCast(m_bRideHorse))` tại lúc phóng chiêu (`knpc.cpp:3126-3131`), và
bản client chạy đúng dòng đó kể cả khi phóng hỏng. Nhánh `CastTerminalReceipt`
vẫn ghi đè bằng mốc biên nhận (sát đồng hồ server hơn) nên đường thành công
không chậm đi. Lệch về phía an toàn: server bỏ gói thì server không đặt khoá còn
bot có — chờ dư một nhịp, không bao giờ sinh CDERR.

### Đối soát hồi chiêu toàn bộ 14 route (2026-09-07)

Cột `EffectiveCooldown` của bảng vòng chiêu so với giá trị bot THẬT SỰ tính từ
`gsfightplan.Skill(id).CastFrames(maxLevel, onHorse)`:

| Route | Chiêu có hồi | Bảng | Bot tính | Khớp |
|---|---|---|---|---|
| 10:2 Kiếm Côn | 1260 / 192 / 190 | 45s / 5s / 2s | 45.00 / 5.00 / 2.00 | ✔ |
| 11:1 Chùy Minh | 198 / 199 | 10s / 3s | 10.00 / 3.00 | ✔ |
| 11:2 Kiếm Minh | 211 / 208 / 205 | 3.5s / 2.5s / 2s | 3.50 / 2.50 / 2.00 | ✔ |
| 2:1 Thương Thiên | 823 | 20s | 20.00 (ngựa 3.00) | ✔ |
| 6:2 Đao Thúy | 1252 | 90s | 90.00 | ✔ |
| 8:2 Ma Nhẫn | 151 / 153 | 2s / 3.5s | 2.00 / 3.50 | ✔ |
| 9:1 Khí Võ | 852 | 30s | 30.00 | ✔ |
| **7:2 Côn Cái** | **845** | **"0s; GlobalCastInterval only"** | **4.00** | **✘ lệch** |

Mọi route còn lại chỉ có chiêu `data-driven` = 0 khung, tức KHÔNG có hồi chiêu
riêng — đúng bảng gốc.

Hai điểm cần biết:

- **7:2 Côn Cái, Đả Cẩu Trận Pháp (845)** là chỗ lệch duy nhất: ghi chú nói
  không có hồi chiêu, bảng game nói 4 giây. Bot theo bảng game nên chờ 4 giây —
  lệch về phía an toàn, không sinh CDERR. Chưa sửa; cần vận hành chốt xem ghi
  chú hay bảng mới đúng.
- **Hồi chiêu TRÊN NGỰA khác hẳn** ở nhiều chiêu (211: 3.5s dưới đất / 0s trên
  ngựa; 823: 20s / 3s; 205, 151, 153 đều 0s trên ngựa).
  `phase6RotationMarkCooldown` đã tra đúng cột theo `mounted`.

**Kiếm Minh (11:2) không có chiêu lấp chỗ trống.** Cả route chỉ có ba chiêu sát
thương (205, 208, 211 — đã nằm đủ trong vòng chiêu), và cả ba đều có hồi chiêu
thật. Nên nhịp đánh tốt nhất của Kiếm Minh là một đòn mỗi ~2 giây, chậm hơn hẳn
Chùy Minh (có Khai Thiên Thức 0 khung đánh liên tục). Đây là thiết kế của game,
không phải lỗi bot — đừng "sửa" bằng cách nhét chiêu không sát thương vào vòng
chiêu.

### Còn bỏ ngỏ sau đợt 07/09

1. **`TIMEOUT/receipt_timeout` còn 326/9.479 đòn (3,4%)**, mỗi lần treo đúng
   `CombatCastTimeout` = 2,5 s trước khi FSM kết luận. Tỉ lệ cao gấp đôi khi
   `fight_mode=-1` (6,7% so với 2,7%). Chưa truy được vì sao server nuốt gói 93;
   `PK_TARGET_TRACE.timeouts` giờ đếm sẵn theo từng mục tiêu để phiên sau soi.
2. **`movement_in_progress` là block_reason đứng đầu khi ĐÃ có mục tiêu** (729
   dòng `PK_IDLE_WITH_TARGET`) — chân đang chạy trong lúc mục tiêu đã trong tầm.
   Nằm ngoài phạm vi đợt này, chưa sửa.
3. **Nhân vật tạo lại TRÙNG TÊN vẫn thừa kế `state_permanent` của lứa trước** —
   đúng luật vận hành đã chốt ("còn trong nameserver thì GIỮ"), và log phiên này
   có 265 dòng `ONBOARD_FENCE_EVIDENCE_OVERRIDE
   reason=db_record_says_done_but_server_evidence_says_pending` cho thấy đường
   "bằng chứng server thắng chốt DB" đang gánh đúng ca đó. Nếu vận hành muốn dọn
   sạch cả nhóm này thì phải chốt luật khác (mục 1 của đợt 06/09 vẫn mở).

## 2026-09-08 (tối) — Đợt sửa theo log 20:34–21:07 + DB thật (300 bot)

**Hiệu chỉnh 09/09:** mục này là lịch sử điều tra. Nhận định "mặc định Đồ Sát",
"Luyện Công không bị Đồ Sát đánh" và "wait_battle_start chứng minh đã ra hậu"
không đúng; bản vá PK nền đã bỏ. Xem mục 09/09 bên dưới và báo cáo 17 role.

Nguồn số: 5 tệp log đã xoay vòng (`bots-...-010` → `-013` + bản đông lạnh của
`bots.log`), DB `wsjx_botstate`, và `old_src` (engine client). Mọi con số dưới
đây đo được, không suy đoán.

### 7.1 Vòng khoá cờ chiến đấu ↔ cách ly chữ ký chiêu (gốc của "đứng im")

Chuỗi nhân quả, mỗi mắt có số đo:

| Mắt xích | Bằng chứng |
|---|---|
| `m_FightMode == 0` | 90% mẫu quan sát (22.032/23.281 ở tệp -010) |
| engine nuốt chiêu (`knpc.cpp:2666`) | `fight_mode=1 → terminal=RECEIPT`, `fight_mode=0 → TIMEOUT`, đối chiếu trên CÙNG nhân vật |
| cách ly chữ ký | `block_reason=cast_signature_quarantined` 115/139 lượt của Atreus |
| không tới biên gửi | `ensureCombatFightState` chỉ được gọi ở `phase6_cast.go` sau khi kế hoạch chiêu READY |
| cờ vẫn tắt | `SELF_DEFENSE_FIGHT_STATE_SENT` 377 gói / 33 phút / 300 nhân vật |

Đã sửa: `ensureCombatFightStateWhenEngaging` (pk_transport.go) đặt đường bật cờ
ở NHÁNH BỊ CHẶN của cả `reconcilePhase6Cast` lẫn `stepPhase6Cast`; trần 3 lần
đổi từ "mỗi lượt sống" thành "mỗi chùm", nghỉ `combatFightStateRearmGap` (90s)
rồi nạp lại. Bỏ `sendRetaliationFightState(false)` trong `stepPKRestore` — hạ
cờ giữa trận là tự tắt PvP cả hai chiều (`knpcrelation.cpp:275`).

### 7.2 Chế độ PK nền — hạm đội tự đặt mình về Luyện Công

- `pk_mode=3` (Đồ Sát): **0 nhân vật, cả phiên**. `gspk.BuildButcherFlag` không
  có người gọi nào trong cây nguồn.
- `pk_mode=0` (Luyện Công): 300 nhân vật; ~94% mẫu trước 20:50.
- `SELF_DEFENSE_PK_RESTORE_ARMED` 201 lượt; `..._DONE pk_mode=0
  reason=server_confirmed_practice`.
- `TONG_KIM_LANE_ADVANCE`: `fight_mode=0` 3.283 / `fight_mode=1` 1.279 → **72%
  số bước tiến quân giữa trận đi với cờ chiến đấu đã tắt** (= "PK phe mà không
  PK được nhau").

Đã sửa: `pk_baseline.go` (mới) giữ chế độ nền, mặc định **Đồ Sát**
(`Config.PKBaselineEnabled/PKBaselineState`). Ba đường "trả cờ" cũ
(`stepReleasePK`, `stepPKRestore`, `battlefieldPKModeDue` của Tống Kim) nay trả
về CHẾ ĐỘ NỀN chứ không về Luyện Công.

**CÒN BỎ NGỎ — cần vận hành chốt:** Đồ Sát cộng SÁT KHÍ, và
`knpc.cpp:2670` khoá TOÀN BỘ kỹ năng khi `GetPKValue() >= PkValueForbidSkill`
(mặc định 99, `kglobalvalue.cpp:94`). Đường tẩy sát khí hiện có nằm trong FSM
tự vệ (`stepPKReset`) nên chỉ chạy lúc kết thúc một vụ — bằng chứng:
`state_hourly.last_pkreset_at` NULL cho **300/300** nhân vật. Đã đặt đáy tạm:
chạm `pkBaselinePKValueCeiling` (66) thì hạ xuống PK Bang. Việc còn phải làm là
một bộ DUY TRÌ tẩy sát khí thường trực, hoặc chốt lấy PK Bang làm nền.

### 7.3 Giằng co con ngựa giữa FOLLOW_LEADER và làn ra đòn

`COMBAT_DISMOUNT_FOR_CAST` 15.279 dòng toàn cửa sổ; riêng MỹĐỗToa 57 dòng /120
giây lúc đội trưởng TiêuViêm dời bãi, `movement_owner=FOLLOW_LEADER`. Đã sửa:
`phase6CastNeedsDismount` nhường làn khi follow ĐANG THẬT SỰ lái (giữ lease VÀ
`mover.Busy()`); dòng log tiết chế 1s và thôi ghi `outbound=true` khi Mover đã
chặn gói.

### 7.4 Hàng rào `perm.horse` rò — 300/300 PENDING vĩnh viễn

`pending_op` có 300 dòng `perm.horse` PENDING (mọi kind khác COMPLETED 920/920)
và `state_permanent.horse_done = 0` cho 300/300, trong khi log có
`ONBOARD_HORSE_SKIP` 300 lần + `HORSE_EQUIP_CONFIRMED` 300 lần và
`mounted=true` trên 22.728/26.660 mẫu. Gốc: hàng rào mở ở `onboardHorseStart`
nhưng chỉ đóng khi RỜI `onboardHorseWait`; ba lối tắt (đã có ngựa xịn, không có
dây cương, hết hạn) nhảy thẳng sang `startEquip`. Đã sửa: `closeHorseStage`.

### 7.5 Timestamp lệch 7 giờ giữa hai cột cùng một dòng

DSN dùng `loc=UTC` (`gamestate/dsn.go:22`) nên `last_enhance_at` v.v. ghi theo
UTC, còn `updated_at` do MySQL sinh (`CURRENT_TIMESTAMP`) theo giờ máy (+07:00).
Round-trip qua driver Go VẪN ĐÚNG — nhưng mọi câu SQL tay so hai cột này, hoặc
so với `NOW()`, đều sai đúng 7 giờ. Đây là lý do "cường hóa chết từ 13:50" đọc
ra từ DB là ẢO: `MAX(last_enhance_at)=13:50 UTC` = 20:50 giờ máy. **Chưa sửa** —
đổi `loc` là đổi ngữ nghĩa mọi cột đã ghi, cần vận hành chốt.

### 7.6 Điều KHÔNG khớp với báo cáo vận hành (báo cáo trung thực)

- "Không 1 bot nào ra khỏi Hậu Doanh": log đo được **3.017** dòng
  `TONG_KIM_LANE_ADVANCE direction=outbound`, waypoint chạy 0→10, và
  `TONG_KIM_REAR_CAMP_GATE_BLOCKED` giảm dần 144 → 104 → 0. Cổng nghỉ 5 giây
  (`tongKimGateRestReady`) và luật "chỉ cần ra khỏi Hậu Doanh" đã đúng như mô
  tả. Có 248 lượt bị chặn thật, lý do `rear_camp_gate_needs_team`.
- Phần lớn "đứng im ở Đại Doanh" trong cửa sổ này là ĐÚNG THIẾT KẾ:
  `block_reason=tong_kim_wait_battle_start` 11.244 lượt (42%) và
  `training_detail=activity_gate_EVENT_*` 21.229/26.660 (80%) — trận mở lúc
  21:00:00, trước đó cả hạm đội chờ theo luật.

## 2026-09-09 — Client engine, hai nhóm 7 PvP + 10 PvE và sửa tiếp

- [FIX_PK_CLIENT_OWNERSHIP 2026-09-09] Client Init/Release đặt PK0 cục bộ;
  SetNormalPKState local không phải ApplySetNormalPKState gửi packet. Bỏ tự ép
  PK nền/login, restore PRACTISE/Butcher và chọn CAMP tự động trong Tống Kim.
  Tự vệ không ghi đè mode khác0 đã biết; không sửa ruột aura/buff.
- [FIX_TELEPORT_CLIENT_STATE 2026-09-09] Bỏ FIGHT_OFF trước predicate phù/home;
  giữ thao tác dùng phù và chờ niệm/đổi map. Đã biết Fight0 thì không tạo cast
  để rồi timeout/cách ly; bridge FIGHT_ON cũ vẫn có dedup và giới hạn.
- [FIX_MANA_TIER_FALLBACK 2026-09-09] Thor 62 thiếu mana không còn khóa59 rẻ;
  giữ learned/weapon/mana/range và suppression cooldown/quarantine.
- [FIX_FOLLOW_TRANSIT_OWNER 2026-09-09] Kiểm transit trước combat Stop bằng
  vị trí/slot của leader; member TK có đội không tự lane vì Follow nhường tạm.
- [FIX_TK_RANDOM_SIDE 2026-09-09] Phe Tống/Kim được ghép hướng1/3 ngẫu nhiên
  mỗi native run (mission.lua:42). Phía quan sát dùng đồng bộ cho hậu/cổng/
  đại doanh/tuyến; không hard-swap hoặc đổi phía khi đã sang doanh địch.
  State: daily.extra `tongkim.movement_side.<RunID>.<Epoch>` =1(Bắc)/2(Nam),
  qua Store.SetDailyExtra idempotent + queue; cache có hydrate guard và reset
  theo native run. Chưa có bằng chứng phía thì không đoán đường qua bên kia.
  Nghỉ5s từ quan sát vào hậu, trước hết10p chỉ ra Đại Doanh rồi chờ.
- [FIX_PERSONAL_WORK_DEPARTURE 2026-09-09] Follow/QianKun dùng chung gate
  reconcile/step, giữ forge còn làm được và dependency nguyên liệu hữu hạn;
  không giữ vì backoff/suppression dài.
- [FIX_YOULONG_TOWN_ROUTE 2026-09-09] Map8/22 không còn finishDay giả; phase
  PREPARE_TOWN dùng Traveler đến thành hỗ trợ. Daily.extra `youlong.travel_target`
  lưu map đích idempotent; HomeMap/PT không đổi. Room/ACK recovery giữ nguyên,
  fresh start nhường sự kiện bằng reset IDLE sau khi drain phù đã gửi.
- [FIX_COMBAT_THROTTLE_TRACE 2026-09-09] Thêm scope vào breaker hiện có;
  PK_IDLE có self_mana/max, SENT có self/target PK/Fight. Không tăng budget.

Báo cáo baseline: [audit-fix-2026-09-09.md](D:/Soucre/dev_kiemthe/src-bot/task/GPT-report/attachments/audit-fix-2026-09-09.md).
Ma trận riêng7PvP/10NPC (170/1.886 SENT, matched đầy đủ) và DB SELECT kèm trong
thư mục task/GPT-report/attachments. DB08/09:134craft0,19youlong0,7enhanceNULL; giờ hourly UTC khác
NOW/updated_at +07, không đổi DSN/dữ liệu lịch sử.

Còn bỏ ngỏ: chưa kiểm game sau vá; chưa có đo riêng respawn vì first_seen là
lifetime entity; Fight1 vẫn có timeout, không gán mọi lỗi cho Fight0; chưa có
trigger thuốc theo mana được đối chiếu template/effect đầy đủ. Không viết thêm
Lua tại thời điểm baseline này/không sửa DB/không bật bot. Sau đó có đợt Lua
thưởng riêng bên dưới; không dùng đoạn lịch sử này làm trạng thái hiện tại.
go build, go vet, go test ./... sạch.

## 2026-09-09 — Triển khai luật di chuyển/hồi sinh và thưởng tự động

- [FLOW_MOVING_RADAR] TK/BHD không chờ target của leader1s khi chưa có target;
  radar riêng vẫn quét khi đi. Cast/approach dùng intent có CD/mana/quarantine
  trước khi giành chân/ngựa; không dựng lại vòng “phải đứng mới được dừng”.
- [FIX_COMBAT_DEADLINE_WAKE] Session thức theo hạn combat/pending input thay
  vì chỉ500ms read wake, vẫn giữ minBrainInterval cho full Tick tránh vòng
  nóng khi lease chặn. Terminal RECEIPT có thể xét tối đa1cast mới trong cùng
  lượt nếu mọi hạn đã tới, clear cache trước replan. Không hạ legal cast floor
  và không giả lập animation khi chưa có self effective-speed.
- [FLOW_TRAIN_NEARBY_LOOP] Sạch0NPC có bằng chứng thì đổi spot ngay trong
  allocation cùng ground/map, bỏ dwell6s. Member dùng leader-arrived + vị trí
  tươi, không dùng ảnh leader cũ/đứng giữa hành trình để mở combat.
- [FLOW_BOSS_ARRIVAL] Leader đến điểm mở đánh ngay, không đợi roster. Movement
  và arrival cùng radius64MPS. Member dùng điểm dừng thật của FOLLOW, không
  bị buộc tới một formation target khác. Arrival chia sẻ theo PT/selection,
  death sequence vô hiệu lượt-arrival cũ, để member tới muộn/hồi sinh không
  buộc leader quay về tọa độ boss sau khi đã vào đánh.
- [FLOW_REVIVE_FOLLOW_RECALL] Train/boss có đường phù bám leader khi khác map
  hoặc thật sự mất dấu cùng map sau thời gian nhớ/grace; giữ cooldown/fail-cap.
  Leader không phù tới chính mình: resume destination của controller.
- [FLOW_PARTY_LIFECYCLE] TK leader chết: member theo leader sống tươi hoặc về
  đại doanh đúng phía để đón, không xuyên tường vào hậu. Leader hồi sinh chờ5s,
  ra đại rồi tiếp route, không thêm hàng rào chờPT. Regroup Busy thì Tick tiếp,
  không dựng lại journey mỗi nhịp.
- [FLOW_BHD_PARTY_RETREAT] Bất kỳ member chết/SACRIFICED đúng run đều bật rút
  PT. Người chết qua hall/xa phu về thôn; người sống đi exit/chờ mở/advance rồi
  về thôn. Không EXIT trên floor, không đăng ký lại/patrol ngược khi đã rút;
  chỉ phòng vệ trong tầm, không đuổi ngược. Rút BHD không chặn boss ở map khác.
- [GAMESTATE_PARTY_ACTIVITY] Bảng mới state_party_activity, PK(team_number,
  SHA256(activity|occurrence|run|epoch)), MySQL5.5-safe. Cache+upsert monotone
  retreat_requested/leader_death_seq/leader_revived_seq/leader_arrived_seq.
  Một poller1s/shard, không SQL trên mỗi Tick/role; reload merge không đè state
  đang chờ ghi. Poller cancel/join trước Flush/Close. Queue pending chưa commit
  không được tuyên bố đã bền khi kill-process; native SACRIFICED/life snapshot
  là lối đối soát khởi động lại.
- [FLOW_TK_AUTO_REWARD] Xem Lua.md: BOT tự nhận, người thường click NPC. Mọi
  native trận11/21/23 kết thúc/finalize mới mở queue, chờ ít nhất10s và rải
  khoảng2role/s/GS. Không giới hạn riêng21h/21:55. Go fence trước yêu cầu Lua,
  UNKNOWN giữ đối soát không nhận lặp. Go chỉ gửi REWARD khi Lua công bố
  khả năng auto_reward, Lua cũ chỉ INSPECT. Ngoại lệ đổi GS trước kết trận
  còn cần positive-finalized evidence (§7). Chi tiết backup ở Lua.md.

Không thêm env runtime. [FIX_REPORT_CLEANUP 2026-09-09] Đã xóa các gói Lua
tạm và helper package-lua-updates.ps1, bỏ nhánh --lua-only theo yêu cầu dọn
build/task. Giữ mission.lua trong đủ bốn danh sách của build đầy đủ; không
thay executable đang vận hành. Báo cáo đầy đủ và bảng đo đọc trực tiếp:
[GPT-report-2026-09-09.md](D:/Soucre/dev_kiemthe/src-bot/task/GPT-report/GPT-report-2026-09-09.md),
[BANG-DO-2026-09-08.md](D:/Soucre/dev_kiemthe/src-bot/task/GPT-report/attachments/BANG-DO-2026-09-08.md).
Chưa chạy lại game, chưa reload GS, chưa apply migration DB trong phiên agent.
Không còn file kiểm thử mới do agent tạo theo yêu cầu người dùng. Cần đối chiếu
log thực sau triển khai; không lấy build/vet/cú pháp thay cho nghiệm thu game.
