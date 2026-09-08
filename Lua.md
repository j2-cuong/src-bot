# Lua.md — Nhật ký sửa Lua server

Mọi thay đổi file Lua trong `server/Gameserver/script` PHẢI được ghi vào đây:
file nào, sửa gì, vì sao. Nguyên tắc: **không xóa logic — chỉ comment + thêm**,
mỗi chỗ sửa đánh dấu `[BOT_LUA_EDIT ngày]` để còn điểm backup.

## 2026-09-09 — Tự nhận thưởng Tống Kim cho BOT, mọi trận, chờ tối thiểu10s

Luật cuối cùng của vận hành: bot tự nhận qua Lua, KHÔNG đi/click NPC;
người chơi thường VẪN bấm NPC. Áp theo native OnClose cho mọi trận11h/21h/23h,
không dựa mốc21:55 hay chỉ một khung giờ. Sau finalize chờ ít nhất10s, xử lý
tuần tự khoảng2role/s/GS; đoàn đông sẽ nhận dần, không phát300role cùng frame.

### File và mục đích

- `server/Gameserver/script/mission/battle/mission.lua`: thêm hook sau
  `AwardPlayerList` và log/`RoundEnd_GS`, trước KickPlayer. Chỉ nhánh trận đã
  từng ACTIVE mới phát tín hiệu. `NativeRewardReady` chỉ thông báo role có
  binding bot đúng native run; không tự nhận hộ người chơi thường.
- `server/Gameserver/script/botai/bot_tongkim.lua`: thêm hàng đợi auto reward,
  không giữ userdata player qua timer, tra lại ID+tên+native epoch+camp trước
  khi phát. Dùng battle level từ battle key, không dùng cấp hiện tại sau EXP.
  Đọc lại task thưởng còn chờ; thiếu túi lùi30s; exception/kết quả chưa rõ thành
  UNKNOWN và không replay. Cache DONE/UNKNOWN dọn sau6h; fence bền ở DB bot.
  REWARD dispatch vào queue, không vào luồng NPC/menu. Các hàm cũ giữ để đối
  chiếu, không còn được dispatch gọi. INSPECT/REWARD cho phép trận ngày trước
  để xử lý lượt23h/túi đầy qua0h; REGISTER vẫn chỉ ngày hiện tại.
- `server/Gameserver/script/mission/battle/npc/mubingxiaowei.lua`: comment
  cổng giờ cứng cũ; giữ kiểm native trận đang ACTIVE, battle key và phe. Người
  chơi thường vẫn mở menu/Đồng ý; thêm chờ10s theo kết thúc trận. Nếu vừa sang
  GS khác thiếu cache thời điểm kết thúc, NPC dùng lần đầu thấy pending làm
  mốc chờ an toàn (có thể chờ thêm10s), không đoán đã đủ thời gian.

Go đi kèm: nhận `BotTongKim:RewardReady`, ghi PENDING theo role+native run
trước một yêu cầu Lua REWARD; không chọn UI/NPC. Lua giữ delay và rate limit.
Go chỉ gửi REWARD sau khi nhận callback RewardReady hoặc reason auto_reward_*
chứng minh Lua mới hỗ trợ queue; Lua cũ chỉ được INSPECT theo hạn một phút,
tránh gửi sang handler cũ phát ngay không qua delay10s. Đây là kiểm phiên bản
khả năng, KHÔNG tự nó chứng minh trận trên GS khác đã finalize.
Chỉ `auto_reward_complete` hoặc empty an toàn trước mutation mới complete
fence. PENDING sau gián đoạn mà không có bằng chứng đủ phải đối soát/manual,
không tự báo xong hoặc tự nhận lại. Không có bảo đảm chống crash bằng cache
Lua; cache chỉ chống reentry và cung cấp bằng chứng trong phiên GS hiện tại.

[FIX_REPORT_SCOPE 2026-09-09] Còn mở khi đổi GS trước kết trận: fallback Query
CLOSING/QueueAutoReward hiện kiểm mission ACTIVE ở GS hiện tại; việc không
thấy mission không đủ chứng minh native run ở GS khác đã kết thúc. Đường
OnClose bình thường có finalize thật, nhưng nhánh dự phòng này chưa được
chứng minh an toàn cho tình huống liên GS. Chưa sửa thêm gameplay trong lượt
dọn file/báo cáo; không tuyên bố toàn bộ ngoại lệ nhận thưởng đã khép kín.

### Backup trước sửa

- [bot_tongkim.lua.bak-20260909-native-officer](D:/Soucre/dev_kiemthe/server/Gameserver/script/botai/bot_tongkim.lua.bak-20260909-native-officer)
- [mubingxiaowei.lua.bak-20260909-native-officer](D:/Soucre/dev_kiemthe/server/Gameserver/script/mission/battle/npc/mubingxiaowei.lua.bak-20260909-native-officer)
- [mission.lua.bak-20260909-auto-reward](D:/Soucre/dev_kiemthe/server/Gameserver/script/mission/battle/mission.lua.bak-20260909-auto-reward)

Tên hai backup đầu lấy lúc còn phương án NPC, nhưng nội dung là nguyên bản
TRƯỚC mọi sửa của lượt này. Luật mới đã thay phương án đó bằng auto Lua.

### Đóng gói / xác nhận

[FIX_REPORT_CLEANUP 2026-09-09] Trong quá trình sửa đã đóng gói3file vào
Sever/ và so SHA256 với nguồn. Sau đó theo yêu cầu dọn build/task, đã xóa các
thư mục lua-updates-20260909-031923/032105/032622, hai zip032105/032622 và
helper package-lua-updates.ps1; bỏ nhánh --lua-only khỏi build-loginprobe.bat.
Không còn gói riêng để tải, không dùng lệnh --lua-only nữa. Giữ
mission/battle/mission.lua trong đủ bốn danh sách kiểm/copy/hash của build
đầy đủ (trước đây thiếu file này). Source và ba backup server vẫn còn;
executable, config và log đang vận hành không bị thay/xóa.

Đã kiểm cú pháp3file bằng luaparse chế độ5.2 (native mission có `break;` từ
trước, parser5.1 của công cụ không nhận); không sửa token cũ chỉ để chiều
parser. Đây KHÔNG phải chạy GS. Chưa reload Lua, chưa nhận thưởng trong game.
Cần dùng đồng bộ bản Go mới và3file Lua. Không tạo/giữ file test mới theo yêu
cầu vận hành; các test cũ của repo không bị xóa.

## 2026-09-08 — Tống Kim: lỗi `tonumber` khi kiểm tra ô túi nhận thưởng

**File sửa:** [bot_tongkim.lua:712](D:/Soucre/dev_kiemthe/server/Gameserver/script/botai/bot_tongkim.lua:712), hàm `AwardPendingReward`.

**Dẫn chứng:** traceback GS9 do người dùng cung cấp trỏ tới `tonumber` trong
`AwardPendingReward`, dòng 712 trước sửa. Hàm
[ExtendAward:DoCheck](D:/Soucre/dev_kiemthe/server/Gameserver/script/event/extendaward/extendaward.lua:103)
trả nhiều giá trị; nhánh Battle tại dòng 140 trả
`nFreeCount, tbFunExecute, szExtendInfo, tbProductSet`.

**Nguyên nhân:** lời gọi `DoCheck(...)` nằm ở vị trí đối số cuối của
`tonumber(...)`, nên Lua truyền cả kết quả thứ hai (bảng callback) vào tham số
cơ số của `tonumber`, gây lỗi. Đây là lỗi xử lý thưởng trong Lua đã có
traceback cụ thể; không có đường client thay thế phép tính này.

**Sửa:** giữ hai dòng cũ dưới dạng comment, thêm biến local `nCheckedCells`
để nhận đúng kết quả đầu tiên rồi gọi `tonumber(nCheckedCells) or 0`.
Không đổi công thức số ô túi hoặc lời gọi phát thưởng. Marker tại chỗ:
`[BOT_LUA_EDIT 2026-09-08]`.

**Backup:** [bot_tongkim.lua.bak-20260908-reward](D:/Soucre/dev_kiemthe/server/Gameserver/script/botai/bot_tongkim.lua.bak-20260908-reward), nằm cạnh file Lua. Có thể đối chiếu bản này hoặc hai dòng cũ đã comment để xem chính xác thay đổi.

**Trạng thái:** đã sửa source, chưa đóng gói/nạp lại Lua, chưa nhận thưởng
trong game để kiểm chứng. Không build hoặc khởi động lại tiến trình theo
yêu cầu người dùng. Lỗi GC `KGC_MySqlDatabase::EncodeString(351)` là mục
riêng, chưa điều tra và chưa sửa. Tiến độ đầy đủ nằm trong
[task/gpt.md](D:/Soucre/dev_kiemthe/src-bot/task/gpt.md), mục 12.

## 2026-09-05 — Bỏ "vào Tống Kim tự out đội"

### 1. `server/Gameserver/script/mission/battle/mission.lua` — `tbMSBase:OnJoin` (dòng ~235)

**Sửa:** comment dòng `pPlayer.TeamApplyLeave();` (logic cũ đứng ngay sau khối
`Cấm PT Tống Kim`, chạy VÔ ĐIỀU KIỆN cho mọi người chơi vừa vào trận).

**Vì sao:** mỗi bot vào Tống Kim bị server tự kéo ra khỏi PT → luồng
`party_follow` / `pk_team` không thể giữ đội hình trong sự kiện. Quyết định
vận hành mới: cho phép giữ PT trong Tống Kim.

**Backup:** bật lại bằng cách bỏ comment dòng
`--pPlayer.TeamApplyLeave();`. Khối `TeamDisable(1)` phía trên vẫn đang
comment từ trước — nếu sau này muốn CẤM PT theo khung giờ thì bật khối đó,
KHÔNG bật dòng vô điều kiện này.

### 2. `server/Gameserver/script/mission/battle/mission.lua` — `tbMSBase:OnLeave` (dòng ~265)

**Sửa:** comment dòng `me.TeamApplyLeave();` trong `OnLeave` (giữ nguyên
`me.SetFightState(0)` và `me.TeamDisable(0)`).

**Vì sao:** `OnLeave` chạy cả khi sự kiện kết thúc (mission `Close` →
`KickPlayer` → `OnLeave`) — đây chính là cơ chế **"kết thúc Tống Kim là mất
tổ đội"**. Comment để PT sống sót qua sự kiện.

**Backup:** bỏ comment dòng `--me.TeamApplyLeave();`.

## 2026-09-05 — Bạch Hổ Đường: ĐÃ KIỂM TRA, KHÔNG SỬA

Yêu cầu vận hành: "loại bỏ logic kết thúc Bạch Hổ Đường là mất tổ đội trong
Lua server". **Kết quả kiểm tra toàn bộ cây script:** không tồn tại logic đó.

- `pvp/baihutang_gs.lua`, `pvp/baihutang_logic.lua`, `pvp/baihutang_def.lua`:
  KHÔNG có lệnh `TeamApplyLeave`/`LeaveTeam` nào. `KickPlayer` của mission
  framework (`mission/mission.lua:428+`) chỉ hoàn tác `TeamDisable` khi
  `nForbidTeam == 1`, mà BHD không set cờ này → đội không bị đụng tới.
- Toàn bộ các chỗ `TeamApplyLeave`/`LeaveTeam` trong `script/`:
  - `mission/mission.lua:263-264` — nhánh generic chỉ chạy khi `nForbidTeam==1`
    (BHD/Tống Kim không rơi vào).
  - `mission/battle/mission.lua:235,255` — Tống Kim (đã xử lý ở trên).
  - `pvp/factionbattle_base.lua:600,631` — Thi đấu môn phái CẤM PT có sẵn
    (đúng định hướng "sự kiện không PT" cho tương lai — giữ nguyên).
  - `boss/atlantis/atlantis_gs.lua:505-507`, `CODE_HNC/ChanPTTrungPhai.lua`,
    `mission/looker.lua`, `mission/bw|dragonboat|esport|towerdefence|wlls|xoyogame/*`
    — các sự kiện khác, không liên quan BHD/Tống Kim.

Nếu sau đó vận hành vẫn thấy đội bị tan sau BHD → nguyên nhân nằm ở phía bot
(không phải Lua server); mở task điều tra với log `FLOW_PLAN_SWITCH` /
`LOGIN_SEQUENCE_*` và bộ log `org_*`.

## Quy ước cho các lần sửa sau

1. Comment, không xóa; marker `[BOT_LUA_EDIT yyyy-mm-dd]` + lý do ngắn.
2. Thêm dòng vào file này ngay trong cùng commit thay đổi.
3. Thư mục `server/` không phải git — diff tự lưu bằng cách giữ khối code cũ
   dạng comment trong chính file.

## 2026-09-06 — Khóa thời gian của server bị đối soát tự động

Không sửa Lua trong lần này, nhưng có hai công cụ mới ĐỌC (và có thể GHI) các
khóa thời gian dưới đây, nên ghi lại để lần sau không ai sửa mà không biết:

| File | Khóa | Giá trị chuẩn |
|---|---|---|
| `Gameserver\script\mission\battle\define.lua` | `Battle.TIMER_SIGNUP` | `Env.GAME_FPS * 60 * 10` (báo danh 10 phút) |
| `Gameserver\script\mission\battle\define.lua` | `Battle.TIMER_GAME` | `Env.GAME_FPS * 60 * 45` (đánh 45 phút) |
| `Gamecenter\setting\scheduletask\tasklist.ini` | block `ScriptFun=ScheduleSongJin` | `TaskTime_*` = giờ Tống Kim trong bảng `activity_schedule` (1050/2050/2250) |
| `Gamecenter\setting\scheduletask\tasklist.ini` | block `ScriptFun=PKStart` | phải chứa giờ BHD trong bảng `activity_schedule` (2200) |

- **Bot (chỉ đọc)**: `tools/loginprobe/server_timers.go` đối chiếu lúc khởi
  động; lệch thì in `SERVER_TIMER_MISMATCH` + từng dòng
  `SERVER_TIMER_MISMATCH_ITEM`. KHÔNG chặn khởi động.
- **AutoStart (có thể ghi)**: `src/ServerScriptFix.cs` — nút *LỊCH HOẠT ĐỘNG >
  KHÔI PHỤC SCRIPT SERVER* sửa hai khóa trong `define.lua` và bổ sung mốc thiếu
  trong `tasklist.ini`, backup `<file>.bak-yyyyMMdd-HHmmss` trước khi ghi.
  Tổng `TIMER_SIGNUP + TIMER_GAME` phải bằng `duration_minutes` của Tống Kim
  trong bảng `activity_schedule` (55 phút) — đó là ràng buộc được kiểm tra.

## 2026-09-07 — Bạch Hổ Đường: báo danh bị phán "hụt" oan vì đọc map đồng bộ

### `server/Gameserver/script/botai/bot_baihutang.lua`

**Triệu chứng vận hành:** "bot chỉ mới báo danh vào tới đại điện, còn thiếu
chọn cổng đông tây nam bắc"; sau đó bot đứng lì trong đại điện tới hết phiên.

**Bằng chứng (log bot 2026-09-07, bản đông lạnh):**

- 54/54 lượt `action=REGISTER_HALL` nhận `status=REJECTED phase=RELEASED
  reason=guard_transfer_not_observed`, ví dụ bot `p2056-s000109` lúc
  `21:52:19.203`.
- Nhưng chính nhân vật đó ghi `WORLD_MAP_CHANGED from_map_id=24 map_id=225
  map="Đại điện"` lúc `21:52:19.506` — tức chuyến chuyển map THÀNH CÔNG,
  chỉ đến muộn hơn callback 303 ms.
- Hệ quả: `0` lượt `ENTER_GATE` trong cả phiên, `0` dòng
  `WORLD_MAP_CHANGED from_map_id=225` trong cả phiên (54 nhân vật kẹt lại).

**Nguyên nhân:** `tb:RegisterHall` gọi `baihutangchuansong:OnTrans(nHallMap)`
rồi đọc NGAY `pPlayer.nMapId` để phán "đã vào đại điện chưa". Engine dời nhân
vật ở nhịp SAU, nên map đọc được vẫn là map thành → trả `REJECTED`. Tệ hơn:
`tb:Snapshot` chạy cùng lúc rơi vào nhánh cuối (`không ở đại điện, nFloor=0`)
và latch binding thành `nTerminal=1 szTerminalReason="outside_bai_hu_tang"` —
mọi QUERY sau đó đều trả terminal, không cứu lại được.

**Sửa (4 chỗ, đều đánh dấu `[BOT_LUA_EDIT 2026-09-07]`):**

1. Thêm hằng `tb.nGuardTransferGrace = 20` (giây) — cửa sổ ân hạn của một
   chuyến chuyển map do NPC thực hiện.
2. Thêm `tb:GuardTransferPending(tbBinding)` — trả 1 khi đã gửi `OnTrans`
   và còn trong cửa sổ ân hạn.
3. `tb:RememberBinding` khởi tạo `tbBinding.nGuardTransferAt = ... or 0`.
4. `tb:Snapshot`:
   - nhánh `nMapId == nHallMap`: đặt `tbBinding.nGuardTransferAt = 0` (đã thấy
     đại điện thì chuyến coi như xong);
   - nhánh cuối (ngoài Bạch Hổ Đường): nếu `GuardTransferPending == 1` thì trả
     `szPhase="ADMISSION" szStatus="OK" szReason="native_guard_transfer_pending"`
     kèm `nMapId = tbBinding.nHallMap`, **không latch terminal**.
5. `tb:RegisterHall`: đóng dấu `tbBinding.nGuardTransferAt = GetTime()` TRƯỚC
   khi chụp `Snapshot`, và trả `status="MOVED"` với `reason` là
   `native_guard_transferred` (đã thấy đại điện) hoặc
   `native_guard_transfer_pending` (chưa thấy) — bỏ hẳn nhánh `REJECTED`
   dựa trên map đọc đồng bộ.

**Thất bại THẬT vẫn được chốt:** hết 20 giây ân hạn mà QUERY vẫn không thấy
đại điện thì `tb:Snapshot` rơi lại đúng nhánh cũ và latch
`outside_bai_hu_tang` như trước.

**Backup — hai đường, dùng đường nào cũng được:**

*Đường 1 — khôi phục toàn bộ:* chép đè `bot_baihutang.lua.bak-20260907` (nằm
cạnh file, là bản nguyên vẹn trước khi sửa).

*Đường 2 — khôi phục tại chỗ, theo đúng quy ước "comment chứ không xóa".* Khối
code cũ VẪN NẰM TRONG FILE dạng comment, không mất đi đâu:

| Nơi | Trạng thái | Cách trả về bản cũ |
|---|---|---|
| `tb:RegisterHall`, cuối hàm | 3 dòng `return` cũ được **comment giữ lại NGUYÊN VĂN** ngay phía trên khối mới (chỉ thêm tiền tố `--`) | xoá khối `return` 4 dòng đang chạy, rồi bỏ 2 ký tự `--` ở đầu 3 dòng phía trên nó |
| `tb:Snapshot`, nhánh `else` cuối | **chỉ THÊM** khối `if GuardTransferPending ... end`, không xoá dòng nào | comment nguyên khối `if ... end` 6 dòng đó |
| `tb:Snapshot`, nhánh `nMapId == nHallMap` | **chỉ THÊM** một dòng `tbBinding.nGuardTransferAt = 0;` | comment đúng một dòng đó |
| `tb:RememberBinding` | **chỉ THÊM** một dòng khởi tạo `nGuardTransferAt` | comment đúng một dòng đó (vô hại nếu để nguyên) |
| đầu file | **chỉ THÊM** hằng `tb.nGuardTransferGrace` và hàm `tb:GuardTransferPending` | để nguyên cũng được — không ai gọi nữa thì nó là code chết vô hại |

Mỗi chỗ đều có chỉ dẫn khôi phục viết ngay tại dòng code, không cần mở lại file
này để tra.

Đây là **chỗ duy nhất có dòng bị thay**; bốn chỗ còn lại chỉ THÊM, không xoá
dòng nào của bản gốc. Kiểm chứng: `diff bot_baihutang.lua.bak-20260907
bot_baihutang.lua | grep '^<'` chỉ ra đúng 2 dòng, và cả hai đang nằm trong
khối comment nói trên.

*Muốn TẮT bản vá mà không sửa code:* đặt `tb.nGuardTransferGrace = 0` —
`GuardTransferPending` có nhánh `nGrace <= 0 → return 0` đặt TRƯỚC phép trừ nên
tắt được thật (nếu xét sau phép trừ thì trong cùng một giây `GetTime() - nAt`
bằng 0 và `0 > 0` là sai, cửa sổ ân hạn vẫn mở — bẫy đã tránh sẵn).
`tb:Snapshot` khi đó rơi lại đúng nhánh latch terminal cũ. Chỉ còn khác một
điểm: `tb:RegisterHall` vẫn trả `status="MOVED"` chứ không trả `REJECTED`; muốn
giống hệt bản cũ thì phải bỏ comment theo bảng trên.

**Phía bot (Go) sửa kèm, không phụ thuộc nhau:**
`bhd_controller.go` `[FIX_BHD_TRANSFER_RACE 2026-09-07]` không còn latch chung
cuộc khi `reason` là `guard_transfer_not_observed` /
`native_guard_transfer_pending` — để một GameServer chưa nạp bản Lua mới cũng
không khoá được cả hạm đội.
