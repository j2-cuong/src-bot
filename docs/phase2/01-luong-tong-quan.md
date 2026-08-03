# Luồng tổng quan — từ lúc vào game tới lúc mặc xong đồ

Bốn giai đoạn, chạy tuần tự, **không giai đoạn nào bỏ qua được**.

```text
            [đã vào game, đã nhận đủ s2c_syncitem]
                          |
        ┌─────────────────┴─────────────────┐
        │ G0  Chuẩn bị                      │  đọc nFaction / nRouteId / bySex / level
        └─────────────────┬─────────────────┘  tìm Túi Tân Thủ {18,1,351,1} trong túi
                          |
        ┌─────────────────┴─────────────────┐
        │ G0.5  Gắn 3 túi mở rộng 15 ô      │  3 × c2s_switchitem -> emROOM_EXTBAGBAR
        │       lên thanh gắn túi           │  nới chỗ chứa cho 11 món ở G3
        └─────────────────┬─────────────────┘
                          |
        ┌─────────────────┴─────────────────┐
        │ G1  Nhập môn                      │  useitem -> "Gia nhập môn phái (12 phái)"
        │     nFaction: 0 -> 1..12          │  -> chọn phái -> "Sư phụ, xin nhận..."
        └─────────────────┬─────────────────┘  ⚠ RỜI TỔ ĐỘI
                          |
        ┌─────────────────┴─────────────────┐
        │ G2  Chốt hệ phái                  │  c2s_fightskill_extend sub 101
        │     nRouteId: 0 -> 1 hoặc 2       │  cần điểm kỹ năng > 0
        └─────────────────┬─────────────────┘  ⚠ KHÔNG ĐỔI LẠI ĐƯỢC tới cấp 60
                          |
        ┌─────────────────┴─────────────────┐
        │ G3  Nhận đồ                       │  useitem -> "Hỗ Trợ Tân Thủ" -> "Trang Bị 5x"
        │     +10 trang bị +1 mật tịch      │  -> phái -> hệ phái
        └─────────────────┬─────────────────┘  ⚠ CHỈ MỘT LẦN (task 3022)
                          |
        ┌─────────────────┴─────────────────┐
        │ G4  Mặc lên                       │  11 × c2s_switchitem
        └───────────────────────────────────┘
```

---

## G0 — Chuẩn bị

| Cần | Lấy từ | Chi tiết |
|---|---|---|
| `bySex`, `nFaction`/`nRouteId` **ban đầu** | `s2c_synccurplayer` (68), byte 34–35 | [02 §8](02-payload-protocol.md#8-s2c_synccurplayer--68--đọc-trạng-thái-môn-phái-của-chính-mình) |
| `nFaction`/`nRouteId` **sau khi đổi** | `s2c_playerfactiondata` (124) | [02 §8.1](02-payload-protocol.md#81-s2c_playerfactiondata--124--báo-đổi-môn-phái--hệ-phái) |
| Điểm kỹ năng còn lại | `s2c_synccurplayer` (68), byte 7..8 | |
| Cấp độ | `KNPC_SYNC` của entity mình, byte 11..12 bit 4–11 | [02 §9](02-payload-protocol.md#9-cấp-độ-nhân-vật--knpc_sync) |
| Vị trí Túi Tân Thủ | `Inventory.Find(Template{18,1,351,1})` | đã có sẵn ở `bot-runtime/gsitem` |
| Số ô trống | đếm từ `Inventory` | **cần ≥ 20** cho G3 |

Nhánh rẽ:

- `nFaction != 0` ⇒ bỏ G1.
- `nRouteId != 0` ⇒ bỏ G2.
- Không tìm thấy túi ⇒ **dừng cả phase**, ghi log. Nhân vật tạo trước khi `playerevent.lua:173` tồn tại thì không có túi và không có đường nào khác lấy.
- `< 20` ô trống ⇒ dừng trước G3 (G1/G2 vẫn chạy được).

---

## G0.5 — Gắn túi mở rộng

`playerevent.lua:182` cấp cho nhân vật mới **3 túi 15 ô** (`me.AddStackItem(21,6,1,1,{bForceBind=1},3)`), nhưng chúng nằm rời trong hành trang. Chưa gắn lên thanh thì các ô đó chưa tồn tại: server chỉ gọi `ResizeRoom` cho phòng `emROOM_EXTBAG1..3` khi túi được thả vào thanh gắn túi (`KSwitchItem::DropExtBagBar`, `$OLDSRC kswitchitem.cpp:487`).

Vì G3 đòi **20 ô trống** cho 11 món, bước này phải xong trước.

```
c2s_switchitem (85)  pick = (Room, X, Y) của túi mở rộng
                     drop = (4 emROOM_EXTBAGBAR, slot 0..2, 0)
   <- s2c_switchitem (126)  bSuccess
   <- s2c_syncitem (98)     túi chuyển sang Room = 4
```

Cùng gói với mặc đồ, chỉ khác phòng đích. Điều kiện phía server (`KSwitchItem::CheckExtBagBar`, `kswitchitem.cpp:231`):

| Kiểm | Với túi 15 ô |
|---|---|
| `GetExtBagSize` trả về kích thước hợp lệ | 5×3, hợp lệ |
| `CanResize(nWidth, nHeight)` trên phòng đích | Phòng rỗng ⇒ luôn qua |
| `GetBagPosLimit() > 0` ⇒ phải đúng ô | `Pos = -1` trong `extbag.txt` ⇒ **không kén ô** |

`BindType = 2` (`emITEM_BIND_EQUIP`) nên túi bị khoá ngay khi gắn — đó là hành vi bình thường, không phải lỗi.

Khác G1–G4 ở một điểm: **gắn túi trượt thì bỏ qua, không dừng cả phase.** Túi mở rộng chỉ để nới chỗ chứa, thiếu một cái vẫn còn hai.

---

## G1 — Nhập môn

Mọi bước đều là `c2s_playeruseitem` (89) rồi lặp `s2c_playeruiscript` (103) → `c2s_playerselui` (95).

| Bước | Gửi | Nhận | Khớp dòng nào |
|---:|---|---|---|
| 1 | `useitem(room, x, y)` của Túi Tân Thủ | 103, menu gốc | — |
| 2 | `selui(idx)` | 103, 13 dòng | `Gia nhập môn phái (12 phái)` |
| 3 | `selui(faction_id - 1)` | 103, 2 dòng | tên phái, **thứ tự = `faction_id` 1→12** |
| 4 | `selui(0)` | 103, 1 dòng | `Sư phụ, xin nhận của đệ tử một lạy.` |
| 5 | `selui(0)` | — | `Đệ tử xin tuân lệnh` (đóng hộp thoại) |

Kèm theo bước 4→5, server gửi **`s2c_playerfactiondata` (124)** với `byFactionId` mới. **Đó mới là bằng chứng thành công** — và nó là gói *duy nhất*: `s2c_synccurplayer` (68) chỉ tới lúc vào game, nhập môn không làm nó gửi lại ([02 §8.1](02-payload-protocol.md#81-s2c_playerfactiondata--124--báo-đổi-môn-phái--hệ-phái)).

Cây hội thoại, điều kiện, và vì sao chỉ số bước 2 thay đổi: [03](03-gia-nhap-mon-phai.md).

### Ba điều phải nhớ

- **Chỉ số bước 2 không cố định.** Dòng "Gia nhập môn phái" chỉ tồn tại khi `nFaction == 0`, và hai dòng nhập code biến mất khi đã nhận. Phải khớp theo **tiền tố chuỗi sau khi bóc `<color=…>`**.
- **`Join2` gọi `me.LeaveTeam()`** (`menpainpc.lua:339`). Nhập môn **trước** khi cho bot vào tổ đội, hoặc phải vào lại sau.
- Trượt hàng rào (cấp < 10, sai giới tính, camp 5) chỉ nhận một `Dialog:Say` báo lỗi — **không có mã lỗi**. Kiểm lại bằng gói 124.

---

## G2 — Chốt hệ phái

Không đi qua hội thoại. Một gói duy nhất:

```
c2s_fightskill_extend (182)  wLength=12  wProtocol=101  nRouteId=1|2  nSkillId=<skill đầu của route>
```

`nSkillId` tra ở [data/mon-phai-he-phai.csv](data/mon-phai-he-phai.csv) (cột `skill_dau_id`). Cả 24 route đều `ReqLevel = 10`.

Điều kiện: còn ≥ 1 điểm kỹ năng, `nRouteId ∈ {1,2}`, skill thuộc đúng phái+route. Tám hàng rào đầy đủ: [03 §4](03-gia-nhap-mon-phai.md#4-chọn-hệ-phái-route).

Xác nhận: **`s2c_playerfactiondata` (124)** có `byRouteId` mới. `s2c_fightskill_extend` (217) sub 6 báo số điểm còn lại, chỉ là thông tin phụ.

> **Mỗi lần gửi lại gói này mà server chấp nhận là tiêu thêm một điểm kỹ năng thật.** Server trả lời ngay trong cùng lượt xử lý, nên gói 124 không tới nghĩa là lệnh đã trượt chứ không phải đang chậm — gửi thêm chỉ đốt điểm. Giới hạn cứng 2 lần.

> **Chốt route là quyết định vĩnh viễn tới cấp 60.** Route phải nằm trong cấu hình bot, mỗi tài khoản một giá trị định trước. Không random.

---

## G3 — Nhận đồ hỗ trợ

| Bước | Gửi | Nhận | Khớp dòng nào |
|---:|---|---|---|
| 1 | `useitem` Túi Tân Thủ | 103, menu gốc (**giờ thiếu dòng nhập môn**) | — |
| 2 | `selui(idx)` | 103, 3 dòng | `Hỗ Trợ Tân Thủ` |
| 3 | `selui(1)` | 103, 12 dòng | `Trang Bị 5x` |
| 4 | `selui(idx)` | 103, 3 dòng | tên phái — **danh sách khác nhau theo giới tính** |
| 5 | `selui(0|1)` | 11 × `s2c_syncitem` (98) | tên hệ phái |

Danh sách hai giới, tên hệ phái, và bảng ghép sang `route_id`: [04 §2, §4](04-tui-tan-thu-do-ho-tro.md#2-túi-tân-thủ-1813511--cây-hội-thoại).

### Nếu bước 3 không có gói trả về

Đó là triệu chứng của rủi ro `GetPlayerInfoForLadderGC` — [04 §5](04-tui-tan-thu-do-ho-tro.md#5-rủi-ro-số-1-getplayerinfoforladdergc). Không phải lỗi packet của bot. Dừng phase, ghi log, báo người vận hành.

### Cửa một chiều

Task `(3022, 1)` được set trong **từng hàm lá**. Set rồi là hết cơ hội. Chọn phái/hệ ở đây phải khớp với G2 — bộ đồ không đòi route để mặc, nhưng skill và vũ khí phải cùng loại thì nhân vật mới đánh được.

---

## G4 — Mặc lên

11 lần, tuần tự:

```
c2s_switchitem (85)  pick=(Room,X,Y) của món  drop=(0, g_anEquipPos[Detail], 0)
   <- s2c_switchitem (126)      bSuccess
   <- s2c_switchitem_end (141)  đã xử lý xong
   <- s2c_syncitem (98) × 1..2  cập nhật ô
```

Bảng `Detail → ô`, hàng rào server, và 7 điểm phải làm đúng: [05](05-mac-trang-bi.md).

Thứ tự đề nghị: 10 món phòng cụ trước, **vũ khí sau cùng** (mốc cấp cao nhất — `LEVEL = 50` bộ 351, `LEVEL = 100` bộ 2082).

---

## Bảng trạng thái để bot lưu

| Trường | Nguồn chân lý | Không được suy từ |
|---|---|---|
| `đã nhập môn` | `s2c_playerfactiondata` (124) bit 0–3 ≠ 0 | "đã bấm nút", và **không phải** gói 68 |
| `đã chốt hệ phái` | `s2c_playerfactiondata` (124) bit 4–7 ≠ 0 | "đã gửi gói 182" |
| `đã nhận đồ` | có đủ 11 món mới trong `Inventory` | task 3022 (bot không đọc được task) |
| `đã mặc` | `s2c_syncitem` báo `Room == 0` | `s2c_switchitem_end` |

Mọi hàng rào phía server đều **trượt trong im lặng**. Không có gói nào nói "bạn chưa đủ cấp". Chốt trạng thái bằng dữ liệu đồng bộ, không bằng chuỗi hành động đã gửi.

---

## Thứ tự bắt buộc và lý do

| Ràng buộc | Vì sao |
|---|---|
| G0.5 trước G3 | 3 túi 15 ô chỉ nới được chỗ chứa sau khi gắn lên thanh; không có chúng thì gần như chắc chắn thiếu 20 ô trống |
| G1 trước G2 | `AddSkillPoint` lấy `byFactionId` từ nhân vật; chưa nhập môn ⇒ `IsHaveSkill(0, route, skill)` trượt (`knpcskill.cpp:1202-1208`) |
| G1 trước khi vào tổ đội | `Join2` gọi `me.LeaveTeam()` |
| G2 trước G3 **nếu** dùng Túi Quà Hỗ Trợ `{18,1,2082,1}` | Script chặn cứng `nRouteId == 0` |
| G2 trước G3 với Túi Tân Thủ | *Không bắt buộc về mặt code* — nhưng phải làm, để bộ đồ khớp hệ phái đã chốt |
| G3 trước G4 | hiển nhiên |
| ≥ 20 ô trống trước G3 | `trangbitanthu:486`; riêng `nmk()` **không kiểm** ([04 §2](04-tui-tan-thu-do-ho-tro.md#bốn-cái-bẫy-trong-trangbitanthu)) |
