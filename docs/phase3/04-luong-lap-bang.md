# Luồng bang hội

Ba việc: lập bang, mời tộc, bổ nhiệm chức vụ.

## 1. Vai trò trong một bang

Chức vụ bang được ghi trong ngoặc ở cột `Tộc trưởng` của `data.txt`:

| Nhãn trong data | Enum Go | **Server figure** |
|---|---|---:|
| `Bang chủ` | `TongOfficeMaster` | **1** |
| `Phó bang chủ` | `TongOfficeViceMaster` | **2** |
| `Trưởng lão` | `TongOfficeElder` | **0** |

> Enum Go là `None=0, Elder=1, ViceMaster=2, Master=3`. **Không** ép kiểu sang server figure — numbering khác nhau, ép trực tiếp biến Trưởng lão thành Bang chủ. Luôn đi qua hàm ánh xạ tường minh.

Server quản chức vụ bang theo **tộc**, không theo từng người. `btTongFigure` nằm trên bản ghi tộc trong `ALL_KIN_INFO`.

## 2. Máy trạng thái lập bang

```text
WAIT_KINS            chờ tộc của key và ít nhất 2 tộc khác cùng bang đã tồn tại
  |  đã có bang đúng tên -> POST_CREATE
  |  đã có bang khác tên -> BLOCKED_CONFIG_DRIFT
  v
SELECT_PARTY         chọn đúng 2 tộc trưởng khác, online, tộc đã tạo, chưa có bang
  v
BUILD_PARTY          key gửi Create + Invite theo tên
  v                  postcondition: SELF_INFO đúng 3 người, đúng tên, key là đội trưởng
TRAVEL               key đi Dương Châu; hai tộc trưởng dùng Càn Khôn Phù bám theo
  v
ENSURE_CASH          xin cấp bạc tới mốc 3.000.000
  v
CREATE               {"TongCmd","CreateTong", tongName, camp}
  v                  postcondition: KINSTATE có TongID != 0 và Tong BASEINFO đúng tên
POST_CREATE          mời tộc thứ tư -> reconcile chức vụ
```

Key là nhân vật có nhãn `Bang chủ`; nó **phải** đồng thời là tộc trưởng của tộc mình (server kiểm `cSelfKin.GetCaptain() == nSelfMemberId`).

`TongFoundingPartySize` mặc định **3** = 1 bang chủ + 2 tộc trưởng. Server đòi ≥ 3 người và mọi người phải là tộc trưởng.

Tộc thứ tư **không** tham gia PT: `MAX_KIN_NUM = 4` nhưng nghi thức lập bang chỉ cần 3 tộc, và thêm người vào PT chỉ tăng khả năng hỏng. Nó được mời sau khi bang đã tồn tại.

## 3. Mời tộc vào bang

Điều kiện phía bang chủ: có `POW_RECRUIT`, target là **tộc trưởng hoặc tộc phó** (`Kin:HaveFigure(kin, member, 2)`), tộc của target chưa có bang, bang chưa đủ 4 tộc.

```text
Bang chủ                                       Tộc trưởng tộc thứ tư
--------                                       ---------------------
{"TongCmd","InviteAdd", targetPlayerID}
                    -- s2c_scriptcall 204 -->
                       Tong:InviteAdd_C2(inviterPlayerID, tongName, inviterName)
                                               kiểm: tongName khớp cấu hình?
                                                     inviter là bang chủ cấu hình?
                                                     tộc mình chưa có bang?
                                                     mình là tộc trưởng?
                    <-- c2s_scriptcall ---
                       {"TongCmd","InviteAddReply", inviterPlayerID, 1}
```

> Chú ý: tham số của `InviteAddReply` bên **bang** là **PlayerID của người mời**, khác hẳn bên **tộc** (dùng Kin MemberID). Hai hàm dựng tách riêng, kiểu tham số khác nhau.

Postcondition là `ALL_KIN_INFO` xin đầy đủ có `btKinCount == 4` và chứa `dwKinId` của tộc vừa mời.

Đủ 4 tộc thì dừng mọi hoạt động tuyển ngay, không thử thêm.

## 4. Bổ nhiệm chức vụ

Khi tạo bang, tộc đầu tiên tự nhận figure 1; các tộc còn lại — kể cả tộc được mời sau — tự nhận figure 0 (`$GS\script\tong\tonglogic.lua`). Vì catalog là 1 Bang chủ + 1 Phó bang chủ + 2 Trưởng lão, **chỉ cần đúng một RPC**:

```lua
{"TongCmd", "ApointAssistant", 2, viceKinID, viceCaptainMemberID}
```

`viceCaptainMemberID` là `nMemberId` của **tộc trưởng tộc đó**, đọc từ `ALL_KIN_INFO` (bản ghi có `byFigure == 1` trong tộc đó). Không phải PlayerID, không lấy từ catalog.

"Tự set trưởng lão" được thực hiện bằng **xác minh**, không bằng RPC: figure 0 là mặc định khi vào bang, và server không có lệnh hạ an toàn về slot chung 0.

```text
RECONCILE
  xin ALL_KIN_INFO đầy đủ (btKinCount = 0)
  master kin  figure != 1   -> BLOCKED_OFFICE_DRIFT
  elder kin   chưa vào bang -> chờ
  elder kin   figure == 0   -> đạt
  elder kin   figure 3..15  -> BLOCKED_OFFICE_DRIFT (không có lệnh hạ an toàn)
  vice kin    chưa vào bang -> chờ, KHÔNG gửi appointment
  vice kin    figure == 2   -> đạt
  vice kin    figure == 0   -> gửi ApointAssistant(2, ...)
  vice kin    figure 3..15  -> BLOCKED_OFFICE_DRIFT
  xin lại ALL_KIN_INFO
DONE khi master=1, vice=2, hai elder=0
```

### 4.1. Ràng buộc bot phải tự áp

Server **không** kiểm hai điều sau (xem [01 §2.6](01-kiem-chung.md)):

1. `targetKin` có thuộc đúng bang của người gọi không — `Tong:HaveFigure(..., 0)` thoát sớm, và GC còn typo biến `nTong`.
2. `nAssistantId` có nằm trong khoảng hợp lệ không.

Vì vậy trước khi gửi, bot bắt buộc:

- `viceKinID` phải **xuất hiện trong `ALL_KIN_INFO` vừa xin đầy đủ của chính bang mình**;
- `viceCaptainMemberID` phải là bản ghi `byFigure == 1` **trong chính tộc đó**;
- `assistantID` hard-code 2 ngay trong hàm dựng, không đi qua cấu hình.

Target **không** cần online: appointment thao tác trên dữ liệu tộc, không cần người có mặt.

### 4.2. Đổi người

Gọi slot 2 khi đang có tộc khác giữ sẽ tự hạ tộc đó về figure 0. Mặc định bot **không** làm: thấy phó bang chủ khác cấu hình thì `BLOCKED_OFFICE_DRIFT`. Bật `OrganizationReplaceOffice=true` mới cho phép.

## 5. Trạng thái kết thúc

```text
DONE khi:  TongID != 0
       AND tên bang khớp cấu hình
       AND ALL_KIN_INFO đầy đủ có đúng 4 tộc cấu hình
       AND master kin figure 1, vice kin figure 2, hai elder kin figure 0
```
