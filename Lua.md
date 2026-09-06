# Lua.md — Nhật ký sửa Lua server

Mọi thay đổi file Lua trong `server/Gameserver/script` PHẢI được ghi vào đây:
file nào, sửa gì, vì sao. Nguyên tắc: **không xóa logic — chỉ comment + thêm**,
mỗi chỗ sửa đánh dấu `[BOT_LUA_EDIT ngày]` để còn điểm backup.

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
