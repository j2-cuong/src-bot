# Kế hoạch: tự động nhận PT + di chuyển tự nhiên toàn map

> **Đã lỗi thời ở phần §2.3.** Tài liệu này giữ lại làm lịch sử quyết định. Phương án
> "đồ thị waypoint sinh lúc build" đã bị thay bằng việc dùng thẳng dữ liệu tìm đường
> gốc của client (`path.txt`: lưới ô + trạm + bảng next-hop) cộng dữ liệu vật cản
> `region_s.dat`, đóng gói bằng `tools/mapdb` thành `mapdata.db`. Lý do: đồ thị lấy
> mẫu thưa làm mất hành lang hẹp và không biết ô cản hình tam giác. Trạng thái hiện
> tại xem [features.md §12–13](features.md).

- **Phương án 1** — người chơi mời PT thì bot tự động chấp nhận. *(đã chốt)*
- **Phương án 2** — bot đi lại bình thường khắp map (thành thị / khu an toàn), không quẩn quanh một điểm neo.

Chi tiết byte-level: [protocol.md](protocol.md). Đường dẫn file: [paths.md](paths.md).

## Nguyên tắc xuyên suốt

1. **GameServer là tài nguyên khan hiếm.** GS xử lý mọi thứ cho mọi người chơi; bot chết thì thôi, GS chết là hỏng cả server. Mọi lựa chọn thiết kế phải trả lời được: *việc này đẩy thêm bao nhiêu vào GS?* Ưu tiên: tính sẵn lúc build > tính lúc chạy phía bot > hỏi GS.
2. **Đọc thụ động, không hỏi.** Mọi thứ bot cần (vị trí, map, lời mời PT) đều đã được GS broadcast sẵn. Không bao giờ gửi `c2s_requestnpc` / `c2s_requestplayer` / `c2s_requestworld`.
3. **`old_src` chỉ là tham khảo.** Dựng packet theo `old_src`, chạy thử; không được mới mở Ghidra (`GS.gpr` → `GS1.exe`, `Game.exe`). Xem [protocol.md §1](protocol.md#1-old_src-là-tham-khảo-không-phải-chân-lý).
4. **Không khoá logic vào một chỗ dùng.** Xem [§3 Cấu trúc code](#3-cấu-trúc-code-và-tái-sử-dụng) — phần này ràng buộc cách viết, không chỉ là gợi ý.

---

## 0. Điều kiện tiên quyết: sửa bảng kích thước protocol

**Chặn cả hai phương án.**

`loadProtocolSizes()` có 35/158 mục, thiếu **78 protocol cố định** và khai sai kiểu **6 mục**. Gặp ID lạ là tính sai kích thước, buffer không advance, bot mất đồng bộ stream vĩnh viễn ([features.md §7](features.md#7-vào-gameserver-và-giữ-phiên)).

Hôm nay ít lộ vì bot đứng yên chỗ vắng. Bot vừa đi là `83 s2c_npcwalk` (21 byte, không có trong bảng) đến liên tục — cả của chính bot lẫn người xung quanh.

1. Sinh đủ 158 mục từ `enum s2c_PROTOCOL` + `gInitClientProtocolSize()`, `sizeof` theo `#pragma pack(1)`. **Sinh bằng script, commit kèm script** — quá lớn để gõ tay và sẽ phải sinh lại khi server nâng version.
2. Sửa 6 mục sai kiểu về `-1`: `74`, `98`, `201`, `202`, `203`, `217`.
3. `feed()` gặp ID không xác định → **bỏ phần buffer còn lại + log ID** rồi đọc tiếp. Giữ nguyên buffer = lặp lỗi vô hạn.
4. Test parser: nhiều packet trong một frame, packet cắt ngang frame, protocol biến độ dài, ID lạ.

Vì `old_src` có thể lệch bản đang chạy, bảng sinh ra là **giả thuyết**: log mọi ID lạ kèm 8 byte đầu, chạy bot vài giờ ở chỗ đông người, rồi đối chiếu ID nào không khớp. Đó cũng là danh sách cần tra Ghidra.

---

## 1. Phương án 1 — Tự động chấp nhận PT

### Luồng

```text
Người chơi mời bot
  <- 109 s2c_team / btMsgID=13 (S2C_TEAM_INVITE_ADD)
     offset 4 = nIdx (playerID đội trưởng), offset 8 = tên (32 byte)
  -> 83  c2s_team / btMsgID=13 (C2S_TEAM_REPLY_INVITE)
     btResult = 1, nPlayerID = nIdx vừa nhận
  <- 109 / btMsgID=2 (SELF_INFO) chứa dwTeamID  => đã vào nhóm
```

Trường hợp thứ hai — người chơi **xin vào nhóm** của bot (bot đang là đội trưởng): nhận `btMsgID=7` → trả `btMsgID=6` (`bAccept` là `BOOL` **4 byte**). Làm luôn cùng lúc vì dùng chung parser.

### Điều kiện server sẽ từ chối

Từ `KTeamManagerAgent_GS::ProcReplyIvite`:

| Điều kiện | Nếu vi phạm |
|---|---|
| Lời mời còn trong `m_setInvite` | Bỏ im lặng |
| Bot **chưa ở trong nhóm nào** | Dispatcher bỏ ngay |
| Người mời vẫn là đội trưởng | Bỏ |
| Nhóm chưa đủ 6 (`KD_MAX_TEAM_MEMBER`) | `s2c_msgshow` báo `FULL` |
| Nếu bot `INBATTLE`: cùng SubWorld + cùng camp | Bỏ |

`m_setInvite` xoay 2 bucket, đổi mỗi 180 giây ⇒ lời mời sống **180–360 giây**.

### Lưu ý khi hiện thực

- **Không tự suy ra trạng thái nhóm.** Chỉ coi là đã vào nhóm khi nhận `SELF_INFO` (`btMsgID=2`) hoặc `SELF_ADD` (`btMsgID=9`). Server bỏ packet im lặng ở nhiều nhánh — gửi xong mà im là bình thường.
- **Không gửi lại `REPLY_INVITE`.** Đã ở trong nhóm thì reply bị bỏ; spam chỉ tạo dấu hiệu bot và tốn dispatch của GS.
- Theo dõi `dwTeamID` qua `SELF_INFO` và `LEAVE` (`btMsgID=10`) để biết khi nào bot ra khỏi nhóm.
- Mời-qua-tên và mời-qua-ID cho ra **cùng một** packet phía bot → một đường xử lý.
- Trễ ngẫu nhiên **0,5–2 giây** trước khi trả lời. Người thật không bấm đồng ý trong 5 ms.
- Chính sách cấu hình được: tự nhận tất cả / chỉ nhận từ whitelist tên / tắt. Mặc định bật.
- Tải GS: **không đáng kể** — một gói 9 byte cho mỗi lời mời.

**Khối lượng**: nhỏ. Một parser sub-protocol `109`, một builder `83`, một state nhóm nhỏ. Không cần dữ liệu map.

---

## 2. Phương án 2 — Di chuyển tự nhiên khắp map

### 2.1 Vì sao cách ngây thơ sinh ra "điểm neo"

Server **không tìm đường dài hộ client**. `KJXPathFinder` (A*) nằm trong `#ifndef _SERVER`. Phía server `KNpc::ServeMove` chỉ:

- huỷ lệnh nếu đích xa quá `MAX_MOVE_DIS = 5000` MPS;
- bước dần về đích, né vật cản **cục bộ**; né không được thì `DoStand()`.

Bắn điểm ngẫu nhiên rồi để server lo ⇒ đích khuất sau tường thì dừng giữa chừng, đích xa thì bị huỷ thẳng. Nhìn từ ngoài đúng là loanh quanh một chỗ.

### 2.2 Ràng buộc tải GS quyết định thiết kế

Chi phí một lệnh di chuyển, nặng nhất trước ([protocol.md §5.1](protocol.md#51-một-lệnh-di-chuyển-tốn-gì-của-gameserver)):

| Hạng mục | Tỉ lệ với | Ghi chú |
|---|---|---|
| Đánh thức region (`AddNearbyPlayer` → 9 region → `AddActiveRegion`) | **số lần đổi region** | Nặng nhất. Đánh thức AI vốn đang ngủ |
| Broadcast `83 s2c_npcwalk` qua `SendDataToNearRegion` | số lệnh × số người xung quanh | |
| `79 s2c_syncnpcmin` định kỳ | — | Đã chạy sẵn, bot đọc ké **không tốn thêm** |
| Dispatch gói tin | số gói | Rẻ nhất |

Hai hệ quả định hình toàn bộ thiết kế:

1. **Đại lượng cần khống chế là số lần đổi region mỗi phút, không phải quãng đường.** Chặng dài + nghỉ lâu rẻ hơn nhiều chặng ngắn liên tục, dù tổng quãng đường bằng nhau.
2. **Đi trong vùng đã có người chơi thật thì gần như miễn phí**, vì region đó đang active sẵn. Mà người chơi thật cũng tụ ở trung tâm thành — nên "rẻ" và "trông tự nhiên" trùng nhau. Ưu tiên vùng đông người là đúng cả hai mặt.

### 2.3 Lựa chọn: tiền xử lý ngoại tuyến *(chọn)*

Đã cân nhắc hai hướng:

| | A — A* trực tuyến trên lưới ô | B — đồ thị waypoint sinh lúc build |
|---|---|---|
| Tìm đường | Lúc chạy, trên 100k–200k ô | Lúc chạy, trên vài nghìn node |
| Đọc file server lúc chạy | Có (`map_publish` hoặc `pak`) | Không |
| Bảo đảm chặng đi được | Phải tự cắt chặng lúc chạy | Mỗi cạnh đã bảo đảm sẵn |
| Map mới / sửa địa hình | Tự đúng theo | Phải chạy lại tool + build |
| Tải GS | Như nhau | Như nhau |

**Chọn B.** Parser obstacle dù sao cũng phải viết cho cả hai, nên B không phí công; và B khớp mô hình sinh-lúc-build đã có của catalog tài khoản. Runtime nhẹ, tất định, đồ thị review/diff/test được. Khi nào cần map sinh động (phó bản) thì mở rộng sang A bằng chính parser đó — đây là lý do parser phải tách rời, không nhét vào tool.

```text
[build] region_s.dat + info.txt + maplist.txt + .wor
          -> tools/mapgraph -> mapgraph_generated.go
[run]   mapgraph_generated.go -> A* trên đồ thị -> chặng -> c2s_npcrun
```

Cách dựng đồ thị:

1. Lấy vị trí NPC trong `info.txt` làm hạt giống — đã chắc chắn đi được.
2. Rải thêm node trên ô trống theo lưới thưa (4–8 ô) để phủ hết vùng trống.
3. Nối cạnh nếu đoạn thẳng giữa hai node không cắt ô cản (raycast trên lưới) **và** ngắn hơn ngưỡng an toàn (~2000 MPS, dưới `MAX_MOVE_DIS = 5000`).
4. Bỏ thành phần liên thông nhỏ (vùng cụt do lỗi dữ liệu).
5. Gắn nhãn mỗi node: `regionX/regionY`, và cờ "vùng lõi" (gần cụm NPC đông) để bộ chọn đích ưu tiên.
6. Chỉ xuất map có `MapType` ∈ {`village`, `tasksafe`} ở giai đoạn đầu.

### 2.4 Vòng lặp di chuyển

1. **Biết mình ở đâu**: `73 s2c_syncworld` → map; `78 s2c_syncnpc` → vị trí đầu; `79 s2c_syncnpcmin` có `ID` khớp playerID → cập nhật liên tục. Luôn tin server, không nội suy.
2. **Chọn đích** theo ngân sách region (§2.5), ưu tiên node "vùng lõi".
3. **Tìm đường** trên đồ thị → danh sách chặng (mỗi cạnh đã là một chặng hợp lệ).
4. **Gửi từng chặng** `76 c2s_npcrun` / `75 c2s_npcwalk`, đúng quy ước `nOrg`: đang đứng → `0,0`; đang đi dở mà nối chặng → vị trí hiện tại. Sai quy ước này là dấu hiệu bot rõ nhất ở tầng protocol.
5. **Chờ tới nơi**: theo `79 s2c_syncnpcmin`, `wDx`/`wDy` (đọc như `int16` có dấu) về 0 là đã dừng.
6. **Nghỉ** rồi lặp lại.

### 2.5 Ngân sách tải — cấu hình được, mặc định dè dặt

| Tham số | Mặc định đề xuất | Lý do |
|---|---:|---|
| Số region mới mỗi phút / bot | ≤ 2 | Đại lượng đắt nhất |
| Nghỉ giữa hai đường đi | 15–60 s ngẫu nhiên | Kéo giãn nhịp đổi region |
| Độ dài chặng | 1200–2000 MPS | Ít lệnh, vẫn dưới `MAX_MOVE_DIS` |
| Lệnh mỗi chặng | 1 (thêm 1 khi phát hiện kẹt) | Không gửi lại theo chu kỳ |
| Tỉ lệ đích trong "vùng lõi" | ~70 % | Region đó thường đã active |
| Chuyến đi xa | ≤ 1 lần / 10 phút / bot | Đây là thứ đánh thức region ngủ |

Ngân sách phải là **tham số**, có thể siết về gần 0 mà không sửa code. Nên có bộ đếm: số region mới đã vào, số lệnh đã gửi, số lần kẹt — để đo tác động thật thay vì đoán. Triển khai theo bậc: 1 bot → vài bot → cả đàn, quan sát `$GS\log` giữa mỗi bậc.

Nhiều bot cùng map thì lệch pha nhau: seed ngẫu nhiên khác nhau và offset khởi đầu khác nhau, đừng để cả đàn cùng đổi region một lúc.

### 2.6 Lưu ý khác

- **Chống kẹt**: vị trí không đổi sau N giây → bỏ đường hiện tại, chọn đích khác. Không gửi lại cùng lệnh liên tục.
- **Đừng gửi lệnh mỗi frame.** Client thật gửi một lệnh cho mỗi lần bấm chuột.
- Đổi qua lại `walk`/`run`, ngẫu nhiên hoá độ dài chặng và thời gian nghỉ. Đi thẳng tắp chu kỳ đều là dấu hiệu bot dễ thấy nhất bằng mắt.
- **Chỉ chạy ở map `village` / `tasksafe`** giai đoạn đầu. Map `fight` có quái mà bot chưa có logic chiến đấu/hồi sinh.
- **Không đi vào trap**: `info.txt` khai báo điểm dịch chuyển; bước lên là đổi map ngoài ý muốn *và* kéo theo nạp region ở map mới. Loại vùng quanh trap khỏi tập đích; đồng thời bám `73 s2c_syncworld` để phát hiện đã bị đổi map.
- `KProtocolMgr::NpcWalkCommand` có nhánh anti-bot nhưng bị comment trong `old_src` — **xác nhận lại trên `GS1.exe` bằng Ghidra trước khi triển khai rộng**. Chỗ duy nhất trong kế hoạch này thực sự cần Ghidra.

**Khối lượng**: vừa, tách được thành 4 phần độc lập (xem §3).

---

## 3. Cấu trúc code và tái sử dụng

Nhiều thành phần dưới đây sẽ được dùng lại cho các chức năng sau (đánh quái, nhặt đồ, đi theo đội trưởng, làm nhiệm vụ). **Không viết chúng dính vào một mục đích cụ thể.**

### Quy tắc

- **Package thuần dữ liệu không được biết gì về network.** `mapdata` chỉ parse file và trả struct; nó không được import `loginprobe`, không biết bot là gì.
- **Package protocol chỉ build/parse byte, không mở socket.** Đúng theo tiền lệ `bot-runtime/bishop` đang có — giữ nguyên ranh giới đó.
- **Chọn đích, tìm đường, thực thi di chuyển là ba thứ khác nhau.** Đừng gộp thành một `wander()`. Đổi chính sách chọn đích (đi lang thang / đi tới NPC / đi theo đội trưởng) không được đụng tới tìm đường hay thực thi.
- **Tham số vào struct config, không hằng số rải rác trong hàm.** Ngân sách ở §2.5 phải sửa được ở một chỗ.
- **Nguồn ngẫu nhiên tiêm từ ngoài** (`*rand.Rand` truyền vào), không dùng global. Nếu không thì không test được và mọi bot sẽ đồng pha.
- **Tách quyết định khỏi tác dụng phụ.** Hàm quyết định "chặng tiếp theo đi đâu" nên là hàm thuần: vào trạng thái, ra hành động. Việc gửi socket nằm ở lớp ngoài. Đây là điều kiện để test được mà không cần server.

### Bố cục đề xuất

```text
bot-runtime/
  gsprotocol/          # TÁCH RA khỏi tools/loginprobe
    sizes_generated.go #   bảng 158 mục, sinh bằng script
    stream.go          #   ghép frame -> packet
    codec.go           #   helper đọc/ghi LE, bitfield, chuỗi cố định
  team/                # parse/build sub-protocol 109 & 83, thuần byte
  movement/
    command.go         #   build 75/76/78; parse 83/84/87
    tracker.go         #   vị trí + map hiện tại từ 73/78/79
    planner.go         #   A* trên đồ thị + cắt chặng (hàm thuần)
    policy.go          #   chọn đích + ngân sách region (thay được)
  mapdata/
    obstacle.go        #   đọc region_s.dat -> lưới ô
    coord.go           #   MPS <-> ô <-> region  (dùng ở cả tool lẫn runtime)
    maplist.go         #   maplist.txt, .wor, info.txt
    pak.go             #   đọc map_publish_s.pak
    graph.go           #   kiểu đồ thị waypoint + A*
tools/
  protocolgen/         # sinh sizes_generated.go từ old_src
  mapgraph/            # sinh mapgraph_generated.go từ mapdata/
```

Hai điểm đáng chú ý:

- `gsprotocol` hiện đang nằm trong `package main` của `tools/loginprobe` nên **không tái sử dụng được**. Tách ra là việc nên làm ngay ở bước 1, không để sau.
- `mapdata/coord.go` dùng ở cả tool ngoại tuyến lẫn runtime. Viết một lần, hai nơi import — đừng chép.
- `mapdata` viết đúng tách bạch thì lựa chọn A (§2.3) sau này chỉ là thêm một `planner` khác, không phải viết lại.

---

## 4. Thứ tự thực hiện

| Bước | Việc | Phụ thuộc |
|---|---|---|
| 1 | Tách `gsprotocol` ra package riêng + sinh bảng 158 mục + sửa xử lý lỗi `feed` | — |
| 2 | `movement/tracker.go` — vị trí + map từ `73`/`78`/`79` | 1 |
| 3 | **Tự động nhận PT** (`team/`) | 1 |
| 4 | `mapdata/` — parser obstacle, toạ độ, maplist, pak | — |
| 5 | `tools/mapgraph` — sinh đồ thị waypoint | 4 |
| 6 | `movement/` — planner + policy + vòng thực thi | 2, 5 |
| 7 | Đo tải: bộ đếm region/lệnh/kẹt, triển khai theo bậc | 6 |

Bước 3 độc lập với 4–6 nên làm song song được, và cho kết quả nhìn thấy sớm nhất. Bước 4 không phụ thuộc bước 1 nên cũng chạy song song được.
