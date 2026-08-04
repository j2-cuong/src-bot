# Hàng rào phía server phải vượt trước khi bật

Bốn hàng rào dưới đây nằm **ngoài** code bot. Bot đã xử lý đúng từng cái (dừng và ghi log thay vì lặp vô hạn), nhưng nếu không giải quyết thì luồng lập tộc không bao giờ tới đích.

## 1. Cấp 50 — chặn cứng việc lập tộc

`$GS\script\kin\kinnpc.lua:29` và `:53`:

```lua
if ... or me.nLevel < 50 then  Dialog:Say("Tổ đội 3 người trên cấp 50 mới lập được gia tộc")  end
if cPlayer.nLevel < 50 then    Dialog:Say("Cấp dưới 50, không thể lập gia tộc!")             end
```

**Cả bốn người** trong PT nghi thức phải từ cấp 50. Nhân vật mới tạo là cấp 1.

Bot đọc cấp từ `KNPC_SYNC` của chính mình và **không** đưa người dưới cấp 50 vào đội hình; nếu không đủ 3 ứng viên hợp lệ thì tộc dừng ở `WAIT_PARTY` và ghi `ORG_KIN_WAIT reason=level`.

Lập **bang** không kiểm cấp, chỉ cần là tộc trưởng.

Mời vào tộc chỉ cần cấp 10.

**Phải làm**: nâng cấp nhân vật cho ít nhất tộc trưởng + 3 thành viên của mỗi tộc trước khi bật, hoặc hạ mốc 50 trong `kinnpc.lua`.

## 2. Phe (camp) — chặn cứng cả lập tộc lẫn tham số RPC

```lua
if me.GetCamp() == 0 then Dialog:Say("Người mới chơi, không thể lập gia tộc!") end
```

Và `Kin:CreateKin` từ chối `nCamp < 1 or nCamp > 3`.

Nhân vật chưa chọn phe có camp = 0. Cột `Phe` trong `data.txt` chỉ là ý định, server không biết tới nó.

Bot đọc camp thật từ `KNPC_SYNC` (4 bit cao của DWORD tại offset 14) và dừng ở `ORG_KIN_WAIT reason=camp` khi camp = 0. Nó **không** đoán, **không** hard-code, và **không** tự đi chọn phe — đó là thao tác một chiều, không thuộc phạm vi phase này.

**Phải làm**: cho mỗi nhân vật tham gia lập tộc chọn phe trước.

## 3. Bạc — cần kênh cấp

| Việc | Hằng số | Nguồn |
|---|---:|---|
| Lập tộc | 500.000 | `$GS\script\kin\kindef.lua:33` |
| Lập bang | 3.000.000 | `$GS\script\tong\tongdef.lua:16` |

Gamecenter đang để giá trị khác (200.000 và 1.000.000) nhưng **tiền bị trừ ở Gameserver**, nên con số phải dùng là của Gameserver. Nên đồng bộ hai bên trước khi rollout để tránh hành vi khác nhau giữa các nhánh.

Bot xin bạc qua `grants.tsv` dạng `CASH` với mốc tuyệt đối; script `bot_item_grant.lua` chỉ chấp nhận hai mốc **500000** và **3000000**, hard cap 3.000.000.

**Phải làm**: cập nhật `$GS\script\botai\bot_item_grant.lua` từ bản mới trong `build/bot-platform/Sever/Gameserver/script/botai/`. Bản cũ chỉ hiểu dòng `v1` và sẽ bỏ qua mọi yêu cầu `CASH`.

## 4. Cap 40 thành viên đấu với catalog 42

`$GS\script\kin\kindef.lua:79` và bản Gamecenter cùng đường dẫn:

```lua
MEMBER_LIMITED = 40;
```

Kiểm tra thực tế là `nRegular + nSigned >= MEMBER_LIMITED` → tối đa **40** người/tộc.

Catalog có **hai tộc 42 người** (`ThiênKiếm`, `HuyếtẢnh`) và sáu tộc 36 người.

Bot xử lý: mời tới khi server từ chối, ghi `ORG_KIN_FULL` một lần rồi coi tộc đó là đã xong ở mức cap server. Nó **không** lặp vô hạn và **không** coi đây là lỗi chí mạng — 40/42 là quyết định nghiệp vụ, không phải lỗi kỹ thuật.

Hai lựa chọn:

- **Nâng cap lên 42**: sửa `MEMBER_LIMITED` ở **cả** `$GS\script\kin\kindef.lua` và `$SERVER\Gamecenter\script\kin\kindef.lua`, rồi thử tạo/mời/ký danh/rời tộc, khởi động lại GS+GC và nạp lại tộc 41–42 người, kiểm giao diện có buffer ngầm 40 không.
- **Giữ 40**: chuyển 2 nhân vật thừa của mỗi tộc 42 sang tộc khác, hoặc để trống cột `Gia Tộc` cho họ.

Cấu hình bot có `PolicyKinTarget` và `ServerKinCap`. Mặc định `ServerKinCap = 40`; nếu `PolicyKinTarget > ServerKinCap` thì bot dùng `min(...)` và ghi cảnh báo mức ERROR một lần lúc khởi động, chứ không từ chối chạy — vì sáu tộc còn lại vẫn hoạt động bình thường.

---

## 5. Nên vá thêm (không bắt buộc để chạy)

Hai lỗ hổng đã kiểm chứng, không ảnh hưởng tới bot nhưng ảnh hưởng tới server:

### 5.1. `Member2Regular` không kiểm quyền

`$GS\script\kin\kinlogic_gs.lua:566` đã comment toàn bộ kiểm tra. Client bất kỳ biết `KinID`/`MemberID` đều nâng chức được cho tộc không phải của mình.

Vá tối thiểu, vẫn giữ việc lên chính thức **ngay**:

```lua
local nSelfKinId, nSelfMemberId = me.GetKinMember();
if nSelfKinId ~= nKinId then return 0; end
if Kin:HaveFigure(nKinId, nSelfMemberId, 2) ~= 1 then return 0; end
if cMember.GetFigure() ~= self.FIGURE_SIGNED then return 0; end
```

Ngoài ra `Member2Regular_GS2` nên gọi `KKinGs.UpdateKinInfo(cMember.GetPlayerId())` và tăng `KinDataVer` — hiện tại không làm cả hai, nên client phải xin lại bằng `dataVer = -1`.

### 5.2. `ApointAssistant` không chứng minh cùng bang

`Tong:HaveFigure(nTongId, nKinId, nMemberId, 0)` thoát sớm khi `nPow == 0`, chỉ kiểm target là tộc trưởng. Bên GC (`$SERVER\Gamecenter\script\tong\tonglogic_gc.lua:427`) còn truyền biến `nTong` **không tồn tại** (typo, phải là `nTongId`).

Vá:

```lua
-- tonglogic_gc.lua:427
if self:HaveFigure(nTongId, nKinId, nMemberId, 0) ~= 1 then return 0 end
-- và ở cả GS lẫn GC, trước khi bổ nhiệm:
local cTargetKin = KKin.GetKin(nKinId);
if not cTargetKin or cTargetKin.GetBelongTong() ~= nTongId then return 0; end
if nAssistantId < 2 or nAssistantId > 15 then return 0; end
```

Bot đã tự chứng minh cả hai điều kiện trước khi gửi, nên không vá vẫn chạy đúng; vá là để chặn client khác.
