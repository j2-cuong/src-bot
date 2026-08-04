# Quy trình kiểm thử phase 3

Tài liệu này là quy trình chạy thử và bảng đối chiếu log.

## 0. Lần chạy 1 — 2026-08-03: phần tổ chức KHÔNG chạy

Log: 719 dòng, 10 tài khoản, 8 vào game được. **Không có một dòng `ORG_` nào.**
Chuỗi ở §2 **chưa đi được bước nào**: nó chưa bắt đầu.

Ba nguyên nhân độc lập, cả ba đều là bước chuẩn bị ở §1 chưa làm:

| # | Bằng chứng | Nguyên nhân | Ứng với |
|---|---|---|---|
| 1 | mọi dòng `BOT_STATS` đều có `org_active=false org_state=` | `build\bot-platform\loginprobe.env` chỉ có 5 dòng `BOT_DB_*`, **không có `BOT_ORGANIZATION`**. Mặc định là tắt (`botbehavior/config.go:301`), nên `runtimeCoordinator` là `nil` và `Bot.New` không dựng `Organizer` (`bot.go:94`) | §1.3 |
| 2 | mọi dòng `BOT_STATS` đều có `level=0` | lỗi thứ tự gói trong `gschar`, đã sửa — xem [01 §7](01-kiem-chung.md#7-trạng-thái-nhân-vật) | — |
| 3 | `$GS\script\botai\bot_item_grant.lua` là bản 11.108 byte ngày 2026-08-02; bản trong repo là 14.396 byte. Bản trên server chỉ nhận dòng `v1` (dòng 183) và **không có `ProcessCash`** | script server chưa chép lại | §1.1 |

Nguyên nhân 1 chặn ngay từ khởi động. Nếu chỉ sửa nó rồi chạy lại, nguyên nhân 2
sẽ chặn ở `ORG_STATE state=wait_self reason=wait_camp` (`kin_fsm.go:183`, phe
kiểm trước cấp), và sau đó nguyên nhân 3 chặn ở `ORG_CASH_REQUESTED` lặp mà
`cash` không tăng. **Phải xử lý cả ba trước lần chạy 2.**

Hai điều lần chạy này **không** nói được gì:

- **Bảng tag Lua codec vẫn chưa được kiểm chứng.** Không có gói `s2c_scriptcall`
  nào được giải mã vì `Organizer.Handle` không bao giờ được gọi. Xem
  [01 §5](01-kiem-chung.md).
- **Không có `ORGANIZATION_*` trong log** không có nghĩa là nó không in ra.
  `initOrganization` luôn in đúng một trong bốn dòng, nhưng nó chạy **trước**
  `ACCOUNT_CONNECT_START` (`application.go:93`), còn log chỉ được ghi từ dòng
  `ACCOUNT_CONNECT_START` đầu tiên. **Lần sau phải giữ cả khối banner khởi động** —
  đó mới là chỗ nói phần tổ chức có bật hay không.

Hai tài khoản hỏng sẵn, không liên quan tới phase 3 nhưng ảnh hưởng đội hình:

- `wenozen` / `HồngThất`: `ROLE_CREATE_ERROR ... reason_code=3` lặp vô hạn, không
  bao giờ vào game.
- `hirisol` / `TâyĐộc`: `configured role is not present on the account`.

Cả hai nằm trong danh sách người được mời ở §2.3; thiếu họ thì `occupancy` sẽ
không lên như chuỗi mong đợi.

## 1. Chuẩn bị

### 1.1. Cập nhật script trên GameServer — **bắt buộc**

```text
$BOT\build\bot-platform\Sever\Gameserver\script\botai\bot_item_grant.lua
   ->  $GS\script\botai\bot_item_grant.lua
```

Bản đang chạy trên server chỉ hiểu dòng `v1` và sẽ **bỏ qua im lặng** mọi yêu cầu cấp bạc.
Khởi động lại GameServer sau khi chép.

Xác nhận đã cài đúng — hai file phải cùng hash:

```powershell
Get-FileHash "$env:BOT\build\bot-platform\Sever\Gameserver\script\botai\bot_item_grant.lua",
             "$env:GS\script\botai\bot_item_grant.lua" -Algorithm SHA256
```

Rồi kiểm log GameServer có dòng `[BotItemGrant] da bat, quet moi 3s`.

Lần chạy 1 trượt đúng ở đây: bản trên server vẫn là bản cũ (xem §0).

### 1.2. Nhân vật phải đủ điều kiện

Cho **tộc trưởng + 3 người STT nhỏ nhất** của tộc định thử:

- cấp **≥ 50**;
- **đã chọn phe** (camp 1..3).

Cả hai đều là hàng rào cứng của server, bot không tự vượt được. Chi tiết ở [06-hang-rao-server.md](06-hang-rao-server.md).

### 1.3. Bật tính năng

Thêm vào `build\bot-platform\loginprobe.env` — **file thật, không phải `loginprobe.env.example`**:

```ini
BOT_ORGANIZATION=true
BOT_VERBOSE_LOG=true
```

`build-loginprobe.bat` chép file này sang cạnh `loginprobe.exe`; nếu sửa thẳng
bản cạnh exe thì lần build sau sẽ ghi đè mất. Không có `BOT_ORGANIZATION` thì
mặc định là **tắt** (`botbehavior/config.go:301`) — đó là lý do lần chạy 1 không
có dòng `ORG_` nào.

Kiểm lại trước khi chạy:

```powershell
Select-String -Path "$env:BOT\build\bot-platform\loginprobe.env" -Pattern '^BOT_ORGANIZATION'
```

Nên thử **một tộc trước**, chưa bật lập bang:

```ini
BOT_ORG_CREATE=true
BOT_ORG_INVITE=true
BOT_ORG_PROMOTE=true
BOT_ORG_OFFICE=true
```

### 1.4. Build lại

```bat
cd D:\Soucre\dev_kiemthe\src-bot\build
build-loginprobe.bat
```

Bắt buộc build lại: catalog nhúng đã đổi (thêm cột `Tộc phó`).

### 1.5. Chạy và ghi log ra file

```bat
cd D:\Soucre\dev_kiemthe\src-bot\build\bot-platform
loginprobe.exe > phase3.log 2>&1
```

**Ghi từ dòng đầu tiên.** Khối banner khởi động (`PROTOCOL_TABLE_OK`,
`MAPDATA_OK`, `ITEM_GRANT_OK`, `ORGANIZATION_*`) in ra **trước**
`ACCOUNT_CONNECT_START` đầu tiên, và đó là chỗ duy nhất nói phần tổ chức có bật
hay không. Log của lần chạy 1 bắt đầu từ `ACCOUNT_CONNECT_START` nên mất toàn bộ
khối này.

Rồi dùng Thẻ Admin gọi tộc trưởng và các thành viên lên. Gọi **tộc trưởng trước**.

## 2. Chuỗi log mong đợi

### 2.1. Khởi động

```text
PROTOCOL_TABLE_OK ...
MAPDATA_OK ...
ITEM_GRANT_OK dir="..." roster=300 max_per_request=5 cash_targets=500000/3000000
ORGANIZATION_OK roles=300 kins=8 tongs=2 assistants=8 largest_kin=42 kin_party=4 tong_party=3 server_kin_cap=40 ...
ORGANIZATION_CAP_MISMATCH largest_kin=42 server_cap=40 ...        <- bình thường, xem [06]
```

Không thấy `ORGANIZATION_OK` là phần tổ chức **không chạy**. Tìm `ORGANIZATION_DISABLED`, `ORGANIZATION_CONFIG_ERROR` hoặc `ORGANIZATION_CATALOG_ERROR` ngay bên trên.

### 2.2. Lập tộc — đường thành công

```text
ORG_STATE state=wait_party reason=wait_members
ORG_PARTY_SELECTED kind=kin kin=ThiênKiếm key=QuáchTĩnh members=HoàngDung,DươngQuá,TiểuLongNữ size=4
ORG_STATE_CHANGE scope=kin kin=ThiênKiếm from=wait_party to=build_party reason=party_selected
ORG_STATE state=build_party reason=invite:HoàngDung
   (phía thành viên)  TEAM_INVITE_RECEIVED -> TEAM_REPLY_SENT -> TEAM_JOINED
ORG_STATE_CHANGE ... to=travel reason=party_ready
ORG_TRAVEL_DRIVER_OPENED driver_id=... template=2597 distance=...
ORG_TRAVEL_DESTINATION_SELECTED option=N text="Dương Châu Phủ"
ORG_TRAVEL_MAP_REACHED map_id=26
ORG_TRAVEL_ARRIVED map_id=26 x=... y=...
   (phía thành viên)  FOLLOW_RECALL -> TELEPORT_ITEM_USED -> TELEPORT_ARRIVED
ORG_STATE_CHANGE ... to=ensure_cash reason=party_at_envoy
ORG_CASH_REQUESTED target=500000 request=... current=0
ORG_STATE_CHANGE ... to=create reason=cash_ready
ORG_KIN_CREATE_SENT kin=ThiênKiếm camp=1 cash=500000 party=...
ORG_STATE_CHANGE ... to=wait_sync reason=create_sent
ORG_CALLBACK source=s2c_kin name=Kin:CreateKin_C2 args={...}
ORG_KIN_SYNC kin_id=N member_id=1 tong_id=0 figure=toc_truong
ORG_KIN_ROSTER kin_id=N kin=ThiênKiếm declared=4 parsed=4 occupancy=4
```

### 2.3. Mời, chuyển chính thức, tộc phó

```text
ORG_INVITE_SENT type=kin kin=ThiênKiếm target=HồngThất target_player_id=...
   (phía HồngThất)  ORG_CALLBACK name=Kin:InviteAdd_C2 -> ORG_INVITE_ACCEPTED
ORG_KIN_ROSTER ... occupancy=5
ORG_MEMBER_OFFICIALIZE kin=ThiênKiếm kin_id=N member_id=5 member=HồngThất from_figure=4
ORG_KIN_ROSTER ...                                  <- roster mới, HồngThất figure 3
ORG_KIN_ASSISTANT_SET kin=ThiênKiếm member_id=2 member=HoàngDung
ORG_KIN_DONE kin=ThiênKiếm kin_id=N members=... occupancy=...
```

## 3. Bảng chẩn đoán

| Log thấy | Nghĩa là | Xử lý |
|---|---|---|
| **Không có dòng `ORG_` nào**, `BOT_STATS ... org_active=false` | Phần tổ chức không được dựng: `Organizer` là `nil` | Kiểm `BOT_ORGANIZATION` trong `build\bot-platform\loginprobe.env` (§1.3). Đọc dòng `ORGANIZATION_*` ở banner khởi động |
| `BOT_STATS ... level=0` kéo dài | Chưa nhặt được `KNPC_SYNC` của chính mình | Đã sửa trong `gschar`; còn thấy nữa nghĩa là bản `loginprobe.exe` cũ, build lại |
| `ORG_SCRIPTCALL_DECODE_FAIL` hoặc `ORG_KIN_CALLBACK_DECODE_FAIL` | **Bảng tag Lua codec sai** — đây là giả định DUY NHẤT chưa kiểm chứng được từ mã nguồn | Lấy trường `hex=` trong dòng log, đối chiếu bảng ở [02 §1](02-payload-protocol.md). Sửa `gsscript/value.go` |
| `ORG_KIN_BASEINFO_PARSE_FAIL` / `ORG_TONG_ALLKIN_PARSE_FAIL` | Offset struct lệch | Đối chiếu `hex=` với bố cục ở [02 §4/§5](02-payload-protocol.md) |
| `ORG_STATE state=wait_self reason=wait_camp` | Nhân vật chưa chọn phe | Chọn phe trong game rồi đăng nhập lại |
| `ORG_STATE state=wait_self reason=leader_level` | Tộc trưởng dưới cấp 50 | Lên cấp |
| `ORG_STATE state=wait_party reason=wait_members` lặp mãi | Không đủ 3 người đủ điều kiện online | Kiểm cấp/phe/đã có tộc của những người STT nhỏ nhất |
| `ORG_PARTY_RELEASED reason=assemble_timeout` lặp | PT không gom đủ | Xem `TEAM_SELF_INFO` — thường là tên thành viên chưa về kịp |
| `ORG_TRAVEL_DESTINATION_NOT_FOUND` | Không tìm thấy dòng "Dương Châu Phủ" | Trường `options=` in cả danh sách; đối chiếu `station.txt` |
| `ORG_TRAVEL_DRIVER_NOT_VISIBLE` lặp | Chưa thấy NPC template 2597 | Bot đang ở map khác 24, hoặc chưa nhận đủ gói đồng bộ NPC |
| `ORG_CASH_REQUESTED` lặp, `cash` không tăng | Script Lua trên server là bản CŨ | Chép lại `bot_item_grant.lua`, khởi động lại GS |
| `ORG_KIN_CREATE_TIMEOUT` mà không có `ORG_KIN_SYNC` | Server từ chối tạo tộc | **Tìm dòng `DIALOG_RECEIVED` ngay trước đó** — server báo lý do bằng `Dialog:Say`, đó mới là nguyên nhân thật |
| `ORG_BLOCKED reason=office_drift_*` | Chức vụ đang do người ngoài cấu hình giữ | Cố ý dừng. Sửa `data.txt`, hoặc bật `BOT_ORG_REPLACE_OFFICE=true` |
| `ORG_BLOCKED reason=member_retired:*` | Có thành viên ở figure 5 | Cố ý dừng; bot không tự hạ chức ai |
| `ORG_INVITE_REJECTED reason=...` | Lời mời không khớp cấu hình | Trường `reason` nói rõ điều kiện nào trượt |
| `ORG_KIN_FULL` | Tộc chạm cap 40 | Xem [06 §4](06-hang-rao-server.md) |
| `GS_PROTOCOL_UNKNOWN id=...` | Bảng kích thước protocol lệch | Chỉ đáng lo nếu id là 204/208/209 |

## 4. Prompt cho session sau

Chép nguyên khối dưới đây, dán kèm file log:

```text
Tiếp tục phase 3 của bot Kiếm Thế: tự lập tộc và bang hội.

Bối cảnh — đọc trước khi làm gì:
- docs/phase3/README.md và toàn bộ thư mục docs/phase3/
- docs/paths.md để biết $GS, $OLDSRC
- Code chính: bot-platform/bot-runtime/{gsscript,gskin,gstong,gsdialog,organization}
  và bot-platform/bot-runtime/botbehavior/{organizer.go,traveler.go}

Trạng thái: đã code xong, build sạch, CHƯA chạy thật lần nào.

Giả định DUY NHẤT chưa kiểm chứng được từ mã nguồn là bảng tag của Lua codec
trong gsscript/value.go. Chỉ tag 's' và '{' đã chứng minh được từ
$OLDSRC/gameworld/coregroup/protocol/kprotocolmgr.cpp:5285. Các tag còn lại
(N F T, '0'..'9', b w d n, ';' '}') dựng theo tài liệu khảo sát.

Tôi đính kèm log của một lần chạy thật, từ lúc gọi nhân vật online tới lúc dừng.

Việc cần làm:
1. Đối chiếu log với chuỗi mong đợi ở docs/phase3/07-kiem-thu.md §2 và bảng
   chẩn đoán §3. Nói rõ chuỗi đi được tới bước nào rồi dừng ở đâu.
2. Nếu có ORG_SCRIPTCALL_DECODE_FAIL hoặc ORG_KIN_CALLBACK_DECODE_FAIL: giải mã
   tay trường hex= để xác định tag nào lệch, rồi sửa gsscript/value.go.
3. Nếu ORG_KIN_CREATE_TIMEOUT mà không có ORG_KIN_SYNC: tìm dòng
   DIALOG_RECEIVED ngay trước đó — server báo lý do từ chối bằng Dialog:Say.
   Đối chiếu chuỗi đó với $GS/script/kin/kinnpc.lua để biết điều kiện nào trượt.
4. Mọi giả thuyết phải kiểm chứng lại từ $OLDSRC hoặc script server đang chạy
   trước khi sửa code. Không đoán từ tên hàm hay tên biến.
5. Sửa xong thì chạy `go build ./...` và `go vet ./...` trong bot-platform.

Ràng buộc:
- KHÔNG viết file test mới. Tôi test trực tiếp trên server, chỉ cần build được.
- Chỉ mở Ghidra khi log chứng minh payload dựng từ old_src thật sự sai.
- Không đưa username/password vào log, tài liệu hay code.
- Cập nhật docs/phase3/ theo những gì lần chạy thật cho thấy, đặc biệt là
  01-kiem-chung.md §5 nếu bảng tag Lua được xác nhận hoặc phải sửa.
```

## 5. Lệnh lọc log nhanh

```powershell
# Toàn bộ dòng của phần tổ chức
Select-String -Path phase3.log -Pattern '^ORG_' | Select-Object -ExpandProperty Line

# Chỉ lỗi
Select-String -Path phase3.log -Pattern 'FAIL|BLOCKED|TIMEOUT|REJECTED|UNKNOWN'

# Một nhân vật
Select-String -Path phase3.log -Pattern 'role=QuáchTĩnh'
```
