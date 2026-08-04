# Phương án khắc phục

Xếp theo thứ tự làm, không theo thứ tự đánh số ở [02](02-diem-dut-gay-logic.md). Mỗi mục ghi **chỗ sửa**, **cách sửa**, và **cách biết là đã ăn** (chỉ số kiểm chứng ở [06](06-do-luong-va-kiem-thu.md)).

Nguyên tắc chung cho cả phase: **mọi giới hạn mới phải là giới hạn của CẢ ĐÀN, không phải của một bot.** Toàn bộ [02](02-diem-dut-gay-logic.md) là hệ quả của việc hệ thống chỉ có giới hạn per-bot.

---

## 1. P0 — phải làm trước khi gọi 300 bot

Năm việc. Không cái nào đụng tới giao thức game, nên không cần chạy thử đối chiếu `old_src`.

### 1.1 Cắt file `grants.tsv` / `grants_done.tsv` lúc chạy

> Chữa [02 §9](02-diem-dut-gay-logic.md#9-grantstsv-và-grants_donetsv-không-bao-giờ-bị-cắt-lúc-chạy). Tác động lớn nhất, công sức nhỏ nhất.

**Phía Go** — `bot-runtime/grantqueue/grantqueue.go`:

1. Đếm số dòng đã append (`q.lines`, đã có `q.mu`). Khi vượt ngưỡng (đề xuất **2 000**), chạy một lần **nén**: đọc `grants_done.tsv`, đọc `grants.tsv`, ghi lại `grants.tsv` chỉ với những dòng **chưa** có trong done và **chưa quá `nMaxAgeSeconds` (300 giây)**, rồi ghi lại `grants_done.tsv` chỉ với id còn có thể xuất hiện lại (cũng 300 giây). Dùng `writeFileAtomic` đã có sẵn (`grantqueue.go:250`) nên Lua không bao giờ đọc phải file ghi dở.
2. Hàm nén này chính là chỗ dùng `Completed()` (`grantqueue.go:221`) — hiện đang là **code chết**.
3. Chạy nén trên **goroutine riêng**, không trong `appendLocked`, để không kéo `fsync` vào đường nóng.

Vì `issuedAt` cũ hơn 5 phút đã bị Lua bỏ (`bot_item_grant.lua`, lớp kiểm tra 5), cắt theo mốc 300 giây là **không mất mát thông tin**.

**Phía Lua** — `bot_item_grant.lua`:

4. Thêm trần cứng số dòng mỗi lần quét (đề xuất `nMaxRowsPerPoll = 200`). Vượt thì bỏ phần còn lại và ghi cảnh báo. Đây là lưới an toàn cuối: kể cả khi Go hỏng, GameServer vẫn không bao giờ phải parse một file khổng lồ trong một khung hình.
5. Giới hạn `tbProcessed` trong RAM theo cùng mốc 300 giây thay vì giữ mãi.

**Biết là đã ăn**: `grants.tsv` và `grants_done.tsv` giữ nguyên kích thước sau 8 giờ chạy.

### 1.2 Sửa phát hiện kẹt: đếm theo GÓI ĐẾN, không theo đồng hồ

> Chữa [02 §3](02-diem-dut-gay-logic.md#3-phát-hiện-kẹt-giả-vì-đói-gói-đồng-bộ) — nguồn tải tự khuếch đại lớn nhất.

**`bot-runtime/gsworld/tracker.go`** — thêm một bộ đếm song song với `selfJumps` đã có:

```go
// selfSyncs đếm số lần server gửi về MỘT vị trí mới của chính bot, qua bất kỳ
// gói nào (78, 79, 80, 193). Đây là đồng hồ THẬT của việc theo dõi vị trí:
// server không hứa nhịp nào, nó phát 1 gói mỗi 2 khung hình cho mỗi region
// nên chu kỳ là 2N/18 giây.
selfSyncs uint64
```

Tăng nó ở cả bốn chỗ đang gán `w.self = entity; w.hasSelf = true` (`tracker.go:132-134, 225-228, 265-268, 302-306`), cộng một getter `SelfSyncs()`.

**`bot-runtime/botbehavior/mover.go:519-528`** — đổi điều kiện lấy mẫu:

```go
// TRƯỚC: lấy mẫu mỗi giây theo đồng hồ tường
if now.Sub(m.lastSample) >= time.Second { ... }

// SAU: lấy mẫu mỗi khi server thực sự báo một vị trí mới
if syncs := m.world.SelfSyncs(); syncs != m.lastSyncSeen {
    m.lastSyncSeen = syncs
    if self.Position == m.lastSeen { m.sameCount++ } else { m.sameCount = 0; m.lastSeen = self.Position }
}
```

Như vậy `StuckSamples = 4` trở thành "**4 lần server báo vị trí mà vị trí không đổi**" — đúng ý định ban đầu, và **miễn nhiễm với mật độ region**.

Còn `LegTimeout = 25 s`: giữ nguyên làm lưới an toàn nhưng nới theo chu kỳ quan sát được. Ước lượng chu kỳ bằng trung bình trượt khoảng cách giữa hai lần `selfSyncs` tăng, rồi dùng `max(LegTimeout, 3 × chu kỳ quan sát)`. Ghi chu kỳ đó vào `BOT_STATS` (`sync_period_ms`) — nó là **chỉ số mật độ region tốt nhất** mà bot có thể tự đo, và [04 §2.3](#23-điều-khiển-mật-độ-thay-vì-điều-khiển-số-bot) dùng lại nó.

**Biết là đã ăn**: trong `BOT_STATS`, tỉ lệ `stuck / legs_sent` tụt từ gần 1,0 xuống dưới 0,05.

### 1.3 Đọc `s2c_npcrun` / `s2c_npcwalk`

> Chữa [02 §4](02-diem-dut-gay-logic.md#4-không-đọc-s2c_npcrun--s2c_npcwalk). Bổ trợ trực tiếp cho 1.2.

Thêm vào `gsworld.World.Apply` nhánh cho `83` / `84` / `87`. Bố cục `NPC_RUN_SYNC` 13 byte (`$OLDSRC\gameworld\include\protocol\kprotocol.h:280-289`):

| Offset | Kích thước | Trường |
|---:|---:|---|
| 0 | 1 | `84` |
| 1 | 4 | `ID` (npc id) |
| 5 | 4 | **`nMpsY`** |
| 9 | 4 | **`nMpsX`** |

> **Y đứng trước X** — đúng cái bẫy đã có ở `NPC_POS_SYNC` (`tracker.go:271`). Đây là chỗ dễ sai nhất của thay đổi này.

Gói này mang **đích**, không phải vị trí hiện tại. Nên:

- Đặt `entity.DeltaX/DeltaY` theo hướng `(đích − vị trí đang biết)` để `Entity.Moving()` đúng ngay lập tức thay vì phải chờ `NormalSync`.
- **Không** ghi đè `entity.Position`.
- Với `id == selfID`: đây là **xác nhận server đã chấp nhận lệnh chạy**. `Mover` dùng nó để đặt `legAcked = true`. Không có nó sau ~1 giây nghĩa là server đã **huỷ** lệnh (`KNpc::ServeMove` huỷ khi đích xa quá `MAX_MOVE_DIS = 5000` trên một trục) — hiện nay bot không phân biệt được trường hợp này với "chưa có gói vị trí mới", và đó là một lớp chẩn đoán bị thiếu hoàn toàn.

Giới hạn phải ghi rõ trong code: gói này **không** có nhánh gửi thẳng cho đồng đội (khác `NormalSync`, `knpc.cpp:5518-5555`) và bị trần `MAX_BROADCAST_COUNT = 100` (`knpc.cpp:3238`). Nên nó **chỉ đáng tin cho chính mình**; với đội trưởng nó là món quà thêm, không phải nguồn có thể dựa vào.

### 1.4 Ngân sách toàn đàn cho `c2s_requestnpc`, và ngừng xoá `fullSynced`

> Chữa [02 §5](02-diem-dut-gay-logic.md#5-c2s_requestnpc-không-có-ngân-sách-toàn-đàn) và [§6](02-diem-dut-gay-logic.md#6-fullsynced-bị-xoá-theo-s2c_npcremove).

Ba thay đổi, cùng nhau đưa 1 200 gói/giây xuống dưới 50.

**(a) Thu hẹp điều kiện xin** — `botbehavior/bot.go:168-211`. Hiện nay bot xin full sync cho **mọi** npc id lạ thấy trong `syncnpcmin`. Nhưng nó chỉ **cần** đúng một liên kết: npc id của đội trưởng. Đổi điều kiện thành:

```text
chỉ xin khi:  EnableFollowLeader
          &&  team.InTeam()
          &&  !world.KnowsPlayer(team.LeaderID())
```

Đồng thời hạ `maxNpcRequestsInFlight` từ 20 xuống **3** và nới `npcRequestRetry` từ 5 s lên **15 s** ⇒ 4 gói/s/bot → **0,2 gói/s/bot**.

**(b) Ngừng xoá `fullSynced` khi rời tầm nhìn** — `gsworld/tracker.go:331`. Bỏ dòng `delete(w.fullSynced, id)`. Lý do giữ nó vốn không có: `fullSynced` chỉ dùng để **khỏi hỏi lại**, và việc gán lại npc id cho người khác đã được `applyNpcSync` xử lý đúng ở `tracker.go:208-213`. Xoá theo bản đồ mới (`applyWorldSync:174`) là đủ, và đó đã là hành vi hiện tại.

**(c) Ngân sách toàn đàn** — package mới `botbudget` ([05 §3](05-phuong-an-refactor.md#3-lớp-ngân-sách-toàn-đàn-botbudget)). Token bucket dùng chung, đề xuất **50 gói/giây cho cả tiến trình**. Đây là trần cứng: kể cả khi (a) và (b) hồi quy về sau, server vẫn được bảo vệ.

**Biết là đã ăn**: đếm `c2s_requestnpc` phát ra ở `BOT_STATS` mới (`npc_requests`), tổng cả đàn dưới 50/s.

### 1.5 Bộ lọc console không được phép chặn

> Chữa [02 §10](02-diem-dut-gay-logic.md#10-bộ-lọc-console-qua-ospipe-có-thể-treo-toàn-đàn). Đây là rủi ro **treo cả đàn**, phải xử lý trước khi chạy 300 bot dù không liên quan gì tới server.

**`bot-runtime/botlog/botlog.go`** — bỏ `sharedMutex` khỏi đường nóng, thay bằng một hàng đợi có trần và **không bao giờ chặn**:

```text
write()  -> select { case queue <- line: default: atomic.Add(&dropped, 1) }
goroutine ghi -> rút queue, ghi ra đích thật
              -> mỗi 10 giây, nếu dropped > 0 thì in "LOG_DROPPED count=N" rồi reset
```

Trần đề xuất **8 192 dòng**. Mất log lúc quá tải là chấp nhận được; treo 300 bot thì không. Và `LOG_DROPPED` chính là tín hiệu cho biết đang quá tải.

**`tools/loginprobe/consolefilter.go`** — ba sửa nhỏ:

1. Thay `bufio.Scanner` bằng `bufio.Reader` + `ReadString('\n')`: bỏ hẳn giới hạn 1 MiB, tức bỏ hẳn nguyên nhân chết goroutine phổ biến nhất.
2. Nếu vòng lặp đọc vẫn thoát vì lý do gì: ghi lý do ra `os.Stderr` (kênh này **không** đi qua pipe) rồi chuyển sang `io.Copy(io.Discard, reader)` để pipe **không bao giờ** đầy.
3. Rút hết pipe lúc tắt trước khi tiến trình thoát.

**Biết là đã ăn**: chạy thử 300 bot với `BOT_VERBOSE_LOG=1` trong 10 phút mà không bot nào ngừng gửi gói; thấy `LOG_DROPPED` thay vì thấy im lặng.

### 1.6 Sửa ngân sách region — đếm LẦN ĐỔI, không đếm region mới

> Chữa [02 §1](02-diem-dut-gay-logic.md#1-ngân-sách-region-tự-tắt-sau-vài-phút) và [§2](02-diem-dut-gay-logic.md#2-khoá-region-không-mang-map-id).

Mô hình hiện tại sai ngay ở gốc. `KRegion::AddNearbyPlayer` (`kregion.cpp:1384-1457`) chạy **mỗi lần bot bước vào một region**, kể cả region đã từng vào. Chi phí là của **lần chuyển**, không phải của **tính mới**.

`bot-runtime/botbehavior/mover.go:641-653` — thay `visitedRegions` bằng:

```go
// currentRegion là region bot đang đứng ở lần kiểm gần nhất. Mỗi lần giá trị
// này đổi là một lần server phải kích hoạt region mới + 8 region kề.
currentRegion mapdata.RegionIndex
hasRegion     bool
```

`noteRegion` cộng vào `regionsThisWindow` **mỗi khi `currentRegion` đổi**, không tra bảng "đã thăm". Ngân sách `MaxNewRegionsPerMinute` từ đó có hiệu lực vĩnh viễn thay vì tắt sau vài phút.

Giữ `visitedRegions` **chỉ để thống kê**, và đổi khoá sang có map id:

```go
type visitKey struct { MapID int32; Region mapdata.RegionIndex }
```

Vì mặc định `MaxNewRegionsPerMinute = 2` được đặt cho một mô hình đã hỏng, sau khi sửa phải chỉnh lại giá trị: đề xuất **4** cho đi lang thang trong thành thị (một hành trình hangout điển hình băng qua 2–4 region).

---

## 2. P1 — làm ngay sau lần chạy 300 bot đầu tiên

### 2.1 Trần và điều kiện bỏ cuộc cho `APPLY_INFO`

`botbehavior/follow.go:622-640`. Ba thay đổi:

- Nới giãn cách từ 5 s lên **15 s**.
- Thêm trần **6 lần liên tiếp** cho một lần "mất dấu"; hết trần thì ngừng hỏi và ghi `TEAM_REFRESH_GIVE_UP` một lần. Đếm lại từ đầu khi `team.Revision()` đổi hoặc khi thấy lại đội trưởng.
- Đưa qua token bucket dùng chung của `botbudget`, trần đề xuất **10 gói/giây cho cả tiến trình**.

Ở 300 bot: từ ≤60 gói/s xuống ≤10 gói/s, và bot không còn hỏi vĩnh viễn khi đội trưởng thật sự đã offline.

### 2.2 `Spreader` phải thử lại, không bỏ cuộc

`botbehavior/spread.go:83-96`. Thay `s.armed = false` bằng hẹn thử lại: giữ `armed`, đặt `s.since = now` và trả `false` để bot làm việc khác trong lúc chờ. Cho tối đa **5 lần thử**, mỗi lần cách nhau `SpreadReadyTimeout`.

Và nới `SpreadReadyTimeout` từ 20 s lên **45 s**: chu kỳ đồng bộ ở một region 300 người là ~36 giây (xem [03 §1](03-tai-300-bot.md#1-mô-hình-chi-phí-phía-gameserver)), nên 20 giây là ngưỡng **chắc chắn** trượt đúng lúc cần nhất.

### 2.3 Điều khiển MẬT ĐỘ thay vì điều khiển số bot

Đây là thay đổi khái niệm quan trọng nhất của phase, và nó dựa trên chỉ số `sync_period_ms` thêm ở [1.2](#12-sửa-phát-hiện-kẹt-đếm-theo-gói-đến-không-theo-đồng-hồ).

Bot có thể **tự đo** mật độ region mình đang đứng, vì chu kỳ đồng bộ chính là `2N/18`:

```text
N ước lượng ≈ sync_period_ms × 18 / 2000
```

Dùng nó làm tín hiệu phản hồi:

| `sync_period_ms` | N ước lượng | Hành vi |
|---:|---:|---|
| < 2 500 | < 22 | bình thường |
| 2 500 – 5 000 | 22 – 45 | nới `IdleMin/IdleMax` gấp đôi |
| > 5 000 | > 45 | ngừng chọn hangout ở map này; chọn map/điểm khác ở lần lang thang sau |

Đây là thứ duy nhất trong toàn hệ thống **tự điều chỉnh theo tải thật của server** thay vì theo một hằng số đoán trước. Nó cũng làm cho bảng ở [03 §1](03-tai-300-bot.md#điều-ngược-đời-phải-nắm-về-normalsync) trở thành một vòng điều khiển thay vì một sự đánh đổi phải chọn tay.

### 2.4 `MarkOnline` ra khỏi `Bot.Tick`

`botbehavior/bot.go:283-285` + `grantqueue/grantqueue.go:303-347`.

Nhịp tim chỉ cần đúng ở độ phân giải 5 giây (Lua chấp nhận tới 20 giây). Nó không có lý do gì nằm trên đường nóng nhất của hệ thống.

- Trong `Bot.Tick`: chỉ gọi khi `now.Sub(b.lastHeartbeat) >= 5*time.Second`. Cắt hàng nghìn lần giành khoá/giây xuống ~60 lần/giây.
- Trong `flushHeartbeatLocked`: dựng nội dung file **trong khi giữ khoá**, rồi **nhả khoá** trước khi `writeFileAtomic` (`WriteString` + `Sync` + `Rename`). Không bot nào còn phải chờ một lần `fsync`.

### 2.5 Nhịp tiết chế cho `Coordinator.Plan`

`botbehavior/organizer.go:361-366`. Thêm `nextPlanAt` giống `Equipper.nextScan`: gọi `coordinator.Plan` **tối đa 1 lần/giây mỗi bot**, và gọi ngay khi có sự kiện đáng phản ứng (lời mời đến, `team.Revision()` đổi, đổi map).

300 bot × 1 Hz = 300 lần/giây trên khoá coordinator — chấp nhận được, thay vì hàng nghìn.

`DrainEvents` gộp luôn vào lời gọi đó thay vì là một lần khoá riêng.

### 2.6 `mapdata.Library`: bỏ khoá toàn cục khỏi đường nóng

`mapdata/library.go:122-196`. Bốn thay đổi:

1. **`sync.RWMutex`**, đường trúng cache chỉ cần `RLock`.
2. **Bỏ `touch()` khỏi đường trúng cache.** Thay LRU-theo-thứ-tự bằng dấu thời gian `atomic` trên `terrainData` (`loadedAt` đã có sẵn, chỉ cần thêm `lastUsed`); việc chọn nạn nhân để loại bỏ chuyển sang một lần quét ở `evict`. Bỏ hẳn việc cấp phát slice mỗi lần gọi.
3. **`singleflight` cho việc nạp.** Nhả khoá trước khi đọc SQLite + giải nén; nhiều bot cùng cần một tài nguyên thì cùng chờ một lần nạp. Không bot nào giữ khoá qua IO.
4. **Bỏ hẳn cơ chế loại bỏ, giữ luôn toàn bộ địa hình trong bộ nhớ.**

   Đây là thay đổi khuyến nghị **sau khi đo thật** trên `build/bot-platform/mapdata.db` — con số nhỏ hơn hẳn ước lượng trong comment của `library.go:13-14` ("map lớn nhất tốn khoảng 4 MB lưới cộng vài MB bảng next-hop"):

   | Phạm vi | Bộ nhớ thường trú |
   |---|---:|
   | Tài nguyên lớn nhất (`liansaijingjichang_2`, lưới 1376×1408, 525 trạm) | **4,4 MB** |
   | 15 map thành thị/thôn trong bảng `hangoutMaps` (15 tài nguyên riêng) | **8,7 MB** |
   | **Toàn bộ 171 tài nguyên trong `mapdata.db`** | **192,6 MB** |

   Nghĩa là `maxLoaded = 8` **không phải một giới hạn về bộ nhớ** — nó chỉ đang tiết kiệm khoảng 8 MB trong khi trả giá bằng thrash dưới khoá toàn cục. Nạp hết 171 tài nguyên tốn 193 MB, và với 6 GB RAM thì đó là chi phí không đáng bàn.

   Nạp lười vẫn giữ (không nạp trước 193 MB lúc khởi động), nhưng **không bao giờ loại bỏ**. Như vậy `evict()`, `touch()` và mảng `order` biến mất hoàn toàn — cùng với chúng là điểm đứt gãy [02 §13](02-diem-dut-gay-logic.md#13-mapdatalibrary-một-mutex-toàn-cục-qua-cả-io--giải-nén) và toàn bộ chi phí cấp phát trên đường trúng cache. Giữ `BOT_MAP_CACHE` như một van an toàn cho máy nhỏ, mặc định 0 = không giới hạn.

### 2.7 Trần số lần tìm đường đồng thời

`mapdata/route.go` + chỗ gọi. Thêm một semaphore đệm (`chan struct{}` sức chứa `GOMAXPROCS`) quanh `NativePath.Route`. Bot nào không lấy được suất thì bỏ nhịp này và thử lại nhịp sau — nó đang bám đội trưởng, chậm 1 giây không sao; còn để 300 goroutine cùng chạy A\* thì mọi vòng đọc packet đều trễ.

Kèm theo: **cache kết quả tìm đường ngắn hạn**. Follower gọi lại với đích chỉ lệch vài chục MPS rất thường xuyên; một cache khoá theo `(mapID, ô xuất phát, ô đích)` với TTL 10 giây cắt được phần lớn.

Và hạ `defaultNodeBudget` từ 60 000 xuống **20 000** cho các lần gọi của Follower (giữ 60 000 cho hành trình dài của Traveler). Một đường đi 20 000 ô đã là hơn 600 ô lưới theo đường chim bay — xa hơn mọi hành trình bám đội trưởng hợp lý.

Lý do con số này quan trọng hơn vẻ ngoài của nó — **đo thật** bốn cấu trúc mà `route.go:234-239` cấp phát cho một lần tìm đường:

| Ngân sách | Bộ nhớ sống của MỘT lần tìm đường |
|---:|---:|
| 500 ô (hành trình điển hình) | 0,06 MB |
| 2 000 ô | 0,25 MB |
| 20 000 ô | 2,40 MB |
| **60 000 ô (mặc định hiện tại)** | **7,51 MB** |

Nhân với số lần chạy đồng thời:

| Số lần A\* đồng thời | Bộ nhớ sống cùng lúc |
|---:|---:|
| 8 (có semaphore = GOMAXPROCS) | 60 MB |
| 32 | 241 MB |
| **100 (300 bot cùng bám đội trưởng, không có trần)** | **755 MB** |

Với `GOGC` mặc định, heap được phép phình gấp đôi phần sống trước khi thu gom ⇒ đỉnh RSS có thể chạm **~1,5 GB** chỉ vì rác tìm đường. Semaphore + hạ ngân sách đưa con số đó về **~30 MB**. Đây là lý do [2.7](#27-trần-số-lần-tìm-đường-đồng-thời) đáng làm dù không đụng gì tới server.

---

## 3. P2 — nợ kỹ thuật, làm khi có thời gian

### 3.1 Lệnh dừng đàn bot

`controlqueue/command.go` + `controller.go` + `admincard.lua`. Thêm `ActionLogoutBatch` với target `ALL` / `10` / `20` / `100` / `200`, và một `ActionLogoutRole`. Phía controller: giữ thêm một `map[string]context.CancelFunc` song song với `active` để huỷ đúng những worker được chọn.

"Gọi lên 300, thấy server lag, hạ xuống 100" là thao tác vận hành cơ bản. Hiện nay cách duy nhất là giết tiến trình — mà làm vậy thì mất luôn `queue-state.bin` đang ghi dở và toàn bộ trạng thái tổ chức trong RAM.

### 3.2 Đăng ký tài khoản song song và không all-or-nothing

`tools/loginprobe/application.go:229-250`. Chạy `registrar.Ensure` qua một worker pool 8 luồng (`registration.Config` đã đặt `MaxOpenConns = 10`). Và **không** chặn khởi động khi vài tài khoản hỏng: ghi `REGISTER_ERROR` cho từng cái, in tổng kết, rồi chạy tiếp với những tài khoản đã sẵn sàng. Chỉ chặn khi **tất cả** đều hỏng — đó mới là dấu hiệu sai cấu hình DB.

### 3.3 Reset hảo hữu theo cặp, không theo cả tộc

`organization/friendship.go:170-190`. `resetFriendshipGeneration` hiện xoá `friendDone` của **cả tộc** khi một thành viên nối lại. Chỉ cần xoá **những cặp có đầu là chính nhân vật đó** (cả hai chiều), không đụng tới cặp giữa hai người khác.

Thêm một trần toàn đàn: tối đa **20 gói `AddRelation_C2S`/giây cho cả tiến trình** (qua `botbudget`). Hạ 100 giao dịch/giây của GameCenter xuống 20; đợt hảo hữu kéo dài hơn (30 phút thay vì 6 phút) nhưng không còn chặn PT và tộc/bang của người chơi thật.

### 3.4 Giảm cấp phát trong `gsprotocol.Stream`

`gsprotocol/stream.go:57-102`. Ở 15 000+ gói/giây vào, ba chỗ cấp phát trên mỗi gói là đáng kể:

- `packet := make([]byte, size)` mỗi gói → dùng `sync.Pool` hoặc cấp một lần một arena theo frame.
- `packets := make([]Packet, 0, 8)` mỗi frame → giữ slice trong `Stream` và cắt về 0.
- `s.buffer = s.buffer[size:]` chỉ cắt tiến, không bao giờ nén lại → khi `len(buffer) == 0` thì đặt lại `s.buffer = s.buffer[:0]` trên mảng gốc.

Kèm sửa một lỗi đếm nhỏ: nhánh `size < 1 || size > maxPacketSize` (`stream.go:83-91`) tăng `s.desyncs++` rồi gọi `dropBuffer()` — hàm này lại tăng lần nữa. Đếm đôi.

### 3.5 Xác nhận cho `StartAll`

`controller.go:352-357`. `StartAll` với 300 tài khoản là thao tác nặng nhất hệ thống có và nó không có xác nhận, không có ước lượng thời gian, không có nút huỷ. Tối thiểu: in `BOT_BATCH_START` **trước** khi bắt đầu kèm `estimated_ramp_seconds` tính từ `admission`, và tôn trọng huỷ giữa chừng qua 3.1.

---

## 4. Thứ tự làm và tác động ước lượng

| Bước | Việc | Công sức | `SendData`/khung hình của GS sau khi làm |
|---:|---|---|---:|
| — | hiện trạng | — | ~1 100 |
| 1 | [1.1](#11-cắt-file-grantstsv--grants_donetsv-lúc-chạy) cắt file grants | **giờ** | ~1 100 (nhưng bỏ được cú giật 3 giây/lần) |
| 2 | [1.2](#12-sửa-phát-hiện-kẹt-đếm-theo-gói-đến-không-theo-đồng-hồ) + [1.3](#13-đọc-s2c_npcrun--s2c_npcwalk) sửa kẹt giả | **ngày** | ~800 |
| 3 | [1.4](#14-ngân-sách-toàn-đàn-cho-c2s_requestnpc-và-ngừng-xoá-fullsynced) cắt `requestnpc` | **ngày** | ~500 |
| 4 | [1.5](#15-bộ-lọc-console-không-được-phép-chặn) log không chặn | **giờ** | không đổi (chống treo bot) |
| 5 | [1.6](#16-sửa-ngân-sách-region--đếm-lần-đổi-không-đếm-region-mới) ngân sách region | **giờ** | ~450 |
| 6 | [2.1](#21-trần-và-điều-kiện-bỏ-cuộc-cho-apply_info)–[2.3](#23-điều-khiển-mật-độ-thay-vì-điều-khiển-số-bot) P1 phía gói tin | **ngày** | **~350** |
| 7 | [2.4](#24-markonline-ra-khỏi-bottick)–[2.7](#27-trần-số-lần-tìm-đường-đồng-thời) P1 phía tiến trình bot | **ngày** | không đổi (bỏ nút thắt phía bot) |

Sau bước 6, **300 bot nằm trong tầm của GameServer**: ~350 lần `SendData` mỗi khung hình, ngang với khoảng 60–80 người chơi thật hoạt động — mức mà server này vốn được thiết kế để chịu.
