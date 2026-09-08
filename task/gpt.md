# Tiến độ sửa bot ngày 2026-09-08

## Trạng thái hiện tại

**Đã sửa source; CHƯA build, CHƯA kiểm chứng các bản sửa trong game.** Người dùng đã yêu cầu tiếp tục sau lần ghi nhật ký đầu. Điểm mới nhất nằm ở phần cập nhật tiếp tục cuối file. Không được hiểu các mục "đã sửa source" là đã hết lỗi khi vận hành.

- Workspace thực tế: `D:\Soucre\dev_kiemthe\src-bot`. Đường dẫn `D:\Soucre\dev\_kiemthe\src-bot` trong tin nhắn không tồn tại trên máy; nhật ký được ghi tại `D:\Soucre\dev_kiemthe\src-bot\task\gpt.md`.
- Mốc Git đầu phiên: `a5c0b6b`. Có 17 file Go được sửa trong phiên và 1 file Lua ở thư mục server ngoài Git. Chưa commit.
- Đã chạy `gofmt` cho các file Go đã sửa. Không chạy `go build`, `go vet`, `go test`, script đóng gói, khởi động lại bot hoặc nạp lại Lua. Không tạo file test Go.
- Nguồn chứng cứ: diff so với mốc Git đầu phiên, code client cũ, code bot hiện tại, log ngày 2026-09-07. Chỉ đối chiếu Lua cho lỗi callback riêng của bot và traceback thưởng Tống Kim đã xác định nằm trong Lua.
- Nhật ký này gom 12 nhóm thay đổi đã thực hiện. Các sửa đổi có sẵn tại mốc Git đầu phiên được ghi riêng ở cuối, không tính là sửa mới.
- **Từ lần sửa tiếp theo: tìm một lỗi, sửa lỗi đó, đối chiếu diff, cập nhật ngay mục tương ứng trong file này rồi mới điều tra lỗi tiếp theo.** Nếu chưa đủ chứng cứ, ghi "chưa kết luận".

## Ràng buộc phải giữ khi tiếp tục

1. Không build vì người dùng đang cần giữ nguyên log và phiên test thực tế. Không tự chạy các lệnh build/test/vet hoặc script vận hành.
2. Tra client và `old_src` trước. Chỉ tìm GS khi client không có đường xử lý tương ứng hoặc lỗi đã chứng minh nằm ở Lua server.
3. Không mở nhiều hướng điều tra cùng lúc; không giao cho nhiều agent. Không tạo file `test.go` hay `*_test.go` trong task này.
4. Không reset/revert thay đổi có sẵn, không sửa/xóa log. Không in credential.
5. Trước giờ Tống Kim, chỉ được đi Hậu Doanh -> Đại Doanh. Phải ở Hậu Doanh đủ 5 giây rồi mới di chuyển tới cổng. Đến Đại Doanh phải chờ; không được đi điểm tuyến đầu tiên, đi theo đội trưởng hoặc đuổi địch ra khỏi doanh trước giờ mở trận. Mặc định mở trận lúc 11:00, 21:00, 23:00.
6. Đọc `Agent.md`, `context.md` phần Tick/flows/state trước khi sửa luồng. State tiến độ quan trọng phải theo cơ chế lưu DB hiện có. Sửa Lua phải giữ backup và cập nhật `Lua.md`.

## 01. Đồng bộ PK/FightMode thiếu gói mini và làm mất dữ liệu khi NPC di chuyển

**Trạng thái:** đã sửa source. Chưa xác nhận tỷ lệ đánh người trong game sau sửa.

**Hiện tượng liên quan:** bot nhìn thấy người nhưng không nhận địch, đi xuyên qua nhau, đánh NPC được nhưng đánh người rất ít. Log Vegeta khoảng 21:05 có `enemy_pk=0`, `self_pk=-1`, `reject_relation` khoảng 13-14; đây là dấu hiệu cần kiểm tra đồng bộ quan hệ, chưa đủ để quy toàn bộ lỗi về CPU/FSM.

**Nguyên nhân trong code:** world chỉ nhận đầy đủ trạng thái player từ opcode 74, bỏ các gói mini 75/76/77 mà client dùng để đổi PK/FightMode. Đồng thời opcode 79 chỉ cập nhật một phần NPC lại xóa bằng chứng HP/FightMode đã có; opcode 80 bị suy diễn thành FightMode=true dù không phải gói mang cờ này.

**Đã sửa:**

- Thêm `ParsePlayerNormalSync` cho opcode 75/76/77, kích thước lần lượt 7/11/22 byte. Đọc NPC ID ở offset 1, cờ ở offset 6; PK dùng bit 0-2, FightMode dùng bit 3.
- World áp dụng cả gói player đầy đủ và ba gói mini. Thêm `OrganizationKnown` để gói mini không xóa thông tin tộc/bang/liên minh đã nhận trước đó.
- Opcode 79 giữ HP/vitals/FightMode không có trong gói; opcode 80 không tự bật FightMode. Khi NPC ID đổi danh tính, xóa bằng chứng FightMode của người cũ.

**Dẫn chứng client:**

- [kprotocol.h:946](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/include/protocol/kprotocol.h:946): các cấu trúc `PLAYER_NORMAL_SYNC_MINI/FIGHT/FULL`.
- [kprotocolmgr.cpp:2487](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/coregroup/protocol/kprotocolmgr.cpp:2487): `SyncPlayerMin` cập nhật PK/FightMode từ các gói mini.
- [kprotocolmgr.cpp:1984](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/coregroup/protocol/kprotocolmgr.cpp:1984): `SyncNpcMin` chỉ cập nhật những trường có trong gói.

**File sửa:** [player_sync.go:58](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/gsprotocol/player_sync.go:58), [tracker.go:384](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/gsworld/tracker.go:384). Marker `FIX_PLAYER_MINI_PK`, `FIX_CLIENT_NPC_DELTA`.

**Còn kiểm chứng:** thứ tự gói đầy đủ/mini sau chuyển GS, ID tái sử dụng, chuyển FightMode trong trận; sửa lại các comment cũ còn diễn giải opcode 80 như bằng chứng FightMode nếu còn sót.

## 02. Panic khi đánh nhiều lần không gây mất máu

**Trạng thái:** đã sửa source tại nhánh gây panic. Chưa chạy lại nhân vật trong game.

**Dẫn chứng log:** YusukeUrameshi, ID `fed2f03545e1`, có `FUTURE_COMBAT_CAST` với `panic:assignment to entry in nil map` lúc 20:11:51.486, 20:14:42.170 và 20:16:04.761. Mốc 20:14:42 trùng khoảng người dùng báo ít đánh.

**Nguyên nhân:** `notePhase6CastEffect` ghi vào `b.phase6Banned` sau chuỗi 5 lần đánh không mất máu, nhưng map có thể chưa được tạo. Nhánh `phase6BanTarget` xử lý NOTARGET có khởi tạo, song không đảm bảo đã chạy trước nhánh này.

**Đã sửa:** tạo `phase6Banned` nếu nil ngay trước phép gán ở nhánh no-effect. Giữ nguyên cơ chế đếm, điều kiện cần chứng cứ máu và thời hạn loại mục tiêu.

**File sửa:** [phase6_no_effect.go:75](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/phase6_no_effect.go:75), marker `FIX_NO_EFFECT_NIL_MAP`.

**Giới hạn kết luận:** đây là lỗi Go có căn cứ trực tiếp từ phép ghi map và panic. Không khẳng định nó giải thích mọi lần Yusuke ít đánh. Một bản sửa nil-map khác trong rotation đã có sẵn trước phiên, xem phần "Sửa có sẵn".

## 03. Lease di chuyển còn giữ làm chặn chiến đấu

**Trạng thái:** đã sửa source. Cần quan sát chuyển đi bộ -> dừng -> đánh -> đi tiếp trong game.

**Nguyên nhân:** sau khi đã dừng một chặng di chuyển, scheduler có thể vẫn giữ lease và `PendingOperation` tới nhịp sau. `movementTransactionBlockReason` coi tình trạng đó như giao dịch cần chờ hoàn tất, khiến combat tiếp tục bị chặn bởi chính luồng đi bộ.

**Đã sửa:** không trả lý do chặn giao dịch nếu owner thuộc nhóm movement mà combat được phép ngắt (`combat approach`, training repeat, `FOLLOW_LEADER`, `TK_MOVE`) và `phase6MovementHaltAllowed` cho phép. Dùng lại cơ chế halt/`Mover.Stop` hiện có; không viết lại buff, aura hoặc tự vệ.

**Dẫn chứng:** kiểm tra trực tiếp `movementTransactionBlockReason`, `phase6PursuitMovementOwner` và `phase6MovementHaltAllowed` của bot. Cách đánh khi tiếp cận nằm trong [knpcai.cpp:3661](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/coregroup/framework/knpcai.cpp:3661) và [kautoai.cpp:1045](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/coregroup/framework/kautoai.cpp:1045) của client cũ.

**File sửa:** [phase6_freshness.go:682](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/phase6_freshness.go:682), marker `FIX_PURSUIT_TRANSACTION`.

**Giới hạn kết luận:** đây là một cổng chặn trong code; chưa đo được bao nhiêu trường hợp thực tế bị nó chặn. Cần kiểm tra các giao dịch phù/xa phu/item/dialog vẫn giữ đúng quyền ưu tiên.

## 04. Danh sách ứng viên bị đầy trước khi tới lượt địch; ưu tiên người trong Tống Kim

**Trạng thái:** đã sửa source. Chưa đo hiệu năng với 300 bot.

**Nguyên nhân:** giới hạn ứng viên gần nhất được áp dụng trước một số bước loại mục tiêu. Xác chết, người không ở FightMode hoặc thực thể không thể đánh có thể chiếm chỗ trong tập hữu hạn, làm địch không lọt vào bước chọn mục tiêu. Trong Tống Kim, NPC gần cũng có thể lấn hết chỗ của người chơi.

**Đã sửa:**

- Bổ sung predicate `Accept` để loại trước khi đưa vào heap: chết, được bảo vệ, thiếu vitals, HP=0, đang bị ban; player phải có FightMode đã biết và đang bật.
- Với NPC và trong Tống Kim, yêu cầu camp đã biết và có quan hệ địch. Ngoài Tống Kim giữ người cùng camp để chính sách tự vệ phía sau có thể xét người vừa đánh mình.
- Thêm `PreferKind`/`PreferredKind`; trên bản đồ Tống Kim 1638 ưu tiên player kind=1. Cập nhật cả hai comparator và cả hai hàm truy vấn tương ứng.
- Giữ một lượt quét world và giới hạn ứng viên hiện có; callback không được gọi ngược vào World vì query đang giữ khóa đọc.

**Dẫn chứng:** thứ tự lọc/heap trong `NearbyEntities`, `NearbyEntitiesByKindPairInto` và nơi gọi `phase6TargetSelectionInput`; đây là vấn đề trong code chọn mục tiêu của bot, không phải kết luận từ số mạng.

**File sửa:** [tracker.go:159](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/gsworld/tracker.go:159), [phase6_shadow.go:1099](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/phase6_shadow.go:1099), marker `FIX_COMBAT_SCAN_CAP`.

**Còn kiểm chứng:** predicate mới chỉ lọc sơ bộ, chưa bao gồm mọi điều kiện quan hệ của `gscombat`; không được nói đã lọc hết mọi ứng viên không hợp lệ. Chưa profile, chưa so sánh cùng điều kiện 60/300 nhân vật và chưa xác định bản binary đang chạy ứng với commit nào.

## 05. Thiếu cờ trận đấu của client, lọc sai quan hệ tộc/bang trong trận

**Trạng thái:** đã sửa source. Chưa xác nhận combat giữa người chơi trong game.

**Nguyên nhân:** bot luôn loại người cùng tộc/bang/liên minh. Client cũ có nhánh riêng khi `INBATTLE`: chỉ áp bộ lọc tổ chức nếu NPC bật `FLITERTONG`. World bot chưa giữ đủ các cờ quyết định nhánh này.

**Đã sửa:**

- Nhận opcode 212 `KPLAYER_GAMESTATE`, lưu `gameState` và cung cấp `World.InBattle()` từ bit 0.
- Đọc `KNPC_SYNC.dwBitsSolt` ở offset 46 của opcode 78, lưu `Entity.SyncBits`.
- Nhận opcode 221 `KNPC_REUNION_SYNC` dài 15 byte để cập nhật protection và sync bits cho thực thể đã có full sync.
- Truyền `InBattle`/`FilterOrganization` vào quan hệ player. Dùng chung `playerOrganizationFriendly` ở cổng quan hệ thường và cổng forced-hostile; chỉ bỏ lọc tổ chức đúng trường hợp client bỏ lọc. Giữ cơ chế loại thành viên cùng đội.

**Dẫn chứng client:**

- [knpcrelation.cpp:392](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/coregroup/logic/knpcrelation.cpp:392) và [knpcrelation.cpp:410](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/coregroup/logic/knpcrelation.cpp:410): đọc `INBATTLE`, điều kiện áp lọc tổ chức.
- [kplayer.h:778](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/coregroup/include/kplayer.h:778): bit `emKPLAYER_GF_INBATTLE`; [knpc.h:112](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/coregroup/include/knpc.h:112): `emNPCSYNCFLAG_PKRELATION_FLITERTONG=2`.
- [kprotocol.h:160](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/include/protocol/kprotocol.h:160): `dwBitsSolt`; [kprotocol.h:172](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/include/protocol/kprotocol.h:172): reunion sync.
- [kprotocolmgr.cpp:3796](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/coregroup/protocol/kprotocolmgr.cpp:3796) và [kprotocolmgr.cpp:3910](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/coregroup/protocol/kprotocolmgr.cpp:3910): xử lý game state và reunion của client.

**File sửa:** [tracker.go:950](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/gsworld/tracker.go:950), [target_selection.go:61](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/gscombat/target_selection.go:61), [phase6_shadow.go](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/phase6_shadow.go), marker `FIX_CLIENT_BATTLE_RELATION`.

**Còn kiểm chứng:** vòng đời `gameState` qua chuyển map/reconnect và cập nhật reunion; rà comment cũ nói bộ lọc tổ chức luôn áp dụng. Không cần gọi GS để quyết định địch cho mỗi lần quét.

## 06. FOLLOW_LEADER bị factory đổi chính sách thành PARK trong sự kiện

**Trạng thái:** đã sửa source. Chưa xác nhận mọi bot đều bám đội trưởng.

**Dẫn chứng log:** Vegeta, ID `81614944910e`, khoảng 21:00-21:45 có 0 cast, 216 lần `combat_mounted`, follow idle, `legs_sent=0` dù `in_team=true`. Các trường này là dấu hiệu theo dõi, không tự chứng minh một nguyên nhân duy nhất.

**Nguyên nhân trong code:** adapter `FOLLOW_LEADER` đã khai báo `EventConflictAllow` để cho phép đi bộ trong sự kiện, nhưng factory `currentTask` ghi đè thành PARK vì task thuộc nhóm normal. Ngoại lệ lúc đó chỉ có mounted và auto-accept-team.

**Đã sửa:** thêm `TaskIDFollowLeader` vào ngoại lệ giữ nguyên chính sách allow. Guard giờ Tống Kim được thêm riêng ở mục 08 để không đi theo đội trưởng ra ngoài Đại Doanh sớm.

**Dẫn chứng:** mâu thuẫn trực tiếp giữa định nghĩa task/adapter follow và phép ghi đè ở `currentTask`; không cần suy từ Lua.

**File sửa:** [task_state.go:777](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/task_state.go:777), marker `FIX_EVENT_FOLLOW_POLICY`.

**Còn kiểm chứng:** mất quan sát vị trí đội trưởng, đường hồi sinh, bot đi lạc như TrishDemon; không gộp hết thành lỗi policy này.

## 07. Đã ở chiến trường nhưng TK_MOVE chờ binding/callback nên không ra Hậu Doanh

**Trạng thái:** đã sửa source; đi cùng guard giờ/rest ở mục 08. Chưa kiểm chứng qua cổng trong game.

**Nguyên nhân:** nhánh xử lý ra doanh nằm sau các cổng accepted/binding/wait-callback. Sau đổi GS hoặc reconnect, gói map có thể chứng minh bot đã ở chiến trường trước khi callback riêng của bot trở về, khiến nhánh di chuyển nội bộ không chạy được.

**Đã sửa:**

- Đăng ký `TK_MOVE` với `RequiredActivityNone` và `EventConflictAllow`, tương tự các task bootstrap đã có.
- Thêm `battlefieldMovementActive`: phải thật sự trên map 1638, giờ server nằm trong cửa sổ từ ReserveAt tới EndAt và không có callback đúng occurrence đã CLOSING/RELEASED.
- Reconcile và Step có nhánh cho phép di chuyển native trong bản đồ trước các gate binding/callback, vẫn đi qua đánh giá rest và giờ mở tuyến.

**Dẫn chứng:** thứ tự gate trong controller và vị trí nhánh `tongKimMoveEvaluation`/`tongKimMoveStep`. Đây là sửa điều phối phía bot; không dùng vị trí để tự ghi nhận đã báo danh hay đã nhận thưởng.

**File sửa:** [tongkim_controller.go:457](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/tongkim_controller.go:457), [tongkim_controller.go:1077](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/tongkim_controller.go:1077), [tongkim_movement.go](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/tongkim_movement.go), marker `FIX_TK_MAP_MOVEMENT_AUTHORITY`.

**Còn kiểm chứng:** reconnect sau khi đã vào map, callback đến muộn, callback đóng trận; không cho phép đi tuyến chỉ vì đã nhận map trước giờ.

## 08. Khóa giờ mở trận và bắt buộc nghỉ 5 giây ở Hậu Doanh

**Trạng thái:** đã sửa source theo yêu cầu mới của người dùng. Chưa xác nhận trong game.

**Căn cứ:** yêu cầu vận hành của người dùng, cộng lịch mặc định trong [activity-schedule.default.json](D:/Soucre/dev_kiemthe/src-bot/bot-platform/tools/loginprobe/activity-schedule.default.json): báo danh 10:50/20:50/22:50, thời gian báo danh hiện có là 10 phút, tương ứng bắt đầu 11:00/21:00/23:00. Không tự suy lịch từ giờ máy nếu thiếu đồng hồ server đáng tin cậy.

**Nguyên nhân/rủi ro trong đường cũ:** callback ACTIVE hoặc một task đã READY có thể mở đường trước kiểm tra giờ hiện tại; các đường follow/combat tiếp cận có thể hoạt động độc lập với guard ở TK_MOVE. Kiểm tra rest chỉ lúc reconcile chưa đủ bảo vệ lúc thực sự gửi lệnh sau hồi sinh.

**Đã sửa:**

- `phase()` chưa công nhận ACTIVE trước giờ bắt đầu. `nativeBattleClockReachedAt(now)` dùng cửa sổ lịch đã chọn và đồng hồ server; mốc mở trận bằng `ReserveAt + 10 phút`.
- Hàm kiểm tra giờ đọc thẳng selected/stored window, tránh vòng gọi đệ quy `phase -> nativeBattleClock -> occurrenceWindow -> roleBound -> phase`.
- Hậu Doanh vẫn được xử lý trước gate mở tuyến; chưa đủ 5 giây thì dừng mover và chờ phần thời gian còn lại.
- Kiểm tra lại rest và giờ trong `tongKimMoveStep` trước khi gửi cờ PK, tương tác chiến đấu, poll mover hay chọn điểm tuyến. Ngoài Hậu Doanh mà chưa mở trận thì dừng và chờ.
- Trước giờ mở trận không phát yêu cầu đổi PK camp trên bản đồ chiến trường.
- `battlefieldCampHoldReason` chặn khi chưa biết vị trí, còn ở Hậu Doanh hoặc chưa tới giờ. Cả Reconcile/Step của FOLLOW_LEADER và kế hoạch combat cast/approach/halt dùng guard này.

**File sửa:** [tongkim_controller.go:905](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/tongkim_controller.go:905), [tongkim_movement.go:523](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/tongkim_movement.go:523), [task_adapters.go:1017](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/task_adapters.go:1017), [phase6_rotation.go:361](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/phase6_rotation.go:361), marker `FIX_TK_START_CLOCK`.

**Còn kiểm chứng:** các đường movement/rally chung có thể đi ngoài TK_MOVE; vòng đời bộ đếm Hậu Doanh khi chết/reconnect; bộ đếm hiện có tính từ lần đầu bot quan sát mình trong doanh. `Mover.Stop` hiện là dừng bộ điều khiển local, chưa phải bằng chứng một gói đứng yên đã được server thực hiện. Không tuyên bố đã bao phủ mọi đường đi trước khi rà và test game.

## 09. Cổng info đóng quá sớm; thứ tự Du Long/cường hóa/phi phong bị đảo

**Trạng thái:** đã sửa source. Cần rà các nhánh kết thúc hợp lệ để không tạo chờ vô hạn. Chưa xác nhận Kitana/Zamasu đã hoàn tất info trong game.

**Dẫn chứng log đã trích:**

- Kitana, ID `3ec62f8435cd`: forge stalled lúc 19:45:59; phi phong `ALREADY_EQUIPPED` khoảng 19:46; Du Long xong 19:56:07 rồi progression chuyển complete ngay. Không thấy `FORGE_ENHANCE_OK` trong phiên log đã kiểm tra.
- Zamasu, ID `9682e2d3cf9e`: forge stalled 19:51:59; phi phong 19:52:47; Du Long xong 20:01:24 rồi complete ngay. Lần enhance thành công đầu tiên tìm được là 20:44:47.

**Nguyên nhân:** thứ tự wave cũ đặt forge/phi phong lần hai trước Du Long, trong khi cổng lò rèn yêu cầu Du Long -> kiểm hành trang. Timeout vẫn được đẩy tới complete; training coi personal work đã xong từ bậc Du Long. Ngoài ra đường scheduler gọi trực tiếp forge thiếu cổng hourly vốn có ở đường periodic.

**Đã sửa:**

1. Đổi thứ tự thành `mantle_first -> book -> formation -> craft_equip -> youlong -> forge -> mantle_second -> complete`.
2. Timeout chỉ mở thêm công việc, không được tự đẩy bước cuối sang complete. Trước complete phải đối soát lại phi phong đầu, sách, trận pháp; không còn việc đồ đang cần làm; forge đã settled nếu có controller; Du Long đã settled; hourly chain mở; lượt hỏi phi phong thứ hai hợp lệ và không còn nâng cấp phi phong có thể thực hiện. Vẫn dùng nhánh tắt capability hiện có khi áp dụng.
3. `progressionWavePersonalWorkSettled` và gate training yêu cầu đúng `complete`. Sau complete vẫn đối soát Du Long khi chuyển ngày.
4. Phi phong lượt hai phải chờ việc đồ, forge và hourly chain dù stage forge đã timeout. Cho phép mantle controller chạy sau complete để xử lý cơ hội nâng cấp về sau.
5. Cả Reconcile và Step của enhance/convert-crystals giữ cùng gate hourly như `tryStartForge` khi không có giao dịch forge đang chạy.
6. Chỉ ghi `last_inventory_check_at` khi inventory/equipment snapshot đã known và equipment fields đã đủ, tránh đánh dấu từ ảnh chụp thiếu sau chuyển GS của Du Long.
7. Vai chưa hoàn tất info và chưa được event sở hữu/reserve được phép hoàn tất lượt kiểm túi cần thiết dù gần lịch sự kiện, tránh vòng khóa: chưa xong info -> không nhận event -> lịch event chặn check túi -> không bao giờ xong info.

**Dẫn chứng quy tắc/code:** [Agent.md:76](D:/Soucre/dev_kiemthe/src-bot/Agent.md:76), [context.md:228](D:/Soucre/dev_kiemthe/src-bot/context.md:228), [bot.go:2945](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/bot.go:2945). Đây là luồng info riêng của bot, không phải cơ chế client cũ cần giả định tương đương.

**File sửa:**

- [progression_wave.go:130](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/progression_wave.go:130): thứ tự và bằng chứng complete.
- [training_controller.go:1267](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/training_controller.go:1267): chờ complete trước khi train.
- [mantle_auto.go:301](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/mantle_auto.go:301): chờ điều kiện cho phi phong lượt hai.
- [task_adapters.go:813](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/task_adapters.go:813): gate enhance/convert-crystals.
- [login_sequence.go:149](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/login_sequence.go:149): snapshot đủ dữ liệu trước mốc kiểm túi.
- [state_store.go:309](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/state_store.go:309): tránh lịch event tự khóa info.

Marker: `FIX_INFO_CHAIN_ORDER`, `FIX_INFO_COMPLETION_PROOF`, `FIX_INFO_INVENTORY_PROOF`, `FIX_INFO_EVENT_SELF_LOCK`.

**State:** dùng các writer/cột DB sẵn có cho mốc hourly/daily, không thêm schema hoặc config mới. Stage progression và registry sống qua TCP reconnect vẫn là cơ chế RAM đã có; chưa bổ sung persistence cho toàn bộ stage, không được mô tả là đã làm việc đó.

**Còn kiểm chứng:** sách/trận pháp đã sở hữu, capability bị tắt, controller không có, hết vật liệu hoặc lý do kết thúc hợp lệ, điều kiện mantle cuối không tự khóa. Riêng đồ 4% Zamasu có thay/transfer đúng hay không vẫn chưa kết luận, không tính là được xử lý xong bởi bản sửa cổng info.

## 10. Watchdog giữ request xin nguyên liệu quá hạn vô hạn

**Trạng thái:** đã sửa source. Cần theo dõi request mới/đối soát túi trong game.

**Dẫn chứng log:** UdaiTaxim, ID `35b853210770`, request `735a36785ebe718d841bb00d001ac5a8-1788786548-UdaiTaxim-12854`, `waiting_since=20:09:08.8219861`. Watchdog 420 giây lặp lúc 20:16:09, 20:23:09, ... 21:40:10, vẫn cùng request; lúc 21:40 đã chờ khoảng 5461 giây. Cuối log khoảng 21:46 vẫn pending.

**Nguyên nhân:** watchdog luôn giữ correlation/request ID và tạo observation fence mới. Trần chờ có trong reconcile không đủ, vì gate safe-zone/event sau đó có thể khôi phục wait cũ. Kết quả là request quá hạn cứ được giữ lại.

**Đã sửa:** `preserveCraftMaterialWatchdogCorrelation` không preserve nếu operation chỉ là chờ station hoặc `taskAdminReceiptExhausted` xác định đã quá trần 6 phút hiện có. Nhánh fallback scheduler được phép bỏ pending/fence quá hạn, nhả lease và đối soát lại. Request theo số lượng đích là idempotent; vòng tiếp theo kiểm tra số còn thiếu trong túi.

**Dẫn chứng code:** [task_adapters.go:36](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/task_adapters.go:36) định nghĩa `craftAdminReceiptGiveUp`; nhánh watchdog giữ correlation là cơ chế riêng của bot, không có tương đương cần tìm trên GS.

**File sửa:** [task_scheduler.go:2239](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/task_scheduler.go:2239), marker `FIX_MATERIAL_WATCHDOG_CAP`.

**Giới hạn kết luận:** đã xử lý một loại request kẹt có log cụ thể; chưa chứng minh đây là nguyên nhân của toàn bộ số bot thiếu báo danh.

## 11. Báo danh Tống Kim bị BUSY vì callback hộp thoại cũ

**Trạng thái:** bản sửa source gần nhất trước lúc người dùng yêu cầu dừng; chưa hoàn tất rà kỹ các đường tranh chấp dialog và chưa test game.

**Dẫn chứng log:** UdaiTaxim liên tục nhận REGISTER `BUSY`, reason `dialog_transaction_in_flight` tới 20:59:53.

**Nguyên nhân:** callback hộp thoại còn treo làm `NativeOperationBusy` của Lua Tống Kim trả BUSY. Retry REGISTER không tự hủy hộp thoại. Đây là reason riêng của script bot, nên đã đối chiếu đúng Lua phát reason sau khi tra cơ chế hủy của client.

**Đã sửa phía bot:**

- Chỉ đặt `staleSignupDialog` khi callback có đúng status BUSY và reason trên.
- Reconcile chỉ cho action `CLOSE_STALE_DIALOG` khi không bận phù báo danh và `phase7ReserveReady()` cho phép. Lấy lease action/dialog.
- Step kiểm tra lại cờ, item workflow và phù báo danh; gửi `gsitem.BuildSelectUI(-1, 0, 0, 0)` để hủy theo gói native đã có. Xóa cờ, chờ 500 ms rồi reconcile lại.
- Mỗi callback BUSY cho phép một lần hủy; reset occurrence xóa cờ. Không sửa logic Lua của dialog.

**Dẫn chứng:**

- [kplayer.cpp:3689](D:/Soucre/dev_kiemthe/src-bot/old_src/gameworld/coregroup/framework/kplayer.cpp:3689): `ProcessPlayerSelectFromUI`, chọn -1 đi theo đường hủy, gọi `Dialog:OnSelect(0)`.
- [onboard.go:2543](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/onboard.go:2543): bot đã dùng cùng gói hủy.
- [bot_tongkim.lua:191](D:/Soucre/dev_kiemthe/server/Gameserver/script/botai/bot_tongkim.lua:191): nơi trả `dialog_transaction_in_flight`; [dialog.lua:239](D:/Soucre/dev_kiemthe/server/Gameserver/script/lib/dialog.lua:239): xóa callback khi OnSelect, nSelect=0 không gọi lựa chọn thưởng/mua nào.

**File sửa:** [tongkim_controller.go:259](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/tongkim_controller.go:259), marker `FIX_TK_STALE_DIALOG`.

**Còn kiểm chứng:** tính nhất quán Reconcile/Step khi owner dialog thay đổi, cách scheduler nhả lease và nhận callback muộn; chưa kết luận toàn bộ 19 bot thiếu mỗi bên đều kẹt cùng lý do.

## 12. GS9: `tonumber` lỗi trong `AwardPendingReward`

**Trạng thái:** đã sửa đúng source Lua theo traceback, có backup. Chưa đóng gói, nạp lại Lua hoặc nhận thưởng để kiểm chứng.

**Dẫn chứng:** traceback người dùng cung cấp trỏ `bot_tongkim.lua:712`, `AwardPendingReward`. [extendaward.lua:103](D:/Soucre/dev_kiemthe/server/Gameserver/script/event/extendaward/extendaward.lua:103) định nghĩa `ExtendAward:DoCheck`; [extendaward.lua:140](D:/Soucre/dev_kiemthe/server/Gameserver/script/event/extendaward/extendaward.lua:140) trả nhiều giá trị: `nFreeCount, tbFunExecute, szExtendInfo, tbProductSet`.

**Nguyên nhân:** biểu thức `tonumber(SpecialEvent.ExtendAward:DoCheck(...))` để lời gọi trả nhiều giá trị ở vị trí đối số cuối. Giá trị thứ hai (bảng callback) bị truyền vào đối số cơ số của `tonumber`, gây lỗi. Đây là lỗi Lua đã được traceback xác định; không có phần client thay thế việc tính thưởng này.

**Đã sửa:** giữ hai dòng cũ dưới dạng comment, lấy kết quả đầu tiên vào local `nCheckedCells`, rồi mới `tonumber(nCheckedCells) or 0`. Không đổi công thức ô túi, điều kiện thưởng hay lời gọi phát thưởng.

**File sửa:** [bot_tongkim.lua:712](D:/Soucre/dev_kiemthe/server/Gameserver/script/botai/bot_tongkim.lua:712), marker `BOT_LUA_EDIT 2026-09-08`.

**Backup:** [bot_tongkim.lua.bak-20260908-reward](D:/Soucre/dev_kiemthe/server/Gameserver/script/botai/bot_tongkim.lua.bak-20260908-reward). File server ngoài Git; không được dựa vào `git diff` của bot để kết luận đã lưu đủ bản Lua.

**Nhật ký kèm:** [Lua.md](D:/Soucre/dev_kiemthe/src-bot/Lua.md), mục ngày 2026-09-08 về `AwardPendingReward`.

## Những sửa đổi đã có tại mốc Git đầu phiên, không phải sửa mới

1. **Đội trưởng đến điểm train là được đánh ngay:** [training_controller.go:2451](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/training_controller.go:2451), marker `FIX_LEADER_FIGHTS_ON_ARRIVAL 2026-09-08`, đã có ở `a5c0b6b`. Cần truy vết các gate khác và binary thực tế; chưa thể nói log cũ đã chạy bản này.
2. **Khóa fallback theo bậc ưu tiên skill:** [phase6_rotation.go:528](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/phase6_rotation.go:528), marker `FIX_ROTATION_TIER_SCOPE`, đã có ở HEAD. Thông tin đã đọc: Minh Giáo Chùy có chuỗi 198 (skill 50, priority 10) -> 199 (skill 30, priority 20) -> 202 (skill 90) hoặc 194 (skill 10). Chưa hoàn tất đối chiếu route/cấp/đòn thực tế, không ghi nhận đã sửa mới lỗi mix skill 50.
3. **Tống Kim retry cờ PK quá 5 lần khi còn thật sự ở chiến trường, sửa thiếu self snapshot** đã có trong [tongkim_movement.go](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/tongkim_movement.go). Các thay đổi mới lần này là binding/time/rest guard nêu ở mục 07-08.
4. **Khởi tạo map ghi rotation level/mount** trong `phase6RotationRecordCastLevel` đã có trong [phase6_rotation.go](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/phase6_rotation.go). Khác lỗi nil-map `phase6Banned` mới sửa ở mục 02.
5. Các thay đổi Bạch Hổ Đường/worldboss ở mốc đầu phiên không được tính vào 12 nhóm sửa này.

## Đối chiếu toàn bộ phản ánh và phần còn mở

| Phản ánh | Kết quả đến lúc tạm dừng / việc cần tiếp tục |
|---|---|
| Shinnok ít đánh 20:00-20:04 | Log đã trích: 12 cast, 6 craft, 2 enhance, 2 session exchange; có chờ/quarantine enhance. Chưa chốt chuỗi nguyên nhân đầy đủ. Mục 01-05 là sửa combat chung, không phải bằng chứng Shinnok đã hết lỗi. |
| Đội trưởng chờ team mới đánh ở điểm train | Có bản sửa arrival từ trước ở HEAD. Cần xem gate đang chặn và bản triển khai; chưa có sửa riêng mới trong phiên cho điều kiện arrival. |
| Team TiểuNgưNhi 20:06:20-20:06:30 không đánh NPC | Riêng TiểuNgưNhi có 0 cast trong 10 giây, `combat_mounted`, `training_combat_ready=true`; cả phút 20:06 có 10 cast. Chưa kiểm hết thành viên trong đúng 10 giây, chưa kết luận cho cả team. |
| Minh Giáo Chùy thiếu skill 50, thứ tự 50 -> 30 -> 10/90 | Có logic priority đã tồn tại. Cần đối chiếu bảng route, cấp và log skill thực tế trước khi sửa thêm. |
| Gothmog 20:09:40-20:10:35 ít đánh; reset bảng xếp hạng 20:11:34, về Long Tuyền 20:12:32 đứng | Khoảng rộng 20:09:40-20:12:40 đã đếm 61 cast, 9 repair, 2 session exchange. Số đếm rộng không giải thích đoạn đứng sau 20:12:32; chuỗi reset/ngự không/phù còn phải tra đúng thời điểm. |
| Kitana chưa cường hóa/phi phong đã đi train | Sửa nhóm 09. Chưa test completion và đường thoát hợp lệ trong game. |
| YusukeUrameshi ít đánh 20:14-20:15 | Khoảng 20:14-20:15:30 có 24 cast và panic 20:14:42. Đã sửa nhánh panic mục 02; chưa kết luận mọi lần ít đánh. |
| 300 bot PK không mượt như 60; có sửa PK trước đó không | Sửa các thiếu sót protocol/quan hệ, chặn movement và bộ lọc ứng viên mục 01/03/04/05. Chưa profile, chưa so runtime binary/commit của hai đợt; không kết luận CPU hay scheduler là nguyên nhân duy nhất. |
| Zamasu chưa xong info, đồ 4% chế được không thay | Sửa gate info mục 09. Có 4 craft 4% thành công; log skip `not_f8_orange_4_percent` không chứng minh đồ 4% bị bỏ. Vũ khí detail=1, particular=679, level=8 lúc 19:51:23 còn cần theo luồng equip/transfer. |
| MasterYoda và nhiều bot đứng ở thành/thôn | MasterYoda có 610 cast trên map 112 trong 20:30-20:50. Chưa xác định đúng cửa sổ đứng im người dùng quan sát, chưa sửa riêng. |
| Đang train tự về thành đứng rồi lại phù lên | Chưa chốt nguyên nhân từng lần; không gán cho forge/repair khi chưa nối đủ log và task. |
| Nhiều đội trưởng không ra Hậu Doanh dù có PT | Sửa mục 07 và 08. Cần kiểm thực tế qua cổng sau 5 giây. |
| Báo danh 136-136, thiếu mỗi bên 19; TiểuMễMễ/UdaiTaxim | UdaiTaxim có request vật liệu kẹt và dialog BUSY, đã sửa mục 10-11. Chưa phân loại đủ số bot thiếu; tên TiểuMễMễ đúng cách viết này chưa tìm thấy trong catalog đã đọc. |
| Trong Tống Kim vừa đi vừa phải quét, gặp địch phải dừng đánh rồi đi tiếp | Sửa các nhánh mục 01/03/04/05. Còn kiểm chuyển movement/combat, mounted và mục tiêu người; chưa xác nhận trong game. |
| DioBrando/TiểuNgưNhi tới phút 7 mới có ít mạng, có thể chỉ là vạ lây khi đánh NPC | Chưa hoàn tất phân tích 7 phút đầu. Tổng cast cả trận không chứng minh bot chủ động PK người ở đoạn này và không chứng minh nguồn kill. |
| Bot không theo đội trưởng, đi lạc; Vegeta/TrishDemon | Sửa policy mục 06 cùng guard mục 08; còn các đường mất leader/path/revive cần kiểm. |
| Đánh NPC được, không đánh người; cần học cơ chế client | Đã đối chiếu và sửa nhận player mini, game state và quan hệ client ở mục 01/05. Chưa kết luận tất cả trường hợp đều được giải thích bởi các thiếu sót đó. |
| Diên Khánh/AChâu đánh NPC xong đứng, AChâu đánh KhangMẫn 21:39:35 | Chưa truy vết đầy đủ đúng mốc 21:39:35 và đoạn sau NPC. Cần tách target người/NPC qua danh tính mục tiêu thực tế. |
| GS9 traceback `tonumber` | Đã sửa source Lua mục 12, chưa reload/kiểm thưởng trong game. |
| GC frame 118/178 ms và `KGC_MySqlDatabase::EncodeString(351)` | Chưa điều tra/chưa sửa. Log `FindMember`/`RoundEnd_GC` ở cạnh lỗi không đủ chứng minh gây ra lỗi encode; không sửa SQL hay server theo suy đoán. |
| Chưa giờ chỉ Hậu Doanh -> Đại Doanh, nghỉ 5 giây rồi qua cổng | Đã bổ sung source mục 08; phải kiểm mọi đường đi và xác nhận game trước khi đóng mục này. |

Các số cast đã trích cả phiên Tống Kim (chỉ để tránh đếm lại, **không dùng làm bằng chứng cho 7 phút đầu hoặc nguồn mạng hạ gục**): DioBrando 335 NPC / 241 người; TiểuNgưNhi 137 NPC / 177 người; AChâu 12 NPC / 93 người; Diên Khánh 10 NPC / 11 người; TrishDemon 58 cast vào người. Chưa nối từng cast với kill.

## Vị trí chứng cứ để tiếp tục mà không quét lại toàn bộ

- Source cũ: [old_src](D:/Soucre/dev_kiemthe/src-bot/old_src).
- Source bot: [bot-platform](D:/Soucre/dev_kiemthe/src-bot/bot-platform).
- Log bot gốc: [logs](D:/Soucre/dev_kiemthe/src-bot/build/bot-platform-diagnostic/logs). Dùng `rg --no-ignore` nếu tìm dưới thư mục build. Tên file rotate biểu thị giờ kết thúc, không phải giờ bắt đầu.
- Log từng nhân vật đã trích trong phiên: [bot-fix-20260908-95pv69e9](C:/Users/-ANONY~1/AppData/Local/Temp/bot-fix-20260908-95pv69e9). Có các file `<character_id>.log`, `roles.json`, `signup.json` và dữ liệu PT009. Đây là cache tạm; nếu bị xóa, tìm lại từ log gốc theo bảng ID và mốc giờ dưới đây.
- Trích đoạn/thống kê log trong nhật ký là kết quả đọc log trước lúc tạm dừng, không phải kết quả chạy bản source mới.

| Nhân vật | Character ID |
|---|---|
| Shinnok | `38279c620b0b` |
| TiểuNgưNhi | `fbddce991a31` |
| Gothmog | `d19ffcbab0c6` |
| YusukeUrameshi | `fed2f03545e1` |
| Kitana | `3ec62f8435cd` |
| Zamasu | `9682e2d3cf9e` |
| MasterYoda | `d1fd12e604df` |
| DioBrando | `78ed763c77e8` |
| Diên Khánh | `24bc8bdbfc9b` |
| AChâu | `2c72b5f06a0b` |
| KhangMẫn | `c036947bb7d9` |
| Vegeta | `81614944910e` |
| TrishDemon | `2c9a4908b69b` |
| UdaiTaxim | `35b853210770` |

| Hậu tố nhận diện file rotate | Khoảng giờ log 2026-09-07 đã xác định |
|---|---|
| `200209.786-003` | 19:54:59-20:02:09 |
| `200837.897-004` | 20:02:09-20:08:37 |
| `201356.752-005` | 20:08:37-20:13:56 |
| `201849.358-006` | 20:13:56-20:18:49 |
| `210056.761-014` | 20:51:29-21:00:56 |
| `210716.318-015` | 21:00:56-21:07:16 |
| `213919.204-020` | 21:32:42-21:39:19 |
| `214559.935-021` | 21:39:19-21:45:59 |
| `bots.log` | 21:45:59-21:47:03 |

## Điểm tiếp tục sau khi người dùng cho tiếp tục

1. Rà bản sửa gần nhất mục 11: Reconcile/Step/lease hủy dialog cũ; chỉ sửa nếu có căn cứ, cập nhật ngay mục 11.
2. Rà riêng các nhánh kết thúc info mục 09 để tránh chờ vô hạn khi đã sở hữu sách/trận pháp, capability tắt hoặc thiếu controller; cập nhật ngay sau sửa.
3. Rà riêng các đường có thể rời Đại Doanh trước giờ mục 08, gồm movement/rally chung và bộ đếm Hậu Doanh; cập nhật ngay sau sửa.
4. Sau đó lần lượt theo bảng phản ánh còn mở, ưu tiên Minh Giáo Chùy, đúng 10 giây team TiểuNgưNhi, equip 4% Zamasu, Gothmog/idle thành, báo danh thiếu, mục tiêu người trong 7 phút đầu và AChâu 21:39:35. Mỗi lần chỉ chọn một vấn đề.
5. Lỗi GC chỉ điều tra khi tới mục đó, theo đúng nguyên tắc client trước và phải có chứng cứ cụ thể trước sửa server.

## Mẫu cập nhật bắt buộc cho mỗi lỗi tiếp theo

- Ngày và mã mục; nhân vật/khung giờ phản ánh.
- Trạng thái: mới nghi ngờ / đã xác định nguyên nhân / đã sửa source / đã kiểm chứng game.
- Dẫn chứng cụ thể: file client + hàm/dòng, log + thời điểm + character ID, hoặc quy tắc vận hành được người dùng chốt.
- Nguyên nhân, thay đổi, đường dẫn file/hàm và marker.
- Kiểm tra đã thực hiện; kiểm tra chưa thực hiện và lý do.
- Phần còn mở; cập nhật dòng tương ứng trong bảng phản ánh. Không chỉ thêm "đã fix" mà thiếu phạm vi và chứng cứ.

## Cập nhật tiếp tục 2026-09-08

### 13. Đối soát lại chủ hộp thoại ngay trước khi hủy (bổ sung mục 11)

- **Đã sửa source, chưa test game.** Reconcile và Step hủy thoại Tống Kim dùng chung `phase7ReserveReadyFor`, chỉ bỏ qua lease do chính task REGISTER giữ. Các gate item workflow, Du Long, checkpoint, planner, tiến độ info và team mutation vẫn được kiểm lại tại biên gửi gói.
- **Lý do/dẫn chứng:** [bot.go:1835](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/bot.go:1835) có đầy đủ gate; Step cũ chỉ kiểm item workflow/phù. [task_scheduler.go:723](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/task_scheduler.go:723) lấy lease trước khi gọi Step, nên gọi nguyên `phase7ReserveReady()` trong Step sẽ tự chặn bởi lease vừa lấy. Helper mới giữ nguyên hành vi các caller cũ và cho Step đối soát đủ mà không tự khóa.
- **File sửa:** [bot.go](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/bot.go), [tongkim_controller.go](D:/Soucre/dev_kiemthe/src-bot/bot-platform/bot-runtime/botbehavior/tongkim_controller.go); marker `FIX_TK_DIALOG_OWNER 2026-09-08`.
- Đã kiểm đường release lease: scheduler nhả toàn bộ sau kết quả cooldown/waiting external; không giữ lease dialog sang lần REGISTER kế tiếp. Đã `gofmt`, kiểm diff whitespace; không build/test/reload.
- **Điểm tiếp tục:** rà các nhánh kết thúc info mục 09; mục 11 vẫn chờ xác nhận báo danh thực tế.
