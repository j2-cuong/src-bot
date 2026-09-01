# Phase 10 · Task 3 — State tổ chức ngủ đông

> Tài liệu này là **Task 3** của Phase 10. Task 1 và Task 2 nằm ở
> `phase10/PHASE10-SPEC.md` (luồng PK và phản kháng).
>
> Phạm vi: **gia tộc, bang hội, hảo hữu, tổ đội** — toàn bộ tầng tổ chức. Đây là
> nguồn spam lệnh script lớn nhất của hạm đội, và là điều kiện bắt buộc để lên 500 bot.

---

## 0. Trục

Cùng một trục với Task 1–2, áp cho tầng tổ chức:

> **Bot chỉ gửi KẾT QUẢ, không bao giờ gửi CÂU HỎI.**

Ở tầng tổ chức, "câu hỏi" là: *"tộc này đủ người chưa?"*, *"người kia vào bang chưa?"*,
*"đã kết bạn chưa?"*. Mỗi câu hỏi là một `c2s_scriptcall` chạy **Lua đồng bộ trong
khung hình GS**. Hạm đội hỏi lại mỗi vòng, mãi mãi, kể cả khi câu trả lời không bao
giờ đổi nữa.

**Nguyên tắc thay thế:** state tổ chức là **chung cuộc và có sự kiện đánh thức**.
Trạng thái đã đạt thì không bao giờ hỏi lại. Chỉ có **một** thứ đánh thức nó:
**một bot mới online**.

---

## 1. Số đo — mức độ của vấn đề

| Chỉ số | Giá trị | Nguồn |
|---|---|---|
| `ORG_FRIEND_ADD_REJECTED` trong 30 phút | **6.932** | soak 31/08 |
| Phiên đăng nhập lại cùng ngày 30/08 | **811 gửi / 810 từ chối / 0 xác nhận**, thử tới attempt=17 | log 30/08 |
| Chuỗi `organization_profile_pending:team_friendship` → `profile_not_ready` | **201.107 dòng = 17,7% toàn bộ log phiên**, dính 36/36 nhân vật | log 30/08 |
| Lệnh script Tống Kim / lần báo danh thành công | 6.148 / 106 = **58:1** | soak 31/08 |
| `ORG_PLAN_INVALIDATED` (phase12) | **589**, kèm 5 `ORG_TONG_CREATE_SENT` và **0** `ORG_INVITE_SENT` | phase12 |
| `tong_wait_kins` (phase 17/08) | **13.435 lần**, 908 `ORG_PLAN_INVALIDATED` | 17/08 |

`ORG_FRIEND_ADD_REJECTED result=0` **là câu trả lời ĐÚNG của server**, không phải lỗi —
xem §5.1. Hạm đội đang hỏi lại một câu đã có đáp án vĩnh viễn, gần 7.000 lần mỗi nửa giờ.

---

## 2. Kết luận của vận hành

> *"Bang nào đã đủ thành viên, hoặc tộc đã đủ, thì state ngủ đông luôn. Chỉ khi thành
> viên mới online thì phát lệnh cho tộc trưởng của thành viên đó gửi yêu cầu. Chứ giờ
> đang như spam đó."*

Diễn giải thành luật thi công:

1. **"Đã vào bang/tộc" là chung cuộc.** Không hỏi lại, không gửi lệnh cho thành viên
   đó nữa, không bao giờ.
2. **Tộc đủ người → ngủ. Bang đủ tộc → ngủ.** Bỏ qua hoàn toàn, không gửi gì.
3. **Đánh thức có địa chỉ.** Bot mới online → đánh thức **đúng tộc trưởng của bot đó**,
   không phải cả hạm đội. Tộc trưởng kiểm bot đó đã trong tộc chưa → chưa thì gửi
   **đúng một** lời mời → **ngủ lại**.
4. **Không có bot mới thì không bao giờ thức dậy.**

**Kết quả mong đợi:** tải Lua tỉ lệ với **số bot mới vào**, không còn tỉ lệ với **thời
gian chạy**.

---

## 3. Máy trạng thái ngủ đông

### 3.1 Ba mức trạng thái

Mỗi tộc và mỗi bang mang đúng một trong ba mức. Đây là mức **mới**, nằm trên FSM hiện
có (`kinRuntime.state` / `tongRuntime.state`), không thay thế nó.

| Mức | Nghĩa | Hành vi |
|---|---|---|
| `BUILDING` | Chưa lập xong, hoặc chưa đủ quân | FSM hiện tại chạy bình thường |
| `DORMANT` | Đã lập xong **và** đủ quân | **Không sinh kế hoạch, không gửi gói, không đọc snapshot** |
| `WOKEN` | Đang xử lý đúng một bot mới | Gửi đúng một lời mời rồi về `DORMANT` |

Chuyển mức:

```
BUILDING ──(đủ quân)──▶ DORMANT ──(bot mới online thuộc tộc này)──▶ WOKEN
                           ▲                                          │
                           └──────(đã gửi lời mời / đã trong tộc)─────┘

DORMANT ──(mất quân: thành viên rời tộc ngoài ý muốn)──▶ BUILDING
```

### 3.2 "Đủ quân" đo bằng gì

Đây là chỗ dễ sai nhất. **Không được đo bằng roster tự đi xin.**

- **Đo bằng số thành viên đã xác nhận trong sổ cục bộ của Coordinator**, khoá theo
  `char_id` — không theo phiên. Mỗi lần một bot được xác nhận vào tộc thì cộng một,
  và **con số đó không bao giờ giảm vì lý do "chưa thấy trong ảnh chụp"**.
- Đối chiếu lại đúng **một lần mỗi phiên lúc login** bằng `c2s_kin BASEINFO` /
  `c2s_tong` — **gói native C++, không chạm Lua** — để dựng lại state thật từ server.
  Tốn đúng 1 gói/bot/phiên, và tự sửa được khi có người rời tộc ngoài ý muốn.
- Ngưỡng "đủ": lấy từ `KinSpec` / `TongSpec` trong catalog. Bang cần đủ số **tộc**
  cấu hình, không phải đủ số người.

### 3.3 Đánh thức có địa chỉ

Sự kiện đánh thức là **bot mới online**, và nó phải mang theo địa chỉ:

```
BOT_ONLINE(char_id) →  tra catalog: char_id thuộc tộc nào
                    →  tộc đó đang DORMANT?
                       ├─ không (BUILDING) → không làm gì, FSM đang chạy rồi
                       └─ có → tộc đó → WOKEN
                                 ├─ char_id đã trong sổ thành viên? → về DORMANT ngay,
                                 │                                     KHÔNG gửi gì
                                 └─ chưa → gửi ĐÚNG MỘT lời mời → ghi sổ → về DORMANT
```

Ba điều bắt buộc:

- **Chỉ tộc của bot đó thức.** Không quét toàn bộ tộc, không quét toàn bộ bang.
- **Một lời mời, không thử lại theo đồng hồ.** Nếu lời mời trượt, lần online sau của
  chính bot đó là cơ hội tiếp theo. Không có vòng lặp nào.
- **Không có bot mới thì không có gì chạy.** Đây là tiêu chí nghiệm thu đo được:
  đội hình ổn định → **0 lệnh** tộc/bang trong 10 phút liên tiếp.

### 3.4 Lưu state qua reconnect

Soak có **119 reconnect trong 30 phút**. State chỉ nằm trong RAM Go thì mỗi lần
reconnect nó tỉnh dậy hỏi lại từ đầu — **đúng vòng đang muốn diệt**.

- Khoá state theo **`char_id`**, không theo phiên, không theo `bot_id`.
  (`bot_id` là **lượt vào game**, không phải nhân vật — 198 `bot_id` từng ứng với chỉ
  144 `char_id`.)
- Giữ trong tiến trình Go, cộng **một lần đọc lúc login** như §3.2.
- **Fleet có thể chia nhiều tiến trình Go** (`runtimeShardBudgetCount`). Mọi registry
  thuần in-process **phải kiểm biến này trước** — nếu > 1 thì sổ phải nằm ở nơi cả
  hai tiến trình thấy được, hoặc mỗi tiến trình chỉ được quản tộc của riêng nó.

---

## 3b. Đã làm (02/09/2026)

### Hảo hữu — `result=0` là đáp án chung cuộc

`OnFriendshipResult` nay chốt `settled` **ngay lần đầu** với `friendResultFailed`,
thay vì leo bậc thang 6 lần. Với TMPFRIEND, server trả `emKEADDRELATION_FAIL` mỗi
khi quan hệ **đã tồn tại** — theo cả hai chiều — nên thử lại không bao giờ đổi
được kết quả.

`friendResultOffline` thì **ngược lại, vẫn thử lại**: người kia offline là trạng
thái tạm thật và nó tự đổi khi họ đăng nhập. Trần cũ giữ nguyên cho nhánh này.

Lời mời vẫn gửi đúng một lần như cũ — **logic không mất gì**, cái bỏ đi chỉ là
việc hỏi lại. `friendshipTaskPending` đã tôn trọng `settled` nên chuỗi
`organization_profile_pending:team_friendship` (17,7% toàn bộ log phiên) tắt theo.

### Mời vào TỘC — ngủ đông theo `generation`

Động cơ spam thật: vòng mời quét lại **mọi thành viên online chưa vào tộc**, cứ
mỗi `SyncTimeout` một lần, **vô hạn** — kể cả người sẽ không bao giờ vào (ngoài lô
account đang chạy, hoặc đã từ chối).

Chốt mới `kinInviteDue` đếm theo **`generation` của thành viên**, mà generation
đổi mỗi lần vai đó đăng nhập lại. Nên nó chính là tín hiệu "bot mới online" mà
không cần dựng thêm sự kiện đánh thức nào:

```
chưa mời trong lượt đăng nhập này   -> GỬI  (đây là "bot mới online")
đã đủ kinInviteAttemptsPerSession   -> NGỦ  (tới khi người đó đăng nhập lại)
chưa đủ, đã qua SyncTimeout         -> GỬI
```

Kết quả: tải Lua tỉ lệ với **số bot mới vào**, không còn tỉ lệ với **thời gian chạy**.

`kinInviteAttemptsPerSession = 2`, không phải 1. Tính chất phải giữ là **có biên
và ngủ**, không phải con số. Đường mời tộc đo được 91 gửi / 84 nhận = **92%**;
chốt ở 1 thì 8% trượt phải chờ tới lần đăng nhập sau, thêm đúng một lần thử đưa
rủi ro xuống dưới 1% mà vẫn không mở lại vòng lặp vô hạn.

Cổng dùng **CHUNG** giữa bên sinh kế hoạch (`stepKin*`) và bên báo có việc
(`kinPostCreateTaskPending`) — đúng bài học §5.3: hai bên viết lại điều kiện riêng
là lỗi tái đi tái lại ở phase 8, 9 và 12.

### KHÔNG áp trần cho bên BANG — và đây là chỗ suýt hỏng

Đã thử áp cùng luật cho `tong.invited` rồi **revert**.

`Tong:InviteAdd_GS1` tra người nhận bằng `KPlayer.GetPlayerObjById` — chỉ thấy
người **cùng một GameServer**, thất bại **trong im lặng**. Hạm đội rải 9 GS nên
~8/9 lời mời rơi mất bất kể nội dung đúng hay sai. Phase16: **39 gửi / 2 nhận /
0 từ chối** — zero từ chối là bằng chứng gói chưa từng tới.

Nghĩa là chính **việc lặp lại đang gánh cho lỗi vận chuyển**: mỗi lần thử là một
lần bốc thăm xem tộc trưởng có tình cờ cùng GS không. Chốt nó lại còn một lần là
cắt mất cơ chế duy nhất khiến tộc vào được bang — hỏng đúng thứ nặng nhất để đổi
lấy một khoản tiết kiệm nhỏ.

**Sửa đúng chỗ trước rồi mới chốt:** đổi sang `Tong:JoinReply_GS1(nKinId,
nMemberId, nAccept)` (`tonglogic_gs.lua:478`). Nhánh `nAccept == 1` chỉ đọc
`KKin.GetKin(nKinId)` — dữ liệu tộc do GameCenter đồng bộ cho **mọi GS** — nên tộc
trưởng đích không cần online, không cần cùng máy chủ, không cần bấm chấp nhận.
Khi lời mời tới được 100% thì áp trần một lần mới an toàn.

---

## 4. Ràng buộc kỹ thuật — đọc trước khi thiết kế lại

### 4.1 Không có gói native để thay Lua

`KGC_KinManager_GS::PorcessClientProtocol` (`community/kgc_kinmanager_gs.cpp:49`) chỉ
nhận **6 thông điệp ĐỌC**:

`BASEINFO` · `MEMBER_SORT_DATA` · `BUILD_FLAG_INFO` · `WEEKLYINFO` · `RECRUITMENT` ·
`All_RECRUITMENT_KIN`

`c2s_tong` cùng dạng. **Lập tộc/bang, mời, bổ nhiệm chỉ tồn tại trong Lua.** Không có
gói native để chuyển sang.

→ **Đòn bẩy duy nhất là giảm SỐ LẦN GỌI** — tức chính cơ chế ngủ đông ở §3.

### 4.2 Lệnh Lua đòi cùng GameServer

`KPlayer.GetPlayerObjById(nPlayerId)` chỉ tìm được người chơi **trên cùng một
GameServer**. Không tìm thấy thì hàm gọi nó `return 0` — **không log, không nhắn người
gửi**. Với hạm đội rải trên 9 GS, mọi lệnh dạng này rơi mất ~8/9 số lần.

**Đã dính:** `Tong:InviteAdd_GS1` và `Tong:InviteAddReply_GS1`
(`Gameserver/script/tong/tonglogic_gs.lua:528, 570`). Phase16: gửi 39 lời mời tộc vào
bang, 2 lời được nhận, **0** lần từ chối. **Zero từ chối là dấu hiệu mạnh nhất** — gói
chưa từng tới, không phải tới rồi bị loại.

**Đường thay thế đã kiểm:** `Tong:JoinReply_GS1(nKinId, nMemberId, nAccept)`
(cùng file, dòng **478**). Trên nhánh `nAccept == 1` nó chỉ đọc `KKin.GetKin(nKinId)`
— dữ liệu tộc do GameCenter đồng bộ cho **mọi GS** — kiểm quyền của chính người gửi,
kiểm `Kin:HaveFigure(nKinId, nMemberId, 2)`, rồi `GCExcute{"Tong:KinAdd_GC", ...}`.
Tộc trưởng đích **không cần online, không cần cùng máy chủ, không cần bấm chấp nhận**.

Bên tộc (`Kin:InviteAdd`) vẫn dùng đường mời cũ và vẫn chạy tốt (91 gửi / 84 nhận) vì
người được mời luôn cùng PT nên cùng map nên cùng GS.

> **Luật:** trước khi dựng một lệnh Lua nhắm vào nhân vật khác, mở hàm `*_GS1` tương
> ứng và đếm xem nó tra người nhận bằng `GetPlayerObjById` (GS-local) hay bằng **id
> tộc/bang** (toàn cục). Nếu là loại đầu, tìm lệnh cùng tác dụng nhận id tộc/bang.

### 4.3 Trần thông lượng cầu nối ops

**8 lệnh / 3 giây.** Đây là nút thắt gốc. Kiểm `bot_ops.tsv` **trước** khi đọc code FSM.

Trần này hiện nằm ở **Lua** — server đã phải nhận gói rồi mới từ chối. Go phải chặn
**trước khi gửi**, đếm **theo `gs_endpoint`** chứ không theo bot.

### 4.4 Tem phiên bản để Lua bỏ vòng đọc tệp lớn

`bot_operations.lua: OnTimerUnsafe` chạy **mỗi 3 giây trên MỌI GS**, gọi
`LoadOnline` / `LoadProcessed` / `LoadDaily` / `LoadEffects` / `LoadRoster` /
`PruneLedgerShards` — toàn bộ `KFile.ReadTxtFile` / `WriteFile` **đồng bộ trong khung
hình**. Comment trong chính tệp đã ghi: *"Chi phi moi lan poll bi chi phoi boi … doc
LAI CA TEP, khong phai boi so lenh thuc thi."*

**Không so được mtime trong Lua.** API `KFile` khả dụng: `ReadTxtFile`, `WriteFile`,
`AppendFile`, `TabFile`, `LoadXmlFile`, `GetCurDirAllFile` — **không có stat/size/mtime**.

→ Go ghi thêm `bot_ops_version.tsv` vài byte (số đếm tăng dần mỗi shard). Lua mỗi nhịp
đọc đúng tệp tí hon đó; số không đổi thì **bỏ qua toàn bộ vòng đọc shard lớn**. Go đã
làm đúng kỹ thuật này ở `adminqueue/queue.go: refreshDefenseIncidentLocked` (`os.Stat`
so size+mtime trước khi `ReadFile`).

**Nhịp hiện tại của `bot_operations.lua`:** `nPollSeconds=3`, `nLedgerReload=15`,
`nRosterReload=60`, `nLedgerPruneInterval=60`, `nForeignShardsPerReload=2`.

### 4.5 Sổ ghi TSV đa tiến trình bị rách

9 GS append vào cùng tệp **không khoá**. **Đừng dùng TSV làm nguồn idempotency.**
Sổ quyết định "đã mời chưa" phải nằm phía Go.

---

## 5. Bảy cái bẫy đã trả giá — đừng đạp lại

### 5.1 Hảo hữu TMPFRIEND luôn trả 0 khi login lại

`Relation:AddRelation_C2S` với `emKPLAYERRELATION_TYPE_TMPFRIEND` trả
`emKEADDRELATION_FAIL = 0` **mỗi khi quan hệ đã tồn tại**. Đó là **hành vi đúng của
server**, không phải lỗi mạng, không phải lỗi tạm.

- `relation_gc.lua:52` → `CheckCanAddRelation` → `KRelation.CanCreateRelation`
- `kbidunequalrelationfactory_t.h`: TMPFRIEND trả FALSE ngay khi `FindRelation(A,B)`
  **hoặc** `FindRelation(B,A)` đã có
- `krelationrulemanager.cpp:41`: cấm tạo TMPFRIEND khi hai người đã là BINDFRIEND

GS-side `KPlayer.CheckRelation` **không** bắt được (nó chỉ soi đúng loại TMPFRIEND),
nên bot không nhận `emKEHAVE_RELATION = 2` mà nhận thẳng 0.

**Hai việc phải làm:**
1. **Bỏ hảo hữu khỏi đường chặn.** `friendshipTaskPending` không có trần, nên
   `RoleTaskPending` trả `team_friendship` vĩnh viễn và khoá cứng `FOLLOW_LEADER`.
2. **Đưa vào sổ ngủ đông:** "đã kết bạn" là **chung cuộc**, khoá theo cặp `char_id`.

### 5.2 `Meta.Known` không được đòi gói mà chính tác vụ bị chặn mới gửi được

`ServerSnapshot.<X>.Meta.Known` là cổng vào của `RequiredSnapshots`. Nếu nó đòi một gói
mà **chính tác vụ bị chặn** mới gửi được, vòng chờ đóng lại vĩnh viễn:
**gói cần tác vụ → tác vụ cần ảnh chụp → ảnh chụp cần gói.**

**Luật:** `Meta.Known` chỉ đo bằng **gói server TỰ ĐẨY** (KINSTATE, login sync). Dữ
liệu phải **tự đi xin** (BASEINFO, ALL_KIN_INFO) thì để ở meta phụ (`BaseMeta`,
`RosterMeta`), và FSM **phải có nhánh chạy được khi nó còn nil**.

**Ca phase14:** `Tong.Meta.Known` đòi `organizer.tongBase` khi `HasTong`, mà
`Organization.Meta.Known = Team && Kin && Tong`, và **mọi** tác vụ `CLAN_*`/`GUILD_*`
đòi `SnapshotOrganization`. 5 bang lập xong là 5 bang chủ chết đứng ở
`snapshot_unknown:ORGANIZATION` trong 19 phút còn lại. Đối chứng tự nhiên: 5 tộc chủ
lập được bang có Roster 0–1 / OnlineMissing 23–29; tộc ViêmLong **không** lập được bang
nên không dính vòng khoá và tuyển đủ 30 người.

**Kiểm kèm:** khoá cache ảnh chụp (`organizationStaticSnapshotKey`) phải có revision
của **mọi** view nó đọc — thiếu `tongKinsRevision` thì ALL_KIN_INFO về xong mà ảnh chụp
vẫn giữ bản cũ.

### 5.3 `planForRole` và `RoleTaskPending` phải dùng CÙNG một cổng

Hai bên độc lập cùng quyết định "vai này đang làm việc gì":

- `RoleTaskPending` (`task_pending.go:15`) — bên **chọn tác vụ** cho bộ lập lịch
- `planForRole` (`coordinator.go:691`) — bên **sinh kế hoạch/gói tin**

Lệch nhau thì bộ lập lịch chọn task A còn `Plan()` trả kế hoạch của B → sinh
`ORG_PLAN_INVALIDATED` mỗi nhịp và **FSM bị bỏ lượt vĩnh viễn**. Lỗi này đã **tái đi
tái lại ở phase 8, 9 và 12**.

**Ca phase12:** cổng sớm của `stepTong` trong `planForRole` là
`state.snapshot.Kin.TongID == 0` — chỉ chạy TRƯỚC khi bang tồn tại. Sau khi lập xong,
`stepTong` chỉ còn cơ hội SAU `stepKin`, mà tuyển người tộc là việc **mở vô hạn** nên
luôn cướp lượt. Kết quả: 5 `ORG_TONG_CREATE_SENT`, **0** `ORG_INVITE_SENT`, 0 lần vào
`invite_kins`, 589 `ORG_PLAN_INVALIDATED`, 7/200 bot có bang.

**Luật:** khi sửa thứ tự trong `planForRole`, **đừng viết lại điều kiện** — gọi thẳng
`c.tongTaskPending(...)` / `c.kinTaskPending(...)`. Kiểm bằng cách đếm
`ORG_PLAN_INVALIDATED`: khác 0 đáng kể là hai bên đang lệch.

### 5.4 Trạng thái "đã bỏ cuộc" không được tính là "đang chặn"

Cổng dạng `XxxBlocksProgression()` / `XxxActive()`: một trạng thái **tận cùng, cố ý
không thử lại** vẫn bị tính là "đang chặn" → cờ chặn không bao giờ hạ → nhân vật bị
park mọi task tới hết phiên.

**Ca 24/08 (đã sửa):** `Onboarder.BlocksProgression()` trả
`state != onboardIdle && state != onboardDone` — **bỏ sót `onboardFailed`**, mà `fail()`
ghi rõ "KHÔNG tự thử lại". Chuỗi khuếch đại:

1. TâyĐộc (bang chủ HắcMinh) vào `gear_root`, menu gốc không có dòng "Hỗ Trợ Tân Thủ"
   — bình thường với nhân vật đã nhận đồ — `chooseRootMenu` gọi `fail()`
2. Mọi task `block_reason=onboarding_progression_blocked:failed`, `packets_sent=1`/phút
   suốt 14 phút
3. `CLAN_CREATE` không chạy ⇒ `stepKin` của tộc HuyếtẢnh không nhịp ⇒ đứng ở
   `return_travel`, `relocationDone=false`
4. `kinFoundationReady` false ⇒ `tongTaskPending` trả `master_kin_foundation_not_ready`
   ⇒ bang HắcMinh kẹt `wait_kins`
5. **Bốn tộc** — HuyếtẢnh, MaDiễm, UMinh, VôThường — không vào được bang

**Một nhân vật hỏng khoá chết 24 nhân vật khác.**

**Cách phát hiện nhanh nhất:** `packets_sent` trong `BOT_STATS` bằng 1–2 mỗi phút liên
tục nghĩa là nhân vật đứng im, dù `onboard_phase`/`org_pending` trông vẫn "đang chạy".
Đối chiếu chéo với `statusKinServer.txt` trong thư mục log — nó liệt kê thẳng tộc nào
chưa vào bang và FSM bang đang ở đâu.

**Luật:** khi thêm một cổng chặn mới, luôn tự hỏi **"trạng thái nào hạ được cờ này?"**
Nếu có nhánh nào không hạ được thì đó là bản án chung thân.

### 5.5 `Dependencies` là gate cứng, không phải công cụ xếp thứ tự

`blockedByDependencies` (`botbehavior/task_scheduler.go`) chỉ coi phụ thuộc là thoả khi
task kia ở **`DONE_FOR_PERIOD`** hoặc **`NOT_APPLICABLE`**. Mọi trạng thái khác —
PARKED, COOLDOWN, FAILED_RETRYABLE, WAITING_* — **chặn vô thời hạn**.

- An toàn: `EQUIP_NEW_EQUIPMENT`, `TRANSFER_ENHANCEMENT` — hết việc là `NOT_APPLICABLE`
- **Không** an toàn: `CRAFT_CURRENT_EQUIPMENT` — đậu vô hạn ở `daily_resource_dependency`

**Luật:** muốn A chạy trước B thì đặt **priority** A > B. Chỉ thêm `Dependencies` khi B
thật sự vô nghĩa nếu A chưa xong, **và** A chứng minh được là luôn kết thúc.

### 5.6 Hàng đợi toàn tiến trình phải có đáy

Một chỗ trong hàng đợi dùng chung không xin được có thể **khoá đứng cả nhân vật**, vì
cờ chờ bị dùng làm cổng cho những việc không liên quan.

`SkillPlanner.MandatoryPending()` trả true **không điều kiện** khi ở `WAIT_ADMISSION`.
Cái true đó khiến `Bot.Tick` bỏ qua **mọi** tác vụ READY giữ `LeaseItem`,
`blockedBySchedulerPolicy` park cả nhóm `FUTURE_PHASE6`, và MOVE tự loại mình.

Phase16: 149 lượt vào `WAIT_ADMISSION`, 148 lượt ra. Đúng **một** nhân vật ở lại —
TiểuLongNữ — đứng im 24 phút, `EQUIP_NEW_EQUIPMENT` READY với
`progress_age_ms=1.166.063`, 156 lời mời PT nhận được và **0** lần vào đội.

**Luật:** mỗi khi một cờ "đang bận" được đọc bởi **nhiều hệ con hơn nơi nó được đặt**,
hỏi ngay **"cờ này có hạn không"**. Nếu không, đó là livelock chờ xảy ra.

### 5.7 Hạn chờ biên nhận chỉ bắt `Missing`

`inspectAdminOperation` trả **bốn** trạng thái: `Receipt`, `Missing`, `Pending`,
`Unknown`. Nhiều nơi viết `if tracking == Missing && quá hạn` — nên một request đứng ở
**Pending** hoặc **Unknown** **không bao giờ hết hạn**.

Trên soak 25/08 đây là **cụm treo lớn nhất hạm đội**: 11 nhân vật giữ
`CLAIM_CRAFT_MATERIALS` ở WAITING_RECEIPT 17–22 phút.

Đã vá: `forge_controller.ensureServerStationProof`, `craft_controller.reconcileAdminWait`
+ `reconcileRecycleReceipt`, `daily_resource`, `reconcileMaterialClaim` /
`reconcileRecipeClaim`. Còn một chỗ **cố ý** chưa vá: `activity_buyback_controller` gia
hạn deadline mỗi vòng để tránh chi tiền hai lần — **đừng vá mù ở đó**.

---

## 6. Ba cái bẫy về đo đạc

### 6.1 `ORG_*` gắn nhầm `bot_id`

Coordinator tổ chức là **một thể dùng chung cho cả tiến trình** (`organization.New` gọi
một lần trong `loginprobe/runtime.go`). Nó gom sự kiện vào `c.events`, và
`DrainEvents()` được gọi bởi **bất kỳ** bot nào tới lượt trước. Bot đó ghi cả lô ra log
dưới `bot_id`/`char_id` của **chính nó**.

→ Lọc `ORG_*` theo **trường nội dung** (`kin=`, `tong=`, `target=`, `role=`), **tuyệt
đối không theo `char_id`**. Ngược lại, `TASK_*`, `BOT_STATS`, `MOVE_*`, `TEAM_*`,
`YOULONG_*`, `BOT_MANTLE_*` thì `char_id` **đúng** là chủ thể.

### 6.2 Catalog 960 vai vs lô account đang chạy

FSM tộc **chỉ chạy khi chính trưởng tộc online** (`planForRole` → `kinForLeader` khớp
`spec.LeaderName`). Không thành viên nào khác đẩy nó tiến được. Tộc có trưởng ngoài lô
nằm im ở `wait_self` tới hết phiên.

Catalog: **960 vai, 24 gia tộc, 6 bang** — mỗi bang gồm **4 tộc**. Nghi thức lập bang
cần `TongPartySize = 3` tộc trưởng.

- Lô 1–300 phủ 12 gia tộc, và cả 12 đều có tộc trưởng trong lô → **gia tộc không đổ được
  cho catalog**
- Mỗi bang chỉ có **2/3** tộc trưởng trong lô → **0/6 bang khả thi**

→ **Trước khi soak, đối chiếu danh sách trưởng tộc trong catalog với lô account.**
`sweepAbsentKinLeaders` (`kin_fsm.go`) log `ORG_KIN_LEADER_NOT_IN_FLEET` sau 10 phút —
thấy dòng đó nghĩa là phải **sửa lô account, không phải sửa code**. Chọn lô theo **đơn
vị gia tộc trọn vẹn**.

**Chốt gài không tự mở:** toàn bộ 15 `ORG_KIN_LEADER_NOT_IN_FLEET` bắn trong một chùm
lúc 12:37:19.500–502, còn ba tộc trưởng thuộc lô đăng nhập lúc 12:37:25/36/43 — **sau**
thời điểm kiểm tra. Cần epoch "fleet admission complete" và block **tự vô hiệu khi
registry đổi**.

### 6.3 Zero của một sự kiện timeout mạnh hơn mọi log trạng thái

`ORG_TONG_CREATE_TIMEOUT = 0` là bằng chứng quyết định: nhánh chờ tự ghi sự kiện đó sau
45 giây, nó im lặng suốt 19 phút ⇒ **hàm bước KHÔNG được gọi**, chứ không phải gọi mà
thất bại.

→ Trước khi tin "FSM kẹt", **đếm sự kiện BƯỚC TIẾP THEO của nó**.

Ngược lại: **sự kiện mức `detail` bị lấy mẫu** — `ORG_KIN_ROSTER = 0` **không** có
nghĩa gói không tới. Tra `detailedEvent` trước.

---

## 7. Watchdog không được dựng lại phiên vì chờ làn dùng chung

`Bot.recoverTask` (`botbehavior/task_adapters.go`) có một `switch` liệt kê tác vụ được
"thử lại tại chỗ"; **nhánh default là dựng lại cả phiên**. Tác vụ nào quên đưa vào danh
sách sẽ tự bắn reconnect mỗi 240 giây.

**Phân loại đúng:** tác vụ đang chờ **người khác** (làn vật phẩm bị task khác giữ, chờ
lời mời PT, chờ roster của đồng đội) thì reconnect **không rút ngắn cái chờ được một
nhịp nào** — chỉ thêm một lượt đăng nhập vào đúng cái tải đang đo.

Phase14: 100 lần `BOT_SESSION_RECOVERY_TAKEN` thì 78 là
`task_watchdog:EQUIP_NEW_EQUIPMENT`, 11 `AUTO_ACCEPT_NORMAL_TEAM`, 3
`TRANSFER_ENHANCEMENT` = **92%**. Cùng log đó, `EQUIP_NEW_EQUIPMENT` nằm PARKED
`item_workflow_owned_by:CRAFT_CURRENT_LEVEL_EQUIPMENT` **23.624 lần** — tức nó chờ đúng
thứ nó phải chờ. 282 nhân vật nhưng **431 phiên**.

**Hệ quả dây chuyền trực tiếp lên Task 3:** mỗi lần rớt giữa nghi thức lập tộc sinh một
`ORG_STATE_CHANGE reason=member_offline` (34 lần), **xé đội hình và bắt đi Dương Châu
lại từ đầu** — chính là triệu chứng "nhân vật chạy đến tạo tộc 2 lần mới được".

→ Thêm tác vụ mới vào runtime thì **phải quyết định ngay** nó thuộc nhóm "thử lại tại
chỗ" hay không.

---

## 8. Tổ đội — hai chi tiết ràng buộc tầng tổ chức

### 8.1 Đội trưởng phải là phái đánh xa

Nhân vật ở **Vị trí PT = 1** phải có chiêu công kích **chính** tầm **≥ 520 MPS**, và
**không được là Nga My**.

Đội trưởng là mốc neo của cả PT — dây xích quét mục tiêu, điểm rally và mục tiêu dùng
chung đều tính từ nó. Nga My Phụ Trợ không có một quy tắc `ActionPrimaryAttack` nào
trong `gsfightplan.Canonical()`.

Ba hệ phái cận chiến (tầm chiêu **chính**): `Thiên Vương Thương Thiên` 140 MPS ·
`Minh Giáo Chùy Minh` 80 · `Đoàn Thị Chỉ Đoàn` 80.

> **Cẩn thận:** `phase6RouteCastRangeMPS` lấy **sàn 520** nên log luôn hiện ≥ 520 kể cả
> với phái cận chiến. Phải đọc `AttackRadiusMPS` của rule `ActionPrimaryAttack`, đừng
> đọc cột `cast_range_mps` trong log.

Sửa bằng cách **hoán đổi hai ô Môn phái/Hệ phái giữa đội trưởng và một đồng đội CÙNG
GIỚI TÍNH trong cùng PT**. Cùng giới tính là **bắt buộc** — `generate_accounts.py` kiểm
mọi bộ ba `(Giới tính, Môn phái, Hệ phái)` phải nằm trong tập bộ ba của 50 PT seed.

Sửa `data_account/data.txt` xong phải chạy đúng hai cổng mà `build/build-loginprobe.bat`
chạy (dòng 339 và 343):
```
python -I -S data_account/generate_accounts.py
go run ./tools/accountpack -check-only -input data_account/data.txt
```

### 8.2 Đội trưởng ma — `npcremove` là gói có điều kiện

Hai đường tin của server hoàn toàn khác nhau, và đó là lý do lỗi này **chỉ lọt vài
người chứ không hỏng cả đội**:

- **Vị trí đồng đội** đi bằng `KNpc::NormalSync` (`knpc.cpp` ~5518): gửi **thẳng** theo
  net connection cho từng thành viên tổ đội, **không giới hạn khoảng cách**, nhưng chỉ
  cho thành viên có `m_SubWorldIndex` **trùng** người phát.
- **`s2c_npcremove`** lúc `ChangeWorld` đi bằng `SendDataToNearRegion` từ chỗ **vừa
  rời**, và `KRegion::BroadCast` lọc theo `MAX_SYNC_RANGE` (`kregion.h` = 32 ô) →
  **gói có điều kiện theo từng người nhận**.

Đội trưởng đổi map ⇒ dòng vị trí tắt cho **tất cả**, còn dấu xoá chỉ tới **một số**. Ai
không nhận được thì `gsworld.Entity.Visible` vẫn bật với toạ độ **map cũ, đóng băng vĩnh
viễn**. Gói 78 (`KNPC_SYNC`) **không mang map/SubWorld id**.

**Luật đúng:** gói tổ đội là **nguồn có thẩm quyền về map**; một lần nhìn thấy **cũ hơn**
mốc đổi map thì không còn là bằng chứng. Đáy phụ là `Config.LeaderMemory`. Hiện thực:
`visibleTeamLeader()` trong `follow.go`.

**Dấu nhận biết:** `teleports=0 recalls=0`, **không một dòng `FOLLOW_LEADER_NOT_VISIBLE`
nào**, `FOLLOW_MOVE` lặp đúng một `leader_x/leader_y` với `gap` không đổi, và
`PK_IDLE_NO_TARGET` ghi `scan_input_reject=leader_position_stale`.

---

## 9. Tiêu chí nghiệm thu Task 3

| Tiêu chí | Ngưỡng |
|---|---|
| Đội hình ổn định → lệnh tộc/bang trong 10 phút liên tiếp | **0** |
| Một bot mới online → số lời mời | **đúng 1**, không lặp |
| Reconnect có làm phát lại lời mời không | **không** |
| `ORG_FRIEND_ADD_REJECTED` | 6.932 → **≈ 0** |
| Tỉ lệ lệnh script / lần thành công | 58:1 → **≤ 2:1** |
| Giây cao điểm của toàn hạm đội | **≤ 20 lệnh script** |
| `ORG_PLAN_INVALIDATED` | **≈ 0** |
| `BOT_SESSION_RECOVERY_TAKEN` vì lý do nội bộ | **0** (chỉ được reconnect vì lỗi vận chuyển) |
| `ORG_STATE_CHANGE reason=member_offline` | **giảm mạnh** — không còn xé đội hình giữa nghi thức |

---

## 10. Phụ lục

### 10.1 Tệp trong `bot-runtime/organization`

| Tệp | Nội dung |
|---|---|
| `coordinator.go` | `Plan` (`:342`), `planForRole` (`:691`), `ConfirmPlanSent` (`:407`), `OnKinCreated` (`:578`), `OnTongCreated` (`:604`), `ObserveKinState` (`:1075`), `ObserveKinRoster` (`:1157`), `ObserveTongBase` (`:1230`) |
| `task_pending.go` | `RoleTaskPending` (`:15`), `kinTaskPending` (`:238`), `tongTaskPending` (`:402`), `friendshipTaskPending` (`:582`), `allConfiguredKinsJoined` (`:564`) |
| `kin_fsm.go` | FSM tộc, `sweepAbsentKinLeaders` |
| `tong_fsm.go` | FSM bang |
| `team_fsm.go` | FSM tổ đội |
| `friendship.go` | Hảo hữu |
| `catalog.go` / `config.go` / `registry.go` | Catalog vai, cấu hình, sổ đăng ký |

### 10.2 Trạng thái FSM

**Tộc** (`kin_fsm.go:41`): `wait_self` · `wait_party` · `build_party` · `travel` ·
`ensure_cash` · `create` · `wait_sync` · `create_reconcile` · `return_build_party` ·
`return_travel` · `return_release` · `invite_members` · `promote` · `assistant` ·
`done` · `blocked`

**Bang** (`tong_fsm.go:28`): `wait_kins` · `build_party` · `travel` · `ensure_cash` ·
`create` · `wait_sync` · `create_reconcile` · `invite_kins` · `offices` · `done` ·
`blocked`

### 10.3 Sự kiện log

`ORG_STATE_CHANGE` · `ORG_PLAN_INVALIDATED` · `ORG_KIN_CREATE_SENT` ·
`ORG_TONG_CREATE_SENT` · `ORG_TONG_CREATE_TIMEOUT` · `ORG_INVITE_SENT` ·
`ORG_KIN_ROSTER` · `ORG_KIN_LEADER_NOT_IN_FLEET` · `ORG_FRIEND_ADD_CONFIRMED` ·
`ORG_FRIEND_ADD_REJECTED` · `BOT_SESSION_RECOVERY_TAKEN` · `BOT_STATS`

**Cần thêm cho Task 3:** `ORG_DORMANT_ENTERED`, `ORG_DORMANT_WOKEN`,
`ORG_DORMANT_NO_ACTION` (bot mới nhưng đã trong tộc — chứng minh cơ chế chạy mà không
tốn gói).

### 10.4 Đường script server

| Nội dung | Vị trí |
|---|---|
| `Tong:InviteAdd_GS1` / `InviteAddReply_GS1` — **GS-local, đừng dùng** | `script/tong/tonglogic_gs.lua:528, 570` |
| `Tong:JoinReply_GS1(nKinId, nMemberId, nAccept)` — **toàn cục, dùng cái này** | `script/tong/tonglogic_gs.lua:478` |
| `Kin:InviteAdd` — vẫn dùng được (người được mời luôn cùng PT ⇒ cùng GS) | `script/kin/` |
| `Relation:AddRelation_C2S` | `script/relation/relation_gc.lua:52` |
| `bot_operations.lua` | `OnTimerUnsafe`, `nPollSeconds=3`, `nLedgerReload=15`, `nRosterReload=60` |
| Kin native (chỉ 6 thông điệp ĐỌC) | `community/kgc_kinmanager_gs.cpp:49` |

### 10.5 Tệp log phụ trợ

`statusKinServer.txt` trong thư mục log liệt kê thẳng **tộc nào chưa vào bang và FSM
bang đang ở đâu** — nhanh hơn đọc log thô rất nhiều. Đọc nó trước.
