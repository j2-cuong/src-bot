----------NOTE ----------
Xử lý lại tài liệu 
tôi không cần bạn đọc logic code. tôi tập trung ở cái tài liệu bạn vừa làm á. có phải là hướng chuyển sang giả lập client hay không.

Không phải. Trả lời thẳng: tài liệu đó không đi theo hướng giả lập client.

Nó là sáu bản vá nằm bên trong kiến trúc hiện tại — làm cho kiến trúc đang có bớt lãng phí, chứ không đổi nguyên tắc tổ chức. Bạn cảm thấy "chưa đúng lắm" là đúng.

Cụ thể chỗ nó lệch hướng:

Mục A coi spam là thứ cần bóp lại — rải nhịp, đặt trần, thêm tem phiên bản. Nhưng client không cần bóp gì cả, vì nó không bao giờ hỏi. Câu hỏi không tồn tại thì không cần hàng đợi cho câu hỏi. Rải nhịp là băng dán lên một câu hỏi lẽ ra không nên có.

Mục E giữ nguyên đường mời qua Lua, chỉ gọi ít lần hơn. Hướng client là: giữ state bang/tộc cục bộ, cập nhật bằng gói đồng bộ, và không hỏi lại bao giờ.

Mục D vẫn để phản kháng đi qua sự vụ tự vệ. Client chỉ có LastDamageNpcIdx trong bộ nhớ của chính nó.

Mục C — chỗ này là quan trọng nhất và tôi đã không nói ra trong tài liệu. Tôi sửa hai vòng tự phủ định, nhưng gốc là điều phối: PK đang nằm trên cùng một bộ lập lịch dùng chung với chế đồ, mua bán, onboarding, tổ chức — mỗi nhịp chỉ chạy một task, phải xin lease, phải qua NextEligibleAt. Client thì kiểm chiến đấu mỗi khung hình, không xin phép ai, không xếp hàng với việc gì.

Đó chính là "PK không kịp thời". Không phải vì thiếu một chốt nào đó — mà vì PK bị đối xử như một việc vặt ngang hàng với đi mua đồ.

Về hồi chiêu: bot đang tự dựng lại đồng hồ hồi chiêu từ bảng số + đồng hồ tường của chính nó, có cả nhánh đoán 1 giây khi không tra được chiêu, và một bản vá CDERR cộng thêm 1 giây khi server bảo chưa xong. Ba lớp đó đều là trạng thái bot tự bịa. Client không dựng lại gì — nó chạy cùng bộ mã với server nên nó biết. Mỗi chỗ bot đoán là một chỗ hai bên lệch nhau, và lệch thì hoặc bắn sớm bị từ chối (thêm gói), hoặc bắn muộn (mất nhịp).

---

Nguyên tắc mà tài liệu thiếu, và lẽ ra phải là dòng đầu tiên của nó:

▎ Cái gì client quyết cục bộ thì bot phải quyết cục bộ. Bot chỉ gửi KẾT QUẢ, không bao giờ gửi CÂU HỎI.

Mọi chỗ bot hỏi server một điều nó có thể tự biết, hoặc tự bịa một trạng thái mà server đã có, đều là chỗ nó thôi làm client. Đó là thước đo duy nhất cần dùng cho từng hạng mục — và tài liệu hiện tại không có thước đo đó.

Nếu bạn đồng ý với cách đặt vấn đề này, tôi sẽ viết lại tài liệu theo trục đó: mỗi hạng mục trả lời "client làm thế nào" trước, rồi mới tới "bot phải đổi gì". Hai mục PK và hồi chiêu sẽ đứng đầu vì chúng lệch xa nhất. Chờ bạn xác nhận trước khi động vào.
-------------


# Phase 10 — Kế hoạch cải thiện bot Kiếm Thế

Phạm vi: **PK, ra chiêu, phản kháng, state ngủ bang–tộc, hồi sinh**, và hạng mục
xuyên suốt là **giảm spam gói tin** — nguyên nhân thật của việc sập GS.

---

## A. Giảm spam gói tin (ưu tiên 1 — gốc của sập server)

### A.1 Số đo hiện trạng (soak 31/08, 300 nhân vật, 20:30–21:01)

| Chỉ số | Giá trị |
|---|---|
| Lệnh script Tống Kim | **6.148** cho **106** lần báo danh thành công = **58:1** |
| Đỉnh nhọn | 20:50:00.261→.386 (**125 ms**): 100+ lệnh/giây; **405 lệnh trong 5 giây đầu từ 290 bot** |
| `ORG_FRIEND_ADD_REJECTED` | **6.932** — server trả `result=0` là **câu trả lời ĐÚNG** (quan hệ đã tồn tại) |
| Thử lại báo danh | trung bình **21,57 lần/nhân vật**, tối đa 25, trung vị 30 giây |
| Tổng gói outbound | **không tăng** lúc 20:50 (10,5k/phút) — vậy vấn đề là **loại gói**, không phải số gói |

**Vì sao gói của bot đắt hơn gói của người chơi:** `c2s_scriptcall` (169) chạy
**Lua đồng bộ trong khung hình GS** (`kprotocolmgr.cpp:5270` →
`CallTableFunction("ServerEvent","OnClientCall")`). Người chơi thật đánh nhau đi qua
`c2s_npcskill` → C++, không chạm Lua. 500 người thật ≠ 300 bot gọi Lua.

### A.2 Đã làm

| Việc | Tệp |
|---|---|
| Bỏ latch sẵn sàng một-lần: cửa sổ còn mở thì "chưa sẵn sàng" = **đang chờ**, không phải **bị loại** | `activity_readiness.go` |
| Rải nhịp báo danh tất định theo tên (trần 4 phút, ≤ nửa cửa sổ) | `tongkim_controller.go` — `tongKimAdmissionDelayFor()` |

### A.3 Còn phải làm

**A.3.1 — Tem phiên bản để Lua bỏ vòng đọc tệp lớn**

`bot_operations.lua: OnTimerUnsafe` chạy **mỗi 3 giây trên MỌI GS**, gọi
`LoadOnline`/`LoadProcessed`/`LoadDaily`/`LoadEffects`/`LoadRoster`/`PruneLedgerShards`
— toàn bộ `KFile.ReadTxtFile`/`WriteFile` **đồng bộ trong khung hình**. Comment
trong chính tệp đã ghi: *"Chi phi moi lan poll bi chi phoi boi ... doc LAI CA TEP,
khong phai boi so lenh thuc thi."*

**Không so được mtime trong Lua** — API `KFile` chỉ có `ReadTxtFile`, `WriteFile`,
`AppendFile`, `TabFile`, `LoadXmlFile`, `GetCurDirAllFile`. Không có stat/size/mtime.

→ Go ghi thêm `bot_ops_version.tsv` vài byte (số đếm tăng dần mỗi shard). Lua mỗi
nhịp đọc đúng tệp tí hon đó; số không đổi thì **bỏ qua toàn bộ vòng đọc shard lớn**.
Go đã làm đúng kỹ thuật này ở `adminqueue/queue.go: refreshDefenseIncidentLocked`
(`os.Stat` so size+mtime trước khi `ReadFile`) — chỉ cần đưa sang phía Lua.

**A.3.2 — Trần lệnh script theo GS phía Go**

Trần 8 lệnh/3 giây hiện nằm ở Lua, tức server đã phải nhận gói rồi mới từ chối. Go
phải chặn **trước khi gửi**, đếm **theo `gs_endpoint`** chứ không theo bot.

### A.4 Tiêu chí nghiệm thu

- Tỉ lệ lệnh script / lần thành công **≤ 2:1** (hiện 58:1).
- Không giây nào toàn hạm đội vượt **20 lệnh script**.
- `ORG_FRIEND_ADD_REJECTED` **≈ 0** khi đội hình đã ổn định.

---

## B. PK — nhận biết địch và quyết định đánh

### B.1 Nguyên tắc: sao chép đúng logic client

Client quyết định đánh bằng `AutoAi::PlayerCanAttack` (`kautoai.cpp:1045`), **đúng
4 kiểm tra, toàn bộ trên bảng NPC cục bộ**:

1. mục tiêu còn sống (`GetDoing() != do_death/do_revive`, `m_dwID > 0`)
2. `InEyeshot` — trong `m_nVisionRadius`
3. `KNpcRelation::CheckRelationSet(self, target, relation_enemy)` = `fnEnemy`
4. (không có bước nào khác)

**Không gói nào, không Lua nào.** Bot phải làm y hệt: quyết định PK hoàn toàn từ
ảnh chụp thế giới cục bộ.

`fnEnemy` — bảng quyết định người ↔ người, theo chiều **của mình**:

| PK mode của mình | Kết quả |
|---|---|
| `PRACTISE` (0) | FALSE — không đánh được ai |
| `CAMP` (1) | đối phương `PRACTISE` → FALSE; `CAMP` → địch khi **khác phe**; còn lại → TRUE |
| `TONG` (2) / `UNION` (4) | đối phương `PRACTISE` → FALSE; còn lại → TRUE |
| `BUTCHER` (3) | TRUE |

Điều kiện chung trước đó: cả hai `m_FightMode != 0` và `!m_bProtected`; không cùng
tong/family/team/union; không chết; không `IsFreshPlayer`.

### B.2 Đã làm

Thêm vế `m_bProtected` vào `playerRelationAllowsTarget`
(`gscombat/target_selection.go`) — người đang được bảo vệ thì server từ chối mọi
quan hệ địch, chọn họ chỉ tạo gói chiêu bị vứt.

### B.3 Cạm bẫy phải nhớ — KHÔNG chốt theo `m_FightMode` ở tầng chọn mục tiêu

`Battle:SignUp → EnterRegistPlace` gọi **`pPlayer.SetFightState(0)`** khi thả người
chơi xuống điểm báo danh Tống Kim. Nghĩa là **cả hai phe cùng ở FightMode 0 lúc vào
trận**. Chốt theo FightMode ở tầng chọn mục tiêu = không ai là địch của ai =
**không một đòn nào trong cả trận Tống Kim**.

→ Vế FightMode chỉ dùng ở đường tự vệ (mục D), không dùng ở đường chọn mục tiêu.

### B.4 Tiêu chí nghiệm thu

- Trong Tống Kim, hai bot khác phe trong tầm nhìn phải **trao đổi đòn trong ≤ 3 giây**
  kể từ khi cùng vào tầm.
- Trên bãi luyện công, bot **không** chuyển chế độ PK khi có người lạ chỉ đứng gần.

---

## C. Ra chiêu — cắt độ trễ 10–15 giây

### C.1 Số đo hiện trạng

`COMBAT_APPROACH_HALTED_IN_RANGE` = **0 dòng** trên **8.183** `PK_IDLE_WITH_TARGET`.
Nghĩa là chốt "vào tầm rồi thì dừng chân bắn" **chưa bao giờ chạy được**.

Phân bố `movement_owner` trên các dòng `block_reason=movement_in_progress`:
`FUTURE_COMBAT_APPROACH` 2.026 (80%), `FOLLOW_LEADER` 235, `FUTURE_TRAIN_REPEAT` 64,
`FUTURE_TK_MOVE` 12, `FUTURE_TRAIN_MOVE_ROUTE` 11.

Đáng chú ý: **chính chuyến đi tiếp cận đang khoá đòn của nó**.

### C.2 Đã làm — hai vòng tự phủ định

**(a) Cổng hồi chiêu đặt sai tầng** (`phase6_rotation.go`).
Vòng duyệt luật chiêu dùng chung cho ba câu hỏi `cast`/`approach`/`halt`. Chuỗi hỏng:
chiêu đang hồi → `halt` trả COOLDOWN → `phase6StopApproachWithinCastRange` false →
cổng ra đòn trả `movement_in_progress` → chân không dừng → nhịp sau chiêu hồi xong
nhưng chân vẫn chạy → lặp vô hạn.
→ **Cổng hồi chiêu chỉ áp cho `phase6PlanCast`.** Bot nay **đứng lại cạnh mục tiêu
chờ hồi chiêu** thay vì chạy qua.

**(b) Bảng liệt kê chủ làn** (`phase6_freshness.go`).
`phase6ApproachOwnedMovement` liệt kê 4 TaskID được phép dừng chân; mọi chủ làn khác
(rally, tuyến train, tuyến boss, BHD, về nhà) rơi vào nhánh cấm.
→ Thay bằng vị từ theo **tính chất**: `phase6MovementHaltAllowed()` chỉ cấm chuyến
đi giữ `LeaseItem`/`LeaseDialog` hoặc đang có `PendingOperation` (giao dịch đang bay).
Thêm `TaskScheduler.TaskRequiresLease()` (`task_scheduler.go`).

**Nguyên tắc rút ra:** bảng liệt kê TaskID là sai nguyên tắc — phải sửa mỗi lần thêm
một task biết đi, và quên sửa = bot đứng nhìn. Luôn hỏi **tính chất**, không hỏi tên.

### C.3 Còn phải làm

Bổ sung số đo độ trễ ra chiêu vào log: mốc **mục tiêu vào tầm** → mốc **gói chiêu
đi**, để lần chạy sau có phân vị thay vì cảm nhận.

### C.4 Tiêu chí nghiệm thu

- `COMBAT_APPROACH_HALTED_IN_RANGE` **> 0** và tỉ lệ thuận với số lần vào tầm.
- p90 độ trễ từ "mục tiêu vào tầm" đến "gói chiêu đi" **< 1 giây**.
- Tỉ lệ `PK_IDLE_WITH_TARGET` mang `movement_in_progress` **giảm > 80%**.

---

## D. Phản kháng

### D.1 Số đo hiện trạng

35 lượt phản kháng toàn hạm đội. **Cả 35 đều đến từ
`SELF_DEFENSE_DAMAGE_ATTACKER_INFERRED`** (đường đoán theo khoảng cách),
**0 từ đường đọc gói** — đường duy nhất có danh tính chắc chắn.

### D.2 Đã làm

Đường đọc gói 93/133 bị treo sau `if b.team == nil { return }` trong
`observePhase6LeaderHit` — bot chưa có tổ đội thì bị đánh cũng không nhận ra.
→ Tách phát hiện kẻ tấn công chạy **trước và độc lập** với tổ đội
(`phase6_targeting.go`).

Thêm vế `m_FightMode` vào `plausibleAttacker` (`self_defense_retaliate.go`) — người
lạ chỉ **đứng** trong vòng quét lúc bot bị quái cắn không còn làm cả đội bật PK.

### D.3 Còn phải làm — xoá đường đoán

Client biết chính xác ai đánh mình qua `CalcDamage → SetLastDamageNpcIdx(nAttacker)`
(`knpc.cpp:3488`) — nó **tự tính sát thương cục bộ** khi nhận gói chiêu 93/133.
**Không có gói "ai vừa đánh tôi".** Client **không bao giờ đoán**.

`noteDamageWithoutObservedCast` là phát minh riêng của bot, không có đối tác bên
client, và là gốc của lỗi tự bật PK sai. Trong engine này **đòn thường cũng là một
chiêu** (`CalcDamage` được gọi từ va chạm chiêu thức), nên gói 93/133 phủ hết mọi
kiểu tấn công — không còn lỗ hổng để đường đoán phải bịt.

→ **Xoá hẳn `noteDamageWithoutObservedCast`** sau khi xác nhận đường gói ở D.2 chạy
thật trên server.

### D.4 Tiêu chí nghiệm thu

- `SELF_DEFENSE_RETALIATION_STARTED` sinh ra từ **đường đọc gói**, không phải đường đoán.
- PK chết một nhân vật → **toàn bộ tổ đội của nó đánh trả trong ≤ 3 giây**.
- 0 lượt bật PK khi không có ai thực sự tấn công.

---

## E. State ngủ của bang hội – gia tộc

### E.1 Thiết kế (vận hành đã chốt)

- State **"đã vào bang/tộc" là chung cuộc** — không hỏi lại, không gửi lệnh cho
  thành viên đó nữa.
- **Bang đủ người thì ngủ hẳn**, bỏ qua hoàn toàn, không gửi gì.
- Chỉ khi **có bot mới online**, hệ thống mới phát tín hiệu đánh thức tộc trưởng →
  kiểm bot đó đã trong tộc chưa → chưa thì gửi lời mời, rồi **ngủ lại**.
- **Không có bot mới thì không bao giờ thức dậy.**

Kết quả mong đợi: tải Lua tỉ lệ với **số bot mới vào**, không còn tỉ lệ với **thời
gian chạy** — đây là điều kiện bắt buộc để lên 500 bot.

### E.2 Chỗ lưu state qua reconnect

Soak có **119 reconnect trong 30 phút**. State chỉ nằm trong RAM Go thì mỗi lần
reconnect nó tỉnh dậy hỏi lại từ đầu — đúng vòng đang muốn diệt.

→ **Phương án chọn: khoá state theo `char_id` (không theo phiên), giữ trong tiến
trình Go, cộng một lần đọc lúc login** từ `c2s_kin` `BASEINFO` /
`c2s_tong` — gói **native C++, không chạm Lua** — để dựng lại state thật từ server.
Tự sửa được khi có người rời bang ngoài ý muốn, tốn đúng 1 gói/bot/phiên.

Lưu ý: fleet **có thể chia nhiều tiến trình Go** (`runtimeShardBudgetCount`), nên
mọi registry thuần in-process phải kiểm biến này trước.

### E.3 Không chuyển được sang gói native

`KGC_KinManager_GS::PorcessClientProtocol` (`kgc_kinmanager_gs.cpp:49`) chỉ nhận **6
thông điệp ĐỌC**: `BASEINFO`, `MEMBER_SORT_DATA`, `BUILD_FLAG_INFO`, `WEEKLYINFO`,
`RECRUITMENT`, `All_RECRUITMENT_KIN`. `c2s_tong` cùng dạng.

→ Lập tộc/bang, mời, bổ nhiệm **chỉ tồn tại trong Lua**. Không có gói native để
chuyển sang. Đòn bẩy duy nhất là **giảm số lần gọi** — tức chính cơ chế ngủ ở E.1.

### E.4 Tiêu chí nghiệm thu

- Đội hình ổn định → **0 lệnh** tộc/bang trong 10 phút liên tiếp.
- Một bot mới online → **đúng 1 lời mời**, không lặp.
- `ORG_FRIEND_ADD_REJECTED` từ 6.932 → **≈ 0**.
- Reconnect **không** làm phát lại lời mời.

---

## F. Hồi sinh

### F.1 Số đo hiện trạng

74 cái chết, 68 nhân vật riêng biệt, **0 lần hồi sinh**. Cả 74 đều
`COMBAT_DEAD_STATE_TIMEOUT waited_seconds=90` → dựng lại phiên.
**Mỗi cái chết = một lần reconnect.**

Gốc: không tồn tại đường hồi sinh nào ngoài chiến trường. `RALLY_REVIVE` của cầu ops
từ chối mọi map thường (`rally_map_not_allowed`); `FUTURE_DEATH_DETECT` chỉ ghi log
rồi `taskDone`.

### F.2 Đã làm — dùng gói gốc của client

`c2s_playerrevive` = **112**, `NPC_REVIVE_COMMAND` = **14 byte**:
`[112, ReviveType, 0×12]` (`#pragma pack(1)`, header 1 byte).

`ReviveType = 0` (`emKREVIVE_TYPE_REMOTE`) → `KPlayer::Revive(0)`
(`kplayer.cpp:3472`) → `GetDeathRevivalPos()` + `ChangeWorld()` + đầy máu/nội/thể lực.

**Một gói ra đúng hành vi ở mọi nơi**, vì điểm hồi sinh `m_sDeathRevivalPos` do
**script bản đồ** đặt: map thường ra **về thành**, chiến trường Tống Kim ra **Hậu
Doanh**. Không qua cầu ops nên không đụng trần 8 lệnh/3 giây.

Không dùng `ReviveType = 1` (LOCAL): nó gọi script `Player:OnLocalRevive`, có giá
phải trả và script được quyền từ chối.

Tệp: `gscombat/protocol.go` (`BuildRevive`), `phase6_shadow.go`
(`requestSelfRevive`, `phase6ReviveRetry = 3s`), `bot.go` (trường bookkeeping).

### F.3 Luật theo từng hoạt động (vận hành đã chốt)

| Hoạt động | Hành vi khi chết |
|---|---|
| Luyện công, tự vệ | Hồi sinh rồi tiếp tục |
| Tống Kim | Về Hậu Doanh rồi **chạy lại ra trận** |
| Săn boss võ lâm cao thủ | Về thành rồi **chạy lại đó** |
| **Bạch Hổ Đường** | **Văng ra ngoài, KHÔNG báo danh lại được** → về thôn để chuẩn bị báo danh Tống Kim |

Đã làm cho BHD: `diedInRun` + `NoteSelfDeath()` (`bhd_controller.go`), gọi từ
`observePhase6Lifecycle` khi chuyển DEAD. **Chốt tại chỗ, không chờ callback
`SACRIFICED`** — vì BHD và Tống Kim tranh nhau qua `BaiHuTangBlockReason()`, một cái
xác chưa được kết luận sẽ **giữ chỗ và chặn luôn việc báo danh Tống Kim**.

Chốt loại trừ: bỏ qua khi `rallyOnBattlefield()` — chiến trường tập kết đã có đường
hồi sinh riêng, tránh hai gói tranh nhau.

### F.4 Tiêu chí nghiệm thu

- `COMBAT_DEAD_STATE_TIMEOUT` = **0**.
- Chết → hồi sinh trong **≤ 5 giây**.
- **0 reconnect** có nguyên nhân là cái chết.
- Chết trong BHD → về thôn, và **vẫn báo danh Tống Kim được**.

---

## G. Thứ tự thi công

1. **A.3.1** tem phiên bản — cắt mức nền, rẻ nhất, tác động rộng nhất.
2. **E** state ngủ bang–tộc — diệt 6.932 lệnh thừa, điều kiện bắt buộc để lên 500 bot.
3. **D.3** xoá đường đoán kẻ tấn công — sau khi xác nhận D.2 chạy thật.
4. **A.3.2** trần lệnh script theo GS phía Go.
5. **C.3** bổ sung số đo độ trễ ra chiêu.
6. Chạy soak, đối chiếu toàn bộ tiêu chí nghiệm thu ở A.4/B.4/C.4/D.4/E.4/F.4.

---

## H. Tham chiếu nhanh

### H.1 Gói tin

| Gói | Số | Ghi chú |
|---|---|---|
| `c2s_playerrevive` | **112** | 14 byte, type 0 = về thành |
| `s2c_playerrevive` | 137 | |
| `c2s_scriptcall` | 169 | **Lua đồng bộ trong khung hình** |
| `c2s_kin` / `s2c_kin` | 173 / 208 | chỉ thông điệp ĐỌC |
| `c2s_tong` / `s2c_tong` | 174 / 209 | chỉ thông điệp ĐỌC |
| skill cast S2C | 93 / 133 | `MpsX == -1` → `MpsY` là id mục tiêu |

PK state: `0 Practice`, `1 Camp`, `2 Tong`, `3 Butcher`, `4 Union`.
**Số hiệu gói lấy từ `gsprotocol/sizes_generated.go`** — đếm enum bằng mắt lệch 3.

### H.2 old_src

| Nội dung | Vị trí |
|---|---|
| `AutoAi::PlayerCanAttack` / `InEyeshot` | `framework/kautoai.cpp:1045` / `:1081` |
| `fnEnemy` | `logic/knpcrelation.cpp:246` |
| `CalcDamage → SetLastDamageNpcIdx` | `framework/knpc.cpp:3488` |
| `KPlayer::Revive` | `framework/kplayer.cpp:3472` |
| `c2sScriptCall` | `protocol/kprotocolmgr.cpp:5270` |
| `c2sPlayerPKExtend` | `protocol/kprotocolmgr.cpp:5261` |
| `NpcReviveCommand` | `protocol/kprotocolmgr.cpp:4572` |
| Kin native (chỉ ĐỌC) | `community/kgc_kinmanager_gs.cpp:49` |

### H.3 Script server

`bot_operations.lua`: `nPollSeconds=3`, `nLedgerReload=15`, `nRosterReload=60`,
`nLedgerPruneInterval=60`, `nForeignShardsPerReload=2`, `OnTimerUnsafe`.
`bot_tongkim.lua`: `MissionAdmissionOpen:112`, `SelectMission:233`, `Register:427`.
`mission/battle/battle.lua`: `EnterRegistPlace` (`SetFightState(0)`),
`BuildBotTongKimCampAssignments:390`.
API `KFile` khả dụng: `ReadTxtFile`, `WriteFile`, `AppendFile`, `TabFile`,
`LoadXmlFile`, `GetCurDirAllFile` — **không có stat/size/mtime**.

### H.4 Toạ độ cổng Tống Kim (map 1638) — đã sửa, giữ lại để kiểm

Nguồn trap (đơn vị **MPS**, chia 32 ra ô):
`setting/map/map_info/zhanchang_pingyuan_fengxiang/trap/houying{1,3}_daying{1,3}.txt`

- **Cổng Tống**: ô x **2001–2011**, y **2740–2751**
- **Cổng Kim**: ô x **1605–1611**, y **3163–3170**
- Bot camp `Song=1` ↔ tệp hậu tố **1**; `Jin=2` ↔ tệp hậu tố **3**

Lỗi cũ: nhắm vào Đại Doanh mong đường đi "cắt qua" trap — phe Tống tình cờ trúng,
**phe Kim trượt 18 ô**. Và `tongKimInRearCamp` dùng vành 32 ô nhỏ hơn khu Hậu Doanh.
Đã sửa: nhắm thẳng ô trap (vành 24 MPS < 1 ô), và nhận vùng bằng cách so khoảng cách
cụm Hậu Doanh ↔ cụm Đại Doanh.

### H.5 Tên sự kiện log

`PK_IDLE_WITH_TARGET`, `COMBAT_APPROACH_HALTED_IN_RANGE`, `COMBAT_CAST_SENT`,
`SELF_DEFENSE_RETALIATION_STARTED`, `SELF_DEFENSE_DAMAGE_ATTACKER_INFERRED`,
`COMBAT_DEAD_STATE_TIMEOUT`, `SELF_REVIVE_REQUESTED` (mới),
`BHD_SELF_DEATH_TERMINAL` (mới), `TONG_KIM_CALLBACK`, `TONG_KIM_REQUEST_SENT`,
`ORG_FRIEND_ADD_REJECTED`, `MOVE_STUCK`, `SOAK_SESSION_END`.

### H.6 Bẫy khi đọc log

1. **`bot_id` là lượt vào game, không phải nhân vật** — đếm nhân vật phải dùng `char_id`.
2. **Sự kiện mức `detail` bị lấy mẫu** — số đếm 0 không chứng minh việc đó không xảy ra.
3. **Log bot xoay rất nhanh** — kiểm khoảng phủ thời gian trước khi tin con số.
4. **Log server chỉ có `LostFps` + `Save Data`** — vụ sập phải tra Windows Event Log.
5. **`build-loginprobe.bat` xoá `logs\` và ghi đè env** — `go build ./...` thì an toàn.
6. **Server chỉ sync 1 npc mỗi khung hình cho mỗi region** — vị trí/máu cũ 5–10 giây.
7. **`PlayerID` của chính bot có thể bằng 0**.
8. **Cổng đo bằng đồng hồ luôn thủng** — ưu tiên đo "không có tiến triển".
