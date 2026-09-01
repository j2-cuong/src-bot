# gamedata — dữ liệu game sao vào repo

Thư mục này là **bản sao nguyên trạng** một phần dữ liệu GameServer, đưa vào repo
để bảng thông số chiêu thức của bot **tái sinh được** và **có version**.

## Vì sao phải có

Bảng cũ `bot-runtime/gsfightplan/data_generated.go` sinh từ 10 tệp CSV ở
`docs/phase6/data/`. Ba vấn đề cùng lúc:

1. `.gitignore` dòng 8 loại `docs/`, nên các CSV **chưa từng được commit**.
2. Thư mục đó **không còn trên đĩa**. Tệp "generated" không tái sinh được.
3. Bộ CSV đó vốn chỉ là **bản demo** người vận hành viết để minh hoạ cách cộng
   điểm, chiêu dùng ở từng cấp và cách trộn delay — nó chưa bao giờ là nguồn
   chân lý về thông số game, nhưng đã bị dùng như thế.

Hậu quả đo được ngày 02/09/2026: **9 chiêu sai tầm đánh**, trong đó hai chiêu bắn
NGOÀI tầm server cho phép nên mọi đòn ở dải đó ăn `RADIUSERR`.

## Nguồn và cách làm mới

Sao từ `D:\Soucre\dev_kiemthe\server\Gameserver\`:

| Trong repo | Nguồn |
|---|---|
| `setting/fightskill/skill.txt` | `setting/fightskill/skill.txt` |
| `script/lib/{lib,calc,tabfile}.lua` | `script/lib/` |
| `script/fightskill/{define,fightskill}.lua` | `script/fightskill/` |
| `script/fightskill/faction/*.lua` | `script/fightskill/faction/` (13 tệp) |

**Lấy bản SERVER, không lấy bản client.** Server là bên áp `RADIUSERR`
(`knpcskill.cpp:559`). Hai bản hiện lệch đúng một dòng: id 93 Âm Phong Thực Cốt,
client 520 / server 600.

Sinh lại bảng:

```
cd bot-platform
go run ./tools/skilldatagen -gamedata ../gamedata \
    -out bot-runtime/gsfightplan/skilltable_generated.go
```

Kết quả hiện tại: `skills=1863 co_ghi_de=75`.

## Đừng sửa tay các tệp ở đây

Chúng là bản sao. Server đổi thì **sao lại rồi chạy lại generator**, đừng vá.
Chính thói quen sửa tay một tệp "generated" là thứ đã tạo ra drift lần trước.
