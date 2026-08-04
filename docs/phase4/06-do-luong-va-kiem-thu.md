# Đo lường và kiểm thử

Dự án này **không viết file test**; kiểm chứng bằng chạy thật trên server và đọc log. Tài liệu này vì vậy nói về **đo cái gì, lấy ở đâu, ngưỡng nào là đạt** — không nói về unit test.

Vấn đề gốc phải giải quyết trước: **hiện nay không có cách nào biết cả đàn đang làm gì.** Chỉ số duy nhất là `BOT_STATS`, mỗi bot một dòng mỗi phút, không có tổng nào. Ở 300 bot đó là 300 dòng/phút phải cộng tay. Nên bước đo đầu tiên chính là [05 §7](05-phuong-an-refactor.md#7-thêm-lớp-quan-trắc-toàn-đàn).

## 1. Đo cái gì

| Chỉ số | Lấy ở đâu | Ngưỡng đạt ở 300 bot | Chữa cái gì nếu lệch |
|---|---|---:|---|
| `stuck / legs_sent` | `BOT_STATS` | **< 0,05** | [04 §1.2](04-phuong-an-khac-phuc.md#12-sửa-phát-hiện-kẹt-đếm-theo-gói-đến-không-theo-đồng-hồ) |
| `sync_period_ms` p90 (mới) | `FLEET_STATS` | **< 5 000** | mật độ region quá cao — [04 §2.3](04-phuong-an-khac-phuc.md#23-điều-khiển-mật-độ-thay-vì-điều-khiển-số-bot) |
| `c2s_requestnpc`/giây (mới) | `FLEET_STATS` | **< 50** | [04 §1.4](04-phuong-an-khac-phuc.md#14-ngân-sách-toàn-đàn-cho-c2s_requestnpc-và-ngừng-xoá-fullsynced) |
| `c2s_team APPLY_INFO`/giây (mới) | `FLEET_STATS` | **< 10** | [04 §2.1](04-phuong-an-khac-phuc.md#21-trần-và-điều-kiện-bỏ-cuộc-cho-apply_info) |
| `path_failures / paths` | `BOT_STATS` | **< 0,10** | dữ liệu địa hình lệch, hoặc ngân sách A\* quá thấp |
| `pathfind.inflight` (mới) | `FLEET_STATS` | **≤ GOMAXPROCS** | [04 §2.7](04-phuong-an-khac-phuc.md#27-trần-số-lần-tìm-đường-đồng-thời) |
| `log_dropped` (mới) | `FLEET_STATS` | **0** ở chế độ thường | quá tải log — [04 §1.5](04-phuong-an-khac-phuc.md#15-bộ-lọc-console-không-được-phép-chặn) |
| Kích thước `grants.tsv` | `$GS\bot-control\` | **không tăng** sau 8 giờ | [04 §1.1](04-phuong-an-khac-phuc.md#11-cắt-file-grantstsv--grants_donetsv-lúc-chạy) |
| Kích thước `grants_done.tsv` | `$GS\bot-control\` | **không tăng** sau 8 giờ | như trên |
| Số `DISCONNECTED` mỗi phút | stderr | **< 3** | reconnect loop |
| Số `RECONNECT_SCHEDULED` mỗi phút | stdout (đã lọt qua bộ lọc console) | **< 5** | như trên |
| `GS_PROTOCOL_UNKNOWN` | stderr | **0 mục mới** | bảng kích thước protocol lệch — [../protocol.md §3](../protocol.md#3-bảng-kích-thước-protocol) |

Ba chỉ số quan trọng nhất, nếu chỉ theo dõi được ba:

1. **`sync_period_ms` p90** — đo trực tiếp mật độ region, tức là đo trực tiếp thứ làm gãy [02 §3](02-diem-dut-gay-logic.md#3-phát-hiện-kẹt-giả-vì-đói-gói-đồng-bộ) và [§8](02-diem-dut-gay-logic.md#8-spreader-bỏ-cuộc-vĩnh-viễn-đúng-lúc-cần-nhất).
2. **`c2s_requestnpc`/giây** — khoản chi phí lớn nhất bot tự tạo cho server.
3. **Kích thước hai file `grants*`** — chỉ số duy nhất của lỗi tải phía GS nghiêm trọng nhất.

## 2. Đo ở phía server

| Nguồn | Xem gì | Nghĩa |
|---|---|---|
| `$GS\log\<ngày>\` | file `script_*=E.log` | lỗi Lua; nơi triệu chứng "GS tự khởi động lại" xuất hiện trước tiên |
| `$GS\log\<ngày>\` | dấu vết khởi động lại giữa phiên | GameServer đã chết và tự dựng lại — dừng ngay và hạ số bot |
| Task Manager | `%CPU` của `GS1.exe` | nếu giữ **> 80% một lõi** liên tục thì đã chạm trần vòng lặp 18 FPS |
| Task Manager | `%CPU` của `GC.exe` | chỉ tăng đáng kể khi `BOT_ORGANIZATION=1`, và chủ yếu ở đợt hảo hữu |
| Trong game | mở một client thật đứng cạnh đàn bot | cách duy nhất đo "server có giật không" theo cảm nhận người chơi; đặc biệt để bắt cú giật 3 giây/lần của timer Lua ([03 §6](03-tai-300-bot.md#6-timer-lua-trên-luồng-chính-gameserver)) |

Không có counter nào phía server đọc được từ ngoài. Client thật đứng cạnh đàn bot là công cụ đo tốt nhất hiện có, và nên dùng ở **mọi** mốc của quy trình ở §3.

## 3. Quy trình chạy thử tăng dần

Không nhảy thẳng lên 300. Mỗi mốc chạy **tối thiểu 30 phút** rồi mới lên mốc kế.

| Mốc | Lệnh | Chờ ổn định | Dừng lại nếu |
|---:|---|---:|---|
| 20 | `LOGIN_BATCH 20` | 10 phút | `stuck/legs_sent > 0,05` — nghĩa là [02 §3](02-diem-dut-gay-logic.md#3-phát-hiện-kẹt-giả-vì-đói-gói-đồng-bộ) đã kích hoạt sớm hơn dự kiến |
| 60 | `LOGIN_BATCH 100` (chỉ 100 là mốc gần nhất) | 30 phút | `sync_period_ms` p90 > 5 000 |
| 100 | như trên | 30 phút | GS1.exe > 60% một lõi |
| 200 | `LOGIN_BATCH 200` | 30 phút | client thật thấy giật, hoặc `DISCONNECTED` > 3/phút |
| 300 | `LOGIN_BATCH ALL` | 8 giờ | bất kỳ ngưỡng nào ở §1 |

Ở mỗi mốc, ghi lại **cả bảng §1** trước khi lên mốc kế. So sánh giữa các mốc là cách duy nhất phân biệt "chi phí tuyến tính, chấp nhận được" với "chi phí siêu tuyến tính, sắp gãy".

Lưu ý về mốc: `LOGIN_BATCH` chỉ nhận `10 / 20 / 100 / 200 / ALL` (`controlqueue/command.go:33-35`). Không có 60 và 300. Muốn có mốc mịn hơn thì phải thêm vào danh sách trắng ở **cả** `command.go:33` và `controller.go:338` — hai chỗ, phải sửa đồng thời, nếu không lệnh bị từ chối ở một trong hai lớp.

Và **chưa có lệnh dừng** ([02 §17](02-diem-dut-gay-logic.md#17-không-có-lệnh-dừng-đàn-bot)): xuống mốc thấp hơn nghĩa là giết tiến trình rồi gọi lại. Cho tới khi [04 §3.1](04-phuong-an-khac-phuc.md#31-lệnh-dừng-đàn-bot) xong, hãy tính điều đó vào kế hoạch chạy thử.

## 4. Đo trước / sau cho từng bước sửa

Mỗi bước ở [04](04-phuong-an-khac-phuc.md) đều có một chỉ số **duy nhất** chứng minh nó ăn. Không cần đo hết bảng cho mỗi bước.

| Bước sửa | Chỉ số chứng minh | Cách chạy nhanh nhất |
|---|---|---|
| [1.1](04-phuong-an-khac-phuc.md#11-cắt-file-grantstsv--grants_donetsv-lúc-chạy) cắt file grants | kích thước `grants.tsv` sau 2 giờ | 50 bot, `BOT_ITEM_GRANT=true`, `BOT_GRANT_COUNT=1` |
| [1.2](04-phuong-an-khac-phuc.md#12-sửa-phát-hiện-kẹt-đếm-theo-gói-đến-không-theo-đồng-hồ) sửa kẹt giả | `stuck / legs_sent` | 100 bot dồn về **một** thành thị — đây là điều kiện làm lỗi lộ ra |
| [1.3](04-phuong-an-khac-phuc.md#13-đọc-s2c_npcrun--s2c_npcwalk) đọc `s2c_npcrun` | `GS_PROTOCOL_UNKNOWN` **không** có 83/84/87 nữa; `legAcked` xuất hiện trong log | 10 bot là đủ |
| [1.4](04-phuong-an-khac-phuc.md#14-ngân-sách-toàn-đàn-cho-c2s_requestnpc-và-ngừng-xoá-fullsynced) cắt `requestnpc` | `npc_requests`/giây toàn đàn | 100 bot cùng map, cùng PT |
| [1.5](04-phuong-an-khac-phuc.md#15-bộ-lọc-console-không-được-phép-chặn) log không chặn | 300 bot + `BOT_VERBOSE_LOG=1` trong 10 phút **không** đứng | đây là bài kiểm tra duy nhất chứng minh được, và nó phải chạy ở 300 |
| [1.6](04-phuong-an-khac-phuc.md#16-sửa-ngân-sách-region--đếm-lần-đổi-không-đếm-region-mới) ngân sách region | `regions_visited` trong `BOT_STATS` **ngừng** bão hoà sau 10 phút | 20 bot, chạy 20 phút, xem đường cong |
| [2.2](04-phuong-an-khac-phuc.md#22-spreader-phải-thử-lại-không-bỏ-cuộc) Spreader thử lại | `SPREAD_MOVE` xuất hiện cho **≥ 95%** bot sau `LOGIN_BATCH ALL` | đếm dòng `SPREAD_MOVE` so với số `LOGIN_OK` |
| [2.6](04-phuong-an-khac-phuc.md#26-mapdatalibrary-bỏ-khoá-toàn-cục-khỏi-đường-nóng) `mapdata` | `MAPDATA_*` không còn lặp lại việc nạp cùng một tài nguyên | thêm một dòng log mỗi lần nạp thật, đếm nó |

## 5. Bảng chẩn đoán

Triệu chứng → nguyên nhân nhiều khả năng nhất → chỗ đọc tiếp.

| Triệu chứng | Nguyên nhân | Đọc |
|---|---|---|
| `MOVE_STUCK` liên tục mà `legs_sent` vẫn tăng | đói gói đồng bộ, không phải kẹt thật | [02 §3](02-diem-dut-gay-logic.md#3-phát-hiện-kẹt-giả-vì-đói-gói-đồng-bộ) |
| Bot đứng chồng nhau ở điểm hồi sinh và không bao giờ tản | `Spreader` đã bỏ cuộc vĩnh viễn | [02 §8](02-diem-dut-gay-logic.md#8-spreader-bỏ-cuộc-vĩnh-viễn-đúng-lúc-cần-nhất) |
| Bot không bám theo đội trưởng dù cùng map, cùng PT | quá 100 người trong vùng 9 region ⇒ không nhận được `s2c_npcrun` của đội trưởng | [02 §4](02-diem-dut-gay-logic.md#4-không-đọc-s2c_npcrun--s2c_npcwalk), trần `MAX_BROADCAST_COUNT` |
| Server giật đều đặn ~3 giây một lần | timer Lua `bot_item_grant` đang parse file khổng lồ | [02 §9](02-diem-dut-gay-logic.md#9-grantstsv-và-grants_donetsv-không-bao-giờ-bị-cắt-lúc-chạy) |
| **Toàn bộ** bot ngừng gửi gói cùng lúc, không có dòng lỗi nào | pipe của bộ lọc console đầy, cả đàn chặn ở `sharedMutex` | [02 §10](02-diem-dut-gay-logic.md#10-bộ-lọc-console-qua-ospipe-có-thể-treo-toàn-đàn) |
| Bot phản ứng chậm dần khi đi qua nhiều map | `mapdata` thrash: cache 8 < 15 map đang dùng | [02 §13](02-diem-dut-gay-logic.md#13-mapdatalibrary-một-mutex-toàn-cục-qua-cả-io--giải-nén) |
| `result=4` hàng loạt lúc đăng nhập, GS tự khởi động lại | nhịp đăng nhập bị nới quá | [03 §2](03-tai-300-bot.md#2-giai-đoạn-đăng-nhập--an-toàn-ở-cấu-hình-hiện-tại) |
| GC ngốn CPU, gói tộc/bang của người chơi thật chậm | đợt hảo hữu 100 giao dịch/giây | [03 §5](03-tai-300-bot.md#5-gamecenter) |
| Đợt hảo hữu không bao giờ kết thúc | có bot flapping, mỗi lần reconnect reset cả tộc | [02 §15](02-diem-dut-gay-logic.md#15-reconnect-xoá-sạch-ngân-sách-hảo-hữu) |
| `LOGIN_OK` rồi `DISCONNECTED` lặp mỗi ~5 giây | worker retry loop, xem `RECONNECT_SCHEDULED reason=` | [../architecture.md §5](../architecture.md#5-log) |
| Tiến trình bot ngốn CPU mà server thì rảnh | A\* không có trần đồng thời | [02 §14](02-diem-dut-gay-logic.md#14-a-chạy-inline-ngân-sách-60-000-ô-không-giới-hạn-đồng-thời) |

## 6. Việc phải làm trước lần chạy 300 bot đầu tiên

Danh sách rút gọn, theo thứ tự:

1. Sửa nhóm **P0** ở [04 §1](04-phuong-an-khac-phuc.md#1-p0--phải-làm-trước-khi-gọi-300-bot) — 6 việc.
2. Thêm **lớp quan trắc toàn đàn** ([05 §7](05-phuong-an-refactor.md#7-thêm-lớp-quan-trắc-toàn-đàn)). Không có nó thì lần chạy 300 bot **không nói lên được gì** — 300 dòng `BOT_STATS` mỗi phút là dữ liệu không dùng được.
3. Xoá tay `$GS\bot-control\grants.tsv` và `grants_done.tsv` trước khi chạy.
4. Kiểm tra `loginprobe.env` **không** nới `BOT_LOGIN_MAX_CONCURRENT` và `BOT_LOGIN_START_INTERVAL_MS`.
5. Mở một client thật đứng ở Phượng Tường trong suốt lần chạy.
6. Chạy theo mốc tăng dần ở [§3](#3-quy-trình-chạy-thử-tăng-dần), không nhảy thẳng lên `ALL`.

Nếu chưa kịp làm 1 và 2 mà vẫn phải chạy: dùng cấu hình tạm ở [03 §9](03-tai-300-bot.md#9-cấu-hình-chạy-tạm-ở-300-bot-khi-chưa-kịp-sửa-code) và **khởi động lại tiến trình bot mỗi 4–6 giờ**.
