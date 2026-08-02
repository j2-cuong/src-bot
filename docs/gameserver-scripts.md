# Script Lua phía GameServer

Tài liệu này liệt kê **mọi thay đổi Lua trên server** phục vụ Bot AI: file nào mới, hàm nào thêm, để làm gì, và chép vào đâu khi dựng lại server.

Đường dẫn viết tắt theo [paths.md](paths.md): `$GS` = `D:\Soucre\dev_kiemthe\Sever\Gameserver`, `$BOT` = `D:\Soucre\dev_kiemthe\src-bot`.

## Tổng quan

| File | Trạng thái | Chiều | Mục đích |
|---|---|---|---|
| `$GS\script\item\class\admincard.lua` | Đã sửa, **đang chạy** | GS → Go | Thẻ Admin gọi bot đăng nhập |
| `$GS\script\botai\bot_item_grant.lua` | Mới, **đã cài** | Go → GS | Cấp Càn Khôn Phù cho bot |

Bản gốc để chép lại: `$BOT\build\gameserver-script\bot_item_grant.lua`.

`admincard.lua` không có bản sao trong repo vì nó là file sẵn có của server bị sửa thêm vào, không phải file do dự án tạo ra. Phần liên quan tới bot được ghi lại đầy đủ ở mục 1 dưới đây để dựng lại được nếu mất.

---

## 1. `admincard.lua` — Thẻ Admin gọi bot

**Vị trí**: `$GS\script\item\class\admincard.lua`
**Lớp vật phẩm**: `admincard`, khai báo ở `$GS\setting\item\001\other\scriptitem.txt` dòng 670 — "Thẻ Admin", template `{18, 1, 22222, 1}`.
**Chiều**: GameServer ghi file → tiến trình Go đọc.

Đây là đường **người quản trị ra lệnh cho bot**. GM dùng Thẻ Admin trong game, chọn menu, script ghi một dòng TSV vào hàng đợi; tiến trình Go quét hàng đợi rồi đăng nhập bot tương ứng.

### Bảng cấu hình thêm vào

| Tên | Dòng | Mục đích |
|---|---:|---|
| `tbAdminCard.BOT_AI_ADMIN_ROLES` | 7 | Danh sách tên nhân vật được phép điều khiển bot. Hiện là `Administrator` và `GameMaster`. |

### Các hàm thêm vào

| Hàm | Dòng | Mục đích |
|---|---:|---|
| `IsBotAIAdmin()` | 38 | Kiểm tra nhân vật đang dùng thẻ có nằm trong `BOT_AI_ADMIN_ROLES` không. Mọi hàm bot khác đều gọi hàm này trước. |
| `OnDialog_BotAI()` | 45 | Mở menu "Điều khiển Bot AI" với 4 lựa chọn: gọi 10 bot, gọi 20 bot, gọi theo tài khoản, gọi theo tên nhân vật. |
| `AskBotAIAccount()` | 60 | Hỏi tên tài khoản bot, tối đa 16 ký tự. |
| `AskBotAIRole()` | 64 | Hỏi tên nhân vật bot, tối đa 31 ký tự. |
| `QueueBotAILogin(szUsername)` | 68 | Đẩy lệnh `LOGIN_ACCOUNT` vào hàng đợi. |
| `QueueBotAIRole(szRoleName)` | 72 | Đẩy lệnh `LOGIN_ROLE` vào hàng đợi. |
| `QueueBotAIBatch(nCount)` | 76 | Đẩy lệnh `LOGIN_BATCH` vào hàng đợi; chỉ nhận 10 hoặc 20. |
| `QueueBotAICommand(szAction, szTarget, szDescription)` | 85 | **Hàm lõi**: kiểm quyền, làm sạch tham số, sinh request id, rồi `KFile.AppendFile` vào hàng đợi. |

Ngoài ra `OnUse()` (dòng 13) có thêm nhánh: nếu `IsBotAIAdmin() == 1` thì hiện thêm mục "Điều khiển Bot AI" trong menu chính của thẻ.

### File hàng đợi

```text
$GS\bot-control\commands_gs_<serverID>.tsv
```

Định dạng 8 cột, phân tách bằng tab:

```text
v1  requestId  action  target  adminAccount  adminRole  serverId  issuedAtUnix
```

`requestId` do script sinh theo dạng `<thời gian>-<serverId>-<playerId>-<số thứ tự>`. Phía Go kiểm lại quyền (`adminRole` phải là `Administrator` hoặc `GameMaster`) và mốc thời gian trong khoảng ±5 phút, nên script bị sửa cũng không vượt qua được vòng kiểm tra thứ hai.

---

## 2. `bot_item_grant.lua` — Cấp Càn Khôn Phù cho bot

**Vị trí cần chép tới**: `$GS\script\botai\bot_item_grant.lua`
**Bản gốc**: `$BOT\build\gameserver-script\bot_item_grant.lua`
**Chiều**: tiến trình Go ghi file → GameServer đọc.
**Trạng thái**: đã cài. Khi dựng lại server phải cài lại theo mục 2.3.
**Tên module**: `Item.tbBotItemGrant` (không phải global riêng — xem mục 2.3).

Đây là đường **bot xin đồ**. Khi bot cần dịch chuyển tới đội trưởng ở map khác mà túi hết Càn Khôn Phù, nó ghi một dòng yêu cầu; script này quét file rồi gọi `AddItem`.

Cố ý **không dùng gói tin**: nếu bot xin đồ bằng một protocol thì client nào cũng gửi được protocol đó. Đi qua file trên máy server thì người chơi thật không có đường nào chạm tới.

### 2.1 Các hàm

| Hàm | Mục đích |
|---|---|
| `Item.tbBotItemGrant:Start()` | Nạp danh bạ + danh sách đã xử lý, bật `Timer` quét mỗi 3 giây. Gọi một lần lúc GameServer khởi động. |
| `Item.tbBotItemGrant:Stop()` | Tắt bộ đếm giờ, dùng để vô hiệu hoá tính năng mà không phải khởi động lại server. |
| `Item.tbBotItemGrant:LoadRoster()` | Nạp `bot_roster.tsv` — danh sách tên nhân vật bot. Nạp lại mỗi 60 giây. |
| `Item.tbBotItemGrant:LoadProcessed()` | Nạp lại id đã xử lý từ `grants_done.tsv`. **Bắt buộc**: nếu chỉ nhớ trong RAM thì mỗi lần GS khởi động lại sẽ cấp lại toàn bộ dòng còn sót. |
| `Item.tbBotItemGrant:LoadOnline()` | Nạp `bot_online.tsv` — nhịp tim phiên game do Go ghi. |
| `Item.tbBotItemGrant:IsBotSessionAlive(szRoleName, nNow)` | Kiểm tra nhịp tim của một nhân vật còn tươi không (dưới 20 giây). |
| `Item.tbBotItemGrant:OnTimer()` | Mỗi 3 giây: nạp lại các bảng rồi duyệt từng dòng yêu cầu. |
| `Item.tbBotItemGrant:ProcessRow(tbRow, nNow)` | **Hàm lõi**: chạy đủ 5 lớp kiểm tra rồi mới `pPlayer.AddItem`. |
| `Item.tbBotItemGrant:AppendDone(...)` | Ghi id đã xử lý vào `grants_done.tsv` để Go dọn file và để `LoadProcessed()` dùng lại sau khi restart. |

### 2.2 Năm lớp kiểm tra trong `ProcessRow`

| Lớp | Kiểm tra | Vì sao |
|---:|---|---|
| 1 | Vật phẩm nằm trong `tbAllowedItem` | Chỉ `{18,1,85,1}` và `{18,1,91,1}` (Càn Khôn Phù). Kênh có bị lạm dụng cũng không đúc được đồ khác. |
| 2 | Tên nhân vật có trong `bot_roster.tsv` | Không cấp nhầm cho người chơi thật. |
| 3 | **Nhịp tim phiên Go còn tươi** | Kiểm theo tên nhân vật là chưa đủ: người thật đăng nhập vào chính tài khoản bot sẽ điều khiển đúng nhân vật đó. Một tài khoản chỉ đăng nhập được một lần, nên người thật vào ⇒ bot bị đẩy ra ⇒ nhịp tim tắt trong ≤20 giây ⇒ khoá lại. |
| 4 | Số lượng ≤ 5, mỗi nhân vật cách nhau ≥ 60 giây | Chặn vòng lặp xin liên tục nếu có gì đó sai. |
| 5 | Yêu cầu trong ±5 phút, id chưa từng xử lý | Chặn phát lại yêu cầu cũ. |

Lớp 3 cố ý **không** đánh dấu đã xử lý khi trượt: bot rớt mạng tạm thời thì vòng sau vẫn cấp được, còn nếu người thật đang giữ tài khoản thì yêu cầu tự hết hạn theo lớp 5.

### 2.3 Cách cài — 2 bước

**Bước 1** — tạo thư mục `$GS\script\botai\` rồi chép file vào:

```text
$BOT\build\gameserver-script\bot_item_grant.lua
   ->  $GS\script\botai\bot_item_grant.lua
```

**Bước 2** — thêm vào **cuối** file `$GS\script\preload\preload_gs.lua`:

```lua
Require("\\script\\botai\\bot_item_grant.lua");
```

`preload_gs.lua` là danh sách nạp module của GameServer — mọi module khác đều đăng ký ở đó.

**Không được tạo biến global mới.** `script\preload.lua` gắn metatable lên `_G` chặn mọi global lạ (chỉ cho `it`, `him`, `me`); global hợp lệ phải khai báo sẵn trong `$GS\setting\scripttable.txt` từ trước khi khoá. Vì vậy module này gắn vào `Item` đã có sẵn:

```lua
Item.tbBotItemGrant = Item.tbBotItemGrant or {};
local tb = Item.tbBotItemGrant;
```

Đúng cách `qiankunfulogic.lua` dùng `Item.tbQianKunFu`. Nếu đặt tên global riêng, GameServer sẽ báo `Attempt create global value` và bỏ luôn file.

**Không phải gọi `Start()` bằng tay.** Cuối script có dòng:

```lua
ServerEvent:RegisterServerStartFunc(tb.Start, tb);   -- tb = Item.tbBotItemGrant
```

Đây là cách các module khác của server đang dùng (`achievement_base.lua`, `qinshihuang_gs.lua`, `domaintask_gs.lua`...). GameServer khởi động là tự chạy.

Dòng `Require` phải nằm **sau** dòng nạp `serverevent.lua` (dòng 9 của `preload_gs.lua`) vì script cần `ServerEvent` đã tồn tại. Thêm vào cuối file là an toàn.

Chưa cài thì bot vẫn chạy bình thường, chỉ là log `GRANT_REQUESTED` rồi không bao giờ thấy phù về túi.

Kiểm tra đã cài đúng: console GameServer in `[BotItemGrant] da bat, quet moi 3s` lúc khởi động.

### 2.4 Tham số chỉnh được ở đầu file

| Tên | Mặc định | Ý nghĩa |
|---|---:|---|
| `nPollSeconds` | 3 | Nhịp quét file yêu cầu |
| `nMaxCount` | 5 | Số lượng tối đa mỗi lần cấp |
| `nMaxAgeSeconds` | 300 | Yêu cầu cũ hơn mức này bị bỏ |
| `nPerRoleCd` | 60 | Giãn cách tối thiểu giữa hai lần cấp cho một nhân vật |
| `nRosterReload` | 60 | Chu kỳ nạp lại danh bạ bot |
| `nHeartbeatMax` | 20 | Nhịp tim cũ hơn mức này coi như phiên bot đã chết |

---

## 3. Các file trao đổi trong `$GS\bot-control\`

| File | Ai ghi | Ai đọc | Nội dung |
|---|---|---|---|
| `commands_gs_<id>.tsv` | `admincard.lua` | Go | Lệnh gọi bot đăng nhập |
| `grants.tsv` | Go | `bot_item_grant.lua` | Yêu cầu cấp vật phẩm |
| `bot_roster.tsv` | Go | `bot_item_grant.lua` | Danh sách tên nhân vật bot |
| `bot_online.tsv` | Go | `bot_item_grant.lua` | Nhịp tim phiên game, làm mới mỗi 5 giây |
| `grants_done.tsv` | `bot_item_grant.lua` | Go | Id yêu cầu đã xử lý |
| `loginprobe.queue-state.bin` | Go | Go | Checkpoint đọc hàng đợi lệnh, mã hoá DPAPI |

Mỗi file chỉ có **một người ghi duy nhất**, nên không có tranh chấp ghi giữa Go và Lua.

Thư mục này do tiến trình Go tự tạo nếu chưa có. Xoá nó thì Go tạo lại, nhưng các yêu cầu đang treo sẽ mất — không sao, bot sẽ xin lại.

---

## 4. Khi dựng lại server

1. Chép `admincard.lua` (giữ nguyên phần bot ở mục 1) vào `$GS\script\item\class\`.
2. Bảo đảm `scriptitem.txt` vẫn có dòng "Thẻ Admin" với `ClassName = admincard`.
3. Chép `bot_item_grant.lua` và thêm dòng `Require` vào `preload_gs.lua` theo mục 2.3.
4. Kiểm tra `$GS\bot-control\` tồn tại và tiến trình Go ghi được vào đó.
5. Chạy `loginprobe.exe`, xác nhận log `ITEM_GRANT_OK` có `roster=<số bot>`.
