# Khảo sát login và keep-connect của src-bot
> `old_src` chỉ giúp đặt giả thuyết. Protocol ID, layout, packing, feature flag,
> timeout và chính sách của server đang chạy có thể đã khác.
>
> Các payload minh đúng tới 90% tùy từng GS build như nào nữa
>

## 2. Bộ dữ liệu 

### 2.1. src cũ 

- `old_src/`.
- Bot executable, cấu hình chạy lab và log stdout/stderr đã lược thông tin nhạy cảm.
- Client chuẩn đúng bản dành cho server lab.
- Tối thiểu hai account lab tương đương và một account đối chứng cho phần login/idle.
- Với phần đo deny dài: một cohort account dùng một lần đủ cho các độ trễ đã chọn;
  nếu lab không có đủ account, giảng viên cấp dataset timestamp của cohort đã chạy.
- Log Bishop/GameServer và **trace packet ứng dụng hai chiều đã giải mã, đã khử danh
  tính** cho phần bài yêu cầu so hex/candidate gap.
- Đồng hồ các máy đã được đồng bộ; trong báo cáo dùng một timezone duy nhất.

### 2.2. Quy tắc an toàn

- Chỉ chạy trên môi trường và account lab được cho phép.
- Không replay packet client chuẩn sang bot.
- Không sửa packet, brute-force field, dò checksum hoặc thử tạo response để né kiểm tra.
- Không lưu mật khẩu, ticket phiên, token đăng nhập, khóa, full proof hoặc full payload nhạy cảm.
- Trace thô chỉ lưu nội bộ theo quyền hạn của lab; bài nộp dùng hex đã che/mask.

## 3. Cách đọc `old_src`

Đọc theo vùng chức năng, không đọc theo một chuỗi gọi hoàn chỉnh:

| Vùng | Dùng để đặt câu hỏi | Không được kết luận ngay |
| --- | --- | --- |
| `old_src/base/include/protocol/` | Khái niệm account, gateway, kết quả login, role và handoff | ID/layout chắc chắn còn đúng |
| `old_src/gameworld/include/protocol/` | Tên họ packet, chiều truyền, fixed/variable size | Bảng protocol của runtime giống hệt |
| `old_src/gameworld/coregroup/protocol/` | Cách client cũ đăng ký handler và tạo phản hồi | Bot hiện tại phải có cùng handler |
| `old_src/base/include/common/` | Interface transport/security cũ | Cách framing hiện tại không đổi |
| `old_src/gameworld/client/gameclient/netconnect/` | Câu hỏi hẹp về ranh giới transport ở client cũ | Thứ tự login hoặc packet construction là đặc tả bot |
| `old_src/gameworld/server/gameserver/` | Dấu vết kết nối và xử lý socket phía server cũ | Policy server lab giống snapshot cũ |

Không bắt đầu bằng các từ khóa anti-bot cụ thể. Trước hết hãy tạo catalog packet từ
capture: chiều, độ dài, chu kỳ, latency, vùng byte ổn định và vùng byte thay đổi. 

Không đọc vùng login/gamerobot theo enum/status hoặc ghi chú chuyển trạng thái để vẽ
lại tiến trình. Những phần đó nằm ngoài phạm vi.

Mỗi kết luận từ source cũ phải có bốn cột:

| Quan sát runtime | Giả thuyết từ `old_src` | Điểm không khớp | Độ tin cậy |
| --- | --- | --- | --- |
|  |  |  | thấp / vừa / cao |

## 4. Login: khảo sát bằng dấu vết, không bằng sơ đồ

### 4.1. Bản đồ trách nhiệm

Có thể tạm chia dấu vết login thành ba nhóm độc lập:

- **Lớp điều khiển bot:** lệnh bắt đầu, account/shard, thời điểm worker được nhận, lỗi admission hoặc quota.
- **Bishop/gateway:** kiểm tra account, trả kết quả, danh sách/ lựa chọn nhân vật và thông tin kết nối tiếp theo.
- **GameServer:** một socket/security context khác, dữ liệu nhận diện phiên và đồng bộ dữ liệu game.

Đây là bản đồ trách nhiệm, không phải thứ tự thực hiện. Tự xác định quan hệ
thời gian bằng endpoint, socket tuple, timestamp và dữ liệu của phiên lab.

### 4.2. Những mốc dễ hiểu nhầm

Bot có thể ghi các chuỗi gần giống sau; tên thật tùy build:

```text
BOT_LOGIN_ACCEPTED
ACCOUNT_CONNECT_START
BISHOP_LOGIN_OK
ROLE_SELECT_OK
GAME_ENTER_OK
LOGIN_OK
DISCONNECTED
```

Một event có chữ `ACCEPTED` hoặc `OK` chỉ chứng minh điều kiện tại nơi nó được ghi.
Khi không có source bot, phải gắn event đó với bằng chứng ngoài:

- socket nào đang mở tại timestamp đó;
- endpoint thuộc Bishop hay GameServer;
- trước/sau event có packet ứng dụng hay chỉ có transport activity;
- client chuẩn ở cùng mốc quan sát có biểu hiện nào;
- server log đã nhận nhân vật hay chỉ nhận account.

`HTTP 202 Accepted`, nếu có, chỉ nên hiểu là yêu cầu quản trị được nhận để xử lý.
Nó không tự chứng minh account hợp lệ hoặc nhân vật đã vào game.

### 4.3. Bằng chứng tối thiểu cho một lượt login

Không điền sẵn thứ tự. Mỗi dòng là một quan sát độc lập:

| Timestamp | Nguồn | Endpoint/socket | Event hoặc packet cluster | Điều chứng minh được | Điều chưa chứng minh được |
| --- | --- | --- | --- | --- | --- |
|  | bot log |  |  |  |  |
|  | socket table |  |  |  |  |
|  | Bishop log |  |  |  |  |
|  | decoded trace |  |  |  |  |
|  | GameServer log |  |  |  |  |

Sau khi thu đủ dòng, học viên có thể viết **timeline timestamp**. Không chuyển timeline
đó thành state/transition, và không suy ra guard/action nội bộ của bot.

### 4.4. Payload login chỉ để hình dung

```text
ACCOUNT_REQUEST ~= kind | declared_length | account_representation
                  | password_representation | version_hints | opaque/reserved

ROLE_DATA       ~= kind | transformed_length | transformed_records

ROLE_CHOICE     ~= kind | opaque_role_reference

GS_ENTRY        ~= kind | session_reference | visibility_hint | version_hint
```

HEX:

```text
# packet
C2S  31 00 a7 2d 00 00 00 6c 61 62 5f 75 73 65 72 00 ...
S2C  1b 00 b8 02 00 00 00 ?? ?? ?? ?? ?? ?? ?? ?? ...
C2S  15 00 c6 <session-reference?> <version?> <opaque?>
```

Khi đối chiếu `old_src`, chỉ ghi kiểu dữ liệu dự kiến và mức độ khớp. Không chép
account/password/ticket từ capture vào báo cáo.

## 5. Security frame và dữ liệu có thể quan sát

Raw Wireshark thường chỉ cho thấy TCP và security frame. Nó không mặc nhiên cho thấy
packet ứng dụng đã giải mã.

Mô hình khái niệm:

```text
TCP bytes
  -> security framing / transform
  -> buffer rõ ở endpoint
  -> tách packet ứng dụng
  -> callback/handler
```

Phân biệt ba loại bằng chứng:

| Loại | Có thể biết | Không thể khẳng định chỉ từ loại này |
| --- | --- | --- |
| PCAP raw | tuple, timestamp, TCP length, FIN/RST, burst | protocol ID và field ứng dụng |
| Metadata secure frame | ranh giới frame, kích thước sau framing | một frame luôn là một packet ứng dụng |
| Trace ứng dụng đã giải mã | direction, packet length, head hex/mask | ý nghĩa field nếu chưa đối chiếu nhiều mẫu |

### 5.1. Cách lấy trace ứng dụng hợp lệ

Ưu tiên trace/tap vì cùng một chỗ có thể nhìn cả
client chuẩn và bot. Học viên không phải build được `old_src`; snapshot cũ có thể thiếu
toolchain, thư viện hoặc cấu hình triển khai:

- đường nhận: sau khi secure socket trả buffer rõ và packet đã được tách, trước handler;
- đường gửi: tại adapter gửi chung, trước khi buffer rõ đi vào secure stream.

Không hook `recv`/`WSARecv` thô rồi gọi đó là plaintext. Không sửa binary release.
Nếu không có tap endpoint hoặc trace server đã giải mã, bài lab phải ghi rõ giới hạn:
chỉ so được timing/kích thước frame, **không đủ bằng chứng** để so payload ứng dụng;
đây là kết luận hợp lệ, không phải lý do để đoán.

Trong trường hợp đó dùng nhánh đề metadata-only: không chấm stable/change
byte mask hoặc candidate application-packet gap; thay bằng phân tích burst, direction,
frame length, disconnect và giới hạn bằng chứng.

Tap quan sát chỉ ghi:

```text
session_alias | monotonic_timestamp | channel | direction
packet_ordinal | application_length | short_digest | masked_head_hex
```

Bật trace GS sau khi cả hai phiên đã đạt cùng tiêu chí "đã vào game" do nhóm tự định
nghĩa. Dừng trace login sớm nếu có nguy cơ chứa credential/ticket. Không đưa trace thô
ra ngoài máy lab.

## 6. Keep-connect: trước hết hãy lập catalog

Tên "keep-connect" dễ làm người đọc gom mọi traffic định kỳ thành một loại ping. Với
mỗi phiên idle, hãy cluster packet mà chưa gán tên:

| Cluster | Direction | Length | Khoảng lặp | Response gần đó | Stable mask | Change mask |
| --- | --- | ---: | --- | --- | --- | --- |
| A | S2C |  |  |  |  |  |
| B | C2S |  |  |  |  |  |
| C | S2C |  |  |  |  |  |

Chỉ sau khi có nhiều mẫu mới dùng `old_src` để thử phân nhóm. Các tên dưới đây là
khái niệm, không phải đáp án cho cluster nào.

### 6.1. Ping vận chuyển

Một họ packet có thể mang yêu cầu liveness/timing và một phản hồi gần đó. Payload
minh họa cố ý không thể hiện đúng field boundary:

```text
S2C_LIVENESS ~= kind | opaque_a | opaque_b...
C2S_LIVENESS ~= reply_kind | opaque_c | opaque_d...
```

Hex:

```text
# Byte, length và vị trí vùng liên quan
S2C  09 00 d7 44 10 8a 22 ee 01
C2S  0b 00 79 3c 44 00 10 12 a0 7e 01
```

Câu hỏi cần tự giải:

- Có byte/word nào của S2C xuất hiện lại ở C2S hay chỉ ngẫu nhiên trùng?
- Giá trị thay đổi theo phiên, theo thời gian hay theo account?
- Latency phản hồi ổn định tới đâu?
- Khi cluster này vẫn được trả lời, phiên có thể vẫn bị đóng vì cluster khác không?

### 6.2. Lock-code

Tên cũ gợi ý một challenge ngắn liên quan tới khóa thao tác. Không đồng nhất nó với
password, ping transport hoặc kiểm tra tính hợp lệ của client.

```text
S2C_SHORT_CHALLENGE ~= kind | opaque_short_value...
C2S_SHORT_REPLY     ~= reply_kind | opaque_short_value...
```


### 6.3. Game-code

`old_src` còn dấu vết về một họ challenge lấy dữ liệu từ thế giới game/nhân vật.
Nó có thể mang tên gần với ping nhưng không vì vậy mà là transport ping.

```text
S2C_GAME_CHALLENGE ~= kind | class_hint | opaque_input...
C2S_GAME_REPLY     ~= reply_kind | class_hint | derived_value...
```

### 6.4. Khoảng trống giữa client chuẩn và bot

Đây là phần quan trọng nhất, nhưng tài liệu không cho trước tên protocol hoặc kết luận.

Thực hiện tối thiểu 3 phiên độc lập của client chuẩn và 3 phiên của bot, cùng server,
version, nhân vật tương đương và cửa sổ idle đủ dài. Với mỗi cluster S2C:

1. Kiểm tra cluster có xuất hiện ở cả hai tập hay không.
2. Tìm cluster C2S ở gần nó bằng latency và tần suất, chưa gán quan hệ nhân quả.
3. So sánh client chuẩn và bot: có/không, độ dài, latency và mask byte.
4. Tìm counterexample ở một phiên khác.
5. Chỉ sau đó mở vùng protocol/handler của `old_src` để đặt tên giả thuyết.

```text
Observation : cluster S2C-X xuất hiện ở cả hai loại phiên
Client chuẩn: thường có C2S-Y trong cửa sổ delta-t
Bot         : không thấy Y hoặc thấy một cluster khác
Old source  : gợi ý X/Y có quan hệ, nhưng layout/runtime còn chưa chắc
Alternative : Y có thể là traffic định kỳ độc lập
Next test   : tăng số phiên và kiểm tra tương quan một-một
```

Không viết trong báo cáo protocol ID thật, offset vùng kiểm tra, độ dài vùng kiểm tra,
checksum, khóa hoặc công thức proof. Được phép báo **mask tương đối đã redaction**, ví dụ:

```text
relative byte mask: SS SS ?? ?? VV VV XX XX
SS = ổn định trong cluster; VV = đổi theo phiên; XX = đã che, không công bố
```

Không chuyển thành code phản hồi và không replay response của client chuẩn.

## 7. Hiện tượng thường gọi là "khóa khoảng 10 giờ"

Quan sát vận hành được mô tả là: sau một số phiên không đi qua client chuẩn, account
có thể bị từ chối login trong khoảng dài. Tên gọi "khóa 10 giờ" là **giả thuyết làm
việc**, không phải một constant đã được chứng minh.

`old_src` cung cấp các manh mối rời rạc:

- có kết quả login dành cho account tạm thời không hợp lệ vì client/protocol;
- dữ liệu login cũ có trường thời gian còn lại và UI có thể hiển thị theo giờ;
- nhiều lớp hạn chế account khác cũng tồn tại, nên cùng thông báo nhìn thấy chưa chắc cùng nguyên nhân;
- branch/server triển khai có thể đổi timeout hoặc chỉ làm tròn thời gian hiển thị.

Cẩn thận với false positive: trong header cũ có những comment chứa con số theo giờ ở
ngữ cảnh account thử hoặc giới hạn chơi. Gặp chữ "10 giờ" trong source không có nghĩa
nó thuộc cơ chế đang khảo sát. Cũng vậy, các từ `freeze`, `timeout`, `blacklist` và
`deny` được dùng ở nhiều chức năng khác nhau.

Giữ ít nhất ba giả thuyết cạnh tranh:

- account chịu một deny tạm thời có liên quan tới hành vi client còn thiếu;
- disconnect và lần deny kế tiếp chỉ cùng xuất hiện, chưa chứng minh quan hệ trực tiếp;
- số giờ thuộc UI/policy downstream khác với thời điểm socket bị đóng.

### 7.1. Thiết kế đo không làm nhiễu TTL

Không probe dồn trên một account vì mỗi retry có thể làm mới hoặc thay đổi policy.

Dùng một cohort account lab tương đương:

- mỗi account bot-exposure chỉ chạy một lượt trong cửa sổ ngắn;
- sau lần socket đóng đầu tiên, dừng bot và tắt reconnect cho account đó;
- mỗi account chỉ được client chuẩn thử lại **một lần** ở một độ trễ đã phân công;
- có cohort client-chuẩn-only cùng máy/mạng làm đối chứng;
- dùng batch thô để tìm khoảng, rồi batch account mới để thu hẹp khoảng;
- lặp tối thiểu hai batch trước khi kết luận.

Nếu không đủ account để chạy cohort, học viên phải thiết kế phép đo và phân tích dataset
ẩn danh do giảng viên cấp; không tái sử dụng dồn dập hai account của phần login để cố
tạo đủ điểm đo.

Không cần chia đúng mốc trong tài liệu. Nhóm tự chọn các độ trễ trước, quanh và sau
con số 10 giờ sao cho có thể tìm được một khoảng chuyển tiếp.

### 7.2. Mốc thời gian phải ghi

```text
account_alias             :
batch_id                  :
t_exposure_start          :
t_last_observed_candidate :
t_socket_close            :
bot_reconnect_disabled_at :
official_probe_at         :
official_probe_result     : accepted | denied | inconclusive
bishop_or_ui_result       :
control_account_result    :
clock_source/timezone     :
```

Kết quả đúng nên được báo dưới dạng khoảng:

```text
Account/batch còn bị deny tại T_low,
đã login lại được tại T_high,
nên thời gian hiệu lực nằm trong (T_low, T_high] với các nguồn sai số ...
```

Không kết luận "đúng 10 giờ" chỉ từ một UI string. UI có thể làm tròn, và lần probe
đầu tiên sau khi hết hạn chỉ cho một cận trên chứ không cho thời điểm hết hạn chính xác.

### 7.3. Liên hệ với capture hex

Mục tiêu là kiểm tra liệu một candidate gap trong mục 6.4 có đồng xuất hiện ổn định
với disconnect/deny hay không. Cần có cả bằng chứng ủng hộ và counterexample. Việc hai
event đứng gần nhau theo timestamp không tự chứng minh packet trước gây ra policy sau.

## 8. Timeout, reconnect và heartbeat

Quan sát:

- **Read wake-up/timeout:** socket còn tồn tại nhưng log có nhịp chờ hoặc không có packet.
- **Socket close:** FIN/RST, lỗi endpoint hoặc server log đóng kết nối.
- **Worker retry:** process còn sống và cùng account tạo lượt kết nối mới.
- **Supervisor restart:** process ID thay đổi, nhiều worker có thể xuất hiện lại.
- **Heartbeat file/queue:** dấu sống cấp ứng dụng cho công cụ quản trị, không phải TCP ping.

Mỗi khái niệm cần một bằng chứng riêng. Không viết bảng `nếu -> thì`, không suy ra
cơ chế nội bộ từ một tên log. Đặc biệt không nhầm khoảng retry của worker với thời
gian account bị Bishop từ chối.

Mẫu quan sát:

| Timestamp | PID | Account alias | Socket tuple | Log event | File/queue heartbeat | Nhận xét |
| --- | ---: | --- | --- | --- | --- | --- |
|  |  |  |  |  |  |  |

Trong thí nghiệm deny dài, phải tắt reconnect sau lần đóng đầu tiên; nếu không, kết quả
không đủ sạch để so giữa các account.

## 9. Quy trình

### Giai đoạn A - Kiểm kê bằng chứng

1. Ghi version/hash của bot binary, client chuẩn, server lab và snapshot `old_src`.
2. Xác định clock source, timezone, account alias và endpoint được phép capture.
3. Chứng minh raw PCAP là ciphertext/security frame hay plaintext ứng dụng.
4. Kiểm tra trace có đủ cả hai direction và có redaction hay không.

### Giai đoạn B - Login

1. Chạy nhiều lượt sạch của client chuẩn và bot.
2. Ghi socket tuple, log và packet cluster theo timestamp.
3. Tự chọn tiêu chí "credential được chấp nhận" và "nhân vật đã vào game".
4. Nêu bằng chứng phản bác việc coi `202`, `BISHOP_*_OK` hoặc một socket mở là đủ.

### Giai đoạn C - Idle/keep-connect

1. Chỉ so các phiên đã đạt cùng tiêu chí vào game.
2. Thu ít nhất 3 phiên mỗi loại; mỗi cluster cần nhiều mẫu trong hoặc qua các phiên.
3. Cluster theo direction, length, period, latency và byte mask trước khi gán tên.
4. Dùng `old_src` sau capture để thử phân biệt liveness, lock-like và game-data challenge.
5. Tìm candidate S2C/C2S lệch giữa client chuẩn và bot, kèm counterexample.

### Giai đoạn D - Deny dài

1. Dùng cohort account mới, không tái sử dụng account đã probe dồn.
2. Exposure một lần, dừng reconnect, mỗi account probe đúng một độ trễ.
3. Có account đối chứng không chạy bot.
4. Báo khoảng hiệu lực và sai số, không ép kết quả thành đúng 10 giờ.

## 10. Phiếu ghi nhận packet

```text
session_alias    :
binary/client    : client chuẩn | bot
timestamp        :
channel          : Bishop | GameServer | unknown
direction        : S2C | C2S
app_length       :
cluster_label    : chưa dùng protocol name khi mới quan sát
masked_head_hex  :
stable_mask      :
change_mask      :
nearby_cluster   :
latency          :
observation      : dữ kiện nhìn thấy
old_src_hint     : giả thuyết, không phải kết luận
counterexample   :
confidence       : low | medium | high
```

## 11. Các bẫy thường gặp

1. `202 Accepted` không phải login thành công.
2. Một log Bishop có chữ `OK` không chứng minh nhân vật đã vào GameServer.
3. TCP còn mở không chứng minh application session hợp lệ.
4. Raw PCAP qua secure stream không phải plaintext protocol.
5. Một secure frame không nhất thiết là một packet ứng dụng.
6. Hai cluster gần nhau chưa chắc là request/response.
7. Trả lời một họ ping chưa chắc đủ để giữ phiên.
8. Tên protocol trong `old_src` có thể đúng ý nghĩa nhưng sai ID/layout.
9. `old_src` có handler không chứng minh bot executable có hành vi tương đương.
10. Một mẫu không đủ xác định byte ổn định hay byte theo phiên.
11. Retry liên tục có thể che lỗi đầu tiên và làm nhiễu phép đo deny.
12. UI báo "10 giờ" có thể là số làm tròn hoặc policy khác.
13. Account đối chứng dùng khác IP/version/máy sẽ làm kết quả khó so sánh.
14. Tìm thấy candidate gap không đồng nghĩa đã chứng minh nguyên nhân khóa.

## 12. Lệnh tìm kiếm gợi ý trong `old_src`

Các lệnh này chỉ dẫn tới vùng rộng. Phải bắt đầu từ capture và tự chọn
symbol phù hợp; không dùng kết quả search để bỏ qua bước kiểm chứng.

```powershell
cd D:\Soucre\dev_kiemthe\src-bot\old_src

rg -n -i "login|role|gateway|gameserver" base\include\protocol
rg -n -i "secure|stream|socket|buffer" base\include\common gameworld\client\gameclient\netconnect
rg -n -i "ping|lock|game.?code" gameworld\include\protocol
rg -n -i "freeze|left.?time|login.*result" base\include\protocol
```

Sau khi đã có cluster ứng viên, tự lần từ định nghĩa protocol sang nơi đăng ký/handler;
tài liệu không cho sẵn từ khóa của kiểm tra client. Nếu một search term đưa thẳng tới
công thức/offset/proof, dừng ở mức xác nhận có cơ chế tương ứng; không chép chi tiết đó
vào báo cáo. Điều được chấm là khả năng nối capture, log và source cũ thành một giả
thuyết có thể kiểm chứng.
