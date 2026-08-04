# Luồng tộc

Bốn việc: lập tộc, mời thành viên, chuyển chính thức, bổ nhiệm tộc phó.

## 1. Vai trò trong một tộc

Lấy từ `data.txt`:

| Cột | Ý nghĩa |
|---|---|
| `Gia Tộc` | tên tộc — **chính là tên sẽ đặt trên server** |
| `Tộc trưởng` | tên nhân vật làm tộc trưởng, kèm chức vụ **bang** trong ngoặc |
| `Tộc phó` (mới) | tên nhân vật sẽ được bổ nhiệm tộc phó |

Tộc trưởng là **key**: chỉ nó tạo PT, gửi `CreateKin`, gửi `Member2Regular` và `SetAssistant`. Mọi nhân vật khác cùng `Gia Tộc` là thành viên.

## 2. Máy trạng thái lập tộc

```text
WAIT_SELF_STATE      chờ biết KinID/level/camp/PlayerID của chính mình
  |  đã có tộc đúng tên -> POST_CREATE
  |  đã có tộc khác tên -> BLOCKED_CONFIG_DRIFT
  v
SELECT_PARTY         chọn đúng N-1 thành viên cùng tộc đang online, đủ điều kiện
  v                  (sort theo STT, đóng băng vào FoundingIntent)
BUILD_PARTY          gửi Create (msg 2), rồi Invite theo tên cho từng người
  v                  postcondition: SELF_INFO có đúng N người, đúng tên, mình là trưởng
TRAVEL               tộc trưởng đi Dương Châu; thành viên tự dùng Càn Khôn Phù bám theo
  v                  postcondition: mọi người map 26 và cách NPC 2606 <= 600 MPS
ENSURE_CASH          xin cấp bạc tới mốc 500.000 nếu thiếu
  v                  postcondition: s2c_syncmoney báo Cash >= 500000
CREATE               {"KinCmd","CreateKin", kinName, camp}
  v                  postcondition: KINSTATE có KinID != 0 và BASEINFO có đúng tên tộc
POST_CREATE          (mục 4, 5, 6)
```

### 2.1. Chọn đội hình

- Key cố định là `Tộc trưởng`.
- Ứng viên: nhân vật khác cùng `Gia Tộc`, đang online, cấp ≥ 50, có phe, chưa có tộc, không bị workflow khác giữ.
- Sắp theo `STT` tăng dần, lấy đúng `KinFoundingPartySize - 1` người.
- Đóng băng bốn vai trong `FoundingIntent`. Không đổi người giữa chừng; hết hạn thì teardown rồi chọn lại.

`KinFoundingPartySize` mặc định **4**. Server chỉ đòi ≥ 3 (xem [01 §2.1](01-kiem-chung.md)), nên giá trị hợp lệ là 3..6; khởi động fail nếu ngoài khoảng đó.

**Không** dùng nhóm 6 người của cột `Nhóm`: đó là metadata của tính năng đi theo cũ, không liên quan tới tộc.

### 2.2. Di chuyển

Chỉ **key** phải tự đi:

```text
PLAN -> MOVE_TO_DRIVER -> OPEN_DRIVER(106) -> WAIT_DIALOG
     -> SELECT "Dương Châu Phủ" -> WAIT_MAP_26 -> MOVE_TO_SLOT -> READY
```

- NPC Xa Phu: chọn thực thể **sống** gần nhất có template 2597 trong tầm nhìn, không hard-code dwID.
- Chọn mục theo **chữ** đã chuẩn hoá dấu/khoảng trắng, không theo chỉ số: server chèn thêm "Xa Phu chinh chiến" khi đang có chiến trường.
- Xác nhận duy nhất: `world.MapTemplateID() == 26`.
- Mỗi bot đứng vào một chỗ riêng quanh NPC (bán kính 96–160 MPS theo `STT`) để không chồng hình.

Thành viên **không** cần luồng riêng: họ đang cùng PT với key, và phần `Follower` sẵn có sẽ tự xin Càn Khôn Phù rồi dịch chuyển tới đội trưởng khi thấy đội trưởng đổi map, sau đó bám theo tới đúng đội hình quanh NPC. Organization chỉ giữ quyền di chuyển của **key**.

### 2.3. Bạc

`CREATE_KIN_MONEY = 500000` (`$GS\script\kin\kindef.lua:33`). Bot xin qua kênh `grants.tsv` dạng `CASH` với **mốc tuyệt đối**, không phải số cộng thêm:

```text
v2  <requestID>  <roleName>  CASH  500000  <issuedAtUnix>
```

Lua tính `delta = max(0, target - pPlayer.nCashMoney)` rồi `Earn(delta)`. Nếu bot đã đủ tiền thì delta = 0 và yêu cầu vẫn được đánh dấu xong.

Postcondition là gói `s2c_syncmoney`, không phải `grants_done.tsv`.

## 3. Tạo tộc

```lua
{"KinCmd", "CreateKin", kinName, camp}
```

`camp` là phe **quan sát được từ server** của chính bot (1..3). Không lấy từ cột `Phe` trong `data.txt` và không hard-code: cột đó là ý định, còn server mới biết sự thật.

Luồng phía server là **bất đồng bộ**: GS kiểm điều kiện → nhờ GC duyệt tên → GC trả về → GS mới trừ tiền, tạo tộc và giải tán PT. Không gửi lại chỉ vì chưa thấy phản hồi ngay; timeout mặc định 45 giây, và trước mỗi lần thử lại phải xin `KINSTATE` để chắc chắn tộc chưa tồn tại.

Thất bại đi bằng `Dialog:Say` (gói 103) hoặc `pPlayer.Msg`, không có mã lỗi riêng. Bot ghi nguyên văn dòng thoại vào log (`ORG_KIN_CREATE_REJECTED`).

## 4. Mời thành viên

Điều kiện phía tộc trưởng/tộc phó: tộc chưa đầy 40 (`nRegular + nSigned < MEMBER_LIMITED`), target online, cấp ≥ 10, có phe, chưa có tộc, và đã rời tộc cũ hơn 3 giờ.

```text
Tộc trưởng                                     Thành viên
-----------                                    ----------
{"KinCmd","InviteAdd", targetPlayerID}
                    -- s2c_scriptcall 204 -->
                       Kin:InviteAdd_C2(kinID, inviterMemberID, kinName, inviterName)
                                               kiểm: kinName khớp cấu hình?
                                                     inviter là tộc trưởng/phó cấu hình?
                                                     mình chưa có tộc?
                                               <= 5 phút?
                    <-- c2s_scriptcall ---
                       {"KinCmd","InviteAddReply", kinID, inviterMemberID, 1}
```

- `targetPlayerID` là **PlayerID thật**, chỉ lấy được khi bot mục tiêu đã đăng nhập và đăng ký PlayerID với coordinator. Vì vậy điều kiện "khi nó online" là bắt buộc chứ không phải tuỳ chọn.
- Mỗi lượt mời tối đa một người, giãn cách `KinInviteInterval` (mặc định 3 giây), tối đa 3 lần cho một target trong TTL 5 phút.
- Postcondition là `BASEINFO` của tộc có thêm bản ghi mang đúng `nPlayerId`.
- Tộc đầy: dừng mời, ghi `ORG_KIN_FULL` **một lần**, không lặp.

Tự chấp nhận **chỉ khi** cả bốn điều kiện khớp. Lời mời lạ bị bỏ qua im lặng và ghi log.

## 5. Chuyển thành viên ký danh lên chính thức

Bốn người sáng lập vào tộc ở figure 3 ngay từ `CreateKin`. Người được mời sau luôn vào ở figure **4** (đã kiểm `CanJoinKinImmediately` luôn trả 0 cho bot).

```text
quét TOÀN BỘ roster trong BASEINFO, không chỉ nhân vật trong catalog:
  figure 3      -> bỏ qua
  figure 1 / 2  -> bỏ qua
  figure 5      -> BLOCKED_MEMBER_DRIFT, không tự hạ ai
  figure 4      -> {"KinCmd","Member2Regular", kinID, memberID}
sau mỗi lô: xin lại BASEINFO với dataVer = -1
```

`memberID` là `nMemberId` trong `BASEINFO`, **không** phải PlayerID.

Bắt buộc xin lại với `-1` vì `Member2Regular_GS2` không tăng `KinDataVer`. Callback `Kin:Member2Regular_C2` chỉ dùng để đánh thức FSM.

Giãn cách giữa hai lệnh: `KinPromoteInterval` (mặc định 1 giây) — 40 thành viên là 40 lệnh, dồn một nhịp là vô ích.

## 6. Bổ nhiệm tộc phó

Thứ tự là **bất biến**: target phải ở figure 3 trước, vì `SetAssistant_GS1` bắt buộc `GetFigure() == FIGURE_REGULAR`.

```text
đọc BASEINFO đầy đủ
  desired (theo cột Tộc phó) đang figure 2  -> XONG
  roster có figure 2 khác desired           -> BLOCKED_OFFICE_DRIFT (mặc định không thay người)
  desired chưa có trong roster              -> chờ, không gửi gì
  desired đang figure 4                     -> chờ Member2Regular xong
  desired đang figure 3                     -> {"KinCmd","SetAssistant", memberID}
xin lại BASEINFO với dataVer = -1
XONG khi desired có figure 2
```

- Chỉ **tộc trưởng** gửi được.
- Không tự bổ nhiệm chính mình (server chặn, bot cũng chặn trước).
- Cooldown thật là **1 giờ** (`CHANGE_ASSISTANT_TIME`); lần đầu không có cooldown. FSM nhớ mốc gửi gần nhất và không thử lại sớm hơn.
- Đổi người sẽ tự hạ tộc phó cũ về figure 3. Vì vậy mặc định **fail closed**: thấy tộc phó khác cấu hình thì dừng, không âm thầm cướp chức. Bật `OrganizationReplaceOffice=true` mới cho phép thay.

## 7. Trạng thái kết thúc

```text
DONE khi:  KinID != 0
       AND tên tộc khớp cấu hình
       AND không còn thành viên nào ở figure 4
       AND tộc phó cấu hình đang ở figure 2
       AND số thành viên = min(số nhân vật cấu hình, 40)
```

Đạt `DONE` thì coordinator ngừng mọi hành động cho tộc đó và chỉ còn quan sát; đăng nhập lại cũng đọc postcondition trước, không gửi lặp.

## 8. Hảo hữu giữa thành viên cùng tộc

Yêu cầu bổ sung sau lần chạy thật đầu: mọi thành viên trong cùng một tộc phải tự kết bạn (hảo hữu) với nhau. Server **không** đòi điều kiện này để lập/mời tộc — kiểm tra độ thân mật (`GetFriendFavor`) đã bị comment từ lâu (xem [01 §2.3](01-kiem-chung.md#23-mời-vào-tộc-kinlogic_gslua164)) — đây là chính sách nghiệp vụ riêng của bot.

### 8.1. RPC dùng lại nguyên xi

Không có protocol mới nào phải dựng: kết bạn đi qua đúng cơ chế `scriptcall` đã dùng cho `KinCmd`/`TongCmd`, chỉ đổi tên lệnh.

```lua
{"RelationCmd", "AddRelation_C2S", targetName, 0}
```

`0` là `Player.emKPLAYERRELATION_TYPE_TMPFRIEND` (`$GS\script\player\define.lua:56`) — quan hệ **một chiều**: "A thêm B làm hảo hữu". Dispatch qua `c2s:RelationCmd` (`$GS\script\misc\c2scall.lua:330`) → `Relation.tbc2sFun["AddRelation_C2S"]` → `Relation:AddRelation_C2S` (`$GS\script\relation\relation_gs.lua:87`).

Không có bước mời/chấp nhận: mỗi phía tự gửi lệnh này nhắm vào phía kia. Khi **cả hai chiều** đã tồn tại, server tự nâng quan hệ lên `emKPLAYERRELATION_TYPE_BIDFRIEND` (hai chiều) — xác nhận qua thông báo `pAppPlayer.Msg("Bạn và [%s] trở thành hảo hữu.")` mà `relation_gs.lua:189` gửi cho phía vừa gửi lệnh, và qua điều kiện `AddFriendFavor` chỉ chạy được khi đã là `BIDFRIEND` (`relation_gs.lua:170`).

Server từ chối lặng lẽ (không có mã lỗi cấu trúc) nếu: target không online (`emKEPLAYER_NOTONLINE`), hai bên đã có quan hệ khác — sổ đen, cừu sát (`emKEHAVE_RELATION`), hoặc tự kết bạn với chính mình. Bot không cố đoán trước các điều kiện này; chỉ lọc target phải **online** (đọc qua coordinator, không qua gói riêng) trước khi gửi, vì đó là điều kiện duy nhất bot có sẵn dữ liệu để biết trước.

### 8.2. Máy trạng thái

Không phải FSM tuần tự như lập tộc — đây là một tập hợp cặp `(role, target)` cần thử, áp dụng cho **mọi thành viên**, không riêng tộc trưởng:

```text
với mỗi role đã có Kin.KinID != 0 (chính họ đã thật sự vào tộc):
  với mỗi target khác trong cùng Gia Tộc (theo data.txt), chưa từng thử:
    target đang online (coordinator biết) -> gửi {"RelationCmd","AddRelation_C2S", target, 0}, đánh dấu đã thử
    target chưa rõ đang online             -> để dành, thử lại nhịp sau, CHƯA đánh dấu
  hết danh sách và không còn ai để dành lại -> đánh dấu tộc này XONG cho role đó, không quét nữa
```

Giãn cách giữa hai lần gửi của **cùng một nhân vật**: `FriendshipInterval` (mặc định 3 giây) — một tộc 40 người thì một người phải gửi tới 39 lệnh, dồn vào một nhịp là vô ích và dễ bị server ghi nhận là spam.

### 8.3. Chỉ thử một lần

Đúng yêu cầu "đã tồn tại rồi thì không gọi lại": mỗi cặp `(role, target)` chỉ được gửi **đúng một lần trong vòng đời tiến trình**, bất kể server có chấp nhận hay không — không có gói đồng bộ nào xác nhận thành/bại nên bot không xác minh lại, chỉ nhớ "đã thử". Khởi động lại tiến trình thì thử lại từ đầu; đây là đánh đổi có chủ ý để không phải dựng thêm một parser `s2c_playerrelation` chỉ để xác nhận một thao tác không quay lại được và không tốn tiền/chức vụ như tạo tộc.

### 8.4. Cấu hình

| Biến | Mặc định | Ý nghĩa |
|---|---|---|
| `BOT_ORG_FRIENDSHIP` | `true` | Bật/tắt toàn bộ bước kết bạn |

`FriendshipInterval` (3 giây) là hằng số compile-time trong `organization.DefaultConfig`, không cần chỉnh qua môi trường.

### 8.5. Log

| Sự kiện | Khi nào |
|---|---|
| `ORG_FRIEND_ADD_SENT` | Mỗi lệnh `AddRelation_C2S` gửi đi, kèm `from`/`to` |
| `ORG_FRIEND_ADD_BUILD_FAIL` | Dựng gói thất bại (tên rỗng) — không nên xảy ra vì tên lấy từ catalog đã kiểm |
