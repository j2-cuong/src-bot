# Phase 10 — Bot phải là client, không phải người đi hỏi

> **Chốt ngày 01–02/09/2026.** Tài liệu này thay thế bản cũ (sáu bản vá A–F bên
> trong kiến trúc cũ). Bản cũ đi sai trục và đã bị bỏ.
>
> Tài liệu được viết để **lần sau chỉ cần đọc nó là làm được**, không phải mở lại
> old_src hay script server. Mọi số hiệu gói, dòng mã, tên hàm, tên tệp đã kiểm
> chứng và ghi thẳng vào đây.
>
> **Bộ tài liệu Phase 10 gồm hai file:**
> - `PHASE10-SPEC.md` (file này) — **Task 1** lõi chiến đấu + hồi chiêu, **Task 2**
>   phản kháng + trạng thái chiến đấu + kêu cứu bang + hồi sinh.
> - `PHASE10-ORG-STATE.md` — **Task 3** state tổ chức ngủ đông (gia tộc, bang hội,
>   hảo hữu, tổ đội) và cắt spam lệnh script.

---

## 0. Nguyên tắc trục

> **Cái gì client quyết cục bộ thì bot phải quyết cục bộ.**
> **Bot chỉ gửi KẾT QUẢ, không bao giờ gửi CÂU HỎI.**

Mọi chỗ bot hỏi server một điều nó tự biết được, hoặc tự bịa một trạng thái mà
server đã có, là chỗ nó thôi làm client — và đó là nguồn tải thật đã làm sập GS.

Thước đo cho mọi hạng mục: **"client làm thế nào"** trả lời trước, **"bot phải đổi
gì"** trả lời sau. Không hạng mục nào được viết ngược thứ tự đó.

### 0.1 Ba sự thật nền, đã kiểm từ mã

**(1) Gói của bot đắt hơn gói của người chơi.** `c2s_scriptcall` (169) chạy Lua
**đồng bộ trong khung hình GS** (`kprotocolmgr.cpp:5270` →
`CallTableFunction("ServerEvent","OnClientCall")`). Người chơi thật đánh nhau đi qua
`c2s_npcskill` → C++ thuần, không chạm Lua. **500 người thật ≠ 300 bot gọi Lua.**
Vấn đề là **loại gói**, không phải số gói (tổng outbound không tăng lúc đỉnh nhọn).

**(2) Toàn bộ luồng PK là logic cục bộ của client.** `AutoAi::PlayerCanAttack`
(`kautoai.cpp:1045`) đúng 4 kiểm tra, toàn bộ trên bảng NPC cục bộ. Không gói nào,
không Lua nào.

**(3) Client không bao giờ đoán kẻ tấn công.** Nó tự tính sát thương cục bộ khi
nhận gói chiêu 93/133 → `CalcDamage → SetLastDamageNpcIdx(nAttacker)`
(`knpc.cpp:3488`). **Không có gói "ai vừa đánh tôi".**

### 0.2 Ba ràng buộc engine phải thuộc lòng

Ba thứ này đá nhau, và hiểu sai bất kỳ cái nào là hỏng cả Task 1 lẫn Task 2.

| Việc | Đòi | Nguồn |
|---|---|---|
| `fnEnemy` giữa hai người chơi | `m_FightMode != 0` **cả hai bên** và `!m_bProtected` | `knpcrelation.cpp:275` |
| Ra chiêu | `m_FightMode \|\| spSkill->PeaceCanUse()` | `knpcskill.cpp:1449` |
| Đổi chế độ PK | `m_FightMode == 0` **và** `!GetForbidClientChangePKFlag()` | `kprotocolmgr.cpp:4601–4602` |

Hệ quả bắt buộc nhớ:

- **Không thể vừa ở trạng thái chiến đấu vừa đổi chế độ PK.** Phải đổi PK **trước**,
  bật `FightState` **sau**. Làm ngược là gói bị vứt im lặng.
- Cột `PeaceCanUse` mặc định **TRUE** (`kfightskilltemplate.cpp:86`), nên bot vẫn
  đánh quái bình thường khi `m_FightMode = 0`. **Điều này che mất vấn đề** — đừng
  lấy "bot vẫn train được" làm bằng chứng là FightMode đang bật.
- Gói đổi PK bị từ chối **không có hồi báo**. Bot chờ xác nhận sẽ thử lại tới trần
  rồi bỏ. Phải đọc điều kiện trước khi gửi, không được thử rồi chờ.

### 0.3 `m_FightMode` bật bằng gì

Grep toàn engine: **không có gói c2s nào.** `SyncPlayer` (`kprotocolmgr.cpp:2447`,
cờ `bySomeFlag & 0x08`) là gói **s2c** — client chỉ nhận.

Ba đường duy nhất, tất cả phía server:

1. Lua `SetFightState` (`kluaplayer.cpp:11526` → `KNpc::SetFightMode`)
2. Trap / switch bản đồ (`map/switch.lua: FIGHTSTATE_ON/OFF`, và trap riêng từng map)
3. Khôi phục `m_OldFightMode` lưu trong DB lúc đăng nhập (`kplayerdbfuns.cpp:1332`)

→ **Bot muốn vào trạng thái chiến đấu chỉ có một cách: gọi Lua `SetFightState`.**
Đây là ngoại lệ có chủ ý duy nhất với nguyên tắc "không gọi Lua" — xem Task 2.

Bot đã đọc được cờ này từ gói sync (`gsworld/tracker.go:347`, trường
`Entity.FightMode` / `HasFightMode`) nhưng **chưa nơi nào dùng**.

### 0.4 Ctrl+F của client gốc KHÔNG phải đường PK

`AutoAi::InitAutoAttack` (`kautoai.cpp:814`) từ chối nếu `m_FightMode != 1`
(báo `MSG_FIGHTMODE_AUTOFIGHT`), và `coreshell.cpp:581` còn từ chối nếu
`GetNormalPKState() != PRACTISE`.

→ **Ctrl+F chỉ bật được ở Hoà Bình.** Nó là chế độ đánh quái. Đừng lấy nó làm
khuôn mẫu cho PK.

### 0.5 Client KHÔNG có config phản kháng

`AI_BFLAG` (`kautoai.h:59`) đúng 4 cờ: `auto_pick`, `auto_drug`, `death_protect`,
`killer_warning`. Không có cờ phản kháng, và `killer_warning` chỉ xuất hiện ở một
dòng **đã bị comment** (`kautoai.cpp:660`).

`AutoAi::OnAttack` (`kautoai.cpp:1174`) nghe tên như "bị đánh" nhưng đọc mã thì là
**"tôi vừa ra đòn"** — gọi từ `KNpcAi::FollowPeople` ngay sau
`SendCommand(do_skill,…)`, chỉ ghi lại toạ độ mục tiêu.

→ Các auto ngoài **tự viết** phần phản kháng bằng cách đọc gói sát thương. Không có
config sẵn để bê. Đường đúng duy nhất là đọc gói 93/133.

---

## 1. Bảng `fnEnemy` đầy đủ (`knpcrelation.cpp:246–520`)

Bảng này là **toàn bộ** luật "ai là địch". Bot phải sao chép đúng, không thêm không
bớt. Server có bản mirror (`#else`) dùng `GetNormalPKState()`; client dùng
`m_nPKFlag` đọc từ sync — **hai bản cùng luật**.

### 1.1 Thứ tự kiểm (dừng ở kiểm đầu tiên khớp)

```
1.  npcTag.m_nDefenseState > 0                          → FALSE
2.  npcThis.m_nHideAll > 0 || npcTag.m_nHideAll > 0      → FALSE
3.  camp_event (GM) một trong hai bên                     → FALSE
4.  fnSelf(this, tag)  — cùng một npc                     → FALSE
5.  IsDead() một trong hai bên                            → FALSE
6.  người chơi mà m_FightMode == 0 || m_bProtected        → FALSE   ← CHỐT SỐNG CÒN
7.  GetRangeDamageFlag() khác nhau                        → FALSE
8.  kind_peace một trong hai bên                          → FALSE
--- nhánh người ↔ người ---
9.  IsFreshPlayer() một trong hai bên                     → FALSE
10. đang PK sinh tử / đồ sát nhắm đúng nhau               → TRUE
11. nếu !bInBattle: cùng UNION → FALSE, cùng TONG → FALSE,
                    cùng FAMILY → FALSE
12. nếu !bInBattle: cùng TEAM → FALSE
13. bảng chế độ PK bên dưới
```

**Bước 11–12 chỉ bị bỏ qua khi ở battle mode** (`emKPLAYER_GF_INBATTLE`). Ngoài
chiến trường thì luôn có hiệu lực — **kể cả khi mình đang Đồ Sát**.

### 1.2 Bảng chế độ PK (bước 13)

| Mình | Đối phương PRACTISE | Đối phương còn lại |
|---|---|---|
| `PRACTISE` (0) | FALSE | **FALSE** — không đánh được ai |
| `CAMP` (1) | FALSE | `CAMP` → địch khi **khác phe**; còn lại → TRUE |
| `TONG` (2) | FALSE | TRUE |
| `UNION` (4) | FALSE | TRUE |
| `BUTCHER` (3) | **TRUE** | TRUE |

Hai hệ quả hay bị quên:

- **Đối phương ở Hoà Bình thì không đánh được**, kể cả mình ở Đồ Sát. Nên hai bot
  muốn PK nhau thì **cả hai** phải rời Hoà Bình.
- **Đồ Sát vẫn không đánh người cùng bang/tộc/tổ đội** (bước 11–12 chạy trước).

### 1.3 Cạm bẫy: KHÔNG chốt theo `m_FightMode` ở tầng chọn mục tiêu

`Battle:SignUp → EnterRegistPlace` gọi `pPlayer.SetFightState(0)` khi thả người chơi
xuống điểm báo danh Tống Kim. **Cả hai phe cùng FightMode 0 lúc vào trận.** Chốt
theo FightMode ở tầng chọn mục tiêu = không ai là địch của ai = **không một đòn nào
trong cả trận Tống Kim**.

→ FightMode chỉ dùng để **quyết định có cần bật FightState hay không** (Task 2),
không dùng làm điều kiện loại mục tiêu.

---

## 2. Luật PK theo bản đồ và theo giờ — server quyết, bot chỉ đọc

### 2.1 Server tự đặt chế độ PK ở đâu

| Nơi | Server đặt | Nguồn |
|---|---|---|
| Chiến trường Tống Kim | `nPkState = CAMP` khi vào mission | `mission/battle/mission.lua:103` |
| Bạch Hổ Đường | PK bang | `pvp/baihutang_gs.lua:252 _SetPKState` |
| Hoa Sơn Luận Kiếm | `BUTCHER` + `nInBattleState=1` + `SetFightState(1)` | `CODE_HNC/Event/HoaSonLuanKiem/ChuyenPKVLMC.lua:22,44` |
| Map PK bang Lâm Kỳ Lan | `TONG` + `SetFightState(1)` | `1.FILE_MOI/map_lamkylan/mappk_banghoi.lua:6,76` |
| Tần Lăng | `TONG` + `SetFightState(1)` rải khắp | `boss/qinshihuang/map/qinshihuangling_*.lua` |
| Chiến Trường Cổ (CTC) | `PRACTISE → BUTCHER` | `CTC/ctc_gs.lua:193` |
| Lãnh thổ chiến | `UNION` / `TONG` | `domainbattle/domainbattle_base.lua:372,377` |

### 2.2 Giờ boss trên map dã ngoại — `Map:OnEnter` (`map/map.lua:693`)

**Khối 1 — ép Đồ Sát và CẤM đổi PK:**

```lua
MapChoPhep = {60,61, 66..75, 130, 100..108, 114..121}     -- 30 map
nTime ∈ 0145–0230 | 0915–0950 | 1515–1550 | 1915–2050 | 2215–2250
  → me.nPkModel      = Player.emKPK_STATE_BUTCHER
  → me.nForbidChangePK = 1
```

**Khối 2 — kéo về PK bang, khung hẹp hơn và tập map KHÁC:**

```lua
maps = {114..121, 75, 76, 104, 100, 70, 74, 71, 72, 73, 66..69,
        105, 101, 106, 103, 102, 1540}
nCurTime ∈ 0200–0220 | 0930–0955 | 1530–1600 | 1930–2000 | 2230–2300
  và me.nFaction > 0
  → me.nPkModel = Player.emKPK_STATE_TONG   (rồi return)
else
  → me.nForbidChangePK = 0
```

**Ba điều phải nhớ:**

1. `nForbidChangePK = 1` nghĩa là **server vứt im lặng mọi gói đổi PK**
   (`kprotocolmgr.cpp:4602`; và `kplayerpk.cpp:469` biến `nFlag` thành `-1`).
   Trong khung Đồ Sát, bot **không có cách nào** về PK bang.
2. `OnEnter` **chỉ chạy khi đổi map.** Bot đứng sẵn trên map lúc giờ boss bắt đầu
   thì không bị đặt gì cả → **chế độ PK của hạm đội trong giờ boss là hỗn tạp theo
   từng con.** Đây là lý do bot phải ĐỌC chứ tuyệt đối không được ĐOÁN.
3. **Map 108 (Hoàng Lăng Tây Hạ) có trong khối 1 nhưng KHÔNG có trong khối 2** →
   kẹt Đồ Sát suốt cả khung giờ, không lối ra.

### 2.3 Ca bệnh Hoàng Lăng Tây Hạ — chuỗi nhân quả đầy đủ

Đây là lỗi đã quan sát được: bot đứng ở cổng map đánh nhau, không con nào đi train.

| Mắt xích | Bằng chứng |
|---|---|
| Hoàng Lăng Tây Hạ = **map 108**, kiểu `fight`, cấp 85 | `setting/map/1maplist.txt:110` |
| 108 nằm trong dải `MapChoPhep` 100–108 → giờ boss ép `BUTCHER` + `nForbidChangePK=1` | `map/map.lua:698` |
| 108 **không** có trong khối 2 → kẹt Đồ Sát cả khung giờ | `map/map.lua:772–783` |
| Mọi cửa ra từ hầm (map 219) về 108 gọi `me.SetFightState(1)` | `map/xixiahuangling_shinei/xixiahuangling_shinei.lua` |
| Trap `to_zhongyangmishi` trong 108 cũng `SetFightState(1)` | `map/xixiahuangling/xixiahuangling.lua` |

Ba điều kiện của `fnEnemy` hội đủ ngay tại cổng: FightMode = 1, PK = Đồ Sát, khác
bang. **Bot đứng đánh nhau là hành vi đúng của luật server, không phải bot chọn sai.**

Đã kiểm phía Go: `defensePKState` (`self_defense_retaliate.go:352`) chỉ trả về
`StateCamp` hoặc `StateTong` — **không nhánh nào trả `Butcher`**. Bot chưa bao giờ
tự chuyển sang Đồ Sát.

**Cái phải sửa không phải chế độ PK, mà là CỔNG "chưa tới đích thì cấm chủ động"** —
xem Task 1 §3.4.

---

## 3. TASK 1 — Lõi chiến đấu tập trung (client-hoá PK)

> **Kết luận của vận hành:** *"Chọn cách làm giống như client. Về code có nhiều mã
> cũng không sao. Bot hoạt động giống người chơi. PK mượt, phản kháng kịp thời là
> được."*

### 3.1 Client làm thế nào

Client không có bộ lập lịch cho chiến đấu. `AutoAi` chạy **mỗi khung hình**, đọc
bảng NPC cục bộ, và quyết định trong đúng 4 kiểm tra (`kautoai.cpp:1045`):

1. mục tiêu còn sống (`GetDoing() != do_death/do_revive`, `m_dwID > 0`)
2. `InEyeshot` — trong `m_nVisionRadius` (`kautoai.cpp:1081`)
3. `KNpcRelation::CheckRelationSet(self, target, relation_enemy)` = `fnEnemy`
4. (không có bước nào khác)

Không xin phép ai. Không xếp hàng với việc gì. Không hỏi server.

### 3.2 Bot đang sai ở đâu

PK hiện là **một task ngang hàng** với chế đồ, mua bán, onboarding, tổ chức. Mỗi
nhịp chỉ chạy **một** task, phải xin lease, phải qua `NextEligibleAt`.

Đo được trên log phase10:

| Số đo | Giá trị |
|---|---|
| `PK_IDLE_WITH_TARGET` | 8.183 dòng |
| `COMBAT_APPROACH_HALTED_IN_RANGE` | **0** — chốt "vào tầm thì dừng chân bắn" chưa bao giờ chạy |
| `block_reason=movement_in_progress`, chủ làn `FUTURE_COMBAT_APPROACH` | 2.026 (**80%**) |
| còn lại | `FOLLOW_LEADER` 235, `FUTURE_TRAIN_REPEAT` 64, `FUTURE_TK_MOVE` 12, `FUTURE_TRAIN_MOVE_ROUTE` 11 |

**Chính chuyến đi tiếp cận đang khoá đòn của nó.**

Đó là "PK không kịp thời": không phải thiếu một chốt nào, mà vì PK bị đối xử ngang
hàng với việc đi mua đồ.

### 3.3 Phải làm gì

**Dựng một lõi chiến đấu duy nhất — tương đương `AutoAi` của client.** Không phải
sáu cái chốt rải rác trong sáu tệp.

```
mỗi tick của bot, TRƯỚC TaskScheduler:
    ảnh chụp thế giới cục bộ
      → ai là địch      (bảng fnEnemy §1, không hỏi ai)
      → chế độ PK của mình đang là gì (đọc từ gói, KHÔNG suy đoán)
      → khoá mục tiêu   (gồm cả kẻ vừa đánh mình — Task 2)
      → trong tầm thì bắn, ngoài tầm thì đi tới
```

`TaskScheduler` **chỉ còn giữ việc vặt**: mua bán, chế đồ, onboarding, báo danh.
Nó không còn quyền nói gì về chiến đấu.

**Đã làm (02/09/2026).** Làn chiến đấu là một khái niệm của **bộ lập lịch**, không
phải một ngoại lệ rải rác:

- `TaskRegistration.CombatLane bool` (`task_state.go`) — khai báo tại chỗ đăng ký.
- `TaskScheduler.RunCombatLane()` (`task_scheduler.go`) — chạy **mọi** tác vụ chiến
  đấu đủ điều kiện trong cùng một nhịp. Chạy tất chứ không chọn một, vì ra đòn giữ
  `LeaseAction` còn tiến vào giữ `LeaseMovement` — hai lease khác nhau nên chúng
  không loại trừ nhau, và bắt chúng thay phiên là dựng lại đúng vòng tự phủ định.
- `TaskScheduler.executeTask()` — thân thực thi tách ra, **dùng chung** giữa lượt
  việc vặt và làn chiến đấu. Sao chép thân này ra chỗ thứ hai là cách chắc chắn nhất
  để hai bên lệch nhau ở hàng rào watchdog, sổ lease hoặc log chuyển trạng thái.
- `runOneReconciled` bỏ qua tác vụ trong làn (trừ nhánh `onlyTask` do người gọi chỉ
  đích danh), nên không có tác vụ nào chạy hai lần một nhịp.
- `Bot.Tick` (`bot.go`) gọi `RunCombatLane` **sau** `Reconcile`, **trước** khối
  dispatch. Đặt trước, không đặt trong một nhánh của nó: mọi cổng ở dưới — planner
  giữ nhân vật, làn vật phẩm bận, giao dịch đang bay — là lý do hoãn VIỆC VẶT, không
  phải lý do ngừng đánh trả.
- Ba tác vụ vào làn: `FUTURE_COMBAT_CAST`, `FUTURE_COMBAT_APPROACH`,
  `FUTURE_COMBAT_TARGET_SELECT`. Chọn mục tiêu phải vào cùng, nếu không cast và
  approach vẫn phải chờ nó tới lượt mới có mục tiêu — nút thắt cũ lùi lại một bước.

**Làn KHÔNG bỏ hai thứ**, và đây là chỗ dễ hiểu sai nhất:

| Giữ nguyên | Vì sao |
|---|---|
| `RequiredLeases` | Hai tay hai chân vẫn phải loại trừ lẫn nhau. Đó là ràng buộc **vật lý**, không phải thủ tục. |
| `NextEligibleAt` | Sàn nhịp ra chiêu và hạn chờ biên nhận là **hợp đồng với server**. |

Cái bị bỏ đúng một thứ: **việc phải xếp hàng với những tác vụ không liên quan.**

**Tệp phải đụng:**

| Tệp | Việc |
|---|---|
| `botbehavior/phase6_combat.go` | `phase6CombatCastPlan` / `…Uncached` — chuyển thành lõi chạy mỗi tick |
| `botbehavior/phase6_targeting.go` | bộ chọn mục tiêu, `phase6TargetSelectionInputWithHold` |
| `botbehavior/phase6_cast.go` | ra chiêu, `phase6CastFloorFrom`, chốt throttle |
| `botbehavior/task_scheduler.go` | gỡ chiến đấu khỏi vòng task; giữ `TaskRequiresLease()` |
| `gscombat/target_selection.go` | `playerRelationAllowsTarget` — sao chép đúng §1.1/§1.2 |
| `gsworld/tracker.go` | đã có `FightMode`/`HasFightMode`, `CurrentCamp`, `m_bProtected` — nay dùng thật |

### 3.4 Bốn kết luận của vận hành cho Task 1

**(a) Phạm vi — sao chép nguyên client, mọi bản đồ.**
> *"Sao chép nguyên client, mọi bản đồ."*

Hễ `fnEnemy` = địch và trong tầm nhìn thì đánh, không phân biệt nơi chốn. **Không
có bảng liệt kê map cấm** — khu an toàn tự nó không ra chiêu được, engine lo.

**(b) Ưu tiên tuyệt đối, hai ngoại lệ.**
> *"Ưu tiên PK. Trong khu an toàn không thể ra skill được nên bất kể ở map nào thấy
> địch là đánh, không có gì có thể ngắt nó, trừ khi gom state đi báo danh sự kiện,
> nếu mà đi săn boss thì ưu tiên chạy lên toạ độ boss xong mới đánh nhau."*

Đúng hai thứ được ngắt PK:
1. **Gom đội đi báo danh sự kiện** (Tống Kim, BHD)
2. **Đi tới toạ độ boss** — tới nơi rồi mới đánh

Không có ngoại lệ thứ ba. Bảng liệt kê TaskID là **sai nguyên tắc** — phải sửa mỗi
lần thêm một task biết đi, và quên sửa = bot đứng nhìn. **Luôn hỏi tính chất, không
hỏi tên.** Dùng `phase6MovementHaltAllowed()` (đã có, `phase6_freshness.go`): chỉ
cấm chuyến đi giữ `LeaseItem`/`LeaseDialog` hoặc đang có `PendingOperation`.

**(c) Cổng "chưa tới đích thì cấm CHỦ ĐỘNG, vẫn ĐÁNH TRẢ".**
> *"Chưa tới đích: cấm chủ động, vẫn đánh trả."*

Đây là chốt chống lại đúng lỗi đứng cổng Hoàng Lăng (§2.3):

| Trạng thái | Chủ động đánh | Đánh trả |
|---|---|---|
| Đang đi tới toạ độ boss / bãi train, chưa tới | **CẤM** | **CHO** |
| Đã tới toạ độ đích | CHO | CHO |
| Đang gom đi báo danh sự kiện | CẤM | CHO |

Đánh trả trên đường đi: **đánh tại chỗ, không rời tuyến để đuổi theo.** Xong thì đi
tiếp.

**Đã làm (02/09/2026).** Cổng nằm ở tầng LUẬT (`phase6ContextBlockReasonAt`), không
phải tầng lịch, và toàn bộ sự khác nhau giữa "cấm chủ động" với "cấm đánh trả" nằm ở
một tham số:

- Nhánh **tiến vào** hỏi bằng `stationary=false` → bị chặn.
- Nhánh **ra đòn** hỏi bằng `stationary=true` → vẫn mở. Giữa hai chặng đường Mover
  rảnh, nhân vật đứng yên, và đó chính là lúc nó được phép đánh trả.

Hai chuyến đi được bảo vệ:

| Chuyến đi | Vị ngữ | Lý do chặn |
|---|---|---|
| Luyện công | `TrainingController.TravellingToSpot` (đã có từ trước) | `training_travel_to_spot` |
| **Săn boss** | `WorldBossController.TravellingToBoss` (**mới**) | `world_boss_travel_to_spawn` |

Chốt boss **không** được đặt sau vế `!combatOwner` như chốt luyện cấp: world boss
CHÍNH LÀ một `combatOwner`, nên đặt sau vế đó thì nó không bao giờ chạy — và đó đúng
là lý do hạm đội dừng lại đánh nhau ở cổng map 108 thay vì đi tới chỗ boss.

`TravellingToBoss` không dùng riêng cờ `travelling` của controller: cờ đó chỉ nói
chuyện **đổi map**, tắt ngay khi vừa đặt chân lên map boss, trong khi quãng đi **trong
map** — từ cổng tới chỗ boss — mới đúng là quãng xảy ra sự cố. Vị ngữ đo bằng
`worldBossArriveRadius` quanh `probePoint()`, và **thấy boss là kết thúc chuyến đi**
(từ đó `formationTarget` cầm lái, dây xích đội hình giới hạn chân chứ không phải lệnh
cấm đánh).

**(d) Ưu tiên mục tiêu — gần nhất, không phân biệt.**
> *"Chọn mục tiêu gần nhất, không phân biệt."*

Không giữ sổ thù hằn để xếp hạng mục tiêu. Kẻ vừa đánh mình được đưa **vào** danh
sách ứng viên (Task 2), rồi cả danh sách chọn theo khoảng cách.

### 3.5 Hồi chiêu — bỏ lớp trạng thái bot tự bịa

**Client làm thế nào:** client **không dựng lại gì**. Nó chạy cùng bộ mã với server
nên nó biết. Mỗi chỗ bot đoán là một chỗ hai bên lệch nhau, và lệch thì hoặc **bắn
sớm bị từ chối** (thêm gói) hoặc **bắn muộn** (mất nhịp).

**Bot đang sai ở đâu** (`phase6_rotation.go:802 phase6RotationMarkCooldown`):

| Lớp | Mã | Trạng thái |
|---|---|---|
| Tra đường cong theo cấp chiêu | `curve.At(level)` | ĐÚNG — lấy từ `skill_mintimepercast_v` |
| Tra `BaseTimePerCastFrames` | `/ phase6ServerFramesPerSecond` | ĐÚNG — cột `TimePerCast` của `setting/fightskill/skill.txt` |
| Bảng nói "không có hồi chiêu" | `delete(readyAt)` | ĐÚNG — đã sửa ở lượt trước |
| **Không tra được chiêu → đoán 1 giây** | `cooldown = 1` (`:832`) | **BỊA** |
| **CDERR +1 giây** | `phase6RotationMarkCooldownError` (`:840`) | **BỊA** |

Lịch sử đã chứng minh lớp bịa gây hại: bản cũ đặt 1 giây mặc định cho mọi chiêu
không có đường cong, rơi đúng vào chiêu đánh CHÍNH của những tuyến chỉ có một chiêu
— Mục Dã Lưu Tinh (123, Thuý Yên Đao), Kim Ngọc Mãn Đường (229, Đoàn Thị Khí Đoàn),
Khai Thiên Thức (194, Minh Giáo Chuỳ), Dương Quan Tam Điệp (43, Thiên Vương Thương)
— cả bốn đều có `TimePerCast = 0` trong bảng gốc. Đo trên log 30/08/2026, ba tuyến
chậm nhất hạm đội đúng là ba trong số đó: Khí Đoàn 3,78 s, Thương Thiên 3,33 s,
Chuỳ Minh 3,34 s trung vị giữa hai đòn.

**Phải làm:**
1. **Bỏ nhánh đoán 1 giây.** Không tra được chiêu = **không đặt hồi chiêu**. Giãn
   cách vẫn còn và vẫn đủ: `castFloorDuration` là sàn chung của cả nhân vật.
2. **Bỏ CDERR +1 giây.** Server trả lỗi Cooldown là **câu trả lời đúng** — nghĩa là
   bot bắn sớm. Đường sửa là làm đúng bảng số, không phải cộng thêm biên an toàn.
3. Bổ sung log **mốc "mục tiêu vào tầm" → mốc "gói chiêu đi"** để lần chạy sau có
   phân vị thay vì cảm nhận.

**Đã làm (02/09/2026), cả ba.**

`phase6RotationMarkCooldown` nay chỉ còn hai nguồn, cả hai đều là số của server:
đường cong theo cấp (`skill_mintimepercast_v`) và `BaseTimePerCastFrames` (cột
`TimePerCast`). Không tra được thì **xoá mốc**, không đoán. `phase6RotationMarkCooldownError`
đã bị xoá hẳn; nhánh `SkillFailureCooldown` nay gọi lại `phase6RotationMarkCooldown`
với mốc "bây giờ" — **đúng như client làm**: `knpc.cpp:3131` gọi `SetNextCastTime` với
`GetDelayPerCast` trên chính nhánh phóng chiêu thất bại, kèm ghi chú của tác giả rằng
client vẫn ghi CD dù chiêu hỏng.

Vì sao CDERR +1 giây nguy hiểm hơn là chỉ "thừa": mốc chỉ **nới ra**, không bao giờ co
lại, nên một lần lệch đồng hồ làm chiêu đó chậm mãi tới hết phiên.

Công thức thật của client, đã kiểm và ghi vào mã để đối chiếu khi nghi bảng số sai:

```
delay = bRideHorse ? TimePerCastOnHorse : TimePerCast     (kfightskill.cpp:362)
next  = now + delay − GetDecreaseSkillCastTime(skillId)   (knpcskill.cpp:597)
cổng  = dwNextCastTime <= dwCurrTime, sai thì CDERR       (knpcskill.cpp:1683)
```

Hai vế bot **chưa có dữ liệu**, và cả hai lệch về phía **an toàn** (bot chờ lâu hơn
client nên không sinh thêm CDERR):

- `TimePerCastOnHorse` — `gsfightplan` chỉ sinh `BaseTimePerCastFrames` từ cột
  `TimePerCast`. Bot xuống ngựa mới đánh (cổng `combat_mounted`) nên đường đi ngựa gần
  như không chạm tới.
- `GetDecreaseSkillCastTime` — giảm hồi chiêu từ trang bị/hiệu ứng. Bỏ qua làm bot chờ
  **dài** hơn mức cần, không bao giờ ngắn hơn.

**Số đo mới:** `COMBAT_TARGET_IN_RANGE` (`target_npc_id`, `reach_mps`, `distance_sq`)
và trường `in_range_latency_ms` trên `COMBAT_CAST_SENT`. Mốc gắn với đúng một npc id;
lệch mục tiêu thì ghi `-1` và bỏ mẫu. Đặt **ngoài** vòng duyệt luật chiêu vì vòng đó
`continue` ở cổng hồi chiêu **trước khi** tính tầm — mốc đặt trong đó sẽ tự giấu mất
phần độ trễ cần đo nhất. Và **không** dùng `phase6RouteCastRangeMPS` (sàn 520 MPS sẽ
báo "vào tầm" từ lúc còn cách bốn lần tầm thật với ba hệ phái cận chiến), mà lấy tầm
lớn nhất trong các luật đã học, không bị cấm, khớp vũ khí.

### 3.6 Tiêu chí nghiệm thu Task 1

- `COMBAT_APPROACH_HALTED_IN_RANGE` **> 0** và tỉ lệ thuận với số lần vào tầm.
- p90 độ trễ từ "mục tiêu vào tầm" đến "gói chiêu đi" **< 1 giây**.
  (Phải bổ sung hai mốc này vào log — hiện chưa có.)
- Tỉ lệ `PK_IDLE_WITH_TARGET` mang `movement_in_progress` **giảm > 80%**.
- Trong Tống Kim, hai bot khác phe trong tầm nhìn **trao đổi đòn trong ≤ 3 giây**.
- **Không bot nào đứng ở cổng map 108 đánh nhau** — tất cả chạy tới toạ độ boss trước.
- **Hồi chiêu:** không còn dòng log nào mang hồi chiêu do bot tự đoán. Cụ thể:
  nhánh `cooldown = 1` và `phase6RotationMarkCooldownError` đã bị xoá khỏi mã.
- Trung vị giữa hai đòn của ba tuyến một-chiêu (Khí Đoàn, Thương Thiên, Chuỳ Minh)
  **về ngang các tuyến khác** — hiện là 3,78 / 3,33 / 3,34 giây.

---

## 4. TASK 2 — Phản kháng, trạng thái chiến đấu, kêu cứu bang

> **Kết luận của vận hành:** *"Hiện tại bot đã thấy người thì nó tự chuyển PK rồi.
> Tự chuyển PK nhưng thiếu phản kháng thôi. Chỗ này làm lại để khi nào nhân vật
> Administrator tấn công nó thì nó mới bật PK và đánh trả."*

### 4.1 Client làm thế nào

Client biết chính xác ai đánh mình qua `CalcDamage → SetLastDamageNpcIdx(nAttacker)`
(`knpc.cpp:3488`) — nó **tự tính sát thương cục bộ** khi nhận gói chiêu 93/133.
**Không có gói "ai vừa đánh tôi". Client không bao giờ đoán.**

Trong engine này **đòn thường cũng là một chiêu** (`CalcDamage` được gọi từ va chạm
chiêu thức), nên gói 93/133 **phủ hết mọi kiểu tấn công** — không còn lỗ hổng nào
để đường đoán phải bịt.

Đọc gói 93/133: `MpsX == -1` → `MpsY` là id mục tiêu.

### 4.2 Bot đang sai ở đâu

**Số đo:** 35 lượt phản kháng toàn hạm đội. **Cả 35 đều đến từ
`SELF_DEFENSE_DAMAGE_ATTACKER_INFERRED`** — đường đoán theo khoảng cách. **0 lượt
từ đường đọc gói**, tức đường duy nhất có danh tính chắc chắn.

`noteDamageWithoutObservedCast` (`self_defense_retaliate.go:419`) quét bán kính
**900 MPS** (`selfDefenseDamageScanRadiusMPS`), lấy tối đa 8 ứng viên
(`selfDefenseDamageScanLimit`), lọc bằng `plausibleAttacker` (`:520`). Đó là **phát
minh riêng của bot, không có đối tác bên client**, và là gốc của lỗi tự bật PK sai
khi chỉ **thấy** người lạ.

### 4.3 Kết luận của vận hành: xoá hẳn đường đoán
> *"Xoá hẳn ngay."*

Xoá `noteDamageWithoutObservedCast` và `plausibleAttacker`, gỡ chỗ gọi ở
`phase6_survival.go:350`. Sau khi xoá, **phản kháng chỉ nổ khi đọc được gói 93/133
nhắm vào mình hoặc đồng đội.**

Đường đọc gói đã có nhưng từng bị treo sau `if b.team == nil { return }` trong
`observePhase6LeaderHit` — bot chưa có tổ đội thì bị đánh cũng không nhận ra. Đã
tách chạy **trước và độc lập** với tổ đội (`phase6_targeting.go`). Cần xác nhận
đường này chạy thật trên server sau khi xoá đường đoán.

### 4.4 `SetFightState` — latch theo toạ độ train

> **Kết luận của vận hành:** *"Tới toạ độ train đầu tiên sẽ tự bật, nó sẽ vào chế độ
> ngủ đông cho tới khi chuyển map, lên lại toạ độ sẽ tự động bật lại. Làm như này để
> tránh nó train 2–3 toạ độ với bang chủ trưởng lão bị spam call server. Ngoài ra
> đến giờ boss hay giờ hoạt động cái này ngủ luôn không cần hoạt động. Hết giờ hoạt
> động kích hoạt lại để state theo dõi đã lên tới toạ độ train hay chưa."*

Đây là **ngoại lệ có chủ ý duy nhất** với nguyên tắc "không gọi Lua", vì §0.3 chứng
minh không có đường nào khác.

**Máy trạng thái:**

```
CHỜ_TỚI_BÃI      ──(tới toạ độ train đầu tiên)──▶  gửi Lua SetFightState(1)
                                                          │
                                                          ▼
                                                    NGỦ_ĐÔNG
                                                          │
                        ┌──(đổi map)──────────────────────┤
                        │                                 │
                        ▼                                 │
                  CHỜ_TỚI_BÃI                             │
                                                          │
                        ┌──(vào giờ boss / giờ hoạt động)─┘
                        ▼
                   NGỦ_HOÀN_TOÀN  ──(hết giờ hoạt động)──▶ CHỜ_TỚI_BÃI
```

**Luật:**

- Bật **đúng một lần** khi tới toạ độ train **đầu tiên** của lượt đó.
- Bật xong → **ngủ đông**: không kiểm, không gửi gì nữa cho tới khi **đổi map**.
- Đổi map → về `CHỜ_TỚI_BÃI`, tới toạ độ mới thì bật lại.
- **Không** bật lại khi đổi từ toạ độ train này sang toạ độ train khác **trong cùng
  map** — đây chính là chỗ sinh spam với bang chủ/trưởng lão.
- **Giờ boss / giờ hoạt động: ngủ hoàn toàn**, không gửi gì cả. Server đã tự đặt
  FightState ở những map đó (§2.1, §2.2).
- Hết giờ hoạt động → kích hoạt lại máy trạng thái, theo dõi lại từ `CHỜ_TỚI_BÃI`.

**Thứ tự gửi bắt buộc** (§0.2): đổi chế độ PK **trước** (khi `m_FightMode` còn 0),
bật `SetFightState` **sau**. Ngược lại là gói PK bị vứt im lặng.

**Ngân sách:** ≤ 1 lệnh Lua mỗi bot mỗi map mỗi lượt. Không có vòng lặp nào, không
có hạn chờ nào.

### 4.5 Bật PK bang cho tổ đội khi bị tấn công

> **Kết luận của vận hành:** *"Ngoài giờ boss cho về luyện công đi, không cần chuyển
> PK nữa. Chỉ khi 1 PT nào đó bị tấn công nó rơi vào trạng thái phản kháng thì hãy
> bật PK bang cho tổ đội đó, rồi gọi bang bằng cách gửi chát kênh bang."*

- Ngoài giờ boss, bot đứng **Hoà Bình**. Không gửi gói đổi PK nào cả.
- Chỉ khi **có gói 93/133 nhắm vào mình hoặc đồng đội** → bật **PK bang (`TONG` = 2)**
  cho **cả tổ đội**.
- Chọn `TONG` chứ không `CAMP`: không đánh người cùng bang, và không dồn sát khí như
  Đồ Sát. (`defensePKState` hiện chọn `CAMP` khi khác phe — **phải bỏ nhánh đó**,
  luôn dùng `TONG`.)

### 4.6 Lan phản kháng — PT tại chỗ + gọi bang bằng chát

> **Kết luận của vận hành:** *"Cho cả PT phản kháng, nếu được phép thì gọi thêm cả
> bang. Chát lên kênh bang, kèm toạ độ. Thành viên nào rảnh thì click vào toạ độ đó
> để đánh nhau. Chỉ các chủ PT quyết định click hay không, vì thành viên trong tổ
> đội đi train là chế độ theo sau rồi, sẽ tự động chạy theo sau."*
>
> *"Trên 1 map chỉ chát 1 lần, không spam. Các thành viên trong toạ độ train đó mới
> có quyền chát kênh bang. Ai bị tấn công thì người đó chát."*

**Hai nửa, chạy song song:**

**Nửa 1 — PT tại chỗ (cục bộ, tính bằng giây, KHÔNG qua cầu ops):**
Đồng đội thấy gói 93/133 nhắm vào người cùng PT thì tự vào đánh. Không gói script,
không hàng đợi.

**Nửa 2 — gọi bang bằng chát (một gói native, KHÔNG qua cầu ops):**

| Luật | Giá trị |
|---|---|
| Ai được chát | **Chính người bị tấn công**, và chỉ khi đang ở toạ độ train |
| Tần suất | **Một lần trên một map**. Không spam |
| Nội dung | Toạ độ nơi bị đánh |
| Ai quyết định tới | **Chỉ chủ PT.** Thành viên đang ở chế độ theo sau, tự chạy theo |
| Chủ PT bận | **Bỏ qua**, tiếp tục việc đang làm. Không phải là lỗi |

**Gói dùng:** `c2s_chat` qua `gschat.BuildChannel(...)`, kênh
`gschat.ChannelTong` = **7** (`emKCHANNEL_TONG`, `kchanneldef.h:51`).

CÓ HAI HỆ CHÁT, đừng nhầm:

| Hệ | Gói | Kênh bang | Phạm vi |
|---|---|---|---|
| Chát người chơi cũ | `c2s_playersendchat` 86 | `CHAT_CUR_CHANNEL_TONG` = 6 | trong một GS |
| **Kênh GameCenter** | `c2s_chat` | `emKCHANNEL_TONG` = **7** | **xuyên mọi GS** |

Hạm đội rải 9 GS nên phải dùng hệ thứ hai. Bot đã nói được nó sẵn:
`bot-runtime/gschat` đã có `BuildChannel` (dựng theo
`KChatChannel_Client::SendChannelMsg`) và đã phân tích chát vào.

Gói **native C++**, không chạm Lua — đúng trục.

**Bỏ hẳn** nửa điều động qua `adminqueue.DefenseIncident` (`selfDefenseController` →
`publishSelfDefenseIncident`). Nó đi qua cầu ops, tính bằng chục giây, và mỗi vụ PK
đẻ thêm một đợt lệnh script.

### 4.7 Thoát khỏi trạng thái phản kháng — ngân sách 20 cục hồi sinh

> **Kết luận của vận hành:** *"Không trả PK về Hoà Bình, để server tự đặt lại khi
> đổi map. Nhưng vẫn có bang lên cứu, lúc đó sẽ vá bằng cách: chọn chủ PT của toạ độ
> train đó, nhận 20 cục hồi sinh Cửu Chuyển Tục Mệnh Hoàn, dùng hết phát lệnh giải
> tán ở trên kênh bang, ai về nhà đó, đội đó tiếp tục đi train. Áp dụng luôn đối với
> team địch: 20 cục cho đội trưởng đội phát động tấn công. Hết 20 thì về thành chạy
> lại bãi train."*

**Đây là cổng đo bằng TÀI NGUYÊN, không phải bằng đồng hồ** — đúng bài học đã rút:
cổng đo bằng đồng hồ luôn thủng, hạn chờ trở thành hành vi mặc định.

**Luật:**

- **Không gửi gói trả PK về Hoà Bình.** Server tự đặt lại khi bot đổi map
  (`map.lua`, `switch.lua: PKMODEL_OFF`). Zero gói thừa.
- Mỗi vụ PK cấp **20 cục Cửu Chuyển Tục Mệnh Hoàn** cho **chủ PT** — cả bên bị đánh
  lẫn **bên phát động tấn công**.
- Dùng hết 20 cục → chủ PT **phát lệnh giải tán trên kênh bang** → ai về nhà nấy →
  đội đó tiếp tục đi train.
- Bên tấn công hết 20 cục → **về thành, chạy lại bãi train**.

**Vật phẩm:** Cửu Chuyển Tục Mệnh Hoàn —
`setting/item/001/other/scriptitem.txt:356`

| Cột | Giá trị |
|---|---|
| Genre / DetailType / ParticularType | `18` / `1` / `218` |
| Level | 1 |
| ObjID | 36 |
| ClassName | `jiuzhuanxumingwan` |
| Script | `script/item/class/jiuzhuanxumingwan.lua` → `tbJiuZhuan:OnUse()` |

Đường mua/dùng có sẵn phía server: `Player:ApplyBuyAndUseJiuZhuan()`
(`script/player/player.lua:1070`), gọi từ `c2scall.lua:143 c2s:ApplyBuyJiuZhuan()`.

### 4.8 Hồi sinh

**Số đo:** 74 cái chết, 68 nhân vật riêng biệt, **0 lần hồi sinh**. Cả 74 đều
`COMBAT_DEAD_STATE_TIMEOUT waited_seconds=90` → dựng lại phiên. **Mỗi cái chết = một
lần reconnect.**

**Đã làm — dùng gói gốc của client:** `c2s_playerrevive` = **112**,
`NPC_REVIVE_COMMAND` = **14 byte**: `[112, ReviveType, 0×12]` (`#pragma pack(1)`,
header 1 byte).

`ReviveType = 0` (`emKREVIVE_TYPE_REMOTE`) → `KPlayer::Revive(0)` (`kplayer.cpp:3472`)
→ `GetDeathRevivalPos()` + `ChangeWorld()` + đầy máu/nội/thể lực + `SetFightMode(0)`.

**Một gói ra đúng hành vi ở mọi nơi**, vì điểm hồi sinh `m_sDeathRevivalPos` do
**script bản đồ** đặt: map thường ra **về thành**, chiến trường Tống Kim ra **Hậu
Doanh**. Không qua cầu ops nên không đụng trần 8 lệnh/3 giây.

Không dùng `ReviveType = 1` (LOCAL): nó gọi script `Player:OnLocalRevive`, có giá
phải trả và script được quyền từ chối.

Tệp: `gscombat/protocol.go` (`BuildRevive`), `phase6_shadow.go` (`requestSelfRevive`,
`phase6ReviveRetry = 3s`), `bot.go` (trường bookkeeping).

**Lưu ý cho Task 2:** `Revive` gọi `SetFightMode(0)` → **sau mỗi lần hồi sinh, máy
trạng thái `SetFightState` phải về `CHỜ_TỚI_BÃI`.**

**Luật theo từng hoạt động:**

| Hoạt động | Hành vi khi chết |
|---|---|
| Luyện công, tự vệ | Hồi sinh rồi tiếp tục |
| Tống Kim | Về Hậu Doanh rồi **chạy lại ra trận** |
| Săn boss võ lâm cao thủ | Về thành rồi **chạy lại đó** |
| **Bạch Hổ Đường** | **Văng ra ngoài, KHÔNG báo danh lại được** → về thôn chuẩn bị báo danh Tống Kim |

Đã làm cho BHD: `diedInRun` + `NoteSelfDeath()` (`bhd_controller.go`), gọi từ
`observePhase6Lifecycle` khi chuyển DEAD. **Chốt tại chỗ, không chờ callback
`SACRIFICED`** — vì BHD và Tống Kim tranh nhau qua `BaiHuTangBlockReason()`, một cái
xác chưa được kết luận sẽ **giữ chỗ và chặn luôn việc báo danh Tống Kim**. Chốt loại
trừ: bỏ qua khi `rallyOnBattlefield()`.


### 4.9 Tiêu chí nghiệm thu Task 2

- `SELF_DEFENSE_RETALIATION_STARTED` sinh ra **từ đường đọc gói**, không phải đường
  đoán. `SELF_DEFENSE_DAMAGE_ATTACKER_INFERRED` = **0** (đã xoá mã).
- **0 lượt bật PK khi không có ai thực sự tấn công.** Cụ thể: bot **thấy** nhân vật
  Administrator đứng gần → không đổi PK, không đánh. Administrator **đánh** bot →
  bot bật PK bang và đánh trả.
- PK chết một nhân vật → **toàn bộ tổ đội của nó đánh trả trong ≤ 3 giây**.
- Số lệnh Lua `SetFightState` ≤ **1 mỗi bot mỗi map mỗi lượt**. Không có lượt nào
  bật lại khi đổi toạ độ train trong cùng map.
- Chát kênh bang: **≤ 1 tin mỗi map mỗi vụ**.
- `ORG_FRIEND_ADD_REJECTED` không tăng (Task 2 không được đụng vào tổ chức).
- **Hồi sinh:** `COMBAT_DEAD_STATE_TIMEOUT` = **0**; chết → hồi sinh trong **≤ 5 giây**;
  **0 reconnect** có nguyên nhân là cái chết.
- Chết trong BHD → về thôn, và **vẫn báo danh Tống Kim được**.
- Sau mỗi lần hồi sinh, máy trạng thái `SetFightState` về `CHỜ_TỚI_BÃI`
  (vì `KPlayer::Revive` gọi `SetFightMode(0)`).

---

## 5. TASK 3 — State tổ chức ngủ đông

> **Tài liệu riêng: `phase10/PHASE10-ORG-STATE.md`.**

Task 3 bị tách ra file riêng vì nó không thuộc luồng chiến đấu và đủ lớn để đứng một
mình: **gia tộc, bang hội, hảo hữu, tổ đội** — toàn bộ tầng tổ chức, cộng phần cắt spam
lệnh script mà nó là nguồn chính.

**Kết luận của vận hành, ghi ở đây để không phải mở hai file mới thấy:**

> *"Bang nào đã đủ thành viên, hoặc tộc đã đủ, thì state ngủ đông luôn. Chỉ khi thành
> viên mới online thì phát lệnh cho tộc trưởng của thành viên đó gửi yêu cầu. Chứ giờ
> đang như spam đó."*

Bốn luật rút ra:

1. **"Đã vào bang/tộc" là chung cuộc.** Không hỏi lại, không gửi lệnh cho thành viên đó
   nữa, không bao giờ.
2. **Tộc đủ người → ngủ. Bang đủ tộc → ngủ.** Bỏ qua hoàn toàn, không gửi gì.
3. **Đánh thức có địa chỉ.** Bot mới online → đánh thức **đúng tộc trưởng của bot đó**.
   Kiểm bot đó đã trong tộc chưa → chưa thì gửi **đúng một** lời mời → **ngủ lại**.
4. **Không có bot mới thì không bao giờ thức dậy.**

Kết quả mong đợi: tải Lua tỉ lệ với **số bot mới vào**, không còn tỉ lệ với **thời gian
chạy** — điều kiện bắt buộc để lên 500 bot.

File riêng còn chứa: ba mức trạng thái `BUILDING`/`DORMANT`/`WOKEN`, cách đo "đủ quân"
mà không đi xin roster, bốn ràng buộc kỹ thuật (không có gói native thay Lua; lệnh Lua
đòi cùng GameServer; trần cầu nối 8 lệnh/3 giây; tem phiên bản cho `bot_operations.lua`),
**bảy cái bẫy đã trả giá** và ba cái bẫy về đo đạc, luật watchdog, và hai ràng buộc tổ đội.

---

## 4b. Tự vệ và chát cứu hộ — đã làm (02/09/2026)

**Xoá đường đoán kẻ tấn công.** Bỏ `noteDamageWithoutObservedCast`,
`npcDamagePlausible`, `plausibleAttacker` và chỗ gọi ở `phase6_survival.go`.

Trước khi xoá đã kiểm lại lý lẽ biện hộ cho chúng — ghi chú cũ nói gói 93/133 "mù
hoàn toàn với đánh thường". **Sai.** `CalcDamage` chỉ tới từ ba nơi:
`ReceiveDamage` (`knpc.cpp:3631`, **luôn kèm một `KFightSkill`** — nên đòn thường
cũng là một chiêu và vẫn có gói), độc theo thời gian (`ProcessState`,
`knpc.cpp:1366`), và phản đòn (`knpc.cpp:3468`). Hai đường sau là nối tiếp của một
chiêu bot ĐÃ thấy, nên danh tính kẻ tấn công không mất.

**Bỏ đăng sự vụ điều động tự động** (`publishSelfDefenseIncident`).

> **Đính chính quan trọng.** Ban đầu tôi ghi lý do là "giảm tải server". **Sai.**
> Sự vụ ghi vào `bot_defense_active.json` qua `adminqueue`, và **không script Lua
> nào đọc tệp đó** — nó là phối hợp thuần phía Go giữa các tiến trình bot, tốn 0
> gói. Đừng nhầm với `bot_ops.tsv`, tệp mà `bot_operations.lua` có đọc.

Lý do thật, đều về hành vi: (1) nó đòi bằng chứng "đang luyện cấp" **và** đòi có
tộc/bang, nên im lặng đúng lúc cần nhất; (2) nó đi qua tệp dùng chung có khoá tiến
trình nên bot khác chỉ thấy sau hàng chục giây, trong khi một vụ PK xong trong vài
giây.

Bên **NGHE** giữ nguyên (`acceptIncident` / `ActiveDefenseIncident`): người vận
hành vẫn ra lệnh điều động tay được, chỉ không còn đường TỰ ĐỘNG nào đẩy vào.

**Chốt thứ tự đổi chế độ PK.** `sendRetaliationFlag` nay bỏ qua khi đã biết chắc
`m_FightMode` đang bật. `kprotocolmgr.cpp:4601` đòi `!m_FightMode` để đổi PK, và
sai điều kiện thì handler **không làm gì — không lỗi, không hồi báo**. Đây gần như
chắc chắn là lý do 41/41 sự kiện `SELF_DEFENSE_PK_MODE` đều đọc ra mode=0: bot bị
đánh nên đã vào trạng thái chiến đấu, rồi mới đi xin đổi PK. Chỉ chặn khi **đã
quan sát được** cờ; chưa biết thì vẫn gửi.

**Chát cứu hộ** (`self_defense_rescue.go`):

| Điểm | Cách làm |
|---|---|
| Gói | `c2s_chat` qua `gschat.BuildChannel`, kênh `emKCHANNEL_TONG` = **7** — xuyên mọi GS |
| Nội dung | `[CỨU] <mapID> <x>,<y> — <tên>` |
| Ai chát | **chỉ chính người bị đánh**; đồng đội đã tự thấy gói 93/133 |
| Trần | **một tin mỗi map**, khoá theo mapID chứ không theo đồng hồ |
| Gửi hỏng | **bỏ luôn**, không xếp hàng thử lại |
| Đọc vào | chỉ nhận đúng khuôn máy sinh; tin người gõ tay không kéo hạm đội đi |
| Hiệu lực | 30 phút, chỉ là trần trên — vụ đóng sớm hơn khi bên phát về thôn |

Cờ **rảnh** (`rescueResponderFree`): **rảnh** = đang ở chính map đó, hoặc đang đi
train nơi khác. **Không rảnh** = đang hoàn thiện thông tin, đang Du Long, đang
cường hóa, hoặc đang tự mình bị đánh. Ba việc đầu đều là nghi thức có gói đang bay
hoặc tài nguyên đã trả tiền — bỏ dở để lại một biên nhận không ai nhận.

Khoá theo map giải quyết luôn "hết PK về thôn rồi chạy lại bãi": về thôn là đổi
map nên chốt tự mở, lên bãi lại là map mới. Thôn cố định lấy từ `config.HomeMapID`
(đã có sẵn, `home_return.go`).

**Còn lại của mục này:** bên nhận mới ghi nhận lời gọi và tính được cờ rảnh; phần
CHỦ PT ra quyết định đi cứu và dẫn đường tới toạ độ chưa nối.

---

## 4c. Ngân sách vụ PK và cổng nhân vật mới — đã làm (02/09/2026)

**Cổng nhân vật mới** (`gscombat.playerRelationAllowsTarget`). `IsFreshPlayer`
(`knpc.cpp:1167`) = **cấp < 50** (`FRESHMAN_LIMIT`, `knpcdef.h:36`) **HOẶC** chưa
gia nhập môn phái (`camp_begin = 0`). `fnEnemy` loại cặp ngay khi **một trong hai
bên** là người mới, nên nhắm vào họ chỉ tạo gói chiêu bị vứt — và nếu chính bot
còn mới thì nó không đánh được ai, kể cả đánh trả.

Chỉ kết luận khi **đã biết** giá trị: cấp 0 hay camp chưa quan sát được là "chưa
biết", không phải "người mới". Coi thiếu dữ liệu là người mới sẽ làm rỗng cả tập
mục tiêu ngay khi một ảnh chụp tới chậm.

**Ngân sách 20 cục** (`self_defense_revive_pill.go`). Theo đúng luồng Càn Khôn Phù:

| Mốc | Hành vi |
|---|---|
| Bị tấn công | **xin luôn 20 cục** qua `granter.RequestItem`, chốt một lần mỗi map |
| Chết trong lúc có vụ PK | dùng một cục (`gsitem.BuildUseItem`) |
| Không còn cục | lệnh dùng trả `errRevivePillExhausted` → **phát lệnh giải tán** lên kênh bang |
| Giữa hai mốc | **không giữ state nào** |

"Không giữ state" là phần quan trọng nhất và không phải để tiết kiệm mã: một bộ
đếm cục thuốc trong RAM Go sẽ lệch với túi đồ thật ngay lần reconnect đầu tiên
(soak có 119 reconnect trong 30 phút), rồi bot hoặc dừng sớm khi vẫn còn thuốc,
hoặc đòi dùng thuốc không tồn tại mãi mãi. **Túi đồ chính là state** — server đồng
bộ, sống qua reconnect, không bịa được. Vì thế **không đếm**; cứ thử dùng, không
tìm thấy trong túi CHÍNH LÀ tín hiệu đã hết.

Đây là cổng đo bằng **tài nguyên**, không phải bằng đồng hồ — đúng bài học "cổng
đo bằng đồng hồ luôn thủng".

**Đo FightMode thay vì đoán.** `COMBAT_TARGET_IN_RANGE` nay mang `self_fight_mode`,
`target_fight_mode`, `target_level`, `target_camp`. Lý do: `fnEnemy` đòi
`m_FightMode != 0` cả hai bên, mà không gói c2s nào bật được cờ đó — engine chỉ
khôi phục từ DB lúc vào thế giới (`kplayer.cpp:3562`). Nếu hạm đội chạy với cờ đã
bật sẵn thì **không cần thêm lệnh Lua `SetFightState` nào**, tiết kiệm đúng một
lệnh script mỗi bot mỗi map. Đo trước, quyết sau.

Cố ý **không** chặn theo cờ này ở tầng chọn mục tiêu: `Battle:SignUp` đặt cả hai
phe về 0 lúc vào Tống Kim, nên chốt theo nó là không đánh một đòn nào trong cả trận.

---

## 5b. Nguồn thông số chiêu thức — đã đổi tận gốc (02/09/2026)

Bảng cũ `gsfightplan/data_generated.go` sinh từ 10 tệp CSV ở `docs/phase6/data/`.
Ba vấn đề cùng lúc: `.gitignore` loại `docs/` nên CSV **chưa từng được commit**;
thư mục đó **không còn trên đĩa**; và bộ CSV vốn chỉ là **bản demo** minh hoạ cách
cộng điểm — chưa bao giờ là nguồn chân lý về thông số game.

Đo được: **9 chiêu sai tầm đánh**, 2 trong đó bắn ngoài tầm server cho phép.

**Đã làm:**

| Việc | Nơi |
|---|---|
| Sao dữ liệu game vào repo (19 tệp, 833K) | `gamedata/` + `gamedata/README.md` |
| Bộ sinh chạy **chính Lua của game** | `bot-platform/tools/skilldatagen/` |
| Bảng sinh ra, 1.863 chiêu / 75 có ghi đè theo cấp | `gsfightplan/skilltable_generated.go` |
| Kiểu + tra cứu | `gsfightplan/skilltable.go` |

**Vì sao chạy Lua thật chứ không viết lại phép nội suy.** Engine KHÔNG tự nội
suy: `KFightSkillMagic::__LoadMagicData` (`kfightskillmagic.cpp:92`) gọi thẳng hàm
Lua `FightSkill:GetLevelData(className, level)`, và hàm đó nội suy bằng
`Lib.Calc:Link` (`script/lib/calc.lua`). `Link` khác `curveAt` của bot ở **bốn**
điểm: **ngoại suy** ở cả hai đầu thay vì kẹp, `math.floor`, và ba dạng đoạn
`Line`/`Conic`/`Extrac`.

**Vì sao tính sẵn ngoại tuyến là tương đương chính xác.**
`KFightSkillMgr::GetSkillMagic` (`kfightskillmanager.cpp:45`) là bộ đệm lười khoá
theo `[skillId][skillLevel]` — Lua chạy **nhiều nhất một lần** cho mỗi cặp trong cả
vòng đời tiến trình, và kết quả không phụ thuộc người chơi, trang bị hay thời
điểm. Không phải mỗi lần thi triển, cũng không phải khi cộng điểm.

**Ba chi tiết trung thành phải giữ:**
1. Lấy bản **server**, không phải client — server là bên áp `RADIUSERR`. Hai bản
   lệch đúng một dòng: id 93, client 520 / server 600.
2. `skill.txt` có **13 id trùng**; engine ghi thẳng vào mảng nên **dòng sau
   thắng** (`kfightskillmanager.cpp:313`). Bộ sinh làm y hệt.
3. `szData` cắt bằng `KSG_StringGetInt` — đọc số nguyên ở đầu, dừng ở ký tự đầu
   tiên không phải chữ số. "45.5" ra 45, không phải 46.

**Chín chiêu được sửa** (cấp chiêu 20): 83 `640→520`, 494/154/155 `800→520`,
845 `640→600`, 864 `140→0`, 27 `520→600`, 93 `520→600`, 156 `520→600`.

Hai cái cuối chứng minh vì sao phải chạy script: 27 và 156 có tầm **nền** 640/520
trong `skill.txt` nhưng script môn phái ghi đè cả hai thành **600**. Đọc suông
`skill.txt` cũng sai hai chiêu đó.

**Mật tịch — vì sao bảng tĩnh vẫn an toàn.** `KEnchantSkill` ghi đè cả hai trường
(`kenchantskill.cpp:266` và `:359`), trộn SET/ADD/MUL với magic gốc. Khảo sát toàn
bộ 12 tệp `enchant/book/*.lua`: `skill_attackradius` **luôn ADD dương**
(+48…+275), `skill_mintimepercast_v` **luôn ADD âm** (tới −33×18 khung ở Nga My).
Nên:

```
tầm thật       >= bảng tĩnh  => bot đứng GẦN hơn cần => không RADIUSERR
hồi chiêu thật <= bảng tĩnh  => bot CHỜ LÂU hơn cần  => không CDERR
```

Bảng tĩnh là **cận dưới an toàn**. Chỗ mất mát lớn nhất: Nga My. Bẫy riêng: mật
tịch Nga My nới `missile_range` (+1…+6) — đó là **phạm vi aura**, magic khác hẳn
`skill_attackradius`.

**Phân vai từ nay:** `SkillTable` = sự thật của game (tầm, hồi chiêu).
`data_generated.go` = quyết định của vận hành (cộng điểm, chiêu nào ở cấp nào,
đội hình, phi phong). Bất đồng về một con số của game thì `SkillTable` đúng.

---

## 6. Thứ tự thi công

1. **Task 1** — lõi chiến đấu tập trung + hồi chiêu. Gốc của mọi thứ còn lại.
   Nghiệm thu §3.6.
2. **Task 2** — phản kháng, `SetFightState`, kêu cứu bang, ngân sách 20 cục, hồi sinh.
   Nghiệm thu §4.9.
3. **Task 3** — state tổ chức ngủ đông + cắt spam lệnh script.
   Tài liệu riêng: `phase10/PHASE10-ORG-STATE.md`, nghiệm thu §9 của file đó.
4. Chạy soak, đối chiếu toàn bộ tiêu chí nghiệm thu của cả ba task.

Làm từ từ, mỗi lượt một task.

---

## 7. Phụ lục tham chiếu

### 7.1 Gói tin

| Gói | Số | Ghi chú |
|---|---|---|
| `c2s_playersendchat` | 86 | Chát người chơi CŨ, chỉ trong một GS. **Không dùng** |
| `c2s_chat` | — | Kênh GameCenter, **xuyên mọi GS**. Kênh bang = `emKCHANNEL_TONG` **7**. Dùng cái này |
| `c2s_chatsetchannel` | 96 | |
| `c2s_playerrevive` | **112** | 14 byte, `ReviveType 0` = về thành |
| `s2c_playerrevive` | 137 | |
| `c2s_scriptcall` | **169** | **Lua đồng bộ trong khung hình** — đắt nhất |
| `c2s_kin` / `s2c_kin` | 173 / 208 | chỉ thông điệp ĐỌC |
| `c2s_tong` / `s2c_tong` | 174 / 209 | chỉ thông điệp ĐỌC |
| `c2s_extendchat` | 251 | |
| skill cast S2C | **93 / 133** | `MpsX == -1` → `MpsY` là id mục tiêu |
| player sync S2C | 2447/2510 (hàm) | `bySomeFlag & 0x07` = PK flag; `& 0x08` = FightMode |

**PK state:** `0 Practice`, `1 Camp`, `2 Tong`, `3 Butcher`, `4 Union`
(`script/player/define.lua:121`).

**Số hiệu gói lấy từ `gsprotocol/sizes_generated.go`** — đếm enum bằng mắt lệch 3.

### 7.2 old_src — dòng đã kiểm

| Nội dung | Vị trí |
|---|---|
| `AutoAi::PlayerCanAttack` / `InEyeshot` | `framework/kautoai.cpp:1045` / `:1081` |
| `AutoAi::InitAutoAttack` (Ctrl+F, đòi FightMode=1) | `framework/kautoai.cpp:814` |
| `AutoAi::OnAttack` (thực ra là "tôi vừa ra đòn") | `framework/kautoai.cpp:1174` |
| `AI_BFLAG` — 4 cờ, không có phản kháng | `include/kautoai.h:59` |
| Ctrl+F đòi PK = PRACTISE | `api/coreshell.cpp:581` |
| `fnEnemy` — bảng quan hệ đầy đủ | `logic/knpcrelation.cpp:246–520` |
| Chốt `m_FightMode` / `m_bProtected` | `logic/knpcrelation.cpp:275` |
| `CalcDamage → SetLastDamageNpcIdx` | `framework/knpc.cpp:3488` |
| `KNpc::SetFightMode` | `framework/knpc.cpp:9997` |
| `KPlayer::Revive` | `framework/kplayer.cpp:3472` |
| Ra chiêu đòi FightMode hoặc PeaceCanUse | `framework/fightskill/knpcskill.cpp:1449` |
| `PeaceCanUse` mặc định TRUE | `framework/fightskill/kfightskilltemplate.cpp:86` |
| Đổi PK đòi `!FightMode` và `!ForbidChangePK` | `protocol/kprotocolmgr.cpp:4601–4602` |
| `SetNormalPKState` — bForce=FALSE thì nFlag = -1 | `logic/kplayerpk.cpp:469` |
| `SyncPlayer` / `SyncPlayerMin` (s2c) | `protocol/kprotocolmgr.cpp:2406` / `:2487` |
| `c2sScriptCall` | `protocol/kprotocolmgr.cpp:5270` |
| `c2sPlayerPKExtend` | `protocol/kprotocolmgr.cpp:5261` |
| `NpcReviveCommand` | `protocol/kprotocolmgr.cpp:4572` |
| Kin native (chỉ ĐỌC) | `community/kgc_kinmanager_gs.cpp:49` |
| Lua `SetFightState` / `getFightState` | `api/kluaplayer.cpp:11526` / `:875` |
| Lua `ForbidChangePK` | `api/kluaplayer.cpp:3580–3588` |
| `PLAYER_SEND_CHAT_COMMAND` | `gameworld/include/protocol/kprotocol.h:738` |
| `CHAT_CUR_CHANNEL_*` | `include/kplayerchat.h:26–35` |

### 7.3 Script server — đường đã kiểm

| Nội dung | Vị trí |
|---|---|
| Giờ boss ép Đồ Sát + cấm đổi PK | `script/map/map.lua:693–715` |
| Khối kéo về PK bang (khung hẹp hơn) | `script/map/map.lua:762–790` |
| `PKMODEL_OFF` / `FIGHTSTATE_ON` / `FIGHTSTATE_OFF` | `script/map/switch.lua:10, 74, 81` |
| Hoàng Lăng Tây Hạ (map 108) — trap `SetFightState(1)` | `script/map/xixiahuangling/…` và `…_shinei/…` |
| Danh sách map + tên tiếng Việt | `setting/map/1maplist.txt` |
| Tống Kim `nPkState = CAMP` | `script/mission/battle/mission.lua:103` |
| Tống Kim `EnterRegistPlace` → `SetFightState(0)` | `script/mission/battle/battle.lua` |
| BHD `_SetPKState` | `script/pvp/baihutang_gs.lua:252` |
| Hoa Sơn Luận Kiếm → Đồ Sát + FightState(1) | `CODE_HNC/Event/HoaSonLuanKiem/ChuyenPKVLMC.lua:22,44` |
| Cửu Chuyển Tục Mệnh Hoàn | `setting/item/001/other/scriptitem.txt:356` |
| `jiuzhuanxumingwan:OnUse` | `script/item/class/jiuzhuanxumingwan.lua:11` |
| `Player:ApplyBuyAndUseJiuZhuan` | `script/player/player.lua:1070` |
| `bot_operations.lua` nhịp | `nPollSeconds=3`, `nLedgerReload=15`, `nRosterReload=60`, `nLedgerPruneInterval=60`, `nForeignShardsPerReload=2`, `OnTimerUnsafe` |
| `bot_tongkim.lua` | `MissionAdmissionOpen:112`, `SelectMission:233`, `Register:427` |
| API `KFile` khả dụng | `ReadTxtFile`, `WriteFile`, `AppendFile`, `TabFile`, `LoadXmlFile`, `GetCurDirAllFile` — **không có stat/size/mtime** |

### 7.4 Toạ độ cổng Tống Kim (map 1638)

Nguồn trap (đơn vị **MPS**, chia 32 ra ô):
`setting/map/map_info/zhanchang_pingyuan_fengxiang/trap/houying{1,3}_daying{1,3}.txt`

- **Cổng Tống**: ô x **2001–2011**, y **2740–2751**
- **Cổng Kim**: ô x **1605–1611**, y **3163–3170**
- Bot camp `Song=1` ↔ tệp hậu tố **1**; `Jin=2` ↔ tệp hậu tố **3**

Lỗi cũ: nhắm vào Đại Doanh mong đường đi "cắt qua" trap — phe Tống tình cờ trúng,
**phe Kim trượt 18 ô**. Đã sửa: nhắm thẳng ô trap (vành 24 MPS < 1 ô), và nhận vùng
bằng cách so khoảng cách cụm Hậu Doanh ↔ cụm Đại Doanh.

### 7.5 Tên sự kiện log

`PK_IDLE_WITH_TARGET`, `COMBAT_APPROACH_HALTED_IN_RANGE`, `COMBAT_CAST_SENT`,
`SELF_DEFENSE_RETALIATION_STARTED`, `SELF_DEFENSE_DAMAGE_ATTACKER_INFERRED` (sẽ về 0),
`SELF_DEFENSE_PK_MODE`, `SELF_DEFENSE_PK_MODE_CHOSEN`,
`COMBAT_DEAD_STATE_TIMEOUT`, `SELF_REVIVE_REQUESTED`, `BHD_SELF_DEATH_TERMINAL`,
`TONG_KIM_CALLBACK`, `TONG_KIM_REQUEST_SENT`, `ORG_FRIEND_ADD_REJECTED`,
`MOVE_STUCK`, `SOAK_SESSION_END`.

Cần **thêm mới** cho Task 1–2: mốc `COMBAT_TARGET_IN_RANGE` → `COMBAT_CAST_SENT`
(đo p90 độ trễ), `FIGHT_STATE_ENABLED`, `TONG_CHAT_HELP_SENT`, `REVIVE_PILL_SPENT`.

### 7.6 Tám cái bẫy khi đọc log

1. **`bot_id` là lượt vào game, không phải nhân vật** — đếm nhân vật phải dùng `char_id`.
2. **Sự kiện mức `detail` bị lấy mẫu** — số đếm 0 không chứng minh việc đó không xảy ra.
3. **Log bot xoay rất nhanh** (~18 giây) — kiểm khoảng phủ thời gian trước khi tin con số.
4. **Log server chỉ có `LostFps` + `Save Data`** — vụ sập phải tra Windows Event Log.
5. **`build-loginprobe.bat` xoá `logs\` và ghi đè env** — `go build ./...` thì an toàn.
6. **Server chỉ sync 1 npc mỗi khung hình cho mỗi region** — vị trí/máu cũ 5–10 giây.
7. **`PlayerID` của chính bot có thể bằng 0** — dùng `npc_id`, đừng dùng `PlayerID`.
8. **Cổng đo bằng đồng hồ luôn thủng** — ưu tiên đo "không có tiến triển".

### 7.7 Ba thứ đã bị loại khỏi phạm vi — đừng đề xuất lại

1. **Phân bổ GS lệch không phải lỗi.** Tống Kim thật chịu được 500 người chia hai
   phe, mật độ 200–300 người cùng khu. 199 nhân vật trên một GS không làm sập được.
2. **Bậc cấp độ Tống Kim không phải nguyên nhân.** Bot luôn trong khoảng cấp 80–200,
   tức cùng một bậc chiến trường (`LEVEL_LIMIT = {50,80,201}`).
3. **Vụ sập GS2 là hệ quả của spam gói tin**, không phải hạng mục riêng.
