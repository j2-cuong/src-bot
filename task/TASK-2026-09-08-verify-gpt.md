# Đối chiếu bàn giao của GPT (commit 4373742) — đúng ở đâu, sai ở đâu

Viết 2026-09-08. Mốc so sánh: `a5c0b6b` (Opus 5, hết token) -> `4373742` (GPT).
Bằng chứng: mã client `old_src`, mã bot hiện tại, và log soak 2026-09-07
19:32:58 -> 21:47:03 (một tiến trình `p22592`, 300 nhân vật, 22 tệp / 1,4 GB,
đã đông lạnh).

Nguyên tắc áp dụng: không tra GameServer trừ khi client không có đường xử lý
tương ứng; không tin comment trong repo; mọi kết luận phải là `file:line` của
client, hoặc dòng log thật kèm `ts=`.

---

## 0. Tóm tắt

GPT làm ĐÚNG phần giao thức: bốn cấu trúc gói nó đọc từ client đều khớp
byte-for-byte khi tôi tự tính lại offset. Nhưng nó làm SAI phần hệ quả: ba bản
vá dựng thêm cổng chặn dựa trên dữ liệu mà chính log đã chứng minh là thường
xuyên không có, và một bản vá tạo bế tắc vĩnh viễn cho đúng nhân vật vận hành
nêu tên (Kitana).

GPT cũng XOÁ tệp bàn giao của phiên trước (`task/TASK-2026-09-08-dieu-tra-tiep.md`,
414 dòng) trong commit của nó — xem `git show 4373742 --stat`.

| Mục | GPT | Kiểm chứng |
|---|---|---|
| 01 giải mã gói 75/76/77 | đúng | OK — xác nhận từng offset |
| 05 gói 212 / 221 / dwBitsSolt | đúng | OK — xác nhận từng offset |
| 02 nil map | đúng | OK — có panic thật trong log |
| 06 FOLLOW_LEADER policy | đúng hướng | không phải nguyên nhân "lạc đường" |
| 11/13 dialog BUSY | đúng | OK — 636 dòng BUSY, đúng 28 bot thiếu báo danh |
| 12 Lua tonumber | đúng | OK — khớp traceback |
| **04 bộ lọc quét** | **SAI — làm chết tự vệ** | xem §2.1 |
| **09 cổng info** | **SAI — bế tắc vĩnh viễn** | xem §2.2 |
| **08 cổng giờ Tống Kim** | **SAI — fail-closed** | xem §2.3 |
| 09 phần mốc kiểm túi | rủi ro tái lập vòng khoá | xem §2.4 |

---

## 1. Những chỗ GPT ĐÚNG (đã kiểm lại, giữ nguyên)

### 1.1 Gói PLAYER_NORMAL_SYNC 75/76/77

`kprotocol.h:16` có `#pragma pack(push, 1)` nên bố cục là gói chặt. Tính lại:

```
PLAYER_NORMAL_SYNC_MINI  : header(1)+dwId(4)+bitfield(1)+bySomeFlag(1) = 7
PLAYER_NORMAL_SYNC_FIGHT : MINI(7) + DWORD bitfield(4)                 = 11
PLAYER_NORMAL_SYNC_FULL  : FIGHT(11) + 4 + 4 + WORD(2) + BYTE(1)       = 22
```

Khớp đúng ba con số 7/11/22 GPT dùng, nên `dwId` ở offset 1 và `bySomeFlag` ở
offset 6 cũng đúng. Chú thích trong chính struct (`kprotocol.h:957`) ghi
`0x07 PKFlag 0x08 FightModeFlag`, khớp `flags&0x07` / `flags&0x08`.

Opcode: `kprotocoldef.h:44` `s2c_clientbegin = 64`, đếm tiếp ra
`s2c_syncplayer=74, min=75, min2=76, min3=77, syncnpc=78, syncnpcmin=79`.
Chú thích `// = 80` cạnh `s2c_npcremove` trong chính file đó là SAI (giá trị
thật 82) — thêm một ví dụ cho luật "không tin comment".

`kprotocolmgr.cpp:2486 SyncPlayerMin` xác nhận client cập nhật
PK/FightMode/TongFlag/RideHorse từ ba gói này.

### 1.2 Gói 212 s2c_gamestate và 221 s2c_replyreuniondata

- `KPLAYER_GAMESTATE` = header(1)+INT(4) = 5 byte; `kprotocolmgr.cpp:3796` gán
  vào `m_nGameState` của CHÍNH người chơi. `kplayer.h:779`
  `emKPLAYER_GF_INBATTLE = _ShiftData(0)` -> bit 0. Đúng cả ba.
- `KNPC_REUNION_SYNC` = 1+4+1+1+4+4 = 15 byte; `byProtected:7` offset 5,
  `dwSyncBitsSlot` offset 11. `kprotocolmgr.cpp:3910` xác nhận.
- `KNPC_SYNC.dwBitsSolt` offset 46 — tính lại toàn bộ 54 byte tiền tố thì đúng.
- `KNpc::CheckBitFlag` (`knpc.cpp:11949`) là `m_dwSyncBitsSlot & eFlag`, tức
  `emNPCSYNCFLAG_PKRELATION_FLITERTONG = 2` là MẶT NẠ chứ không phải chỉ số
  bit. `SyncBits&2` của GPT đúng.

### 1.3 Bỏ suy diễn FightMode từ opcode 79/80

`kprotocolmgr.cpp:136-139` cho thấy opcode 79 VÀ 80 cùng vào
`KProtocolMgr::SyncNpcMin`, và hàm đó (`:1984`) không đụng FightMode lần nào.
Comment cũ trong bot ("opcode 80 is sent only for players in fight mode") là
suy diễn không có cơ sở client. GPT gỡ đúng.

Đây cũng giải thích một con số kỳ lạ trong log: `n*_pk` của 100% slot người
chơi đều "đã biết" trong khi `n*_fight` có 48,98% là `-1`. Hai trường đó đến
từ CÙNG gói 74 nên không thể lệch — trừ khi có thứ khác xoá riêng FightMode.
Thứ đó là nhánh `entity.HasFightMode = false` trong `applyNpcMini` mà GPT đã gỡ.

### 1.4 Panic nil map — có thật

```
ts=2026-09-07T20:14:42.170 BOT_SESSION_RECOVERY_REQUESTED char_id=fed2f03545e1
  reason=task_callback_panic task_id=FUTURE_COMBAT_CAST
  block_reason="panic:assignment to entry in nil map"
```

YusukeUrameshi mất kết nối, vào lại lúc 20:15:02, và không đánh đòn nào từ
20:14:40.837 tới hết 20:15:30 (49 giây). Đúng khoảng vận hành báo.

### 1.5 Báo danh Tống Kim — GPT chẩn đúng, con số khớp tuyệt đối

```
TONG_KIM_CALLBACK status=JOINED  -> 272 char_id = Kim 136 / Tống 136
Hạm đội có mặt 20:46-21:10       -> 300 char_id = Kim 150 / Tống 150
Thiếu                            -> 28 = Kim 14 / Tống 14
status=BUSY reason=dialog_transaction_in_flight -> 636 dòng
```

Số vận hành đọc trong game (136-136) khớp chính xác. "Thiếu 19" là so với 155
kỳ vọng; thực tế chỉ 150 mỗi phe hoạt động, nên phần bot KẸT là 14 mỗi bên,
đúng lý do `dialog_transaction_in_flight` mà GPT nhắm.

Kẹt theo CỤM ĐỘI, không rải đều: PT100 mất 5 thành viên, PT098 mất 3,
PT087/PT049/PT015/PT014 mất 2 mỗi đội.

"TiểuMễMễ" CÓ trong catalog. Cả GPT lẫn báo cáo Opus đều kết luận "không tìm
thấy". Đúng tên là **TiêuMễMễ**, `char_id=27ad0520cacd`, PT010, đội trưởng
YêuNguyệt, phe Kim — và nó nằm trong đúng danh sách 28 bot kẹt.

---

## 2. Những chỗ GPT SAI (đã sửa)

### 2.1 Mục 04 — bộ lọc quét giết chính sách tự vệ

GPT chèn `Accept` vào vòng quét vùng (`phase6_shadow.go:1099`):

```go
if entity.Kind == 1 {
    if !entity.HasFightMode || !entity.FightMode { return false }
    ...
}
hostile, known := phase6CurrentCampHostility(input.LeaderCurrentCamp.Value, entity.CurrentCamp)
return entity.HasCurrentCamp && known && hostile
```

**SAI THỨ NHẤT — nó phá bản vá nằm ngay 20 dòng phía trên.** Khối chú thích tại
`phase6_shadow.go:1053-1071` viết bằng số đo ngày 01/09/2026:

> "VÒNG QUÉT VÙNG PHẢI LẤY CẢ NGƯỜI CHƠI KHI ĐANG BỊ ĐÁNH. [...] Mọi ngoại lệ
> đánh trả phía sau (ForceHostile, KindAllowed, LeaderLockNpcID) đều thao tác
> trên danh sách ứng viên này — mà kẻ tấn công chưa bao giờ có mặt trong đó,
> nên không ngoại lệ nào có gì để mở. [...] Đây là 'cả team TâyĐộc bị giết mà
> không đánh lại tí nào'."

Tầng dưới BỎ QUA phép thử camp cho ứng viên `ForceHostile`
(`target_selection.go:792`). GPT áp phép thử đó ở vòng quét, nơi `ForceHostile`
chưa tồn tại. Kẻ đang đánh mình bị loại trước khi bất kỳ ngoại lệ nào kịp mở.
Vi phạm thẳng `claude.md` §3: *"aura, tự vệ, buff thời hạn là ba cái đang ngon"*.

**SAI THỨ HAI — FightMode không phải cổng quan hệ trong engine.**
`knpcrelation.cpp:275-500`, cả ba nhánh của `fnEnemy`, không hỏi FightMode lần
nào. Cờ quyết định là PK flag, camp, tổ chức, `m_bProtected`, `IsFreshPlayer`.

**SAI THỨ BA — dữ liệu không tồn tại:**

| | tệp 005 (luyện công) | tệp 018 (Tống Kim) |
|---|---|---|
| tổng `players` | 122.368 | 2.848.876 |
| tổng `players_fight_known` | 66.928 (54,69%) | 2.742.036 (96,25%) |
| slot `n*_fight=-1` (kind=1) | 8.644/17.649 = **48,98%** | 5,33% |

Trên bãi luyện, cứ hai người quanh bot thì một người bot KHÔNG BIẾT cờ chiến
đấu. Lọc theo cờ đó là tự bịt mắt một nửa.

**ĐÃ SỬA** `[FIX_SCAN_PREFILTER_SAFE 2026-09-08]`: `accept` chỉ giữ ba vế mà
tầng dưới cũng loại VÔ ĐIỀU KIỆN kể cả với `ForceHostile` — đã chết, đang được
bảo vệ, đang trong sổ cấm. Giữ nguyên `PreferKind` (Tống Kim ưu tiên người) vì
đó là XẾP HẠNG, không phải bộ lọc, và nó giải đúng vấn đề GPT muốn giải: 237
NPC chiếm hết 64 chỗ ứng viên của 51 người chơi.

### 2.2 Mục 09 — cổng info thành bế tắc vĩnh viễn

GPT đồng thời làm ba việc:

1. `training_controller.go:1267` — train phải chờ `progressionWaveComplete`.
2. `progression_wave.go:189` — timeout KHÔNG được đẩy sang `complete`.
3. `progression_wave.go:404` — `mantle_second` chỉ terminal khi
   `forgeWorkSettled` VÀ `hourlyChainBlocked(now) == ""`.

Cộng lại: nếu `forgeWorkSettled` không bao giờ true thì bậc cuối không bao giờ
terminal, timeout bị chặn, `complete` không bao giờ tới,
`personalProgressionBlock` trả `personal_progression_pending:mantle_second`
vĩnh viễn -> **NHÂN VẬT KHÔNG BAO GIỜ ĐI TRAIN.**

Không phải giả thuyết. Chính Kitana — nhân vật vận hành nêu tên:

```
ts=2026-09-07T19:56:17.064 FORGE_ENHANCE_START char_id=3ec62f8435cd equipment_id=208 target=11 crystals=2
ts=2026-09-07T19:56:20.154 FORGE_STATION_REJECTED detail="forge_master_absent:seen=-2" failure=1 retry_after=15s
ts=2026-09-07T19:56:20.157 FORGE_ENHANCE_STATION_DEFERRED retry_at=2026-09-07T19:56:35.15
```

Đó là `FORGE_ENHANCE_START` DUY NHẤT của Kitana trong cả 22 tệp, và
`FORGE_ENHANCE_OK` = 0. Lý do là trạm rèn vắng NPC, một điều kiện môi trường.
`forgeWorkSettled` đòi `snapshot.Crafting.NextEnhancement == nil`
(`progression_wave.go:486`) nên nó mãi mãi false.

`hourlyChainBlocked` còn tệ hơn: nó là cổng CHU KỲ (Du Long trong ngày + mốc
kiểm túi 3 giờ), đóng theo lịch chứ không theo việc còn dở. Đưa nó vào điều
kiện terminal là dựng lại đúng vòng khoá mà `FIX_HOURLY_CHAIN_SELF_LOCK` ngày
06/09 đã gỡ (bằng chứng hôm đó: 300/300 dòng
`state_hourly.last_inventory_check_at` còn NULL).

**ĐÃ SỬA** `[FIX_INFO_COMPLETION_ESCAPE 2026-09-08]`:
- Bỏ vế `hourlyChainBlocked` khỏi điều kiện terminal của `mantle_second`.
- Giữ luật "timeout không tự đẩy sang complete", nhưng thêm hạn chót
  `progressionWaveCompleteGrace = 20 phút`; quá hạn thì nhả và ghi
  `PROGRESSION_WAVE_COMPLETE_FORCED` kèm đúng việc còn dở.
- Giữ nguyên thứ tự mới của GPT (`craft_equip -> youlong -> forge ->
  mantle_second`): thứ tự đó ĐÚNG, vì `hourlyChainYoulongBlocked` bắt lò rèn
  chờ Du Long, nên đặt Du Long sau lò rèn thì forge chỉ thoát bằng timeout.

### 2.3 Mục 08 — cổng giờ Tống Kim fail-closed lên cả vòng chiêu

GPT gắn `battlefieldCampHoldReason` vào đầu `phase6RotationPlan`
(`phase6_rotation.go:361`) — tức TOÀN BỘ đường ra đòn — và vào chính đường gửi
cờ PK Doanh Trại (`tongkim_movement.go:1136`). Hàm
`nativeBattleClockReachedAt` (`tongkim_controller.go:1017-1023`) trả `false`
cho CẢ HAI trường hợp "chưa tới giờ" và "không biết giờ" (thiếu cửa sổ lịch,
hoặc `authoritativeServerNow` không trả về).

Thiếu ảnh chụp bản thân là chuyện đo được, không phải ngoại lệ hiếm: tệp 018
có 13.267/22.794 dòng `WORLD_ENEMY_SCAN` mang `fight_mode=-1`. Biến ảnh chụp
thiếu thành "cấm đánh suốt trận" là đổi lỗi dữ liệu lấy một nhân vật đứng làm
bia — đúng thứ vận hành đang phàn nàn. Với đường gửi cờ PK thì hậu quả còn
nặng hơn: xem §3.1.

**ĐÃ SỬA** `[FIX_TK_CLOCK_FAIL_OPEN 2026-09-08]`: tách
`nativeBattleClockState(now) (reached, known bool)`; thêm
`battlefieldCombatHoldReason` chỉ chặn khi có BẰNG CHỨNG DƯƠNG (đang ở Hậu
Doanh, hoặc BIẾT CHẮC chưa tới giờ). Cổng DI CHUYỂN (`FOLLOW_LEADER`,
`TK_MOVE`) giữ nguyên fail-closed như GPT muốn — chậm một tuyến thì chấp nhận
được, đứng làm bia thì không. Đường gửi cờ PK cũng chuyển sang fail-open.

### 2.4 Mốc kiểm túi không có đáy

`login_sequence.go:149` của GPT `return` khi ảnh chụp thiếu trường, nên
`last_inventory_check_at` không được ghi. Nhưng chính mốc đó nuôi
`inventoryCheckFresh` -> `hourlyChainBlocked` -> `tryStartForge` defer -> không
cường hoá -> (từ bản 08/09) không hoàn tất info -> không train. Đúng vòng khoá
06/09, chỉ khác chỗ bấu víu.

**ĐÃ SỬA** `[FIX_INVENTORY_PROOF_FLOOR 2026-09-08]`: giữ cổng bằng chứng nhưng
có đáy `inventoryCheckProofGrace = 5 phút`, quá hạn thì ghi mốc bằng ảnh đang
có và để lại `LOGIN_SEQUENCE_INVENTORY_PROOF_FORCED`.

---

## 3. Những mục còn bỏ ngỏ — nay đã có kết luận

### 3.1 GỐC RỄ "bot không đánh người": PK mode = 0 với 100% người chơi

Con số quan trọng nhất của cả phiên điều tra:

```
tệp 005 (luyện công): tổng players_pk_on = 0 trên 122.368 lượt quan sát người chơi
tệp 018 (Tống Kim):   tổng players_pk_on = 0 trên 2.848.876 lượt quan sát người chơi
slot n*_pk của kind=1: 100% giá trị = 0, KHÔNG có -1/1/2/3/4 nào
```

Không một người chơi nào, ở bất kỳ đâu, trong bất kỳ lúc nào của cả phiên, có
PK mode khác 0. `kplayerpk.h:49` — `emKPK_STATE_PRACTISE = 0`. Và
`knpcrelation.cpp:465`:

```cpp
if (npcThis.m_nPKFlag == emKPK_STATE_PRACTISE) return FALSE;
```

Ai còn ở Luyện Công thì KHÔNG CÓ ĐỊCH, hết. Bot cũng đã tự chặn đúng chỗ đó
(`target_selection.go:853`). Nên "đi xuyên qua nhau, không thấy PK" không phải
lỗi FSM, không phải CPU, không phải bộ lọc ứng viên: **CẢ HẠM ĐỘI CHƯA BAO GIỜ
BẬT CỜ PK.** `TONG_KIM_PK_MODE_SENT` chỉ 238 dòng cho 300 nhân vật.

Bản vá `FIX_TK_CAMP_PK_NO_CAP` ở `a5c0b6b` (Opus) bỏ trần 5 lần gửi khi còn
đứng trên map 1638 — đúng hướng. Nhưng GPT lại đặt cổng giờ fail-closed ngay
trước đường gửi đó, tức bịt lại chính lối vừa mở. Đã sửa ở §2.3.

CHƯA KIỂM CHỨNG TRONG GAME. Số cần theo dõi lượt sau: `players_pk_on` phải
khác 0, và `TONG_KIM_PK_MODE_SENT` phải xấp xỉ số bot vào trận (238 -> ~300).

### 3.2 Bảng camp KHÔNG áp cho người ↔ người (lỗi mới, đã sửa)

Ngay cả khi cờ PK đã bật, còn một cổng nữa chặn. AChâu, sau khi giết KhangMẫn
lúc 21:39:38, đứng im 159,5 giây:

```
ts=2026-09-07T21:39:50.661 PK_IDLE_NO_TARGET char_id=2c72b5f06a0b faction=8 route=2
  enemy_seen=106 allies_seen=129 scan_examined=64 scan_eligible=0
  reject_hostility=31 reject_relation=23 reject_dead_protected=8
  enemy_id=1411 enemy_dist=286 enemy_pk=0 enemy_fight=1
```

Thấy 106 người, xét 64, lọt 0. Ba mươi mốt người bị gạch ở `reject_hostility`
— tức `ResolveHostility(selfCamp, targetCamp)`.

Trong Tống Kim mọi thực thể quan sát được đều `camp=2`, nên bảng camp trả
"không địch" cho tất cả. Nhưng client KHÔNG dùng bảng camp cho cặp người ↔
người: `knpcrelation.cpp` chia `fnEnemy` làm ba nhánh, và nhánh người ↔ người
(`:378-500`) đi thẳng vào chuỗi cờ PK. Camp chỉ được hỏi qua `fnCamp`
(`:85-92`, so `m_CurrentCamp` bằng nhau) và CHỈ KHI cả hai bên đang ở
`emKPK_STATE_CAMP`.

**ĐÃ SỬA** `[FIX_PVP_CAMP_TABLE 2026-09-08]`:
- `validTargetCandidate` chỉ áp bảng camp cho `candidate.Kind != 1` (quái giữ
  nguyên hành vi cũ, không đụng).
- Thêm `playerPKFlagAllowsTarget` sao chép đúng chuỗi
  `knpcrelation.cpp:465-500`: CAMP+CAMP -> địch khi camp khác nhau;
  CAMP+khác -> địch; TONG/UNION/BUTCHER -> địch; PRACTISE -> không.

Phạm vi rủi ro có giới hạn: `playerRelationAllowsTarget` vẫn đòi
`self.PKMode != 0`, mà ngoài sự kiện PK mode luôn là 0, nên đường luyện công
không đổi hành vi.

### 3.3 Kitana chưa cường hoá — đã tìm ra vòng khoá thật (đã sửa)

Trái với suy đoán ban đầu, Kitana CÓ thử lại lần hai lúc 20:03:59
(`FORGE_STATION_RESERVED` -> `FORGE_STATION_READY` 20:04:14 ->
`FORGE_STATION_PROBE_REQUESTED` 20:04:15), rồi phiên bị hoán đổi sau 3,3 giây:

```
ts=2026-09-07T20:04:19.056 SOAK_SESSION_END scope=gs_session duration_ms=36188 reason=gs_exchange
```

Từ 19:56 tới 20:04 có 5 lần `gs_exchange` (123s, 34s, 22s, 133s, 36s). Sau đó
là một phiên ổn định 1.821 giây (20:04 -> 20:34) mà enhance KHÔNG hề chạy lại,
dù `LOGIN_STATE_AUDIT` liên tục ghi
`gap_detail="ENHANCE_EQUIPMENT=next_enhancement=true"`.

Lý do đọc thẳng trên log:

```
ts=2026-09-07T19:57:23.664 FLOW_EVENT_EXEMPT char_id=3ec62f8435cd
  exempt_activity=WORLD_BOSS window=active
  reason=hourly_chain_pending:inventory_check_stale
```

Dây chuyền: cửa sổ sự kiện chặn lượt kiểm túi (`activityWindowNear` trong
`gameStateHourlyMaintenanceDue`) -> `last_inventory_check_at` còn trống ->
`hourlyChainBlocked` = `inventory_check_stale` -> `tryStartForge` defer ->
Kitana có ĐÚNG 0 dòng `FORGE_ENHANCE_OK`, trong khi 298/300 nhân vật khác
cường hoá được.

Ngoại lệ mà GPT viết cho đúng ca này (`FIX_INFO_EVENT_SELF_LOCK`) lại gắn điều
kiện `progressionWaveStage < complete`. Kitana chốt `stage=complete` lúc
19:56:07 TRƯỚC khi đụng lò rèn, nên ngoại lệ không bao giờ áp cho nó.

**ĐÃ SỬA** `[FIX_INVENTORY_MARK_NEVER_SET 2026-09-08]`: điều kiện ngoại lệ đổi
từ "bậc chưa xong" sang "MỐC CHƯA TỪNG ĐƯỢC GHI" (`inventoryCheckMarkExists`).
Lượt kiểm túi đầu tiên không gửi gói game nào nên cho nó chen vào cửa sổ sự
kiện là an toàn.

### 3.4 "300 bot không mượt bằng 60" — KHÔNG phải lỗi số lượng bot

Không đo được bằng lát cắt đầu phiên: trong 19:33->19:50 có 0 dòng
`COMBAT_CAST_SENT` (đòn đầu tiên của cả phiên là 19:52:25). Phải so hai lát
CÙNG 300 bot, KHÁC hoạt động:

| | C: 20:20-20:35 (luyện công) | B: 21:30-21:45 (Tống Kim) |
|---|---|---|
| char online | 300 | 300 |
| `COMBAT_CAST_SENT` | 77.386 | 18.810 |
| cast/char/phút | **17,20** | **4,18** |
| char có >=1 cast | 253/300 | **192/300** |
| char 0 cast | 47 | **108** |
| `WORLD_ENEMY_SCAN`/char/phút | 11,72 | 11,73 |
| `PACKET_CIRCUIT_BREAKER_OPEN` lane=combat | 6.194 | 1.607 |

Tần suất quét KHÔNG đổi (11,72 vs 11,73); circuit breaker combat CAO HƠN ở lát
luyện công (vì có nhiều lượt bắn hơn). Không có dấu hiệu nghẽn điều phối theo
số bot. Cái sụt là THEO HOẠT ĐỘNG: 108/300 bot không bắn đòn nào trong Tống
Kim, và §3.1 + §3.2 giải thích tại sao.

Duy nhất một thứ xấu đi thật theo tải — đói ảnh chụp, và nó nằm ở ĐUÔI phân
phối chứ không ở trung vị:

| `n1_age_ms` | p50 | p90 | p99 |
|---|---|---|---|
| A 19:33-19:50 (ramp-up) | 450 ms | 1.903 ms | 163.785 ms |
| C 20:20-20:35 | 460 ms | 33.101 ms | 1.665.540 ms |
| B 21:30-21:45 | 228 ms | 76.207 ms | 1.866.454 ms |

p50 không xấu đi (thậm chí tốt hơn ở B), p90 tăng 17 lần A->C rồi 2,3 lần
C->B. `task_id=REFRESH_NPC_SNAPSHOT` với `npc_full_snapshot_required` 3.454
lần; ở lát B nó thức nhiều gấp 41 lần lát C dù cùng 300 bot.

CHƯA SỬA GÌ cho mục này — đúng luật "đo trước khi kết luận nút thắt": đói ảnh
chụp là có thật nhưng chưa chứng minh được nó gây ra số cast thấp, vì
§3.1/§3.2 đã đủ giải thích 108 bot im lặng. Đo lại sau khi cờ PK chạy đúng.

### 3.5 Minh Giáo Chùy — KHÔNG có lỗi

Bảng luật (`gsfightplan/data_generated.go:28152-28218`, faction 11 route 1;
`gsfaction/faction.go:153` = "Minh Giáo"/"Chùy Minh") đúng thứ tự vận hành mô
tả, và log tự in ra:

```
ts=2026-09-07T20:51:01.620 PK_ROTATION_PLAN char_id=8e67e9a1b223 faction=11 route=1 level=80
  order=198@p10/r520/cd10s,199@p20/r520/cd3s,194@p30/r80/cddata-driven/max89
  primary_rules=3 tier_fallbacks=0
```

Đếm thực tế trên 7 nhân vật Chùy Minh của phiên: **198 = 358 lần** (7/7 đều
dùng), 199 = 3.063, 194 = 1.933, **202 = 0**.

- 198 CÓ được dùng. Nó thưa hơn vì hồi chiêu 10 giây so với 3 giây và gần-0
  của 199/194 — đúng thiết kế vòng chiêu, không phải lỗi.
- 202 = 0 vì cần cấp 90; cả 7 nhân vật đều `level=80`. Không phải lỗi.

Bản vá `FIX_ROTATION_TIER_SCOPE` ở `a5c0b6b` nhắm kịch bản khác (cấp 90 mà
chưa học 202 thì cờ chặn dùng chung tắt luôn 194) — kịch bản đó KHÔNG xảy ra
trong log này (`tier_fallbacks=0` ở mọi dòng).

### 3.6 "Đang train lại chạy về thành đứng im rồi phù lên" — là gs_exchange

Không phải bot tự quyết định về:

```
ts=2026-09-07T20:37:51.943 COMBAT_CAST_SENT char_id=3ec62f8435cd  (đang train, map 108)
ts=2026-09-07T20:37:59.955 SOAK_SESSION_END scope=gs_session reason=gs_exchange reconnect=false
ts=2026-09-07T20:37:59.997 WORLD_MAP_CHANGED from_map_id=108 from_session_start=true map_id=27 map="Thành Đô Ph"
            ... im lặng 31 giây ...
ts=2026-09-07T20:38:31.066 TELEPORT_ITEM_USED task_id=USE_QIANKUN_TALISMAN item_id=16425 map_id=27
ts=2026-09-07T20:38:31.586 WORLD_MAP_CHANGED from_map_id=27 map_id=108
ts=2026-09-07T20:38:36.103 COMBAT_CAST_SENT   (đánh tiếp)
```

GameServer bàn giao phiên theo chu kỳ; nhân vật vào lại và bị đặt về BẢN ĐỒ
NHÀ, đứng đó 31-66 giây, rồi bot tự dùng Càn Khôn Phù quay lại bãi. Cơ chế
phục hồi ĐANG CHẠY ĐÚNG; cái vận hành thấy là quãng lặng giữa hai bước.
`HOME_RETURN_THRASH_SUPPRESSED` 53 dòng / 48 char cho thấy chốt chống dội cũng
đang làm việc.

Cùng cơ chế giải thích Gothmog: 20:11:32 map 108->7 (Long Tuyền), 20:12:31 phù
ngược 7->108 — NGƯỢC CHIỀU với lời kể của vận hành, nhưng đúng hai mốc giờ
20:11:34 và 20:12:32.

### 3.7 "MasterYoda đứng ở thành" — thật ra nó vào Tống Kim

MasterYoda (`d1fd12e604df`) trong 20:28->21:00: map 112 (train) 1.582 dòng,
rồi 20:51:03 đổi sang map 182 (Báo Danh) -> 1638. `COMBAT_CAST_SENT` cuối cùng
là 20:51:03.130, sau đó 0 cast. Nó không đứng ở thành — nó đứng trong chiến
trường, và đó lại là §3.1/§3.2.

Toàn hạm đội trong cửa sổ đó có 44 char_id ở map thành/thôn mà không đánh gì
(gồm Vegeta `81614944910e` và UdaiTaxim `35b853210770`) — phần lớn trùng với
28 bot kẹt báo danh.

Top `TASK_BUSINESS_STUCK` trong 20:28->21:00 (đếm | char duy nhất):

```
232 | 155  FUTURE_AURA_SELECT   | aura_receipt_pending
203 | 165  REFRESH_NPC_SNAPSHOT | npc_full_snapshot_required
 68 |  57  DAILY_BLESSING_PRAY  | daily_boon_pray
 50 |  25  RETURN_TO_HOME_MAP   | onboarding_safe_zone_recovery_due
 42 |  39  FOLLOW_LEADER        | remote_team_leader
```

`FUTURE_AURA_SELECT` có hạn chờ riêng và tự hết (`phase6_buff.go:160`, `:260`)
nên đây là dòng WATCHDOG, không phải tê liệt. KHÔNG đụng vào aura theo
`claude.md` §3.

### 3.8 "Không đi theo đội trưởng" — hai nguyên nhân khác nhau

- Trong cửa sổ Tống Kim 21:00->21:39, `FLOW_FOLLOW_PHASE` có 0 dòng ở cả 6 tệp
  liên tiếp. Đó là CỐ Ý: `bot.go:1561` huỷ mọi hộp thoại Càn Khôn trong sự
  kiện PK (`PK_QIANKUN_DIALOG_IGNORED reason=pk_event_transport_restricted`,
  1.457 dòng / 298 char). Trong trận, bot nghe TongKim controller chứ không
  bám đội trưởng. KHÔNG PHẢI LỖI.
- Ngoài sự kiện: `TASK_BUSINESS_STUCK task_id=FOLLOW_LEADER
  reason=remote_team_leader` 196/206 dòng, 116 char. `remote_team_leader` là
  lý do task trả READY (`task_adapters.go:1118`), nên dòng stuck nghĩa là
  "READY mãi mà không nhích". Bằng chứng của TrishDemon cho thấy nghẽn nằm ở
  MOVER chứ không ở chính sách:

  ```
  ts=2026-09-07T21:10:54.509 MOVE_STUCK char_id=2c9a4908b69b task_id=FUTURE_COMBAT_REGROUP
    leg=2 of=2 x=50544 y=102320 target_x=50528 target_y=101600 waited_s=6 acked=true protocol=76
  ```

  Gói đi đã được server nhận (`acked=true`) mà vị trí không đổi. Đây là vấn đề
  TÌM ĐƯỜNG, cần một lượt soak riêng để đo — CHƯA SỬA, không đoán.
- Vegeta trong 21:00-21:45 có 0 dòng `task_id=FOLLOW_LEADER` — nó đang chạy
  TONG_KIM (`phase7_activity=TONG_KIM`, `follow_phase=idle`). Bản vá mục 06
  của GPT không sai, nhưng nó KHÔNG giải thích ca Vegeta.

### 3.9 DioBrando / TiểuNgưNhi 7 phút đầu — vận hành đọc đúng

Trường `target_kind=` có thật trên `COMBAT_CAST_SENT`. Đếm 21:00->21:07:

- DioBrando `78ed763c77e8`: 92 cast, **90 vào NPC** (kind=0), **2 vào người**.
- TiểuNgưNhi `fbddce991a31`: 4 cast, **toàn bộ vào NPC**, 0 vào người.

Đúng như vận hành cảnh báo: *"nó đánh npc hệ thống, có người đi qua bị vạ lây
thôi"*. Không được dùng số mạng làm bằng chứng bot biết PK.

### 3.10 Bốn ca "ít đánh" — bốn nguyên nhân khác nhau

| ca | cast | nguyên nhân đọc từ log |
|---|---|---|
| Shinnok 20:00-20:04 | 12 | `training_admission_invalid:personal_item_work_actionable:enhancement_plan_ready` 21/25 — bận việc đồ, không phải lỗi combat |
| TiểuNgưNhi 20:06:20-30 | 0 | `block_reason=combat_mounted` + `TRAINING_SPOT_HOLD reason=cluster_clear_confirming remaining_npcs=2`, `scan_eligible=0` với `reject_dead_protected=1 reject_stale=1` |
| Gothmog 20:12:34-20:14 | 2 | `rotation_target_out_of_range` 12/13 (`distance_sq=542720` vs `cast_range_mps=520`) sau hai lần đổi map |
| Yusuke 20:14-20:15:30 | 24 rồi 0 | panic nil map 20:14:42 -> reconnect |

Riêng TiểuNgưNhi: cửa sổ 10 giây vận hành chọn rơi đúng lúc cụm quái đã hết
(còn 2 con, cả hai bị gạch vì chết/quá hạn) nên không có mục tiêu -> nhánh
xuống ngựa (`phase6CastNeedsDismount`, `phase6_cast.go:95`) đòi CÓ mục tiêu
nên không mở. Cả phút 20:05 nó cast 25 lần và phút 20:07 cast 27 lần.
KHÔNG PHẢI LỖI — cửa sổ quan sát quá hẹp.

`combat_mounted` là cổng có thật và đã có đường xuống ngựa được ba phiên trước
đo và vá. KHÔNG SỬA theo `claude.md` §3 (không viết lại logic đã ổn định).

### 3.11 Đồ 4% của Zamasu — chưa kết luận được, đã thêm cột chẩn đoán

Log chỉ có `EQUIP_CRAFTED_SKIPPED` / `FORGE_REPLACEMENT_SKIPPED
reason=not_f8_orange_4_percent` (Kitana 7 dòng, Zamasu 68 dòng) — tức các món
BỊ BỎ VÌ KHÔNG PHẢI 4%. Không có dòng nào chứng minh có một món 4% thật bị bỏ
nhầm.

Nhưng có một khả năng lỗi cụ thể chưa loại trừ được: khoá tra cứu là cặp
(Template, Series) (`craft_controller.go:127`). Nếu server trả Series khác
Series ghi trong công thức thì món 4% hợp lệ bị gạch ÂM THẦM, và dòng log hiện
tại không phân biệt được hai khả năng đó.

**ĐÃ THÊM** `[FIX_ORANGE_4PC_DIAG 2026-09-08]`: hai cột `series=` (của món) và
`catalog_series=` (các hệ mà catalog đăng ký cho ĐÚNG template đó) trên cả hai
dòng log. Lượt soak sau đọc thẳng: hai cột khác nhau = khoá lệch, món 4% bị
gạch nhầm; `catalog_series=-` = món đó thật sự không phải sản phẩm 4%.

---

## 4. Đã sửa gì trong phiên này

| Marker | Tệp | Việc |
|---|---|---|
| `FIX_SCAN_PREFILTER_SAFE 2026-09-08` | `botbehavior/phase6_shadow.go` | Bộ lọc quét chỉ loại chết/được bảo vệ/đang bị cấm; bỏ cổng FightMode và cổng camp; giữ `PreferKind` |
| `FIX_INFO_COMPLETION_ESCAPE 2026-09-08` | `botbehavior/progression_wave.go` | Bỏ `hourlyChainBlocked` khỏi terminal `mantle_second`; hạn chót 20 phút + `PROGRESSION_WAVE_COMPLETE_FORCED` |
| `FIX_TK_CLOCK_FAIL_OPEN 2026-09-08` | `botbehavior/tongkim_controller.go`, `tongkim_movement.go`, `phase6_rotation.go` | Tách `nativeBattleClockState`; thêm `battlefieldCombatHoldReason`; đường gửi cờ PK Doanh Trại chuyển sang fail-open |
| `FIX_INVENTORY_PROOF_FLOOR 2026-09-08` | `botbehavior/login_sequence.go` | Cổng bằng chứng ảnh chụp có đáy 5 phút + `LOGIN_SEQUENCE_INVENTORY_PROOF_FORCED` |
| `FIX_INVENTORY_MARK_NEVER_SET 2026-09-08` | `botbehavior/state_store.go`, `hourly_chain.go` | Ngoại lệ cửa sổ sự kiện gắn vào "mốc chưa từng ghi" thay vì "bậc chưa xong" |
| `FIX_PVP_CAMP_TABLE 2026-09-08` | `gscombat/target_selection.go` | Bảng camp chỉ áp cho quái; người ↔ người dùng chuỗi cờ PK của `knpcrelation.cpp:465-500` |
| `FIX_ORANGE_4PC_DIAG 2026-09-08` | `botbehavior/craft_controller.go`, `equipper.go`, `forge_controller.go` | Thêm cột `series`/`catalog_series` để lượt sau kết luận được ca đồ 4% |

`gofmt` các tệp đã sửa; `go build ./...` sạch; `go vet ./...` sạch.
**CHƯA build gói vận hành, CHƯA chạy trong game.**

Lệnh hoàn tác nếu lượt đo sau tệ hơn:

```
git diff -- bot-platform/ | git apply -R
```

---

## 5. Còn mở — việc của phiên sau

1. **Kiểm chứng cờ PK trong game.** Số phải theo dõi: `players_pk_on` khác 0
   trên `WORLD_ENEMY_SCAN`, `TONG_KIM_PK_MODE_SENT` từ 238 lên xấp xỉ số bot
   vào trận, và `reject_hostility` trên `PK_IDLE_NO_TARGET` phải giảm mạnh.
2. **`MOVE_STUCK` khi bám đội trưởng** (`acked=true` mà vị trí không đổi):
   cần một lượt soak riêng đo tỷ lệ theo bản đồ và theo chặng. Không sửa theo
   suy đoán.
3. **Đồ 4%:** đọc hai cột mới `series`/`catalog_series` ở lượt sau.
4. **Lỗi GC** (`KGC_MySqlDatabase::EncodeString(351)`, frame 118/178 ms):
   chưa điều tra. Không sửa server theo suy đoán.
5. **Đói ảnh chụp** (`n1_age_ms` p90 76 giây trong Tống Kim): có thật, chưa
   chứng minh là nút thắt. Đo lại sau khi cờ PK chạy đúng.
6. **`gs_exchange` quá dày** (Kitana 5 lần trong 8 phút, có phiên chỉ 22
   giây): mỗi lần là một giao dịch lò rèn/di chuyển bị cắt ngang. Đây là hành
   vi của hạ tầng, cần vận hành xác nhận có chủ đích hay không trước khi bot
   tự bù.
