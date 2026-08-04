# Tải khi gọi 300 bot

Câu hỏi: **gọi 300 bot thì GameCenter và GameServer có quá tải không?**

Trả lời ngắn: **GameCenter không, GameServer có** — nhưng không ở chỗ thường bị nghi. Băng thông là **~600 KB/s**, không đáng kể. Cái làm gãy là **số lần gọi `SendData` mỗi khung hình**, **số region được đánh thức**, và **công việc Lua trên luồng chính**.

Toàn bộ số liệu dưới đây suy ra từ hằng số của server (xem bảng nguồn ở [README](README.md#phương-pháp)) cộng cấu hình mặc định của bot. Chỗ nào là ước lượng thì ghi rõ.

## 1. Mô hình chi phí phía GameServer

Bốn khoản, xếp theo mức tốn (mở rộng [../protocol.md §5.1](../protocol.md#51-một-lệnh-di-chuyển-tốn-gì-của-gameserver) bằng phần tần suất):

| # | Khoản | Tỉ lệ với | Hằng số server |
|---:|---|---|---|
| 1 | **Đánh thức region** — region active thì mọi NPC/obj/missile trong đó tick mỗi khung hình | số region **active**, không phải số bot | `AddNearbyPlayer` cộng vào region hiện tại **và 8 region kề** (`kregion.cpp:1384-1457`) |
| 2 | **Broadcast di chuyển** — mỗi `c2s_npcrun` phát `s2c_npcrun` ra 9 region | (số lệnh di chuyển) × (người xung quanh), **trần 100** | `MAX_BROADCAST_COUNT = 100` (`knpcdef.h:18`), dùng ở `knpc.cpp:3238` |
| 3 | **NormalSync định kỳ** | (số region active) × (mật độ người trong vùng 9 region), **không có trần** | 1 gói mỗi 2 khung hình mỗi region (`kregion.cpp:517-536`); `MAX_PLAYER` ở `knpc.cpp:5556` |
| 4 | **Timer Lua `bot_item_grant`** | (số bot) × (thời gian chạy) | quét mỗi 3 giây trên luồng chính (`bot_item_grant.lua:84,171`) |

Khung hình game: **18 FPS** ⇒ ngân sách **55,5 ms mỗi khung**. Mọi con số dưới đây quy về "bao nhiêu việc mỗi khung hình".

### Điều ngược đời phải nắm về NormalSync

Vì server tự giới hạn ở **1 gói / 2 khung hình / region** bất kể region đó có bao nhiêu đối tượng, tổng lưu lượng NormalSync **không** tăng theo N². Nó tăng theo **số region active**.

Hệ quả trực tiếp cho việc điều phối đàn bot:

| Bố trí | Tổng gói NormalSync | Độ trễ vị trí của một bot |
|---|---|---|
| Dồn 300 bot vào 1 region | **thấp** (~2 700 gói/s) | **thảm hoạ** (`2×320/18 ≈ 36 s`) |
| Rải 300 bot trên 30 region | **cao** (~10 800 gói/s) | tốt (`2×42/18 ≈ 4,7 s`) |

Tức là **không có cách bố trí nào tốt cả hai mặt**. Dồn lại thì rẻ cho server nhưng bot mù; rải ra thì bot thấy đường nhưng server tốn gấp bốn. Đây là ràng buộc kiến trúc, không phải bug — và nó nói rằng con số cần điều khiển là **mật độ**, không phải tổng số bot. Chi tiết cách chọn ở [04 §2.3](04-phuong-an-khac-phuc.md#23-điều-khiển-mật-độ-thay-vì-điều-khiển-số-bot).

## 2. Giai đoạn đăng nhập — an toàn ở cấu hình hiện tại

Nhịp thật của `StartAll` với 300 tài khoản:

| Cơ chế | Tác dụng | Nguồn |
|---|---|---|
| `loginStartDelay` | chia lô 10 tài khoản/giây ⇒ bot cuối chờ 29 s | `controller.go:427-436` |
| `loginAdmission` | 4 phiên đang đăng nhập đồng thời, giãn 500 ms giữa hai lần bắt đầu ⇒ **2 phiên/giây** | `controller.go:70-71,104-137` |

Ràng buộc chặt hơn thắng ⇒ **ramp thật là 300 × 0,5 s = 150 giây**.

Chi phí O(N²) của việc 300 nhân vật cùng hồi sinh ở một toạ độ (`playerevent.lua:172`, `me.NewWorld(24, 1767, 3540)` → region (110, 110)):

| Khoản | Công thức | Tổng | Trải trên 150 s |
|---|---|---:|---:|
| Gói `NPC_SYNC` gửi cho người mới vào | `Σ k, k=1..300` | ~45 150 | ~300 gói/s |
| Broadcast người mới ra region (trần 100) | `Σ min(k,100)` | ~25 000 | ~170 gói/s |

**~470 gói/giây, tức ~26 gói mỗi khung hình.** Hoàn toàn trong tầm.

> **Cảnh báo vận hành**: hai biến này là chỗ dễ tự bắn vào chân nhất. `BOT_LOGIN_MAX_CONCURRENT` cho phép tới 32 và `BOT_LOGIN_START_INTERVAL_MS` cho phép xuống 100 ms ⇒ **10 phiên/giây**, ramp 30 giây, đỉnh burst gấp 5 lần. Đó chính là vùng đã gây ra triệu chứng `result=4` hàng loạt và GameServer tự khởi động lại, đã ghi ở `controller.go:414-426`. **Không được nới hai biến này.**

## 3. Lưu lượng c2s của cả đàn

Ước lượng theo cấu hình mặc định (`botbehavior/config.go:247-327`), giả định bot đi lang thang trong thành thị.

| Nguồn c2s | Mỗi bot | 300 bot | Ghi chú |
|---|---:|---:|---|
| `c2s_npcrun` (76) | 0,08/s | **25/s** | ~5 chặng/hành trình, ~1 hành trình/60 s |
| `c2s_npcrun` **khi #3 kích hoạt** | 0,3/s | **~100/s** | kẹt giả ⇒ `rest(IdleMin=15 s)` ⇒ đi lại sớm gấp 4 |
| `c2s_itemride` (119) | 0,03/s | 10/s | lên/xuống ngựa mỗi hành trình |
| `c2s_switchitem` | 0,017/s | 5/s | `AutoEquipInterval = 60 s`, mỗi lần 1 món |
| `c2s_team` APPLY_INFO (83/1) | ≤ 0,2/s | **≤ 60/s** | [02 §7](02-diem-dut-gay-logic.md#7-c2s_team-apply_info-lặp-vô-hạn) |
| **`c2s_requestnpc` (73)** | **≤ 4/s** | **≤ 1 200/s** | [02 §5](02-diem-dut-gay-logic.md#5-c2s_requestnpc-không-có-ngân-sách-toàn-đàn) |

**Kết luận của bảng này**: kênh "hỏi thêm thông tin" có thể đắt gấp ~12 lần toàn bộ phần còn lại cộng lại. Đây là khoản chi phí bot **tự tạo ra**, và là khoản dễ cắt nhất.

## 4. Lưu lượng s2c GameServer phải phát ra

| Nguồn | Công thức | 300 bot, đã tản trên ~30 region |
|---|---|---:|
| NormalSync | `R × 9 × P` (R region active, P người trong vùng 9 region) | ~10 800 gói/s |
| Broadcast di chuyển | `(c2s_npcrun/s) × min(P, 100)` | 2 500 – 10 000 gói/s |
| Trả lời `requestnpc` | 1 : 1 với c2s | ≤ 1 200 gói/s |
| Trả lời `APPLY_INFO` | 1 : 1, gói `SELF_INFO` lớn hơn | ≤ 60 gói/s |

**Tổng ước lượng: 15 000 – 25 000 lần `SendData` mỗi giây** ⇒ **830 – 1 400 lần mỗi khung hình**.

Băng thông: `20 000 × ~30 byte ≈ 600 KB/s` — **không phải vấn đề**.
Chi phí thật là **CPU trên một luồng**: `g_pCoreServer->SendData` + mã hoá, ~1 000 lần/khung, cộng AI của mọi region active, cộng Lua.

## 5. GameCenter

GC gánh: đăng nhập/chọn nhân vật, thành viên tổ đội (`KGC_TeamLogic`), dữ liệu tộc/bang, và **bảng quan hệ (hảo hữu)**.

| Hoạt động | Nhịp ở 300 bot | Đánh giá |
|---|---|---|
| Đăng nhập | 2/s trong 150 s | ✅ nhẹ |
| Đổi đội trưởng / vào–ra PT | thưa, chỉ khi thao tác | ✅ |
| Đổi map của thành viên PT | fan-out cho tối đa 5 người/lần | ✅ |
| Lập tộc / lập bang / bổ nhiệm | vài chục lần, một đợt | ✅ |
| **Hảo hữu (`AddRelation_C2S`)** | **~100 giao dịch/giây liên tục ~6 phút** | 🔴 **đây là điểm quá tải GC duy nhất** |

Cách ra con số hảo hữu:

```text
FriendshipInterval = 3 s, mỗi nhân vật tối đa 1 gói quan hệ mỗi nhịp   (organization/config.go:142)
300 nhân vật cùng gửi                              -> 100 gói/giây
ServerKinCap = 42; tộc 40 người -> mỗi người 39 đích × 3 lần thử = 117 lần
117 lần × 3 s                                      -> 351 giây cho một nhân vật đi hết lịch
```

⇒ **100 giao dịch ghi bảng quan hệ mỗi giây, liên tục gần 6 phút.** GC cũng chạy một luồng; trong khoảng đó mọi gói tộc/bang/PT của mọi người chơi đều xếp hàng sau.

Và [02 §15](02-diem-dut-gay-logic.md#15-reconnect-xoá-sạch-ngân-sách-hảo-hữu): **mỗi lần một bot reconnect, cả tộc bị xoá `friendDone` và gửi lại từ đầu.** Một bot flapping giữ đợt bão này chạy vô thời hạn.

> Toàn bộ mục này **chỉ áp dụng khi `BOT_ORGANIZATION=1`**. Với `BOT_ORGANIZATION=0` (mặc định), GameCenter không quá tải ở 300 bot.

## 6. Timer Lua trên luồng chính GameServer

Chi tiết ở [02 §9](02-diem-dut-gay-logic.md#9-grantstsv-và-grants_donetsv-không-bao-giờ-bị-cắt-lúc-chạy). Tóm tắt con số:

| Thời gian chạy | Dòng mỗi file | Dòng phải parse mỗi phút | Dòng mỗi khung hình (trung bình) |
|---:|---:|---:|---:|
| 1 giờ | 3 600 | 144 000 | 133 |
| 4 giờ | 14 400 | 576 000 | 533 |
| 8 giờ | 28 800 | 1 152 000 | **1 067** |

Nhưng con số "trung bình mỗi khung hình" đánh lừa: công việc này **dồn vào đúng một khung hình mỗi 3 giây**. Sau 8 giờ, một khung hình đơn lẻ phải đọc và parse **~58 000 dòng** (`grants.tsv` + `grants_done.tsv` + `bot_online.tsv`) trong ngân sách 55,5 ms. Đó là một cú giật thấy được bằng mắt cho **mọi người chơi thật** trên server, cứ 3 giây một lần.

Đây là lỗi tải phía GS nghiêm trọng nhất, và cũng là lỗi dễ sửa nhất.

## 7. Tải bên trong tiến trình bot

Thường bị bỏ qua vì "máy chạy bot khoẻ". Nhưng ba thứ ở đây có thể làm cả đàn đứng im mà **không** để lại dấu vết nào phía server.

| Nút thắt | Cơ chế | Ở 300 bot |
|---|---|---|
| `botlog.sharedMutex` + `os.Pipe` | mọi dòng log của mọi bot đi qua một mutex và một pipe 64 KiB; goroutine rút pipe không được giám sát | **treo toàn đàn** nếu goroutine chết — [02 §10](02-diem-dut-gay-logic.md#10-bộ-lọc-console-qua-ospipe-có-thể-treo-toàn-đàn) |
| `mapdata.Library.mu` | một mutex cho mọi lần tìm đường; giữ qua đọc SQLite + giải nén; cache 8 map < 15 map đang dùng | **thrash**, mỗi lần nạp khoá cả 300 bot — [02 §13](02-diem-dut-gay-logic.md#13-mapdatalibrary-một-mutex-toàn-cục-qua-cả-io--giải-nén) |
| A\* inline | tối đa 100 lần/giây, mỗi lần tới 60 000 ô + 3 map Go; lần hỏng tốn 120 000 ô | 2–4 lõi CPU chỉ để tìm đường; khoá vòng đọc packet của chính bot đó |
| `grantqueue.Queue.mu` | chạm mỗi `Bot.Tick`; flush `fsync` 300 dòng dưới khoá mỗi 5 s | hàng nghìn lần giành khoá/giây |
| `Coordinator.mu` | chạm 2 lần mỗi `Bot.Tick`, FSM chạy bên trong | hàng nghìn lần/giây khi bật tổ chức |
| `gsprotocol.Stream.Feed` | cấp phát một `[]byte` mới cho **mỗi gói**, một `[]Packet` mỗi frame; buffer chỉ cắt tiến, không nén lại | áp lực GC đáng kể ở 15 000+ gói/s vào |

## 8. Kết luận theo quy mô

| | 100 bot | 200 bot | 300 bot |
|---|---|---|---|
| Đăng nhập (nhịp hiện tại) | ✅ | ✅ | ✅ ramp 150 s |
| Băng thông | ✅ | ✅ | ✅ ~600 KB/s |
| `SendData`/khung hình của GS | ~350 ⚠️ | ~700 ⚠️ | **~1 100 🔴** |
| Đói gói vị trí (#3) | 🔴 đã hỏng | 🔴 | 🔴 |
| `c2s_requestnpc` | ~400/s ⚠️ | ~800/s 🔴 | **~1 200/s 🔴** |
| Timer Lua sau 8 giờ | ~19 k dòng/quét ⚠️ | ~39 k 🔴 | **~58 k 🔴** |
| GameCenter, `BOT_ORGANIZATION=0` | ✅ | ✅ | ✅ |
| GameCenter, `BOT_ORGANIZATION=1` | ⚠️ 33 gd/s | 🔴 67 gd/s | **🔴 100 gd/s trong 6 phút** |
| Rủi ro treo tiến trình bot | ⚠️ | 🔴 | 🔴 |

**Kết luận**:

1. **300 bot làm quá tải GameServer** ở cấu hình hiện tại. Nhưng phần lớn tải đó là **do bot tự tạo ra** (`c2s_requestnpc`, vòng lặp kẹt giả, file grants phình) chứ không phải chi phí không tránh được của việc có 300 nhân vật online.
2. **Sửa xong nhóm P0 ở [04](04-phuong-an-khac-phuc.md#1-p0--phải-làm-trước-khi-gọi-300-bot), 300 bot nằm trong tầm.** Ước lượng sau khi sửa: `SendData` xuống ~300–400/khung hình, `c2s_requestnpc` xuống dưới 50/s, timer Lua về hằng số.
3. **GameCenter chỉ quá tải khi bật phần tổ chức**, và chỉ ở đợt hảo hữu. Cách chữa là trải lịch, không phải tắt tính năng.
4. **Ngưỡng an toàn khi CHƯA sửa gì: khoảng 60–80 bot.** Trên mức đó, #3 (kẹt giả) bắt đầu tự khuếch đại và #5 vượt lưu lượng làm việc thật.

## 9. Cấu hình chạy tạm ở 300 bot khi chưa kịp sửa code

Không thay thế được [04](04-phuong-an-khac-phuc.md), nhưng cắt được phần lớn rủi ro chỉ bằng `loginprobe.env`:

```ini
# Giữ nguyên nhịp đăng nhập — TUYỆT ĐỐI không nới
BOT_LOGIN_MAX_CONCURRENT=4
BOT_LOGIN_START_INTERVAL_MS=500

# Cắt vòng lặp kẹt giả: nghỉ lâu hơn thì số hành trình giảm theo
BOT_IDLE_MIN_SECONDS=90
BOT_IDLE_MAX_SECONDS=240

# Tắt bám đội trưởng khi chỉ cần "300 nhân vật online" — đây là nguồn A* dày nhất
BOT_FOLLOW_LEADER=false
BOT_TELEPORT_ITEM=false

# Càn Khôn Phù tắt thì không còn dòng nào chảy vào grants.tsv
BOT_ITEM_GRANT=false

# Log verbose ở 300 bot là treo chắc chắn
BOT_VERBOSE_LOG=false

# Cache map phải phủ hết số map đàn bot đang đứng (bảng hangout có 15 map)
BOT_MAP_CACHE=20

# Bật tổ chức thì làm SAU khi đàn đã ổn định, không bật cùng lúc gọi bot
BOT_ORGANIZATION=false
```

Và **khởi động lại `loginprobe.exe` mỗi 4–6 giờ** cho tới khi #9 được sửa — đó là cách duy nhất hiện nay để cắt `grants.tsv`, vì `Cleanup()` chỉ chạy lúc khởi động. `grants_done.tsv` thì phải xoá tay.
