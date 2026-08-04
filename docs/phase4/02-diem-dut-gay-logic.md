# Điểm đứt gãy logic

"Đứt gãy" ở đây nghĩa hẹp: **code chạy đúng ở quy mô nhỏ và sai ở quy mô lớn**, hoặc code có một giả định ngầm mà không chỗ nào kiểm. Không tính lỗi cú pháp hay lỗi biên dịch — `go build` và `go vet` đều sạch.

Mỗi mục ghi rõ **ngưỡng**: từ con số nào trở đi thì bắt đầu sai. Đó là thứ quyết định thứ tự sửa ở [04](04-phuong-an-khac-phuc.md).

## Bảng tóm tắt

| # | Đứt gãy | Mức | Ngưỡng bắt đầu sai |
|---:|---|---|---|
| 1 | Ngân sách region tự tắt sau vài phút | 🔴 | ~5 phút chạy, mọi quy mô |
| 2 | Khoá region không mang map id → đụng nhau giữa các map | 🔴 | bot thứ 2 đổi map |
| 3 | Phát hiện kẹt giả vì đói gói đồng bộ vị trí | 🔴 | **~36 đối tượng/region** |
| 4 | Không đọc `s2c_npcrun`/`s2c_npcwalk` — mất nguồn vị trí nhanh duy nhất | 🔴 | như #3 |
| 5 | `c2s_requestnpc` không có ngân sách toàn đàn | 🔴 | **~80 bot** |
| 6 | `fullSynced` bị xoá theo `s2c_npcremove` → xin lại vĩnh viễn | 🔴 | đông người trong một map |
| 7 | `c2s_team APPLY_INFO` lặp vô hạn, không có trần số lần | 🟠 | ~100 bot trong PT |
| 8 | `Spreader` bỏ cuộc vĩnh viễn đúng lúc cần nhất | 🔴 | ~50 bot cùng điểm hồi sinh |
| 9 | `grants.tsv` / `grants_done.tsv` không bao giờ bị cắt lúc chạy | 🔴 | tăng theo bot × giờ, không có trần |
| 10 | Bộ lọc console qua `os.Pipe` có thể **treo toàn đàn** | 🔴 | mọi quy mô, xác suất tăng theo số bot |
| 11 | `MarkOnline` gọi mỗi Tick; flush `fsync` dưới khoá | 🟠 | ~100 bot |
| 12 | `Coordinator.Plan` dưới một khoá toàn cục, gọi mỗi Tick | 🟠 | ~100 bot (chỉ khi bật tổ chức) |
| 13 | `mapdata.Library` một mutex toàn cục qua cả IO + giải nén | 🔴 | ~50 bot rải trên >8 map |
| 14 | A\* chạy inline, ngân sách 60 000 ô, không giới hạn đồng thời | 🟠 | ~100 bot cùng bám đội trưởng |
| 15 | Reconnect xoá sạch ngân sách hảo hữu → bão quan hệ lặp lại | 🟠 | có bot flapping + bật tổ chức |
| 16 | Đăng ký 300 tài khoản tuần tự, hỏng một là không khởi động được | 🟠 | 300 tài khoản |
| 17 | Không có lệnh DỪNG đàn bot | 🟠 | vận hành, mọi quy mô |

---

## A. Nhóm mô hình vị trí — cái sai nguy hiểm nhất

Bốn mục đầu là **một lỗi duy nhất nhìn từ bốn phía**: bot giả định vị trí do server báo về là *tương đối tươi*, còn server thì không hứa như vậy.

### Sự thật phía server

`KRegion::Activate` (`$OLDSRC\gameworld\coregroup\framework\kregion.cpp:517-536`):

```cpp
if ((nCounter << 1) == m_nNpcSyncCounter)
    Npc[nNpcIdx].NormalSync();
nCounter++;
...
m_nNpcSyncCounter++;
if (m_nNpcSyncCounter > m_NpcList.GetNodeCount() * 2)
    m_nNpcSyncCounter = 0;
```

Mỗi lần `Activate` (một khung hình) chỉ có **đúng một** NPC được `NormalSync`, và bộ đếm quay vòng ở `2N`. Với `_GAMEWORLD_FRAME = 18` (`antibotsigncode.cpp:26`):

> **Chu kỳ cập nhật vị trí của MỘT đối tượng = `2N / 18` giây**, với N là số đối tượng trong region đó.

| N (đối tượng/region) | Chu kỳ vị trí |
|---:|---:|
| 20 | 2,2 s |
| 36 | **4,0 s** |
| 100 | 11,1 s |
| 320 | 35,6 s |

Region rộng **512 × 1024 MPS** (`kregion.h:16-17`, ô 32 MPS). Một thành thị có sẵn hàng chục NPC tiệm/lính; cộng bot vào là vượt 36 rất nhanh.

### 1. Ngân sách region tự tắt sau vài phút

`botbehavior/mover.go:641-653`:

```go
func (m *Mover) noteRegion(now time.Time, target mapdata.Point) {
	index := mapdata.PointToRegion(target)
	if m.visitedRegions[index] {
		return                      // <-- thoát TRƯỚC khi cộng vào ngân sách
	}
	m.visitedRegions[index] = true
	...
	m.regionsThisWindow++
}
```

`visitedRegions` **không bao giờ hết hạn** và không bị xoá kể cả khi đổi map (`Reset` ở `mover.go:596-604` không chạm tới nó). Nghĩa là một region chỉ tính vào ngân sách **đúng một lần trong cả phiên**. Sau vài phút đi lang thang quanh một thành thị, mọi region lân cận đều đã "đã thăm", `regionsThisWindow` đứng yên ở 0, và `regionBudgetAvailable` (`mover.go:629-638`) luôn trả `true`.

`MaxNewRegionsPerMinute` là **cơ chế chống quá tải GameServer duy nhất được tài liệu hoá** ([../protocol.md §5.1](../protocol.md#51-một-lệnh-di-chuyển-tốn-gì-của-gameserver): đánh thức region là chi phí lớn nhất). Nó tự tắt sau vài phút, ở mọi quy mô.

**Ngưỡng**: ~5 phút chạy. Không phụ thuộc số bot.

### 2. Khoá region không mang map id

`mapdata/coord.go:51`:

```go
func PointToRegion(p Point) RegionIndex {
	return RegionIndex{X: floorDiv(p.X, RegionSizeX), Y: floorDiv(p.Y, RegionSizeY)}
}
```

`RegionIndex` chỉ có `X, Y` — **không có map id**. Toạ độ MPS của mọi map thành thị đều nằm trong cùng một dải (X 45 000–62 000, Y 95 000–131 000 theo `botbehavior/hangout.go`), tức region X 88–122, Y 92–128 ở **mọi map**.

Hệ quả: region (110, 110) của Phượng Tường và region (110, 110) của Biện Kinh là **cùng một khoá** trong `visitedRegions`. Bot đi Phượng Tường rồi sang Biện Kinh sẽ coi nửa Biện Kinh là "đã thăm". Cộng với #1, ngân sách hỏng nhanh gấp đôi.

**Ngưỡng**: bot thứ hai đổi map.

### 3. Phát hiện kẹt giả vì đói gói đồng bộ

`botbehavior/mover.go:519-537`:

```go
if now.Sub(m.lastSample) >= time.Second {
	m.lastSample = now
	if self.Position == m.lastSeen {
		m.sameCount++
	} else { m.sameCount = 0; m.lastSeen = self.Position }
}
if m.sameCount >= m.config.StuckSamples || now.Sub(m.legSentAt) > m.config.LegTimeout {
	m.stuckCount++
	... m.rest(now, "stuck")
}
```

`StuckSamples = 4`, lấy mẫu 1 giây/lần ⇒ **cửa sổ phát hiện kẹt là 4 giây**. Giả định ngầm: vị trí của chính bot được làm mới ít nhất ~1 lần/giây.

Server không hứa như vậy. Chu kỳ thật là `2N/18` giây. Khi `2N/18 ≥ 4`, tức **N ≥ 36**, bot **luôn** thấy vị trí của mình đứng yên đủ 4 lần lấy mẫu và **luôn** kết luận là kẹt — kể cả khi nó đang chạy bình thường.

Chuỗi hậu quả là một vòng lặp tự khuếch đại:

```text
đông người -> chu kỳ sync giãn ra -> bot tưởng kẹt -> rest -> hết idle -> Wander lại
   -> tìm đường mới (A*) -> gửi loạt c2s_npcrun mới -> region càng bận -> quay lại đầu
```

Ở 300 bot dồn về một thành thị, đây là nguồn tải lớn nhất mà bot **tự tạo ra cho chính nó và cho server**, và nó không xuất hiện ở 20 bot.

**Ngưỡng**: N ≈ 36 đối tượng trong region. Một thành thị đạt mức này với khoảng 20–25 bot.

**Dấu hiệu nhận ra trong log**: `MOVE_STUCK` xuất hiện đều đặn trong khi `BOT_STATS` vẫn báo `legs_sent` tăng, và `stuck` tăng gần bằng `legs_sent`.

### 4. Không đọc `s2c_npcrun` / `s2c_npcwalk`

`gsmove/command.go:20-23` khai báo:

```go
ProtocolWalkSync uint8 = 83  // s2c_npcwalk
ProtocolRunSync  uint8 = 84  // s2c_npcrun
ProtocolJumpSync uint8 = 87  // s2c_npcjump
```

Không có chỗ nào xử lý chúng. `gsworld.World.Apply` (`tracker.go:99-121`) chỉ nhận 68, 73, 78, 79, 80, 82, 193. `Mover.Handle` (`mover.go:125-128`) chỉ nhận `ProtocolRideSync`. `MoveSync` (`gsmove/command.go:31-35`) là struct chết, không ai dựng.

Đây là mất mát thật, vì `s2c_npcrun` là gói **tức thời**, không đi qua nhịp `NormalSync`:

- Server phát nó ngay trong `KNpc::Goto` (`knpc.cpp:3232-3238`) — tức là **ngay khi lệnh di chuyển được chấp nhận**.
- Bố cục (`$OLDSRC\gameworld\include\protocol\kprotocol.h:280-289`, 13 byte): `[0]` id, `[1..4]` `ID`, `[5..8]` **`nMpsY`**, `[9..12]` **`nMpsX`** — chú ý **Y đứng trước X**, đúng cái bẫy đã gặp ở `NPC_POS_SYNC`.

Đọc nó cho bot hai thứ mà hiện nay nó không có:

1. **Xác nhận server đã nhận lệnh chạy** — đủ để phân biệt "server chưa cho đi" với "chưa có gói vị trí mới". Đây là cách chữa gốc rễ cho #3.
2. **Đích của đội trưởng ngay khi họ bắt đầu chạy**, thay vì phải chờ tới lượt `NormalSync` của họ.

Lưu ý một hạn chế phải ghi rõ: `s2c_npcrun` **không** có nhánh gửi thẳng cho đồng đội (khác `NormalSync`, xem `knpc.cpp:5518-5555`), và nó bị trần `MAX_BROADCAST_COUNT = 100` người nhận (`knpcdef.h:18`, dùng ở `knpc.cpp:3238`). Nên với >100 người trong vùng 9 region, phần lớn bot **không** nhận được gói này của người khác. Nó chỉ đáng tin cho **chính mình** (server luôn gửi cho region của chính người vừa ra lệnh, và người đó nằm trong 100 đầu tiên của region mình).

---

## B. Nhóm gói tin bot tự sinh

### 5. `c2s_requestnpc` không có ngân sách toàn đàn

`botbehavior/bot.go:165-211`. Trần hiện tại: `maxNpcRequestsInFlight = 20`, `npcRequestRetry = 5 * time.Second` ⇒ **tối đa 4 gói/giây/bot**. Ở 300 bot là **1 200 gói/giây**, mỗi gói buộc GameServer dựng và gửi một `NPC_SYNC` đầy đủ (≥46 byte).

Để so sánh: lưu lượng **lệnh di chuyển** của cả 300 bot chỉ khoảng **25 gói/giây** (tính ở [03 §3](03-tai-300-bot.md#3-lưu-lượng-c2s-của-cả-đàn)). Nghĩa là kênh "hỏi thêm thông tin" có thể **đắt gấp 50 lần** kênh làm việc thật.

Và nó vi phạm thẳng nguyên tắc do chính package đặt ra — `gsworld/tracker.go:1-7`:

> Package này **TUYỆT ĐỐI không được sinh ra gói hỏi thông tin** (`c2s_requestnpc` / `c2s_requestplayer` / `c2s_requestworld`): những gói đó đẩy thêm việc cho GameServer trong khi dữ liệu đã có sẵn trên luồng.

Quy tắc được giữ trong `gsworld` nhưng bị phá ở `botbehavior/bot.go` — cùng một luồng dữ liệu, chỉ khác package.

**Ngưỡng**: ~80 bot (lúc lưu lượng hỏi vượt lưu lượng di chuyển của cả đàn).

### 6. `fullSynced` bị xoá theo `s2c_npcremove`

`gsworld/tracker.go:322-332`:

```go
func (w *World) removeEntity(id uint32) {
	...
	if id != w.selfID { delete(w.entities, id) }
	delete(w.fullSynced, id)      // <-- ở đây
}
```

Comment ngay bên trên giải thích rất kỹ vì sao **liên kết `players`/`owners` phải được giữ** khi đối tượng ra khỏi region. Lập luận đó đúng, nhưng `fullSynced` lại bị xoá — mà `fullSynced` chính là thứ `handleNpcDiscovery` dùng để quyết định có phải xin lại hay không (`bot.go:186`).

Hệ quả: mỗi lần một đồng đội ra khỏi region rồi gói `s2c_syncnpcmin` của họ lại tới (mà nó **luôn** tới, vì `SyncMin` gửi thẳng cho đồng đội cùng SubWorld bất kể khoảng cách), bot lại xin một `c2s_requestnpc` nữa. Trong một thành thị đông người, việc ra/vào region xảy ra liên tục ⇒ **vòng xin lại không bao giờ hội tụ**.

Đây là thứ biến #5 từ "một đợt lúc mới vào map" thành "tải nền vĩnh viễn".

### 7. `c2s_team APPLY_INFO` lặp vô hạn

`botbehavior/follow.go:622-640`. Giãn cách 5 giây/bot, **không có trần số lần**, **không có điều kiện bỏ cuộc**. Nó được gọi từ bốn chỗ khác nhau trong `Tick`/`followSameMap` (dòng 214, 222, 229, 295, 302) — tất cả đều là trạng thái "chưa thấy đội trưởng", mà đó chính là trạng thái **bình thường** khi region đông và gói đồng bộ bị đói (#3).

300 bot trong PT mà không thấy đội trưởng ⇒ **60 gói/giây**, mỗi gói buộc server dựng lại `SELF_INFO` cho cả đội. Vĩnh viễn.

---

## C. Nhóm hành vi hỏng khi đông

### 8. `Spreader` bỏ cuộc vĩnh viễn đúng lúc cần nhất

`botbehavior/spread.go:83-96`:

```go
self, ok := s.world.Self()
if !ok {
	if now.Sub(s.since) < s.config.SpreadReadyTimeout { return true }
	s.log.Debug("SPREAD_SKIP", "reason", "no_self_position")
	s.armed = false          // <-- KHÔNG BAO GIỜ thử lại cho lần vào map này
	return false
}
```

`SpreadReadyTimeout = 20 s`. Biết vị trí của chính mình đòi hỏi một gói `s2c_syncnpc`/`NormalSync` cho chính bot — mà chu kỳ đó là `2N/18` giây (#3).

Vòng lặp chết:

```text
300 bot cùng hồi sinh ở MỘT toạ độ (playerevent.lua: me.NewWorld(24, 1767, 3540))
   -> N ≈ 320 trong một region -> chu kỳ sync ≈ 36 giây
   -> quá SpreadReadyTimeout 20 giây -> Spreader tắt vĩnh viễn
   -> bot đứng chồng nhau -> N vẫn ≈ 320 -> không bao giờ tự thoát ra
```

Đây là **failure mode tự củng cố**: cơ chế duy nhất có thể phá thế chen chúc lại bị chính thế chen chúc vô hiệu hoá. Ở 20 bot nó chạy tốt và không lộ ra.

**Ngưỡng**: ~50 bot cùng điểm hồi sinh (chu kỳ vượt 20 s ở N ≈ 180, nhưng cộng NPC sẵn có trong region thì đạt sớm hơn nhiều).

### 15. Reconnect xoá sạch ngân sách hảo hữu

`organization/friendship.go:170-190`, gọi từ `coordinator.go:141-143` mỗi lần `Register` với generation mới:

```go
func (c *Coordinator) resetFriendshipGeneration(roleKey string) {
	delete(c.friendRetries, roleKey)
	delete(c.lastFriendAction, roleKey)
	for sender, retries := range c.friendRetries { delete(retries, roleKey); ... }
	for _, team := range c.teams { ... clearFriendshipDone(...) }
	for _, kin := range c.kins  { ... clearFriendshipDone(...) }
}
```

Lập luận trong comment đúng ở quy mô nhỏ (dữ liệu quan hệ nạp theo phiên). Nhưng ở 300 bot, reconnect là chuyện **thường xuyên**, và mỗi lần một bot nối lại thì **cả tộc** (tối đa 42 người) bị xoá `friendDone` và phải gửi lại toàn bộ lịch `AddRelation_C2S`.

Một bot flapping (rớt/nối lại mỗi 5 giây do backoff) sẽ giữ cả tộc trong trạng thái gửi quan hệ liên tục. Xem [03 §5](03-tai-300-bot.md#5-gamecenter) để biết con số.

---

## D. Nhóm tài nguyên phía tiến trình bot

### 9. `grants.tsv` và `grants_done.tsv` không bao giờ bị cắt lúc chạy

Đây là **lỗi tải phía GameServer nghiêm trọng nhất**, và nó không nằm ở gói tin.

Ba sự thật, kiểm chứng trực tiếp:

| Sự thật | Nguồn |
|---|---|
| Go **chỉ append** vào `grants.tsv` | `grantqueue/grantqueue.go:190-205` (`appendLocked`) |
| Go **chỉ cắt file lúc khởi động** | `grantqueue.go:237-241` (`Cleanup`), gọi duy nhất ở `tools/loginprobe/runtime.go:216` |
| Lua **chỉ đọc** `grants.tsv`, **chỉ append** `grants_done.tsv` | `bot_item_grant.lua:182` (`LoadTabFile`), `:369-377` (`AppendDone`) |

Và `bot_item_grant.lua:171-188` (`OnTimer`, chạy mỗi 3 giây trên **luồng chính GameServer** — `Timer:Register(nPollSeconds * Env.GAME_FPS, ...)` ở dòng 84):

```lua
self:LoadOnline();        -- đọc + parse TOÀN BỘ bot_online.tsv   (300 dòng)
self:LoadProcessed();     -- đọc + parse TOÀN BỘ grants_done.tsv  (tăng mãi)
local tbFile = KLib.LoadTabFile(self.szRequestFile);  -- TOÀN BỘ grants.tsv (tăng mãi)
for nRow = 1, #tbFile do self:ProcessRow(tbFile[nRow], nNow); end
```

Tính cho 300 bot với `GrantCooldown = 5 phút` (`botbehavior/config.go:312`): trong trường hợp xấu ~300 yêu cầu / 5 phút = **1 dòng/giây** ⇒ **3 600 dòng/giờ** vào *mỗi* file.

| Thời gian chạy | Dòng mỗi file | Dòng phải parse mỗi phút trên luồng GS |
|---:|---:|---:|
| 1 giờ | 3 600 | 144 000 |
| 4 giờ | 14 400 | 576 000 |
| 8 giờ | 28 800 | **1 152 000** |

Bảng `tbProcessed` trong RAM của Lua cũng phình theo, không bao giờ được dọn.

Đây là tải **O(số bot × thời gian chạy)** trên vòng lặp game 18 FPS. Không có trần. Nó là ứng viên số một cho triệu chứng "GameServer tự thoát và khởi động lại giữa chừng" đã ghi trong `controller.go:414-426`.

Phụ chú: `grantqueue.Queue.Completed` (`grantqueue.go:221-233`) — hàm được viết ra chính để dọn file — **không được gọi ở đâu cả**. Vòng dọn mà nó phục vụ chưa từng được viết.

### 10. Bộ lọc console qua `os.Pipe` có thể treo toàn đàn

`tools/loginprobe/consolefilter.go:23-42`:

```go
reader, writer, err := os.Pipe()
os.Stdout = writer                       // MỌI thứ ghi stdout giờ đi qua pipe

go func() {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	for scanner.Scan() {
		if consoleLineAllowed(scanner.Text()) { fmt.Fprintln(real, scanner.Text()) }
	}
	// scanner.Err() KHÔNG được kiểm; goroutine kết thúc im lặng
}()
```

Và `botlog/botlog.go:77-79`:

```go
l.mu.Lock()                      // sharedMutex — DÙNG CHUNG cho cả 300 bot
defer l.mu.Unlock()
fmt.Fprint(target, builder.String())   // syscall ghi, thực hiện KHI ĐANG GIỮ KHOÁ
```

Chuỗi hỏng:

```text
scanner dừng (dòng > 1 MiB, hoặc bất kỳ lỗi đọc nào) -> goroutine thoát, không ai báo
   -> không ai rút pipe nữa
   -> buffer pipe (~64 KiB) đầy
   -> bot đầu tiên ghi log bị chặn trong write(), TRONG KHI ĐANG GIỮ sharedMutex
   -> 299 bot còn lại chặn ở Lock()
   -> TOÀN ĐÀN ĐỨNG IM, không có dòng lỗi nào giải thích
```

Kể cả khi goroutine không chết, kiến trúc này vẫn có ba vấn đề ở 300 bot:

1. **Một mutex + một syscall cho mọi dòng log của mọi bot** — trần thông lượng log là trần chung, không chia theo bot.
2. **Không có gì rút pipe lúc tắt** — dòng đang nằm trong buffer bị mất khi tiến trình thoát.
3. **`BOT_VERBOSE_LOG=1` ở 300 bot là treo chắc chắn** — `MOVE_LEG_SENT`, `FOLLOW_IN_RANGE`, `ORG_PACKET_SENT` là log mỗi nhịp.

Ngoài ra `os.Stdout` không còn là terminal, nên mọi thứ dò `IsTerminal` sẽ hiểu sai.

### 11. `MarkOnline` gọi mỗi Tick, flush `fsync` dưới khoá

`botbehavior/bot.go:283-285` — dòng **đầu tiên** của `Bot.Tick`:

```go
if b.granter != nil && b.role != "" {
	b.granter.MarkOnline(b.role, now)
}
```

`Bot.Tick` chạy **mỗi lần có gói tới** (xem [01 §3.1](01-kiem-tra-du-an.md#31-vòng-đọc-của-một-phiên)). Ở chỗ đông người, một bot có thể Tick vài chục lần/giây ⇒ cả đàn hàng nghìn lần/giây trên một `sync.Mutex` (`grantqueue.go:308`).

Tệ hơn, mỗi 5 giây một lần, chủ nhân khoá đó thực hiện `flushHeartbeatLocked` (`grantqueue.go:336-347`) → `writeFileAtomic` → `WriteString` + **`file.Sync()`** + `os.Rename` cho 300 dòng — **toàn bộ trong khi đang giữ khoá**. Mỗi lần như vậy, cả 300 bot dừng chờ đúng thời gian một lần `fsync`.

Nhịp tim là thứ chỉ cần đúng ở độ phân giải **5 giây** (`heartbeatInterval`, và Lua chấp nhận tới 20 giây — `bot_item_grant.lua:50`). Không có lý do gì để nó nằm trên đường nóng nhất của cả hệ thống.

### 12. `Coordinator.Plan` dưới một khoá toàn cục, gọi mỗi Tick

`botbehavior/organizer.go:361-366`:

```go
func (o *Organizer) Tick(now time.Time) bool {
	if !o.Active() { return false }
	plan := o.coordinator.Plan(o.role, o.snapshot(), now)   // c.mu.Lock() toàn cục
	o.drainEvents()                                          // c.mu.Lock() lần nữa
```

`Coordinator.Plan` (`organization/coordinator.go:178-267`) giữ `c.mu` qua toàn bộ FSM: `finishTeamDismissals`, `replyPendingInvite`, `planAdminTeamDismiss`, `planRitualTeamRelease`, `leaveUnexpectedCaptaincy`, `planForRole` → `stepTong`/`stepKin`/`planConfiguredTeam`/`appendFriendship`. Mỗi bước quét catalog và roster.

Cộng thêm `teamstatus.go:38-47` gọi `TeamSummaries()` + `KinSummaries()` mỗi 5 giây, cả hai đều duyệt toàn bộ `c.roles` (300 phần tử) dưới cùng khoá đó.

Ở 300 bot × vài chục Tick/giây = **hàng nghìn lần/giây** giành một khoá có công việc thật bên trong. Chỉ xảy ra khi `BOT_ORGANIZATION=1`, nhưng đó chính là cấu hình của phase 3.

Không có nhịp tiết chế: `Organizer.Tick` không có `nextPlanAt` như `Equipper` có `nextScan`.

### 13. `mapdata.Library` một mutex toàn cục qua cả IO + giải nén

`mapdata/library.go:122-172`. `prepare()` được gọi từ **mọi** lối vào: `Route`, `Terrain`, `Walkable`, `NearestWalkable`, `RandomWalkable`. Nó `l.mu.Lock()` ngay đầu và giữ tới hết hàm.

Trường hợp trúng cache vẫn chạy `l.touch(info.Resource)` (`library.go:175-182`):

```go
l.order = append(append(l.order[:index:index], l.order[index+1:]...), resource)
```

`l.order[:index:index]` chặn capacity ⇒ **cấp phát một slice mới mỗi lần gọi**, dưới khoá toàn cục, ở tần suất mỗi lần tìm đường của mỗi bot.

Trường hợp trượt cache thì tệ hơn nhiều: `db.LoadNativePath` (truy vấn SQLite + giải nén zlib + `ParseNativePath` một lưới vài MB) và `db.LoadObstacles` + `db.LoadTraps` chạy **trong khi vẫn giữ khoá** ⇒ **cả 300 bot đứng chờ**.

Và `maxLoaded` mặc định là **8** (`runtime.go:152`, `BOT_MAP_CACHE`), trong khi bảng `hangoutMaps` một mình đã có **15 map** thành thị/thôn, chưa kể map đi ngang khi dùng Xa Phu. Đàn bot rải trên >8 tài nguyên ⇒ `evict()` liên tục ⇒ **thrash**: nạp–xoá–nạp lại nhiều MB dữ liệu, mỗi lần khoá cả đàn.

### 14. A\* chạy inline, ngân sách 60 000 ô, không giới hạn đồng thời

`mapdata/route.go:211-291`. Mỗi lần tìm đường cấp phát ba map Go (`cost`, `parent`, `closed`) và mở tới `defaultNodeBudget = 60000` ô. Chạy **trên goroutine của phiên**, tức là **khoá vòng đọc packet của bot đó** suốt thời gian tính.

Nguồn gọi dày nhất là bám đội trưởng: `FollowRepathInterval = 3 s` (`config.go:277`) ⇒ tối đa **100 lần tìm đường/giây** ở 300 bot. Không có hàng đợi, không có trần đồng thời, không có cache kết quả.

Trường hợp xấu nhất là **thất bại**: `search` đốt hết 60 000 ô rồi mới trả `ErrNoRoute`, và `Route` còn **thử lại lần hai** khi một trạm trung gian không tới được (`route.go:139-149`) — tức 120 000 ô cho một lần gọi hỏng. `pathsFail` trong `BOT_STATS` là chỉ số phải theo dõi.

---

## E. Nhóm vận hành

### 16. Đăng ký 300 tài khoản tuần tự, hỏng một là không khởi động được

`tools/loginprobe/application.go:229-250`:

```go
for _, metadata := range vault.List() {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	status, err := registrar.Ensure(ctx, credential.Username, credential.Password)
	...
}
if failed > 0 {
	return fmt.Errorf("account catalog provisioning failed for %d of %d accounts", ...)
}
```

300 round trip MySQL **tuần tự**, mỗi cái timeout 8 giây. Lần chạy đầu (fingerprint chưa khớp) mất từ vài giây tới **40 phút** nếu DB chậm. Và **một** tài khoản hỏng là `STARTUP_ERROR`, exit 2 — 299 tài khoản còn lại không chạy được.

Chỉ xảy ra khi fingerprint đổi (`ensureAccountCatalog` bỏ qua nếu đã provision — `application.go:224-227`), nhưng đó đúng là lúc vừa đổi `data.txt`, tức lúc hay chạy nhất.

### 17. Không có lệnh DỪNG đàn bot

`controlqueue/command.go:13-25` liệt kê 5 action: `LOGIN`, `LOGIN_ACCOUNT`, `LOGIN_ROLE`, `LOGIN_BATCH`, `TEAM_DISMISS`. Không có `LOGOUT`, không có `STOP_BATCH`, không có `STOP_ALL`.

`botController.Close()` (`controller.go:170-174`) huỷ `workerCtx` cho tất cả, nhưng nó chỉ được gọi từ `defer` trong `runApplication`. Cách duy nhất để dừng 300 bot là **giết tiến trình**.

Thêm nữa, `LOGIN_BATCH` chỉ nhận `10 / 20 / 100 / 200 / ALL` (`command.go:33-35`). Muốn 300 bot thì phải dùng `ALL`, mà `StartAll` (`controller.go:352-357`) không có xác nhận, không có trần, không có nút huỷ giữa chừng.

Ở 300 bot, "gọi lên rồi thấy server lag, muốn hạ xuống 100" là thao tác vận hành cơ bản — và hiện nay nó không tồn tại.
