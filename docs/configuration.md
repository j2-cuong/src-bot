# Cấu hình

## 1. Nguồn và độ ưu tiên

Ứng dụng có hai nguồn cấu hình:

1. Process environment.
2. File `loginprobe.env` cạnh executable.

Process environment có ưu tiên cao hơn. Loader chỉ set một key từ file nếu key đó đang rỗng trong environment.

File `loginprobe.env` chỉ hỗ trợ:

- `BOT_DB_HOST`
- `BOT_DB_PORT`
- `BOT_DB_USER`
- `BOT_DB_PASSWORD`
- `BOT_DB_NAME`

Các biến Bishop/runtime khác chỉ được đọc từ process environment. Build script chủ động từ chối key lạ trong env file để tránh tạo cảm giác rằng chúng có hiệu lực.

## 2. Bảng biến môi trường

| Biến | Mặc định | Hợp lệ | Bắt buộc | Nguồn | Ý nghĩa |
|---|---:|---|---|---|---|
| `BOT_DB_HOST` | `127.0.0.1` | Host/IP không rỗng sau normalize | Không | env file hoặc process | MySQL host |
| `BOT_DB_PORT` | `3306` | `1..65535` | Không | env file hoặc process | MySQL TCP port |
| `BOT_DB_USER` | không có | Chuỗi sau trim phải khác rỗng | Có | env file hoặc process | MySQL user và username Basic Auth |
| `BOT_DB_PASSWORD` | không có | Runtime đầy đủ yêu cầu khác rỗng | Có trong thực tế | env file hoặc process | MySQL password và password Basic Auth |
| `BOT_DB_NAME` | không có | Chuỗi sau trim phải khác rỗng | Có | env file hoặc process | Database chứa bảng `account` |
| `BOT_BISHOP_PORT` | `3517` | `1..65535` | Không | process only | Port Bishop tại `127.0.0.1` |
| `BOT_HANDSHAKE_ONLY` | `false` | true: `1,true,yes,on`; false: `0,false,no,off` | Không | process only | Chỉ kiểm tra security handshake rồi thoát |
| `BOT_GAME_PROTOCOL_VERSION` | `79` | `0..255` | Không | process only | Byte protocol version gửi trong logic login |
| `BOT_NATIVE_PLACE` | `1` | `1..8` | Không | process only | Native place dùng khi tạo role mới |

Giá trị boolean không phân biệt hoa thường và được trim trước khi parse.

## 3. Cấu hình DB nội bộ

`registration.Config` có thêm các field dùng được khi package được nhúng vào chương trình khác:

| Field | Mặc định |
|---|---:|
| `Timeout` | 5 giây |
| `ReadTimeout` | 5 giây |
| `WriteTimeout` | 5 giây |
| `MaxOpenConns` | 10 |
| `MaxIdleConns` | 5 |
| `ConnMaxLifetime` | 5 phút |

`tools/loginprobe` hiện không expose các field này ra env, nên luôn dùng mặc định. Giá trị âm bị từ chối; `MaxIdleConns` không được lớn hơn `MaxOpenConns`.

## 4. Hằng số vận hành chưa cấu hình được

| Hằng số | Giá trị hiện tại | Nơi dùng |
|---|---:|---|
| Admin API address | `127.0.0.1:18080` | HTTP listener |
| Admin max body | 16 KiB | JSON request body |
| HTTP read-header timeout | 5 giây | `http.Server` |
| HTTP read timeout | 10 giây | `http.Server` |
| HTTP write timeout | 15 giây | `http.Server` |
| HTTP idle timeout | 60 giây | `http.Server` |
| HTTP max header | 16 KiB | `http.Server` |
| Queue poll interval | 500 ms | Lua command poller |
| Queue max line | 4096 byte | Poller mặc định |
| Request IDs nhớ trong RAM | 4096 | Chống duplicate gần nhất |
| Lua command age | +/- 5 phút | Controller validation |
| Bot reconnect delay | 5 giây | Worker retry loop |
| Bishop connect timeout | 5 giây | `net.Dialer` |
| Bishop handshake read deadline | 3 giây | Security handshake |
| Bishop login/role read deadline | 5 giây | Login flow |
| GameServer connect timeout | 3 giây | Sau select role |
| GS read polling deadline | 2 giây | Vòng giữ phiên |
| Shutdown timeout | 5 giây | HTTP shutdown |
| Batch sizes | chỉ `10` hoặc `20` | Queue/controller |

Muốn thay đổi các giá trị này hiện phải sửa code và build lại.

## 5. Dò thư mục GameServer

Ứng dụng lấy tối đa hai điểm bắt đầu:

1. Thư mục chứa executable.
2. Current working directory.

Từ mỗi điểm, nó đi lên tối đa 8 cấp. Ở mỗi cấp, nó kiểm tra:

```text
<current>/Sever/Gameserver
```

Ứng dụng chọn candidate đầu tiên tồn tại và là directory, sau đó tạo:

```text
<candidate>/bot-control
```

Nếu không tìm thấy, startup dừng với lỗi liệt kê các path đã kiểm tra.

## 6. State path

State không phụ thuộc current working directory mà luôn nằm cạnh executable:

```text
<exe-dir>/loginprobe.credentials
<exe-dir>/loginprobe.queue-state.bin
```

Điều này giúp service chạy từ working directory khác vẫn dùng cùng state, nhưng cũng khiến `go run` khó dự đoán path vì executable nằm trong thư mục tạm.

## 7. Cấu hình admin API

`loginprobe` tạo API bằng:

```go
adminapi.Config{
    Username: databaseConfig.User,
    Password: databaseConfig.Password,
}
```

Do đó:

- Không có credential HTTP riêng.
- Rotation DB password đồng thời thay credential API sau lần restart tiếp theo.
- Basic Auth được gửi qua HTTP loopback, không có TLS trong process.
- Nếu expose loopback qua proxy/tunnel, lớp ngoài phải chịu trách nhiệm TLS và access control.

## 8. Cấu hình account catalog

Catalog không đọc từ `data_account/data.txt` lúc runtime. Nó được compile vào binary qua hai biến:

```go
embeddedAccountData
embeddedAccountCount
```

Bản generated hiện khai báo 300 record. Con số này thay đổi khi chạy lại `accountpack` với nguồn khác.

Thay đổi file account chỉ có hiệu lực sau khi:

1. Chạy lại `tools/accountpack`.
2. Build lại executable.
3. Triển khai executable mới.

Fingerprint mới khiến startup đồng bộ lại catalog với DB.

