# Phân tích luồng Auto — Project KiemTheMonitor (AutoPK)

> ## ⚠️ CẢNH BÁO QUAN TRỌNG
> - **Project này NGHI NGỜ NHIỄM VIRUS**: BitDefender đã phát hiện `Gen:Variant.Barys.523343` và cách ly các file
>   `KiemTheMonitor.BridgeHost32.dll` (bin\Debug, obj\Debug, bin\Release). Kết luận bước đầu: heuristic của AV dính
>   vào **hành vi DLL injection** của chính tool (OpenProcess → VirtualAllocEx → WriteProcessMemory →
>   CreateRemoteThread → LoadLibraryW trong `src/KiemTheMonitor.BridgeHost32/BridgeAttachRuntime.cs`); đã quét tĩnh
>   toàn bộ project và **không tìm thấy mã độc ngoại lai / DLL lạ không có source**. Tuy nhiên **tuyệt đối không
>   build/chạy** cho đến khi xử lý xong với AV.
> - **Tài liệu này chỉ PHÂN TÍCH CODE TĨNH (đọc)**. Không build, không chạy, không dùng/tham chiếu thư viện của project.
> - Mọi trích dẫn đều kèm đường dẫn file + số dòng để tự đối chiếu.

---

## 0. Kiến trúc tổng quan (bắt buộc hiểu trước khi đọc các luồng)

```
┌──────────────────────────────┐
│ KiemTheMonitor.App (WPF x64) │  ← "Bộ não": radar, chọn target, planner, throttle
│  - TargetRadarService        │     Đọc thẳng memory của game.exe (ReadProcessMemory)
│  - AutoCombatService         │
└──────┬───────────────────────┘
       │ ① Named pipe (BridgeIpcProtocol)     — điều khiển BridgeHost32
       │ ② Shared memory 256B "…Attack"       — LỆNH ĐÁNH (nhanh, ~µs ghi)
       │ ③ Shared memory 32KB "…LuaScript"    — script Lua dài (utility, path)
       │ ④ Shared memory "…Heartbeat"         — DLL báo sống mỗi 50ms
       ▼
┌──────────────────────────────┐
│ BridgeHost32 (x86 console)   │  ← môi trường 32-bit cần để inject vào game 32-bit
└──────┬───────────────────────┘
       │ guarded-inject: OpenProcess/VirtualAllocEx/WriteProcessMemory/
       │ CreateRemoteThread(LoadLibraryW)   ← ĐÂY là hành vi AV gọi là malware
       ▼
┌──────────────────────────────────────────────────────────────┐
│ KiemTheBridge32.dll (CHỲNG TRONG PROCESS GAME)               │
│  - Heartbeat thread (Sleep 50ms) tạo mapping + PostMessage   │
│  - Hook WNDPROC cửa sổ game (WM_APP+0x42B) → chạy lệnh trên  │
│    GAME THREAD (an toàn thread với engine)                   │
│  - Gọi thẳng hàm native của game + Lua state của game        │
└──────────────────────────────────────────────────────────────┘
```

**Địa chỉ hàm native game mà DLL gọi trực tiếp** (`src/KiemTheBridge32/KiemTheBridge32.cpp:31-47`) — đây là mấu chốt
tốc độ vì KHÔNG đi qua UI/keyboard:

| Hằng số | Địa chỉ | Ý nghĩa |
|---|---|---|
| `GameContextPointer` | `0x01CF45FC` | Con trỏ context toàn cục (image base 0x400000) |
| `NpcArrayPointer` | `0x01CF4348` | Mảng NPC: `npc = npcArray + index * 0x2C30`, tối đa 512 slot |
| `MapArrayPointer` | `0x01D02E88` | Mảng map (cell width/height để tính khoảng cách) |
| `SelectTargetAddress` | `0x007D2160` | **Chọn target** — `__thiscall(context+0x13BC8, npcIndex)` |
| `CastLeftSkillAddress` | `0x007BABF0` | **Thả skill chuột trái** — `__thiscall(localNpc, skillId)` |
| `StartAutoPathAddress` | `0x007CFED0` | Chạy pathfinding native `__thiscall(player, x>>5, y>>5, 0)` |
| `StopAutoPathAddress` | `0x007D0110` | Dừng path |
| `LuaScriptPointerAddress` | `0x01A44098` | Lua state của game |
| `LuaDoBufferFunctionPointerAddress` | `0x00AEFD80` | `DoBuffer(luaState, script, nullptr)` — thực thi Lua |
| `CreateTeam/Invite/Reply/Leave` | `0x713A90/0x713DB0/0x714000/0x7144C0` | Team manager (`0x01C4EB58`) |
| `GetImmediateSkills/GetSecondarySkills` | `0x820DF0/0x820F70` | Đọc danh sách skill đã học |

> ⚠️ Các địa chỉ trên là của **client AutoPK (Kiếm Thế 2 / jxsj2-style)** mà project này nhắm tới.
> Bên C# tương ứng là RVA trong `src/KiemTheMonitor.Core/GameClientLayout.cs` (ví dụ GameContext RVA `0x018F45FC`,
> vì `0x400000 + 0x018F45FC = 0x01CF45FC`). Port sang client khác (KT1) phải **tìm lại toàn bộ địa chỉ/offset**.

**Offset field NPC trong slot 0x2C30** (dùng chung C++/C#):

| Offset | Field |
|---|---|
| `0x0248` | Character name |
| `0x02A0` / `0x02A4` | MaxLife / CurrentLife |
| `0x02F8` / `0x02FC` | MaxMana / CurrentMana |
| `0x0BD8` | EntityIndex (dynamic index — phải == slot index) |
| `0x0BF0` / `0x0BF4` | Level / Kind (0 = quái/boss, 1 = người chơi) |
| `0x0C84` | TemplateId |
| `0x0E24` | Skill container |
| `0x0E28` | ActiveSkill hiện tại |
| `0x0E2C`–`0x0E38` | MapIndex, RegionIndex, RegionX, RegionY |
| `0x0E48`/`0x0E4C` (+ fallback `0x0E50`/`0x0E54`) | WorldX / WorldY |
| `0x0F0C` | **Target index hiện tại của nhân vật (ghi trực tiếp để khóa mục tiêu)** |
| `0x10A8` | Carrier state (đang ôm đồ vật — bị chặn đánh) |
| `0x133A4` | TeamId (trong player object) |
| `0x14D4` | InteractionId/PlayerId |
| `0x245C` | Tên (char[]) |
| `0x24E4` | IsMounted |

---

## 1. LUỒNG TRAIN NHIỀU TỌA ĐỘ (luyện công nhiều bãi)

**File chính:** `src/KiemTheMonitor.App/TrainingLoop.cs`, `TrainingLoopPlanner.cs`, `TrainingLoopDecisionEngine.cs`,
`TrainingRouteRequestBuilder.cs`, `TrainingRouteMoveStepBuilder.cs`, `TrainingMoveCommandPlanner.cs`,
`TrainingMoveDispatcher.cs`, `TrainingLoopStateStore.cs`.

### 1.1. Cấu hình (`AppSettings.cs:132-172`)
- `TrainingRouteSettings { Enabled, Radius=600 (clamp 100–5000), EmptyMonsterDelayMilliseconds=1500 (clamp
  200–60000), Points[] {Order, MapId, WorldX, WorldY}, AutoUseKimTe, AutoDrinkWine, AutoUseTrainingPearl,
  ReturnAfterDeath }`.
- Danh sách điểm là **vòng tròn**: hết điểm cuối quay về điểm 0 (`TrainingLoopPlanner.NextPointIndex`: `(i+1) % n`).

### 1.2. State machine per client (`TrainingLoopStateStore`)
Mỗi client (theo PID) giữ 5 trạng thái: `pointIndex`, `phase` (`MovingToPoint`/`FightingAtPoint`), `emptySince`
(thời điểm bắt đầu hết quái), `arrivalConfirms` (xác nhận đã tới), `movingBetweenPoints` (đang di chuyển giữa 2 điểm).

### 1.3. Bộ não quyết định (`TrainingLoopDecisionEngine.Decide`) — 5 intent:
1. **Wait** — chưa có vị trí hiện tại (radar chưa đọc được).
2. **MoveToPoint** — khác map HOẶC khoảng cách tới điểm > giới hạn cho phép:
   - phase `FightingAtPoint` cho phép bán kính `max(Radius, arrivalDistance)` (đánh lan trong bãi);
   - phase `MovingToPoint` đòi về đúng `arrivalDistance` (đến sát điểm).
3. **FightAtPoint** — đã tới bãi, đang có target.
4. **HoldEmptyPoint** — radar mới (fresh) nhưng **hết quái** trong radius: đứng chờ thêm
   `EmptyMonsterDelayMilliseconds` (mặc định 1500ms) trước khi bỏ bãi — chống đổi bãi vội khi quái vừa respawn.
5. **AdvancePoint** — hết quái quá lâu → chuyển điểm kế tiếp, gửi lệnh di chuyển, đánh dấu `movingBetweenPoints`.

### 1.4. Lọc quái theo bãi (`TrainingLoopPlanner.FilterCombatCandidates`)
**Chỉ đánh quái khi phase = `FightingAtPoint`** và quái nằm trong bán kính `Radius` quanh tọa độ điểm hiện tại
(tính bằng WorldX/WorldY). Khi đang di chuyển giữa 2 điểm → danh sách quái rỗng (không đánh dọc đường).

### 1.5. Di chuyển (3 bước tuần tự, `TrainingMoveCommandPlanner.Plan`)
1. **StopCurrentPath** — nếu điểm đến thay đổi so với lần chuẩn bị trước → gửi `StopAutoPath` trước (chống chồng path).
2. **MountBeforeMove** — đang di chuyển giữa 2 điểm mà chưa cưỡi (`effectiveMounted == false`) → gửi `Mount`
   (chạy nhanh hơn); tới nơi combat sẽ tự dismount.
3. **DispatchMove** — gửi `FollowPosition` (cùng map) hoặc `FollowPositionCrossMap` (khác map) với payload nén:
   `TargetTemplateId = mapId, SkillId = worldX, SkillRange = worldY, ScanRange = arrivalDistance`
   (`TrainingMoveRequestFactory.cs`).

Lặp lệnh di chuyển bị **giữ lại 1000ms** (`TrainingMoveRepeatInterval`) — không spam path. Tới nơi phải **xác nhận
250ms** (`TrainingPointArrivalConfirmation`) mới coi là đã tới (chống nhiễu vị trí). Điều phối gửi độc quyền qua
`SendTrainingMoveExclusiveAsync`.

### 1.6. Thực thi trong game (C++)
- Cùng map: `StartAutoPath(player, x>>5, y>>5, 0)` (native). Nếu native từ chối → fallback chuỗi Lua
  `me.AutoPath(x,y)` → `me.StartAutoPath` → `AutoAi.AiAutoMoveTo` → `Ui.tbLogic.tbAutoPath:GotoPos` →
  `KPlayer.GotoWhere` (`KiemTheBridge32.cpp:209-250`).
- Khác map: patch-wrap `CalcPosToPos` của `Ui.tbLogic.tbAutoPath` / `Map.tbSuperMapLink` để **cấm chuyển map khi
  cùng map** rồi `GotoPos({nMapId, nX, nY})` hoặc `StartGoto({szType='pos'...})` (`KiemTheBridge32.cpp:147-198`).

### 1.7. Utility Lua gắn kèm (`AutoCombatService.cs:1333-1566`, `TrainingUtilitySyncPlanner.cs`)
Cài một Lua module chạy trong game (`KtmTrainingUtility`) — chỉ gửi lại khi cấu hình đổi (signature):
- **ReturnAfterDeath**: `me.IsDead() == 1` → `me.SendClientCmdRevive(0)` cooldown 8s (xem luồng 6).
- **Kim Tê (sửa đồ)**: dùng item tên "Kim Tê/Kim Te" hoặc GDPL `{18,1,2,4}/{18,1,2,3}` cooldown 60s.
- **Uống rượu**: item tên "Rượu/Ruou/Tửu/Tuu/Tây Bắc Vọng/Đào Hoa Hương/Nữ Nhi Hồng/Hạnh Hoa Thôn" → sau khi dùng tự
  trả lời dialog `UI_SAYPANEL` ("Ruou Tay Bac Vong") qua `tbTimer:Register(3/9/18, ...)`.
- **Tu Luyện Châu**: GDPL `{18,1,258,1}` hoặc theo tên → trả lời dialog "Ta muon mo tu luyen" → "Ta muon mo 0.5 gio".

---

## 2. LUỒNG THEO SAU ĐỘI TRƯỞNG (CÓ KHOẢNG CÁCH)

**File chính:** `src/KiemTheMonitor.App/SharedFollowRequestPlanner.cs`, `FollowPartyRequestFactory.cs`,
`FollowPartyLoop.cs`, `FollowDispatchTracker.cs`, `FollowDispatchSuppressionPlanner.cs`,
`FollowPositionStateTracker.cs`, `src/KiemTheMonitor.Core/MultiClientCoordination.cs` (FollowGeometry),
`KiemTheBridge32.cpp:284-342` (FollowTeamLeader Lua).

### 2.1. Nguồn dữ liệu vị trí
- App đọc radar của TẤT CẢ client (kể cả main) → vị trí WorldX/WorldY từng người (từ NPC array trong memory).
- Fallback cache `FollowPositionStateTracker` khi radar chập chờn; snapshot quá cũ (`Stale`) thì tính lại bằng
  thời điểm hiện tại.

### 2.2. Cây quyết định (`SharedFollowRequestPlanner.Plan`)
1. **Khác map + đủ điều kiện teleport + thiếu tọa độ main** → `TeleportToPartyMember` (Qiankunfu).
2. **Cùng map + đủ điều kiện teleport + thiếu tọa độ main** → `FollowTeamLeader` — Lua tự tìm đội trưởng qua
   `me.GetTeamMemberInfo()` + `SyncNpcInfo()` rồi `me.StartAutoPath(tx*8, ty*16)` (`KiemTheBridge32.cpp:284-342`).
3. **Khác map (có tọa độ main)** → nếu `CanUsePartyTeleport` (autoPartyTeleportFollow bật + localTeamId ==
   mainTeamId + mainTeamId > 0) → `TeleportToPartyMember`; ngược lại → `FollowPositionCrossMap`.
4. **Cùng map**: `ContinuousFollowPlanner.Plan` tính:
   - `FollowGeometry.CalculateDestination` (`MultiClientCoordination.cs`): điểm đến =
     `main + (follower-main) * (followDistance / dist)` → **luôn giữ đúng khoảng cách `followDistance`**
     (mặc định 300 world units, `AppSettings.cs`). Nếu `dist <= followDistance` → đứng yên (không gửi lệnh).
   - Plan `Stale` → tính lại với thời điểm hiện tại; chỉ `MoveSameMap`/`MoveCrossMap` mới gửi request.

### 2.3. Thực thi trong game (C++ `ActionFollowPosition`, `KiemTheBridge32.cpp:812-913`)
- Mất vị trí world → dùng `g_lastValidLocalPosition` cache ≤ 2s.
- `dist <= stopDistance + 32` → trả `FOLLOW_DISTANCE_REACHED` (đứng nghỉ, không chạy nữa).
- Điểm dừng: `destination = local + delta * ((dist - stopDistance)/dist)` rồi gọi
  `StartAutoPathAddress(player, x>>5, y>>5, 0)` — pathfinding native, mượt như tự động đi thật.
- **FollowPlayer (theo một người cụ thể)**: validate target là người (kind==1), scan range cố định 100000, gọi
  `StartAutoPathAddress(player, ...)`.

### 2.4. Chống spam lệnh (`FollowDispatchTracker` + `FollowDispatchSuppressionPlanner`)
- `FollowPosition`: cùng đích → chờ `SameMapFollowRepeatInterval` 1000ms (refresh sớm hơn nếu tọa độ main đổi đủ lớn
  qua `FollowRouteRefreshPolicy.ShouldRefresh`).
- `FollowPositionCrossMap`: chờ `CrossMapFollowRepeatInterval`; `TeleportToPartyMember`: 3000ms;
  `FollowTeamLeader`/`FollowPlayer`: `FollowRepeatInterval` 250ms.
- Nhận `FOLLOW_DISTANCE_REACHED` → xóa lệnh cũ + **nghỉ 1s** (`leashReachedUntil`) để không giật lệnh liên tục.

### 2.5. An toàn tương tác
`ManualInputGate` — phát hiện người dùng thật đang thao tác chuột/bàn phím trên cửa sổ game → auto **nhường quyền
điều khiển** (`AutoCombatService.cs:365-377`), thả chuột mới tiếp tục (`ResumeFollowAfterManualInput`).

---

## 3. LUỒNG TỰ ĐÁNH (NPC và NGƯỜI)

**File chính:** `src/KiemTheMonitor.Core/{TargetRadar.cs, NearbyEntityMemoryReader.cs, AutoCombat.cs,
OneShotAttack.cs, BridgeAttackChannel.cs}`; `src/KiemTheMonitor.App/{TargetRadarService.cs, AutoCombatService.cs,
CombatLoop.cs, TargetCombatLoop.cs, CombatTargetGoalTracker.cs, LagTargetTracker.cs, CombatSkillPlanner.cs}`.

### 3.1. QUÉT NPC (radar) — đọc trực tiếp bộ nhớ, không qua Lua/UI
`TargetRadarService.ScanLoopAsync` chạy **mỗi client một vòng lặp riêng**:
1. `NearbyEntityMemoryReader.Read()` — `OpenProcess(PROCESS_VM_READ|QUERY_INFORMATION)` rồi:
   - Đọc 3 pointer: `GameContext`, `NpcArray`, `MapArray` (RVA trong `GameClientLayout.cs`).
   - Duyệt **512 NPC slot** (`NpcStride 0x2C30`): đọc tên (UTF-8, fallback CP936), level, life/mana, entityIndex,
     templateId, nKind, nDoing, vị trí world/region.
   - **Lọc rác theo bất biến**: `1 <= level <= 255`, `0 <= life <= maxLife`, `entityIndex == slotIndex`, tên không có
     ký tự control → slot trống/rác bị loại ngay.
   - Phân loại: `nKind==1` → **Player**; `nKind==0` → Boss nếu templateId nằm trong boss catalog, còn lại
     **NormalMonster**.
   - Khoảng cách: ưu tiên world X/Y (`sqrt(dx²+dy²)`), fallback region + cell size từ MapArray.
2. `TargetRadarLoadPolicy`: **chỉ giữ 80 candidate gần nhất** để đánh giá (>160 quái → delay 180ms, >80 → 100ms,
   còn lại 50ms).
3. `NormalMonsterTargetFilter.Evaluate`: chấm điểm từng candidate (Selectable/Rejected* kèm lý do) và chọn
   **candidate gần nhất trong range skill**; snapshot cũ hơn **1.5s** bị loại (`MaximumSnapshotAge`).
4. Đồng thời đọc `LeftMouseSkillSnapshot` (skill chuột trái + range) — chưa xác minh range thì **không đánh**.

### 3.2. CHỌN MỤC TIÊU (`AutoCombatTargetSelector.Select`, `Core/AutoCombat.cs`)
Thứ tự ưu tiên khóa cứng:
1. **Loại mục tiêu**: `Player > Boss > NormalMonster` (TargetTypePriority) → trong PvP người luôn được ưu tiên trước
   quái.
2. **System priority**: khớp `PreferredSeries` / `PreferredSeriesOrder` / `PreferredFactionOrder` (sổ hệ/pha).
3. **Trong range skill trước, ngoài range sau** → rồi khoảng cách tăng dần → cuối cùng so NPC index.
Điều kiện hợp lệ: snapshot ≤ 1.5s, còn sống, life hợp lệ, có khoảng cách, ≤ `ScanRange`, đúng loại được bật trong
`AutoCombatTargetPolicy { AttackMonsters, AttackBosses, AttackPlayers, ScanRange, PriorityMode, ... }`.

Giữ mục tiêu (`CombatTargetGoalTracker`): chọn được target thì **cam kết đánh tới khi chết/invalid** (nhả goal khi
C++ trả code 17 target changed, 18 dead, 21 different map, 22 out of scan, 27 no position, 35 not combat npc,
47/50/51) — chống "nhảy target" mỗi tick radar.

### 3.3. NHỊP RA QUYẾT ĐỊNH (`AutoCombatPlanner.Evaluate`, `Core/AutoCombat.cs:180-261`) — lý do mượt
- `Attack` nếu `distance <= skillRange`, ngược lại `Approach` (chạy vào range).
- **Một lệnh một lúc**: `CommandInFlight` — lệnh cũ chưa xong thì chỉ `WaitForProgress`.
- **Chống lặp**: sau khi gửi lệnh phải đợi **100ms** (`DuplicateSuppression`) hoặc thấy **tiến triển** mới gửi tiếp:
  - tiến triển khi Attack = máu target đổi **hoặc** `nDoing` của mình đổi;
  - tiến triển khi Approach = khoảng cách giảm > 0.5 **hoặc** doing đổi.
- **Watchdog 400ms** (`ProgressWatchdog`): không thấy tiến triển → cho phép thử lại có kiểm soát (chống treo).
- Snapshot mới (fresh) + quá 100ms → cho phép đòn tiếp theo → **nhịp đánh ≈ tick radar (50ms) + 100ms giữ**.

### 3.4. GỬI LỆNH ĐÁNH (kênh nhanh nhất trong project)
`BridgeAttackChannelClient.Send` (`Core/BridgeAttackChannel.cs`): ghi 256 byte vào
`Local\KiemTheBridge32.v24.{pid}.Attack` (payload + `RequestSequence` = tick hiện tại, `CommandState=1`, flush) rồi
**poll kết quả mỗi 10ms** tới 2s. Không pipe, không process, không window message từ phía App.

### 3.5. THỰC THI TRONG GAME (`KiemTheBridge32.cpp:579-1227` — `ExecuteAttackOnGameThread`)
Heartbeat thread của DLL (Sleep 50ms) thấy `CommandState==1` + sequence mới → `PostMessageW(gameWindow,
WM_APP+0x42B)` → **WndProc hook đưa lệnh vào chạy trên đúng game thread** (thread-safe với engine). Khi chạy,
validate lại toàn bộ bằng **đọc in-process (không qua ReadProcessMemory)**:
1. ABI/ProcessId khớp; image base == 0x400000; request tuổi ≤ **1500ms** (stale → `BLOCKED_STALE_REQUEST`).
2. Target vẫn tồn tại: `npc[0x0BD8] == request.TargetNpcIndex`, kind/templateId khớp, còn sống, cùng map, khoảng cách
   ≤ ScanRange (và ≤ SkillRange nếu Attack) — tính **trong process**, tức thời.
3. Chuỗi "khóa mục tiêu như người chơi thật":
   - `*(int*)(localNpc + 0x0F0C) = targetDynamicIndex` (ghi thẳng target field của engine);
   - gọi `SelectTargetAddress(context+0x13BC8, targetIndex)` — hàm chọn mục tiêu của client;
   - Lua: `if AutoAi then AutoAi.SetTargetIndex(%d) end` — kích hoạt auto-fight native trỏ đúng target;
   - gọi `CastLeftSkillAddress(localNpc, skillId)` — **thả skill chuột trái bằng hàm native của client**.
4. `ActionSelectNativeAutoFightTarget`: cấu hình hẳn hệ thống auto-fight native của game —
   `AutoAi.attack_skill[1]=skillId; AutoAi.SetTargetIndex(n); AutoAi:ChangeSkill();` rồi cast active skill →
   **game tự giữ target và đánh liên tục bằng engine** (mượt nhất, giống bật auto trong game).
5. `ActionApproach`: gọi `StartAutoPathAddress` tới điểm cách target đúng `skillRange - 40`.

### 3.6. TỰ ĐÁNH NGƯỜI (PvP)
- Bật `PvpModeEnabled` (`AppSettings`) → `AutoCombatModeRouter` → loop kind `Pvp`.
- `CombatTargetPolicyResolver.Resolve` (`App/CombatTargetPolicyResolver.cs`): policy đổi thành
  `AttackMonsters=false, AttackBosses=false, AttackPlayers=true` → selector **chỉ chọn người chơi**,
  ưu tiên Player đứng đầu bảng (mục 3.2).
- Nhận diện người: `nKind==1` hoặc chính là local NPC index; snapshot còn có `AttackablePlayer`/`AttackableReason`.
- Combo skill có `ComboTargetKind.Players` → skill đó chỉ thả lên người (`CombatSkillResolver`).
- Enum `AutoCombatSelectionCode.PvpNotImplemented` chỉ là di tích; selector hiện xử lý Player đầy đủ.

---

## 4. LUỒNG TỰ VỆ / PHẢN KHÁNG

**File chính:** `src/KiemTheMonitor.App/{EmergencyRecoveryPlanner.cs, ReflectMonsterCatalog.cs, LagTargetTracker.cs,
NoTargetPathStopLoop.cs, NoTargetPathStopPlanner.cs, MountStateTracker.cs, MountTransitionPlanner.cs}`,
`src/KiemTheMonitor.Core/MultiClientCoordination.cs` (TeleportEscapeGeometry), `App/AutoCombatService.cs:1032-1110`.

### 4.1. Khẩn cấp chạy trốn (`EmergencyRecoveryPlanner` — `AutoCombatService.cs:1032`)
- Kích hoạt khi: `EmergencyRecoveryEnabled` + còn sống + **máu % <= EmergencyLifePercent** + có quái/boss sống quanh
  radar + hết interval từ lần bỏ chạy trước.
- **Hướng chạy** = `TeleportEscapeGeometry`: tính **trọng tâm các quái xung quanh**, chạy theo vector ngược chiều
  trọng tâm, độ dài `EmergencyEscapeDistance` — tự chọn hướng thoáng nhất, không nướng vào bầy.
- Gửi `FollowPosition` tới tọa độ bỏ chạy (dùng native pathfinding), ghi `LastEscapeAtUtc` chống lặp.

### 4.2. Phản kháng quái phản dame (`ReflectMonsterCatalog`)
- Skip quái có **buff phản sát thương** — buff id cứng: 3170 (Kinh Tượng bỉ động cận thân phản đòn), 3208 (Vô Ảnh Ú
  Viêm), 3282/3673 (Yến Nguyệt Bảo Điển-Liêm Trinh), 3370 (Băng Nguyên Hàn Phách phản đón tầm xa), 4521 (NPC vòng
  sáng phản đòn); hoặc tên/evidence chứa "phan don / phan kich / phan sat thuong / reflect" (đã bỏ dấu, lowercase).
- Sau khi skip, chọn target kế tiếp gần hơn — **không tự sát vào quái phản đòn**.

### 4.3. Phản ứng với target "lag" (`LagTargetTracker`)
- Sau **1200ms** quan sát, máu target không giảm dù đã ra đòn (đứng vô lý/teleport/lag server) → bỏ target đó
  **5 giây** (`skipDuration`), chọn target khác — tránh đứng né đòn vô nghĩa.

### 4.4. Phản kháng mục tiêu lỗi (`RememberUnavailableTarget`)
- Target bị C++ từ chối (BLOCKED_*) → đưa vào `temporarilyUnavailableTargets` + `InvalidTargetRetryDelay` 500ms trước
  khi thử lại; skill bị `CAST_FUNCTION_REJECTED` (code 23) → mark unavailable 5s (`AutoCombatService.cs:810-817`).

### 4.5. Dừng đúng lúc (`NoTargetPathStopPlanner`)
- Combat bật + radar FRESH + **không có target hợp lệ** + đang có path action → gửi `StopAutoPath`. C++ thực hiện:
  Lua `if me.nAutoFightState==1 then AutoAi:UpdateCfg(...) end; AutoAi.SetTargetIndex(0)`, ghi
  `localNpc+0x0F0C=0`, `SelectTarget(context+0x13BC8, 0)`, gọi `StopAutoPathAddress(player,"AutoExternal")`
  → nhân vật **đứng yên, không kéo train** khi bãi trống.

### 4.6. Ngựa/phương tiện (`MountTransitionPlanner`)
- Follow → muốn Mounted (chạy theo kịp); Attack/Approach/Cast → muốn Dismounted (đánh được); buff → Unchanged.
- Trạng thái mount có **override confirm 250ms** (`MountStateOverridePlanner`) chống nhiễu radar; bị carrier block
  (code 19) thì xóa override.

---

## 5. LUỒNG PK THEO ĐỘI TRƯỞNG (team PvP)

**File chính:** `src/KiemTheMonitor.App/{CoordinationRequestPlanner.cs, PartyCoordinationPlanner.cs,
RemotePartyLuaPlanner.cs, RemotePartyLuaBuilder.cs, CombatTargetPolicyResolver.cs, AutoCombatCycleOwnership.cs}`,
`App/AutoCombatService.cs:2003-2110, 2505-2730`, `Core/MultiClientCoordination.cs` (SharedTargetMatcher).

### 5.1. Ghép đội tự động
- **Main giữ đội**: chưa có team + có phụ → `CreateTeam` (native `CreateTeamAddress`); thấy phụ đứng gần trong radar
  (`VisibleSecondary`) → `InvitePlayer(playerId, tên)` bằng hàm native của game.
- **Phụ tự động**: đang ở team khác → `LeaveTeam`; chưa có team + thấy main → `AcceptTeamInvite`.
- **Kênh Lua "RemoteParty"** (khi 2 client xa nhau): main mời qua **hảo hữu từ xa** (`me.TeamInvite(0, szTarget)` với
  danh sách tên phụ); phụ bật **auto-accept team** (`nDisableTeam=0`, `nAutoTeamFlag=1`) và **hook
  `tbConfirm.OnTeamReceiveInvite`** để tự `me.TeamReplyInvite(1, nPlayerId, szMain)` khi chính main mời, ẩn confirm
  box. Lặp 2s/lần (`RemotePartyLuaRepeatInterval`) đến khi xong.

### 5.2. Đánh cùng mục tiêu với main (`FightMainAccountTarget`)
- Main chọn target → publish `PublishedCombatTarget {TemplateId, Name, Classification, WorldX/Y, age}`.
- Phụ chạy `SharedTargetMatcher.Match`: tìm trong radar của mình entity **cùng templateId + cùng tên + cùng loại +
  còn sống + vị trí lệch ≤ 128 world** → đánh đúng con main đang đánh (cùng tên nhưng khác chỗ sẽ không dính nhầm).
- `SharedTargetWaitPlanner.ShouldWait`: phụ bật chế độ này mà chưa match được → **đứng chờ**, không tự chọn lung tung.

### 5.3. PK đi theo + đánh cùng lúc
- Phụ có `FollowMainAccount` hoặc `PvpModeEnabled` → luôn build follow request (mục 2).
- **`AutoCombatCycleOwnership.ShouldCombatOwnCycle(..., allowFollowPathPreemption: pvpModeEnabled)`** — trong PvP, có
  target (người) trong range skill → **combat GIÀNH chu kỳ ngay cả khi đang theo sau** (preemption). Chế độ thường
  phải đợi follow nhả. Kết quả: chạy theo đội trưởng vừa di chuyển vừa giao tranh.
- Ưu tiên mục tiêu Player (mục 3.2/3.6) → thấy địch là nhảy vào trước quái.

### 5.4. Hỗ trợ đồng đội
- `BuffLoop` + `SupportBuffPlanner`: buff bản thân (`CastSelfSkill` → Lua `AutoAi.AssistSelf(skillId)`) và
  buff/heal người khác (`CastSupportSkill` → Lua `UseSkill(skillId)` lên target kind==1).
- **Heal main tự động**: `canAutoHealMain` khi client có `FactionId==5` (Nga My) + đã học skill **98** (hồi xuân/
  heal) + main máu dưới `MainHealThresholdPercent` (mặc định 95%) — main yếu máu là phụ đứng gần bơm máu.

---

## 6. LUỒNG VỀ THÀNH / HỒI SINH / TỰ DÙNG THUỐC

### 6.1. Hồi sinh sau khi chết (`BuildTrainingUtilityLua`, `AutoCombatService.cs:1435-1447`)
- Lua trong game: `if cfg.returnAfterDeath==1 and me.IsDead()==1` →
  `KtmUseWithCooldown("revive", 8, ...)` → **`me.SendClientCmdRevive(0)`** — lệnh client-side hồi sinh (về điểm hồi
  sinh/thành theo tham số 0), cooldown 8s.
- Lua timer tự kiểm tra mỗi nhịp → phản ứng chết gần như tức thì, không cần App can thiệp từng tick.
- Bật qua `TrainingRouteSettings.ReturnAfterDeath` (kèm khối utility luyện công).

### 6.2. Tự dùng thuốc HP/MP (`RecoveryItemPlanner.cs` + C++ `UseRecoveryItem`, `KiemTheBridge32.cpp:344-455`)
- Điều kiện: `RecoveryEnabled` + còn sống + `Life/Mana % <= AutoLifePercent/AutoManaPercent` + hết interval
  `RecoveryIntervalMilliseconds` tính từ lần dùng **thành công** trước (`recoveryCooldowns`).
- Gửi `BridgeCombatAction.UseRecoveryItem` với `SkillId = 1 (HP) / 2 (MP)`.
- C++ chạy Lua **trong game**: `me.FindItemInBags(g,d,p,l)` theo danh sách GDPL đầy đủ các loại thuốc —
  HP `(17,1,1,7) (17,4,1,7) …` theo cấp 7→1; MP `(17,2,…)`, mixed `(17,3,…)` — **ưu tiên thuốc cấp cao trước**, hết
  thuốc mới mở **hộp thuốc** (HP box `(18,1,241,1)`…) kèm tự trả lời dialog `UI_SAYPANEL` (index 1) qua
  `tbTimer:Register(3/9/18)`.
- Kênh in-process → dùng thuốc gần như tức thời khi máu tụt, không phụ thuộc chu kỳ App.

### 6.3. Chạy trốn khẩn cấp — đã trình bày ở mục 4.1 (cơ chế "sống còn" khi bị gank).

### 6.4. Phục hồi sau cross-map (`TryBuildCrossMapRecoveryRequest`, `AutoCombatService.cs:2271-2475`)
- Khi phụ teleport theo main (`FollowPositionCrossMap`/`TeleportToPartyMember` thành công) → lưu
  `CrossMapFollowRecoveryState.Teleporting(sourceMap, targetMap, x, y, startingLife, time)`.
- Vòng sau: đã tới map đích → chuyển `PositionFollowRequest` same-map; main đổi map giữa chừng → hủy; mỗi chặng mới
  → `BeginLeg` với life hiện tại; quá `CrossMapFollowRecoveryPlanner.TeleportTimeout` → bỏ và để follow thường.

---

## 7. BẢNG THAM SỐ TỐC ĐỘ (đối chiếu với bot của bạn)

| Kênh/throttle | Giá trị | Ghi chú |
|---|---|---|
| App main poll | **50ms** | `MainWindowViewModel.cs:10` |
| Radar scan (quét NPC) | **50 / 100 / 180 ms** | theo số quái ≤80 / >80 / >160 (`TargetRadarLoadPolicy`) |
| Candidate tối đa đánh giá | 80 | gần nhất trước |
| Tuổi snapshot tối đa | **1.5s** | quá 1.5s target bị loại (`RejectedStale`) |
| Nhịp DLL heartbeat | 50ms | `Sleep(50)` trong HeartbeatThread |
| Poll kết quả lệnh đánh | **10ms** | `BridgeAttackChannelClient.Send` |
| Request stale (C++ từ chối) | > 1500ms | `BLOCKED_STALE_REQUEST` |
| Chống lặp lệnh đánh | 100ms | `DuplicateSuppression` |
| Watchdog thử lại | 400ms | `ProgressWatchdog` |
| Retry combo/target lỗi | 500ms | `ComboSuccessRetryDelay` / `InvalidTargetRetryDelay` |
| Skip target lag | quan sát 1200ms → skip 5s | `LagTargetTracker` |
| Follow repeat | 250ms (FollowPlayer/TeamLeader) · 1000ms same-map · 3000ms teleport | |
| Throttle Lua chung | 800ms | `LuaDispatchThrottle` |
| Arrival confirm (train) | 250ms | `TrainingPointArrivalConfirmation` |
| Move repeat (train) | 1000ms | `TrainingMoveRepeatInterval` |
| Hồi sinh | cooldown 8s (Lua) | `me.SendClientCmdRevive(0)` |
| Uống thuốc | theo % máu/mana + interval | `AutoLifePercent` / `AutoManaPercent` |
| RemoteParty Lua | 2s/lần | `RemotePartyLuaRepeatInterval` |

**Vì sao AutoPK mượt — tóm tắt 5 lý do:**
1. **Quét NPC đọc memory trực tiếp** (ReadProcessMemory 512 slot) — không phụ thuộc UI/Lua, radar 50–180ms.
2. **Lệnh đánh = ghi 256 byte shared memory** + poll 10ms; DLL pick-up ≤ 50ms và chạy **trên game thread** qua
   WNDPROC hook → không vỡ thread engine, đúng nhịp frame game.
3. **Dùng hàm native của game** (`SelectTarget`, `CastLeftSkill`, `StartAutoPath`) chứ không mô phỏng bàn phím →
   chính engine xử lý animation/cooldown/hit — không có đòn bị "nuốt".
4. **Kích hoạt auto-fight native của game** (`AutoAi.attack_skill/SetTargetIndex/ChangeSkill`) → game tự đánh liên
   tục giữa hai lệnh điều khiển (kênh `SelectNativeAutoFightTarget`).
5. **Re-validate trong process trước khi cast** (stale ≤ 1500ms, check khoảng cách/skill range in-process) → đòn
   không bị từ chối vì target chết/khác map → ít lãng phí nhịp.

---

## 8. ĐÁNH GIÁ PHÙ HỢP ENGINE KIẾM THẾ (áp dụng cho bot KT1)

### 8.1. Những phần PHỤ THUỘC client (phải làm lại khi port)
- Toàn bộ **địa chỉ hàm native + offset field** (bảng mục 0) là của client AutoPK/KT2-style. Client KT1 khác build →
  khác địa chỉ. Phải tìm lại bằng reverse-engineering hoặc — tốt hơn — tra từ **source engine** bạn có
  (`D:\Soucre\dev_kiemthe\src-bot\old_src`): nếu đó là source client/server JX thì đây là nơi tra cấu trúc KNpc/
  KPlayer, hàm select-target, cast skill để **tự tính offset lúc compile**, khỏi phải đoán.
- **Image base check 0x400000** cứng trong DLL.
- Lua API phụ thuộc client: `AutoAi.SetTargetIndex/attack_skill/ChangeSkill/AssistSelf`, `me.AutoPath`,
  `me.SendClientCmdRevive`, `me.FindItemInBags`, `me.TeamInvite/TeamReplyInvite`, `Ui.tbLogic.tbAutoPath`,
  `Map.tbSuperMapLink`, `SyncNpcInfo`, `Ui.tbLogic.tbTimer:Register` (đơn vị frame ~1/18s). Bản JX1/KT1 thường có tập
  API tương đồng nhưng **tên/tham số có thể khác** — code này cũng phải fallback nhiều đường
  (`me.AutoPath → StartAutoPath → AutoAi.AiAutoMoveTo → tbAutoPath:GotoPos → KPlayer.GotoWhere`).

### 8.2. Những phần HOÀN TOÀN TÁI SỬ DỤNG ĐƯỢC (độc lập client)
- Kiến trúc 4 kênh IPC (pipe + 3 shared memory) và hook WNDPROC chạy lệnh trên game thread.
- State machines: training route, follow planner + geometry (giữ khoảng cách, escape vector), cross-map recovery.
- Target selector + planner (duplicate suppression / progress watchdog / lag skip / reflect skip) — logic C# thuần,
  chỉ ăn đầu vào là radar snapshot.
- Toàn bộ bảng throttle ở mục 7 (trừ khi engine của bạn khác nhịp).

### 8.3. Bot KT1 của bạn đang CHẬM — checklist rút ra từ code này
1. **Bạn đang ra đòn bằng gì?** Nếu là gửi phím/PostMessage key hoặc gọi Lua `UseSkill` mỗi tick → chậm và hay bị
   "nuốt" đòn vì cooldown engine. Hãy gọi **hàm cast native** (đối ứng `CastLeftSkill`) + **ghi target field**
   (`localNpc+0x0F0C` tương đương) thay vì mô phỏng thao tác.
2. **Lệnh đi qua đâu?** Pipe/process-relay chậm hơn nhiều so với **shared memory + WNDPROC hook**. Chuẩn hóa: block
   request 256B + sequence + CommandState, App poll 10ms, DLL PostMessage vào game thread.
3. **Radar quét thế nào?** Nếu qua Lua/UI mỗi giây → quá chậm. Đọc thẳng NPC array (chu kỳ 50–180ms), cache snapshot
   1.5s, chọn target gần nhất trong range một lượt rồi **giữ target** (goal tracker) — không chọn lại lung tung.
4. **Có đánh 1 target tới chết dù nó đứng im không?** Thêm progress watchdog 400ms (máu không giảm → đổi target) và
   lag skip 1.2s/5s — PK sẽ bớt đứng hình.
5. **Bật kênh native auto-fight** của engine nếu có (đối ứng `AutoAi`): để game tự lặp đòn giữa hai lệnh điều
   khiển — đây là lý do các bản AutoPK "Pk rất mượt".

---

## 9. Danh sách file đã đọc để lập tài liệu (tham chiếu nhanh)

- **Radar/quét NPC**: `src/KiemTheMonitor.Core/{TargetRadar.cs, NearbyEntityMemoryReader.cs, GameClientLayout.cs,
  AutoCombat.cs, OneShotAttack.cs, BridgeAttackChannel.cs}`; `src/KiemTheMonitor.App/{TargetRadarService.cs,
  TargetRadarLoadPolicy.cs}`
- **Auto attack/PvP**: `src/KiemTheMonitor.App/{AutoCombatService.cs, CombatLoop.cs, TargetCombatLoop.cs,
  CombatSkillPlanner.cs, CombatSkillResolver.cs, CombatTargetGoalTracker.cs, LagTargetTracker.cs,
  CombatTargetPolicyResolver.cs, AutoCombatModePlanner.cs, AutoCombatModeRouter.cs, AutoCombatLoopPolicy.cs,
  AutoCombatCycleOwnership.cs, AutoCombatRuntimeTracker.cs, PostSelectionCommandPlanner.cs}`
- **Train**: `src/KiemTheMonitor.App/Training*.cs` (15 file); `AppSettings.cs` (TrainingRouteSettings)
- **Follow/PK đội**: `src/KiemTheMonitor.App/{SharedFollowRequestPlanner.cs, FollowPartyLoop.cs,
  FollowPartyRequestFactory.cs, FollowDispatchTracker.cs, FollowDispatchStatusPlanner.cs,
  FollowDispatchSuppressionPlanner.cs, FollowPositionStateTracker.cs, CoordinationRequestPlanner.cs,
  PartyCoordinationPlanner.cs, RemotePartyLuaPlanner.cs, RemotePartyLuaBuilder.cs}`;
  `src/KiemTheMonitor.Core/MultiClientCoordination.cs`
- **Tự vệ/hồi sinh/thuốc**: `src/KiemTheMonitor.App/{EmergencyRecoveryPlanner.cs, RecoveryItemPlanner.cs,
  RecoveryLoop.cs, ReflectMonsterCatalog.cs, NoTargetPathStopLoop.cs, NoTargetPathStopPlanner.cs,
  MountStateTracker.cs, MountTransitionPlanner.cs, MountStateOverridePlanner.cs}`
- **Thực thi trong game**: `src/KiemTheBridge32/KiemTheBridge32.cpp` (toàn bộ 1512 dòng)

*Hết tài liệu. Chỉ mang tính phân tích code tĩnh phục vụ nghiên cứu/khôi phục kiến trúc cho bot của bạn.*
