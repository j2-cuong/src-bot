# Hiện thực trong bot

Tài liệu 01–06 mô tả **server làm gì**. File này mô tả **bot làm gì** — code đã viết, chạy ở đâu, bật thế nào.

Trạng thái: **đã code, đã có test, CHƯA chạy thử với server thật.** Kế hoạch kiểm thử ở [06 §5](06-kiem-chung-va-ghidra.md#5-kế-hoạch-kiểm-thử--theo-thứ-tự-dừng-ở-lỗi-đầu-tiên).

---

## 1. Chạy khi nào — lần đăng nhập đầu tiên, khi nhân vật chưa có môn phái

Mốc là **`nFaction == 0` đọc từ gói server**, không phải cờ "phiên này vừa tạo nhân vật".

> **Đổi so với bản đầu.** Bản đầu lấy `roleCreated` làm điều kiện duy nhất, với lý do "ba việc đều một chiều nên không được chạy lần hai". Lập luận đó chặn nhầm chỗ: cửa một chiều nằm ở phía server và đã được chính server canh (task `(3022,1)` cho bộ đồ, `nFaction != 0` cho việc nhập môn, hệ phái khoá tới cấp 60), nên chạy lại **không** hỏng được gì. Cái nó chặn thật là trường hợp thường gặp hơn nhiều: tạo nhân vật xong, rớt mạng trước khi nhập môn — sẽ không bao giờ còn phiên "vừa tạo nhân vật" nào nữa, và nhân vật đó ở lại không phái vĩnh viễn.

`Onboarder.tickWaitReady` quyết định ngay khi có gói đầu tiên (`s2c_synccurplayer`, hoặc `s2c_playerfactiondata` nếu nó tới trước):

| Trạng thái server | Việc làm |
|---|---|
| `nFaction == 0` | Chạy toàn bộ chuỗi |
| `nFaction != 0`, phiên này vừa tạo nhân vật | Chạy tiếp, bỏ qua bước nhập môn (chuỗi đứt giữa chừng ngay lần trước) |
| `nFaction != 0`, `BOT_ONBOARD_EXISTING_ROLE=1` | Như trên |
| `nFaction != 0`, còn lại | `ONBOARD_SKIPPED reason=already_joined`, ngồi im |

`roleCreated` vẫn được `main.go` đặt đúng như cũ (`true` chỉ ở nhánh `ROLE_CREATE_OK`) nhưng bây giờ nó chỉ phục vụ dòng thứ hai của bảng trên.

Ba lớp chặn xếp chồng, chỉ cần một lớp không thoả là Onboarder ngồi im:

| Lớp | Điều kiện | Ở đâu |
|---|---|---|
| 1 | `EnableOnboard` (mặc định bật, tắt bằng `BOT_ONBOARD=0`) | `runtime.go` |
| 2 | Bảng tài khoản có môn phái + hệ phái hợp lệ | `accounts.Validate` |
| 3 | Nhân vật chưa có môn phái (hoặc một trong hai ngoại lệ ở trên) | `tickWaitReady` |

---

## 2. Cấu hình nằm ở bảng tạo nhân vật

Môn phái và hệ phái là **thuộc tính của từng nhân vật**, không phải cấu hình tiến trình — mỗi bot một phái, và chọn rồi không đổi được. Vì vậy chúng nằm cùng chỗ với tên nhân vật và giới tính: `data_account/data.txt`.

Thêm hai cột vào **header**, ở bất kỳ vị trí nào — cột được nhận theo TÊN, không theo thứ tự:

```text
| STT | Nhóm | Tác phẩm | Phe | Bang hội | Username | Password | Tên nhân vật | Giới tính | Môn phái | Hệ phái |
| 001 | 01 | ... | Chính diện | Thiên Minh | botuser01 | ... | Nhân Vật A | Nam | Thiên Vương | Thương Thiên |
| 002 | 01 | ... | Chính diện | Thiên Minh | botuser02 | ... | Nhân Vật B | Nữ  | 5          | 2            |
```

Tên cột nhận được: `Môn phái` / `mon phai` / `faction`, và `Hệ phái` / `he phai` / `route`.

**Tên nhân vật không được chứa chữ số** — `accounts.Validate` từ chối ngay lúc nạp bảng, không để một dòng gõ nhầm đi tới tận Bishop rồi bị từ chối lúc tạo nhân vật. 300 dòng hiện có trong `data.txt` đều hợp lệ.

Giá trị nhận được (`gsfaction.Parse`, `gsfaction.ParseRoute`):

| Ô | Chấp nhận |
|---|---|
| Môn phái | số `1..12`, tên trong `faction.xml` (`Thiên Vương`), hoặc tên trong menu nhận đồ |
| Hệ phái | số `1` hoặc `2`, tên hệ (`Thương Thiên`), hoặc tên menu (`Thiên Vương Thương`) |
| Cả hai | bỏ trống ⇒ bot bỏ qua phần khởi tạo nhân vật, mọi thứ khác chạy như cũ |

Sửa bảng xong phải chạy lại `tools/accountpack` — dữ liệu tài khoản được nhúng vào binary, không đọc file lúc chạy:

```powershell
cd bot-platform
go run ./tools/accountpack
```

Cột `Bang hội` đã có sẵn trong bảng nhưng **chưa được đọc**. Thêm nó đi theo đúng đường của `faction`/`route`: một `case` trong `canonicalColumnName`, một trường trong `accounts.Account`, một trường trong `accountvault.seedRecord`.

### Sai cấu hình chết ngay lúc nạp bảng

`accounts.ValidateFaction` chạy trong `Parse`, tức là lúc `accountpack` đọc file **và** lúc bot khởi động đọc dữ liệu nhúng. Ba lỗi bị chặn:

| Sai | Thông báo |
|---|---|
| Nữ + Thiếu Lâm, hoặc nam + Nga My | `môn phái ... chỉ nhận đệ tử ...` |
| Có môn phái, thiếu hệ phái | `sets a sect without a branch` |
| Môn phái không tồn tại | `không nhận ra môn phái ...` |
| Tên nhân vật có chữ số | `role name ... must not contain digits` |

Chặn ở đây chứ không để server từ chối, vì server từ chối **trong im lặng** — không có gói báo lỗi nào, và lúc đó nhân vật đã tồn tại rồi.

---

## 3. Code mới

### Package mới

| Package | Việc | Test |
|---|---|---|
| `bot-runtime/gsfaction` | Bảng 12 phái × 2 hệ: tên trong hộp thoại nhập môn, tên trong menu nhận đồ, id skill đầu, giới hạn giới tính | Đối chiếu trực tiếp với [data/mon-phai-he-phai.csv](data/mon-phai-he-phai.csv) và [data/gear-tui-tan-thu-351.csv](data/gear-tui-tan-thu-351.csv) |
| `bot-runtime/gschar` | Đọc `s2c_synccurplayer` (68) lấy trạng thái ban đầu, **`s2c_playerfactiondata` (124)** lấy môn phái/hệ phái sau khi đổi, `KNPC_SYNC` (78) lấy cấp độ | Bố cục bitfield, ranh giới 12/2, "chưa biết" ≠ "chưa nhập môn", và bài kiểm chống đúng bug dưới đây |
| `bot-runtime/gsskill` | Dựng `c2s_fightskill_extend` (182) sub 101 | Từng byte của gói 13 byte |

`gsfaction` có hai test đối chiếu bảng trong code với CSV sinh từ server thật. Chúng **tự bỏ qua** khi không tìm thấy thư mục `docs/` (máy chỉ có source vẫn `go test ./...` xanh), nhưng trên máy dev thì bắt được mọi sai lệch — kể cả gõ nhầm một id skill, thứ sẽ khoá nhầm nhánh võ công vĩnh viễn.

### Mở rộng package cũ

| File | Thêm gì |
|---|---|
| `gsitem/equip.go` | Hằng số phòng/ô trang bị, bảng `g_anEquipPos`, `BuildEquip`, `ParseSwitchResult`, `IsBagRoom`, `IsEquipGenre` |
| `gsitem/inventory.go` | `FindID` (tra lại theo id trước mỗi lệnh) và `Snapshot` (duyệt túi theo thứ tự ổn định) |
| `accounts` | Cột `Faction`/`Route` tuỳ chọn + `ValidateFaction` |
| `accountvault` | Hai trường mới đi qua dữ liệu nhúng; `omitempty` để catalog cũ giữ nguyên hình dạng JSON |
| `botbehavior/config.go` | `EnableOnboard`, `OnboardFaction`, `OnboardRoute`, `OnboardHorse`, `OnboardHorseName` và 5 tham số thời gian |

### `botbehavior/onboard.go` — máy trạng thái

20 bước, mỗi bước một gói. Tên bước in ra log ở trường `onboard_phase` của `BOT_STATS`.

```text
wait_ready ──> ext_bags ──> join_root ──> join_pick ──> join_confirm ──> join_ack
                                                                            │
                                                                            v
             gear_wait <── gear_route <── gear_faction <── gear_support <── gear_root
                 │                                                          ^
                 v                                                          │
horse_pick ──> horse_confirm ──> horse_wait ──> equip ──> done   route_verify <── join_verify
     └───────────────┴────────────────┴──────────> equip  (bỏ ngựa, không dừng)
```

**`ext_bags` chạy trước tiên và đó là bắt buộc.** Nhân vật mới được cấp 3 túi 15 ô (`playerevent.lua:182`) nhưng chúng nằm rời trong hành trang, chưa dùng được — phải gắn lên thanh gắn túi thì server mới `ResizeRoom` cho phòng túi mở rộng tương ứng (`KSwitchItem::DropExtBagBar`). Bước nhận đồ đòi **20 ô trống** cho 11 món, nên không nới túi trước là kẹt ngay ở `gear_faction`.

Gắn túi dùng **chính gói `c2s_switchitem`** như mặc đồ, chỉ khác phòng đích: `emROOM_EXTBAGBAR = 4`, ô `0..2`, `byDropY = 0`. Túi 15 ô (`{21,6,1,1}`) có `Pos = -1` trong `extbag.txt` nên không kén ô — gắn vào đâu cũng được.

Khác bước nhập môn ở chỗ: **gắn túi trượt không dừng cả quá trình.** Túi mở rộng chỉ để nới chỗ chứa; thiếu một cái vẫn còn hai. Bot nhớ id đã trượt, trả lại ô cho túi kế tiếp, rồi đi tiếp.

Ô nào đã gửi lệnh gắn được đánh dấu ngay lúc gửi (`barClaimed`), không chỉ dựa vào `s2c_syncitem`: thứ tự `s2c_syncitem` so với `s2c_switchitem` không có gì bảo đảm, mà chọn trúng ô vừa gắn thì lệnh sau sẽ **hoán đổi** hai túi thay vì gắn thêm cái thứ hai.

### `horse_*` — đổi Dây Cương Thần Bí lấy ngựa

Chạy **giữa** bước nhận đồ và bước mặc, không phải sau: con ngựa đổi được cũng đi vào một ô trang bị như mọi món khác, nên để nó có mặt trong túi từ lúc dựng hàng đợi thì cả bộ chỉ cần một lượt mặc.

Bot nhận cả hai bản dây cương đang có trên server — `{18,1,237,1}` và `{18,1,638,1}` (`scriptitem.txt:375` và `:1075`). Hai bản dùng chung class Lua `shenmijiangsheng`, cùng cây hộp thoại hai tầng: chọn 1 trong 4 con → xác nhận "ngựa sẽ tự động khóa" → server `DelItem` dây cương rồi `AddItem` ngựa.

Hai chỗ **không** khớp chuỗi cứng, vì hai bản viết khác nhau:

- **Chọn ngựa**: lấy dòng đầu tiên không phải dòng huỷ. Bốn con cùng yêu cầu cấp 90, cùng thuộc tính, chỉ khác tạo hình — không có gì để cân nhắc. Đặt `BOT_ONBOARD_HORSE_NAME` nếu muốn một con cụ thể; tên không có trong danh sách thì bot vẫn đổi, chỉ log `ONBOARD_HORSE_NAME_ABSENT`.
- **Xác nhận**: thử "Chắc chắn sử dụng" (bản 237) rồi "Được ta chọn con này" (bản 638), không thấy cái nào thì lại lấy dòng không phải dòng huỷ. Dòng huỷ nhận ra bằng tiền tố chung `"Để ta suy nghĩ"`.

Mốc "đã đổi xong" là **số ngựa trong túi tăng lên**, không phải "dây cương đã biến mất": hai gói đó tới rời nhau.

**Bước này hỏng thì bỏ qua, không dừng.** Khác hẳn ba bước trên: đổi ngựa không phải cửa một chiều và không phải điều kiện của bước nào khác. Không có dây cương, hộp thoại không tới, hết giờ chờ ngựa — tất cả đều ra `ONBOARD_HORSE_SKIPPED` rồi đi thẳng tới bước mặc. Bỏ dở bộ trang bị vì một con ngựa là đánh đổi sai. Tắt hẳn bằng `BOT_ONBOARD_HORSE=0`.

### `equip` — mỗi ô trang bị một món

Hàng đợi mặc chọn **một món cho mỗi ô**, không phải mọi món mặc được. Đây là điều kiện đúng đắn chứ không phải tối ưu: sau bước dây cương, túi có hai con ngựa — con cấp 50 nhân vật mới được cấp sẵn (`playerevent.lua:181`) và con cấp 90 vừa đổi. Mặc lần lượt cả hai thì lệnh thứ hai **hoán đổi** con vừa mặc trở lại túi, và con nào nằm trên người là do thứ tự duyệt túi quyết định.

Thang điểm dùng chung với `Equipper` (`scoreCandidate`): yêu cầu cấp trước, rồi độ quý, rồi bậc đồ. Hai nơi chấm điểm khác nhau thì ngay nhịp rà đầu tiên `Equipper` sẽ đổi lại món `Onboarder` vừa mặc.

Ba nguyên tắc, đều ngược với phần bám theo đội trưởng:

**1. Thà dừng còn hơn đoán.** Không tìm thấy dòng cần bấm ⇒ `ONBOARD_ABORTED` và dừng hẳn, không thử lại. Ngoại lệ duy nhất: *mở túi* (chỉ sinh một hộp thoại, vô hại) được thử lại tối đa `OnboardBagRetries` lần.

**2. Xác nhận bằng gói đồng bộ, không bằng "đã bấm nút".** `join_verify` và `route_verify` chờ **`s2c_playerfactiondata` (124)** báo `nFaction`/`nRouteId` đổi. Bấm xong mà server im ⇒ hết giờ ⇒ dừng, chứ không đi tiếp.

> ⚠️ **Bản đầu tiên chờ nhầm gói 68 và sẽ chết ngay ở `join_verify`.** `s2c_synccurplayer` chỉ được gửi từ `KPlayer::SendSyncData_BaseInfo_PlayerAttr`, mà hàm đó chỉ có ba nơi gọi: vào game, `Watch()`, `DisWatch()`. Nhập môn và chốt hệ phái **không** đi qua nó. Gói đúng là 124, gửi thẳng trong `KPlayerFaction::ChangeFactionRoute`. Đã sửa, và có test `TestOnboardDoesNotRelyOnCurPlayerSyncForFactionChange` khoá lại.

**3. Không hard-code chỉ số hộp thoại.** Menu gốc của Túi Tân Thủ thay đổi theo trạng thái — dòng "Gia nhập môn phái" biến mất sau khi nhập môn và mọi dòng sau dịch lên một bậc. Khớp bằng chuỗi.

### Khớp chuỗi hộp thoại — `matchDialogOption`

Ba việc, theo đúng thứ tự này:

1. **Bóc tag.** Chuỗi server gửi còn nguyên `<color=yellow>…<color>`, `<pic=135>`.
2. **Khớp chính xác trước.** "Thiên Vương" vừa là tên một môn phái vừa là tiền tố của "Thiên Vương Thương" — ưu tiên sai là bấm nhầm.
3. **Khớp tiền tố hai chiều sau**, dùng khi server đã cắt dòng còn 100 byte (`KLuaPlayer::LuaSelect`). **Chỉ chấp nhận khi có đúng một dòng khớp**; nhập nhằng thì trả về "không tìm thấy".

---

## 4. Bot giữ quyền điều khiển trong lúc chạy

`Bot.Tick` gọi `onboarder.Tick` **trước** follower và mover. Còn đang chạy thì bot không đi lang thang: hộp thoại script khoá thao tác nhân vật, đi lại giữa chừng vừa vô ích vừa làm rối chuỗi hộp thoại.

`Bot.Handle` phân phối gói 68 và 78 cho `gschar` **trước và không dừng lại** — hai protocol này dùng chung với `gsworld`, dừng ở thành phần đầu tiên nhận là hỏng theo dõi vị trí.

Hộp thoại đi qua follower trước (giữ nguyên hành vi Càn Khôn Phù đang chạy được), rồi mới tới onboarder. Cả hai đều tự kiểm bước của mình nên thứ tự không quan trọng về mặt đúng sai, chỉ là giữ nguyên phần đã chạy thật.

---

## 5. Quyết định tự chọn — cần xác nhận ở session sau

Bốn chỗ tài liệu không nói rõ, đã chọn theo hướng an toàn nhất. Ghi ra đây để review.

| # | Chỗ | Đã chọn | Vì sao | Đổi được không |
|---:|---|---|---|---|
| 1 | Không cấu hình môn phái | Bỏ qua toàn bộ, log `ONBOARD_NOT_CONFIGURED` | Không tự chọn phái thay người dùng: chọn rồi không đổi được | Có — thêm quy tắc chọn theo tên nhân vật |
| 2 | Bước nào thất bại | Dừng hẳn, không thử lại | Chuỗi hộp thoại đã lệch mà bấm tiếp là bấm nhầm | Có — nhưng phải phân biệt lỗi mạng với lỗi logic |
| 3 | Mặc đồ trượt (`bSuccess=0`) | Bỏ món đó, mặc tiếp món sau | Gần như luôn là thiếu cấp hoặc sai giới tính; thử lại vô ích | Có |
| 4 | Thứ tự mặc | 10 món phòng cụ trước, **vũ khí cuối** | Vũ khí có mốc cấp cao nhất trong bộ; trượt thì trượt sau cùng | Không nên |
| 5 | Chọn con ngựa nào | Dòng đầu tiên không phải dòng huỷ | Bốn con cùng yêu cầu cấp 90, cùng thuộc tính, chỉ khác tạo hình | Có — `BOT_ONBOARD_HORSE_NAME` |
| 6 | Đổi ngựa hỏng | Bỏ ngựa, mặc tiếp bộ đồ | Không phải cửa một chiều, không phải điều kiện của bước nào | Không nên |

Hai câu hỏi cần trả lời trước khi chạy thật:

1. **`GetPlayerInfoForLadderGC` có chạy trên GameServer không?** ([04 §5](04-tui-tan-thu-do-ho-tro.md#5-rủi-ro-số-1-getplayerinfoforladdergc)) Nếu không, bước `gear_support` sẽ hết giờ và dừng ở `ONBOARD_ABORTED reason=dialog_timeout`. Phần nhập môn và chốt hệ phái **không** bị ảnh hưởng. Kiểm bằng client thật, 30 giây.
2. **Nhân vật mới có đủ 20 ô trống không?** Sau `OnFirstLogin` túi đã có ngựa, 3 túi mở rộng và vài vật phẩm. Thiếu ô thì bot dừng ở `ONBOARD_ABORTED reason=gear_menu_rejected` kèm nguyên văn thông báo của server.

---

## 6. Đọc log

Một lần chạy trọn vẹn in ra chuỗi này:

```text
ONBOARD_ARMED          faction_id=2 faction=Thiên Vương route_id=1 route=Thương Thiên skill_id=38
ONBOARD_EXTBAG_SENT    slot=0 room=2 x=1 y=0 detail=6
ONBOARD_EXTBAG_OK      slot=0 attached=1
ONBOARD_EXTBAG_SENT    slot=1 ...
ONBOARD_EXTBAG_OK      slot=1 attached=2
ONBOARD_EXTBAG_SENT    slot=2 ...
ONBOARD_EXTBAG_OK      slot=2 attached=3
ONBOARD_EXTBAGS_DONE   attached=3
ONBOARD_BAG_USED       room=2 x=1 y=2 next=join_root
ONBOARD_SELECT         stage=join option=0 want=Gia nhập môn phái
ONBOARD_SELECT         stage=join_faction option=1 want=Thiên Vương
ONBOARD_SELECT         stage=join_confirm option=0
ONBOARD_SELECT         stage=join_ack option=0
ONBOARD_JOINED         faction_id=2                         <- server đã xác nhận
ONBOARD_ROUTE_REQUESTED route_id=1 skill_id=38
ONBOARD_ROUTE_SET      route_id=1                           <- server đã xác nhận
ONBOARD_BAG_USED       next=gear_root
ONBOARD_SELECT         stage=gear option=0
ONBOARD_SELECT         stage=gear_support option=1
ONBOARD_SELECT         stage=gear_faction option=1
ONBOARD_SELECT         stage=gear_route option=0
ONBOARD_GEAR_RECEIVED  items=11
ONBOARD_REINS_USED     room=2 x=0 y=0 particular=638 horses_in_bag=1
ONBOARD_HORSE_PICKED   option=0 name=Mã bài (Ô Vân Đạp Tuyết)
ONBOARD_HORSE_CONFIRMED option=0
ONBOARD_HORSE_RECEIVED
ONBOARD_EQUIP_QUEUED   items=12
ONBOARD_EQUIP_SENT     index=0 slot=horse ...
ONBOARD_EQUIP_OK       slot=horse
...
ONBOARD_DONE           equipped=12 failed=0
```

Sự kiện cần chú ý:

| Log | Nghĩa |
|---|---|
| `ONBOARD_SKIPPED reason=no_faction_configured` | Bảng tài khoản chưa có cột môn phái |
| `ONBOARD_NOT_CONFIGURED` | Như trên, in ra ở tiến trình chính kèm gợi ý sửa |
| `ONBOARD_SKIPPED reason=already_joined` | Nhân vật đã có phái từ phiên trước — không phải lần đăng nhập đầu, ngồi im |
| `ONBOARD_JOIN_SKIP reason=already_joined` | Có phái sẵn nhưng vẫn được chạy tiếp (vừa tạo nhân vật, hoặc bật cờ), bỏ qua bước nhập môn |
| `ONBOARD_HORSE_SKIP reason=no_reins` | Túi không có Dây Cương Thần Bí — bình thường, đi thẳng tới bước mặc |
| `ONBOARD_HORSE_SKIPPED` | Bước đổi ngựa hỏng giữa chừng; bộ đồ vẫn được mặc |
| `ONBOARD_HORSE_NAME_ABSENT` | `BOT_ONBOARD_HORSE_NAME` không khớp dòng nào; bot lấy con đầu tiên |
| `ONBOARD_ABORTED reason=sex_limit` | Cấu hình phái không hợp giới tính — lẽ ra bị chặn từ lúc nạp bảng |
| `ONBOARD_EXTBAG_REJECTED` | Server từ chối gắn một túi mở rộng — không dừng quá trình, bỏ túi đó và đi tiếp |
| `ONBOARD_EXTBAGS_DONE attached=0` | Không gắn được túi nào; nếu thanh chưa đầy thì bước nhận đồ nhiều khả năng sẽ thiếu ô |
| `ONBOARD_ABORTED reason=gear_menu_rejected` | Túi chưa đủ 20 ô trống, hoặc đã nhận đồ rồi (task 3022) |
| `ONBOARD_ABORTED reason=dialog_timeout` | Hộp thoại không tới — nghi `GetPlayerInfoForLadderGC` |
| `ONBOARD_ABORTED reason=no_skill_points` | Hết điểm kỹ năng, không chốt được hệ phái |
| `ONBOARD_EQUIP_REJECTED` | Server từ chối một món, gần như luôn là thiếu cấp hoặc sai giới tính |

`BOT_STATS` mỗi phút có thêm `faction`, `route`, `level`, `onboard_phase`.
