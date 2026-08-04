# Kiểm chứng độc lập

Tài liệu khảo sát đầu vào: `D:\Soucre\GPT\HANDOFF_TU_DONG_PT_TOC_BANG.md`.
Mọi khẳng định dưới đây đều được đọc lại từ nguồn, không chép lại kết luận của tài liệu đó.

Ký hiệu đường dẫn theo [../paths.md](../paths.md). Script cũ được bung từ `$OLDSRC\JX.7z` (`gameserver/script/kin`, `gameserver/script/tong`).

## 1. Payload RPC — đúng toàn bộ

| RPC | Chữ ký trong old_src | Chữ ký server đang chạy | Kết luận |
|---|---|---|---|
| `KinCmd/CreateKin` | `CreateKinApply_GS1(szKinName, nCamp)` | như cũ, `kinlogic_gs.lua:29` | ✅ |
| `KinCmd/InviteAdd` | `InviteAdd_GS1(nPlayerId)` | `kinlogic_gs.lua:164` | ✅ **PlayerID thật** |
| `KinCmd/InviteAddReply` | `InviteAddReply_GS1(nKinId, nInvitorId, bAccept)` | `kinlogic_gs.lua:210` | ✅ `nInvitorId` là **Kin MemberID** của người mời |
| `KinCmd/Member2Regular` | `Member2Regular_GS1(nKinId, nMemberId)` (dòng 564) | dòng 566 | ✅ |
| `KinCmd/SetAssistant` | `SetAssistant_GS1(nMemberId)` (dòng 826) | dòng 828 | ✅ **một tham số** |
| `KinCmd/FireAssistant` | `FireAssistant_GS1(nMemberId)` (dòng 882) | dòng 884 | ✅ |
| `TongCmd/CreateTong` | `CreateTongApply_GS1(szTongName, nCamp)` | `tonglogic_gs.lua:22` | ✅ |
| `TongCmd/InviteAdd` | `InviteAdd_GS1(nPlayerId)` | `tonglogic_gs.lua:435` | ✅ PlayerID của **tộc trưởng** đích |
| `TongCmd/InviteAddReply` | `InviteAddReply_GS1(nPlayerId, bAccept)` | `tonglogic_gs.lua:472` | ✅ `nPlayerId` là **PlayerID người mời** |
| `TongCmd/ApointAssistant` | `ApointAssistant_GS1(nAssistantId, nKinId, nMemberId)` (dòng 675) | dòng 675 | ✅ giữ nguyên lỗi chính tả một chữ `p` |

Dispatcher: `$GS\script\misc\c2scall.lua:44` (`c2s:KinCmd`) và `:58` (`c2s:TongCmd`) — cả hai đều tra `Kin.c2sFun` / `Tong.c2sFun` do `RegC2SFun` đăng ký. Không có lớp kiểm quyền nào giữa dispatcher và hàm nghiệp vụ.

## 2. Điều kiện server — có khác tài liệu khảo sát

### 2.1. Lập tộc (`$GS\script\kin\kinnpc.lua:18`)

```lua
me.GetCamp() ~= 0                     -- phải có phe
me.IsCaptain() == 1                   -- phải là đội trưởng
nPlayerNum >= 3                       -- PT tối thiểu 3 người
me.nLevel >= 50
nPlayerNum == nLocalPlayerNum         -- cả đội cùng một GameServer
me.nCashMoney >= 500000
mọi thành viên khác: nLevel >= 50, GetCamp() ~= 0, chưa có tộc
```

Kiểm tra độ thân mật (`GetFriendFavor`) **đã bị comment**, không còn hiệu lực.

> **Khác tài liệu khảo sát**: server chỉ đòi PT **≥ 3 người**, không có mốc "3..6" hay "đúng 4". Con số 4 là quy ước nghiệp vụ, không phải ràng buộc server. Bot vẫn dùng 4 làm mặc định nhưng để cấu hình được, và chặn cứng ở mức tối thiểu 3.

Không có kiểm tra map hay khoảng cách tới NPC: `DlgCreateKin` được `RegC2SFun("CreateKin", ...)` gọi thẳng, không đi qua NPC. Comment `--TODO:判断是否在周围` xác nhận việc kiểm tra quanh mình chưa từng được viết.

### 2.2. Lập bang (`$GS\script\tong\tongnpc.lua:12`)

```lua
me.IsCaptain() == 1
nPlayerNum >= 3                       -- 3 tộc trưởng
me.dwTongId == 0
người gọi là tộc TRƯỞNG (cSelfKin.GetCaptain() == nSelfMemberId)
nPlayerNum == nLocalPlayerNum
me.nCashMoney >= 3000000
mỗi thành viên khác: dwTongId == 0 và Kin:CheckSelfRight(kin, member, 1) == 1
```

`CreateTongApply_GS1` gọi `DlgCreateTong(1, szTongName, nCamp)` — tham số `bConfirm` đã là 1 nên **không có bước hỏi xác nhận**; gọi RPC một lần là chạy thẳng.

Không kiểm cấp độ ở luồng lập bang.

### 2.3. Mời vào tộc (`kinlogic_gs.lua:164`)

```lua
CheckSelfRight(kin, self, 2)          -- figure <= 2, tức tộc trưởng hoặc tộc phó
_CheckMemberCount: nRegular + nSigned < MEMBER_LIMITED (40)
target.GetCamp() ~= 0
target.nLevel >= 10
GetTime() - TSK_LEAVE_KIN_TIME >= 3*3600
```

Kiểm tra thân mật đã comment. Lời mời hết hạn sau 5 phút (`Timer:Register(5*60*18, ...)`).

`InviteAddReply` chỉ chấp nhận khi `aInviteEvent[nPlayerId]` còn sống, và figure lúc vào phụ thuộc `me.CanJoinKinImmediately()`.

> **Đã kiểm**: `$GS\script\player\kluaplayer.lua:613` — `CanJoinKinImmediately` chỉ trả 1 cho người chơi thuộc sự kiện "hồi quy" (`tbPlayerCallBack:IsOpen(self, 2)`). Bot luôn nhận 0, nên **luôn vào ở figure 4 (ký danh)** và bắt buộc phải `Member2Regular`.

### 2.4. Chuyển chính thức (`kinlogic_gs.lua:566`)

Server đang chạy **đã comment toàn bộ kiểm tra**: quyền của người gọi, target đang là ký danh, `Can2Regular`, và độ thân mật. Chỉ còn:

```lua
cKin = KKin.GetKin(nKinId);  cMember = cKin.GetMember(nMemberId)
-> GCExcute{"Kin:Member2Regular_GC", nKinId, nMemberId}
```

Bên GC (`$SERVER\Gamecenter\script\kin\kinlogic_gc.lua`) chỉ kiểm target đang là ký danh rồi đổi figure.

> Hệ quả: chuyển chính thức chạy **ngay lập tức**, đúng như yêu cầu nghiệp vụ, nhưng đây cũng là lỗ hổng — bất kỳ client nào biết `KinID/MemberID` đều gọi được cho tộc không phải của mình. Bot tự áp ràng buộc (chỉ tộc trưởng gửi, chỉ cho member cùng `KinID` đang figure 4); phần vá server nằm ở [06](06-hang-rao-server.md).
>
> `Member2Regular_GS2` **không** gọi `UpdateKinInfo` và **không** tăng `KinDataVer`. Vì vậy postcondition bắt buộc là xin lại `BASEINFO` với `dataVer = -1`; xin bằng version hiện tại sẽ chỉ nhận `MININFO`.

### 2.5. Bổ nhiệm tộc phó (`kinlogic_gs.lua:828`)

```lua
CheckSelfRight(kin, self, 1)          -- chỉ tộc trưởng
nExcutorId ~= nMemberId               -- không tự bổ nhiệm
cMember.GetFigure() == FIGURE_REGULAR -- BẮT BUỘC đã chính thức
GetTime() - nLastSetAssistantTime >= CHANGE_ASSISTANT_TIME
```

`CHANGE_ASSISTANT_TIME = 1*3600` (`$GS\script\kin\kindef.lua:41`) — **1 giờ**, không phải 24 giờ như old_src. Lần đầu chạy ngay vì `nLastSetAssistantTime` chưa tồn tại.

`SetAssistant_GS2` tự hạ tộc phó cũ về `FIGURE_REGULAR` và có gọi `UpdateKinInfo` + `SetKinDataVer`.

### 2.6. Bổ nhiệm chức vụ bang (`tonglogic_gs.lua:675`)

```lua
Tong:CheckSelfRight(tong, selfKin, selfMember, POW_MASTER)   -- POW_MASTER = 32
không tự bổ nhiệm mình
Tong:HaveFigure(tong, targetKin, targetMember, 0) == 1
```

`Tong:HaveFigure(..., nPow = 0)` (`tonglogic.lua:309`) **thoát sớm** ngay sau `Kin:HaveFigure(nKinId, nMemberId, 1)`: nó chỉ chứng minh target là **tộc trưởng của một tộc nào đó**, chưa chứng minh tộc đó thuộc bang mình. Bên GC (`tonglogic_gc.lua:427`) gọi `self:HaveFigure(nTong, ...)` với biến `nTong` **không tồn tại** (typo, phải là `nTongId`) — nil rơi vào đúng nhánh thoát sớm nên cũng không kiểm.

> ✅ Xác nhận cả hai lỗi tài liệu khảo sát nêu. Bot phải tự chứng minh `targetKin` nằm trong `ALL_KIN_INFO` của chính bang mình trước khi gửi.

`ApointAssistant_GC` duyệt mọi tộc trong bang, tộc nào đang giữ đúng `nAssistantId` thì bị hạ về `CAPTAIN_NORMAL`; nếu tộc đang giữ chính là target thì trả 0 (không làm gì).

## 3. Bảng chức vụ

Từ `$GS\script\kin\kindef.lua:53` và `$GS\script\tong\tongdef.lua:56`:

```text
Kin  : 1 tộc trưởng, 2 tộc phó, 3 chính thức, 4 ký danh, 5 danh dự
Tong : 0 trưởng lão thường, 1 bang chủ, 2 phó bang chủ, 3..7 trưởng lão chuyên trách, 8..15 tuỳ biến
```

Enum Go hiện tại (`bot-runtime/accounts/character_data.go:12`) là `None=0, Elder=1, ViceMaster=2, Master=3` — **khác hẳn** numbering của server. Ép kiểu trực tiếp sẽ biến Trưởng lão thành Bang chủ. Bắt buộc dùng bảng ánh xạ tường minh.

## 4. Cấu trúc gói — có sửa so với tài liệu khảo sát

### 4.1. `KPtcKinMemberInfo` dài **thay đổi**, không cố định

`$OLDSRC\gameworld\include\gc_core\kgc_kinprotocoldef.h:51`:

```c
INT nMemberId; INT nPlayerId; BYTE btOnline; BYTE btFigure;
BYTE btFaction; BYTE btSex; BYTE btLevel; WORD wHonorRank;
DWORD dwHonor; CHAR szName[1];
```

19 byte cố định rồi tới tên kết thúc bằng NUL. Vòng lặp client (`kkinmanager_client.cpp:193`) nhảy bằng `pMemberInfo->szName + strlen + 1`.

> Tài liệu khảo sát chỉ liệt kê 5 trường và không nói bản ghi có độ dài thay đổi. Parser phải đi tuần tự, không được nhân chỉ số.

Sau danh sách thành viên còn **một chuỗi thông báo tộc** (announce) kết thúc NUL.

### 4.2. `ALL_KIN_INFO` cũng lồng bản ghi dài thay đổi

`KTongPtcAllKinInfo` (`kgc_tongprotocoldef.h:121`) → mỗi `OneKinInfo` 43 byte rồi tới `btMemberCount` bản ghi `KOneTongMemberInfo`, mỗi bản ghi 25 byte + tên NUL — **trừ khi** `btUpdateType == emKTONG_MEMBER_UPDATE_MIN`, lúc đó chỉ có 9 byte/thành viên (`KOneTongMemberMinInfo`).

Xin đầy đủ (`btKinCount = 0`) thì server luôn trả `UPDATE_BASE` cho mọi tộc (`kgc_tongmanager_gs.cpp`, nhánh `nIndex >= pPtc->btKinCount`), nên đường đi trong bot chỉ cần cover `BASE` là đủ; nhánh `MIN` vẫn được viết để không vỡ nếu server đổi.

### 4.3. Gói xin thông tin

| Việc | Gói | Kích thước |
|---|---|---|
| Xin `Kin BASEINFO` đầy đủ | `c2s_kin`, msg 0, `INT nDataVer = -1` | 8 byte |
| Xin `Tong BASEINFO` đầy đủ | `c2s_tong`, msg 0, `INT nDataVar = -1` | 8 byte |
| Xin **toàn bộ** danh sách tộc | `c2s_tong`, **msg 4** (`MEMBER_INFO`), `btSortDataType = 0`, `btKinCount = 0` | 6 byte |

`msg 4` đúng như tài liệu khảo sát viết, dù tên enum là `MEMBER_INFO`; phản hồi về bằng `msg 3` (`ALL_KIN_INFO`). Xác nhận ở `ktongmanager_client.cpp:347` (`ApplyMemberData`) và `kgc_tongmanager_gs.cpp:741`.

Server chỉ gửi bản đầy đủ khi `nDataVer < 0` hoặc khác version hiện tại (`kgc_kinmanager_gs.cpp:53`), nếu không chỉ trả `MININFO`.

### 4.4. Đường về của callback

`KTongGs.TongClientExcute` (`ktongscriptfuns_gs.cpp:38`) → `KGC_TongManager_GS::ExcuteTongClientScript` (`kgc_tongmanager_gs.cpp:552`) → lặp qua từng tộc gọi `g_KinManager.ExcuteKinClientScript` → gói `s2c_kin` **msg 2**.

> ✅ Xác nhận: `Tong:CreateTong_C2`, `Tong:KinAdd_C2`, `Tong:ApointAssistant_C2` đều về bằng `s2c_kin` msg 2, **không** phải `s2c_tong`.

Còn `cPlayer.CallClientScript{...}` (dùng cho `Kin:InviteAdd_C2` và `Tong:InviteAdd_C2`) đi bằng `s2c_scriptcall = 204` (`kluaplayer.cpp:4926`).

## 5. Lua codec — mức độ chắc chắn

> **Trạng thái sau lần chạy thật 1 (2026-08-03): VẪN CHƯA KIỂM CHỨNG.** Lần chạy
> đó không giải mã gói `s2c_scriptcall` nào vì phần tổ chức không được bật, nên
> `Organizer.Handle` chưa bao giờ được gọi. Mục này giữ nguyên như trước khi chạy.
> Chi tiết ở [07 §0](07-kiem-thu.md).


Bản cài đặt `SaveValue2Buffer` / `LoadBuffer2Value` nằm trong engine đã biên dịch; `$OLDSRC` chỉ có phần khai báo (`base/include/engine/kjxscript.h:305`), không có mã nguồn.

Chứng cứ trực tiếp lấy được từ `old_src`:

- `$OLDSRC\gameworld\coregroup\protocol\kprotocolmgr.cpp:5285` đọc lại buffer vừa nhận:
  ```c
  CHAR* pBegin = (CHAR*)&pProtocol->arBuffer[1];   // bỏ qua arBuffer[0]
  for (INT i = 0; *pBegin == 's' && i < 2; ++i) {
      pBegin++;
      WORD wLength = *((WORD*)pBegin);
      pBegin += sizeof(WORD);
      ...                                          // wLength byte dữ liệu
      pBegin += wLength;
  }
  ```
  → **chắc chắn**: `arBuffer[0]` là mở đầu table; chuỗi mã hoá là `'s'` + `uint16` độ dài (little-endian) + đúng số byte đó, **không có NUL**.
- `KSCRIPT_REMOTECALL::arBuffer[10240]` (`kprotocol.h:2367`) → giới hạn 10 KiB.
- `wProtocolSize = nLen + 2`, gửi `wProtocolSize + 1` byte → khung `[0] id, [1..2] len, [3..] nLen byte`.

Các tag còn lại (`N F T`, `'0'..'9'`, `b w d n`, `{ ; }`) **không kiểm chứng được từ `old_src`**. Phase này dựng chúng theo tài liệu khảo sát và xử lý rủi ro bằng cách:

1. Chỉ mã hoá **chuỗi và số nguyên** — hai loại duy nhất mọi RPC cần.
2. Bot **decode** mọi `s2c_scriptcall` và mọi `s2c_kin` msg 2 rồi ghi ra log cả dạng đã giải mã lẫn hex thô. Server gửi đúng những giá trị này liên tục trong lúc chơi, nên lần chạy thật đầu tiên là đủ để xác nhận toàn bộ bảng tag.
3. Mỗi gói gửi đi cũng ghi hex (`ORG_SCRIPTCALL_SENT`).

Nếu log cho thấy tag lệch thì mới mở Ghidra (`GS.gpr` → `Game.exe`, hàm `_SaveValue2Buffer`), đúng quy trình ở [../protocol.md](../protocol.md).

## 6. Toạ độ và NPC

| Việc | Nguồn | Giá trị |
|---|---|---|
| Dương Châu Phủ | `$GS\setting\map\maplist.txt` | TemplateId **26**, res `yangzhoufu` |
| Đặc sứ Võ Lâm Minh Chủ | `$GS\setting\map\map_info\yangzhoufu\info.txt:36` | tên `Hoàng Thường`, template **2606**, MPS **(50368, 107968)** |
| Phượng Tường Phủ (điểm xuất phát) | `maplist.txt` | TemplateId **24** |
| Xa Phu | `$GS\setting\map\map_info\fengxiangfu\info.txt` | template **2597**, 4 điểm |
| Loại map | `$GS\setting\map\station.txt` | 24 và 26 đều `city` |

✅ Cả hai map là `city` nên Xa Phu ở map 24 có mục "Dương Châu Phủ" (`$GS\script\npc\chefu.lua:90`). Danh sách mục được dựng động và có thể chèn thêm "Xa Phu chinh chiến" khi đang có chiến trường ⇒ **chọn theo chữ, không theo chỉ số**.

`c2s_dialognpc` là **106**, khớp bảng sinh của bot (`gsprotocol/sizes_generated.go`), không phải 110 như comment cũ trong header.

## 7. Trạng thái nhân vật

| Cần | Nguồn thật | Ghi chú |
|---|---|---|
| PlayerID thật | `KNPC_SYNC` (78) của chính mình, `dwOwnerId` 23 bit tại offset 42 | `gsworld.Self().PlayerID` đã có |
| Self NPC dwID | `s2c_synccurplayer` (68) offset 1 | `loginprobe/session.go` gọi nhầm tên là `playerID` |
| Phe (camp) | `KNPC_SYNC` offset 14, **4 bit cao** của DWORD; hoặc `s2c_playerfactiondata` (124) | 124 chỉ được gửi khi ĐỔI môn phái/hệ phái (`kplayerfaction.cpp:92`) nên **không thể trông vào lúc đăng nhập** |
| Cấp độ | `KNPC_SYNC` offset 11, bit 4..11 | đã có trong `gschar` |
| Bạc thường | `CURPLAYER_SYNC` offset **40**; cập nhật bằng `s2c_syncmoney` (100) offset 1 | `CURPLAYER_SYNC` dài đúng 50 byte, `nCashMoney` là INT thứ nhất sau `wWorldStat` |

> **Khác tài liệu khảo sát**: tài liệu nói phải lấy camp từ `KNPC_SYNC` và ngụ ý bot chưa có. Thực tế `gschar` đã đọc camp từ gói 124 — nhưng gói đó **không đến lúc đăng nhập**, nên phase này bổ sung đường đọc camp từ `KNPC_SYNC`. Cả hai đường cùng ghi vào một trường.

### 7.1. Thứ tự gói lúc đăng nhập — sửa sau lần chạy 1

Lần chạy thật đầu tiên cho thấy **mọi** dòng `BOT_STATS` đều có `level=0`, kéo dài
suốt phiên. Nguyên nhân đọc được thẳng từ `$OLDSRC`, không cần Ghidra.

`KPlayer::SendSyncData_BaseInfo` (`kplayer.cpp:1671`) — đường đăng nhập, gọi từ
`kplayerdbfuns.cpp:108` — làm đúng ba việc theo thứ tự này:

```text
1673  SubWorld[...].SendSyncData(m_nPlayerIndex)      // NPC xung quanh
1678  Npc[m_nIndex].SendSyncData(m_nNetConnectIdx)    // KNPC_SYNC của CHÍNH MÌNH  (78)
1685  SendSyncData_BaseInfo_PlayerAttr(...)           // s2c_synccurplayer          (68)
```

Chú thích ngay trên dòng 1685 nói rõ thứ tự đó là **bắt buộc**, để client kịp dựng
đối tượng `Npc` trước khi nhận thuộc tính nhân vật.

Hệ quả: **gói 78 của chính bot luôn tới TRƯỚC gói 68**. Nhưng cấp độ và phe chỉ có
trong gói 78, còn npc id để nhận ra "gói này là của mình" thì mãi gói 68 mới tới.
`gschar.applyNpcSync` yêu cầu `NpcID != 0` nên **luôn vứt** đúng gói mình cần.

Server không gửi lại: `Npc[m_nIndex].SendSyncData(<client của chính mình>)` chỉ có
ở đường đăng nhập này và đường xem trận (`kplayer.cpp:4698`). Vì vậy `Level` và
`Camp` ở 0 **suốt phiên**.

`gsworld` không dính lỗi này vì nó cất mọi thực thể vào `w.entities` rồi nhặt lại
lúc biết id (`gsworld.setSelfID`, `tracker.go:131`) — đó là lý do bot vẫn đi lại
bình thường trong khi `gschar` mù.

**Đã sửa**: `gschar.Tracker` giữ `pendingNpc` (bản đồ id → cấp độ/phe, trần 1024)
cho các gói 78 tới trước khi biết id, rồi giải quyết trong `applyCurPlayer`.

Ảnh hưởng tới phase 3: `eligibleForKinCreate` đòi `Camp.Valid()` **và**
`Level >= 50` (`registry.go:93`), nên trước khi sửa, FSM sẽ dừng vĩnh viễn ở
`ORG_STATE state=wait_self reason=wait_camp` (`kin_fsm.go:183` — phe kiểm trước cấp).

## 8. Catalog hiện tại

Đếm lại từ `bot-platform/data_account/data.txt` (không trích xuất tài khoản/mật khẩu):

```text
300 nhân vật, 50 nhóm 6 người (metadata cũ), 8 tộc, 2 bang
mỗi bang đúng 4 tộc, mỗi bang đúng 1 Bang chủ + 1 Phó bang chủ + 2 Trưởng lão
ThiênMinh : ThiênKiếm 42 (Bang chủ) | HạoNhiên 36 (Phó bang chủ) | LongVân 36 (Trưởng lão) | TinhHỏa 36 (Trưởng lão)
HắcMinh   : HuyếtẢnh 42 (Bang chủ) | UMinh 36 (Phó bang chủ) | MaDiễm 36 (Trưởng lão) | VôThường 36 (Trưởng lão)
```

✅ Khớp con số tài liệu khảo sát đưa ra. Hai tộc 42 người **vượt** `MEMBER_LIMITED = 40` của server — xử lý ở [06](06-hang-rao-server.md).

Cột `Tộc phó` chưa tồn tại; phase này thêm vào (`KinAssistantName`).

`Nhóm`/`Vị trí` (6 người) là metadata của tính năng đi theo cũ. **Không** dùng nó để chọn đội hình lập tộc — `accounts.ValidateCatalog` đang bắt tộc trưởng phải đứng đầu một nhóm 6, đó là ràng buộc của phase cũ và được giữ nguyên để không phá dữ liệu, nhưng coordinator dựng PT nghi thức từ `KinName` + trạng thái online thật.

## 9. Sai lệch tổng hợp so với tài liệu khảo sát

| # | Tài liệu khảo sát nói | Thực tế | Ảnh hưởng |
|---|---|---|---|
| 1 | PT lập tộc "server cho phép 3..6" | server chỉ đòi **≥ 3**, không có cận trên riêng ngoài giới hạn 6 người của PT | Cho cấu hình, mặc định 4 |
| 2 | `KPtcKinMemberInfo` gồm 5 trường | 9 trường + tên **dài thay đổi** | Parser phải đi tuần tự |
| 3 | Camp phải lấy từ `KNPC_SYNC` vì bot chưa có | `gschar` đã có camp nhưng chỉ từ gói 124 (không đến lúc login) | Vẫn phải bổ sung, nhưng ghi vào trường sẵn có |
| 4 | `ALL_KIN_INFO` "có thể incremental" | đúng, nhưng bản ghi thành viên đổi **kích thước** theo `btUpdateType`, tài liệu không nói | Parser phải rẽ nhánh |
| 5 | Chuyển chính thức: bàn nhiều về luật 48h/thân mật của old_src | server đang chạy đã comment **hết**, kể cả kiểm quyền | Bot tự áp quyền; server nên vá |
| 6 | Cooldown tộc phó "GS 1 giờ, GC 24 giờ" | đúng; GC không kiểm nên thực tế là 1 giờ | FSM chờ theo 1 giờ |
| 7 | Bảng tag Lua codec | chỉ chứng minh được `'s'` và `'{'` | Log hex hai chiều để xác nhận khi chạy thật |
| 8 | Cần `RecruitmentPublish` + rao thế giới | không nằm trong 6 yêu cầu | Bỏ khỏi phạm vi |
| 9 | `MEMBER_LIMITED` xung đột 42 | đúng, `kindef.lua:79` = 40 ở cả GS và GC | Bot dừng ở 40 và ghi log, xem [06](06-hang-rao-server.md) |
