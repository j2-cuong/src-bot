# Command API v1

## Mục đích

Command API là contract file TSV giữa phía phát lệnh GameServer/Lua và package Go `bot-runtime/controlqueue`. Lệnh chỉ mang selector và thông tin audit, **không bao giờ mang password**. Consumer tra credential trong kho riêng.

Tài liệu này mô tả cả hai lớp:

- Quy tắc cú pháp bắt buộc của `controlqueue.ParseLine`.
- Chính sách nghiệp vụ bổ sung mà `tools/loginprobe` đang áp dụng.

Source hiện tại trong `src-bot` chỉ có consumer. Không có implementation producer Lua hiện hành ngoài phần đã loại trừ, vì vậy producer mới phải tuân theo contract dưới đây.

## Transport bằng file

Mỗi GameServer ghi vào một file riêng:

```text
commands_gs_<server-id>.tsv
```

Regex chính xác:

```regex
^commands_gs_([1-9][0-9]*)\.tsv$
```

Ví dụ hợp lệ:

```text
commands_gs_1.tsv
commands_gs_2.tsv
commands_gs_10.tsv
```

Ví dụ không hợp lệ:

```text
commands_gs_0.tsv
commands_gs_01.tsv
commands_gs_-1.tsv
commands_gs_1.txt
commands_gs_1.tsv.bak
```

File phải là regular file, không phải directory hay symlink. Consumer chỉ đọc append-only record và không xóa file.

## Encoding và framing

- Mỗi command là đúng một dòng.
- Field phân tách bằng byte TAB (`\t`).
- Record phải kết thúc bằng LF (`\n`); CRLF cũng được consumer chấp nhận.
- Không có quoting hoặc escaping trong v1.
- Toàn dòng không được chứa CR, LF hoặc NUL sau khi bỏ line ending.
- Producer nên ghi UTF-8 không BOM. Parser thao tác phần lớn theo byte và không xác nhận UTF-8.
- Dòng mặc định không được dài quá 4096 byte trong poller, dù giới hạn từng field thấp hơn nhiều.

Consumer không xử lý partial line. Nếu producer mới ghi nửa record nhưng chưa có newline, checkpoint đứng trước record và lần poll sau sẽ đọc lại từ đầu record.

## Schema tám field

```text
version<TAB>request_id<TAB>action<TAB>target<TAB>admin_account<TAB>admin_role<TAB>server_id<TAB>issued_at_unix<LF>
```

| # | Tên | Kiểu/giới hạn | Ý nghĩa |
| --- | --- | --- | --- |
| 1 | `version` | Literal `v1` | Phiên bản schema. |
| 2 | `request_id` | 1..128 byte, `[A-Za-z0-9._:-]+` | Khóa truy vết và idempotency. |
| 3 | `action` | Enum | Loại thao tác. |
| 4 | `target` | Theo action | Username, role hoặc batch size. |
| 5 | `admin_account` | 1..64 byte | Account quản trị phát lệnh, phục vụ audit. |
| 6 | `admin_role` | 1..64 byte | Role/quyền quản trị, consumer quyết định authorization. |
| 7 | `server_id` | Integer thập phân `>= 1` | Phải khớp ID trong tên file. |
| 8 | `issued_at_unix` | Int64 thập phân `>= 1` | Unix timestamp theo giây. |

Phải có đúng 8 field. Tab thừa tạo field thừa và làm cả dòng bị reject.

## Quy tắc field text

`target` của các action login, `admin_account` và `admin_role` dùng quy tắc chung:

- Không được rỗng.
- Không có whitespace đầu/cuối theo `strings.TrimSpace`.
- Không chứa byte control `< 0x20` hoặc `0x7f`.
- Giới hạn độ dài tính theo byte.

Giới hạn:

| Field | Min | Max |
| --- | --- | --- |
| `target` cho login | 1 byte | 31 byte |
| `admin_account` | 1 byte | 64 byte |
| `admin_role` | 1 byte | 64 byte |

Vì TAB là byte control, field không thể chứa tab. Không có cú pháp escape thay thế.

## Request ID

Request ID chỉ nhận các ký tự ASCII:

```text
A-Z a-z 0-9 . _ : -
```

Khuyến nghị format:

```text
<server-id>:<unix-seconds>:<counter-or-random>
```

Ví dụ:

```text
1:1785600000:42
gs1-20260801T163000Z-a8f29c
```

ID phải duy nhất trên **toàn bộ thư mục queue** mà một poller đọc, không chỉ duy nhất trong một file. Cùng ID ở file khác vẫn bị chống trùng trong RAM.

Nếu side effect không được phép lặp sau crash, consumer phải persist request ID cùng transaction nghiệp vụ. Cửa sổ duplicate trong RAM và byte checkpoint không tạo bảo đảm exactly-once.

## Action

### `LOGIN_ACCOUNT`

Target là username trong account catalog riêng của consumer.

```text
v1<TAB>1:1785600000:1<TAB>LOGIN_ACCOUNT<TAB>bot001<TAB>gm001<TAB>GameMaster<TAB>1<TAB>1785600000
```

Trong `loginprobe`, lookup không phân biệt hoa/thường và chỉ tìm theo username.

### `LOGIN_ROLE`

Target là role name.

```text
v1<TAB>1:1785600000:2<TAB>LOGIN_ROLE<TAB>BotRole001<TAB>gm001<TAB>GameMaster<TAB>1<TAB>1785600000
```

Trong `loginprobe`, lookup không phân biệt hoa/thường và chỉ tìm theo role.

### `LOGIN`

Action tương thích ngược. Target có thể là username hoặc role:

```text
v1<TAB>1:1785600000:3<TAB>LOGIN<TAB>BotRole001<TAB>gm001<TAB>GameMaster<TAB>1<TAB>1785600000
```

`loginprobe` gọi `vault.Find`, ưu tiên username nếu cùng text có thể khớp cả username và role. Producer mới nên dùng action tường minh để tránh nhập nhằng.

### `LOGIN_BATCH`

Target bắt buộc chính xác là `10` hoặc `20` ngay từ parser:

```text
v1<TAB>1:1785600000:4<TAB>LOGIN_BATCH<TAB>10<TAB>gm001<TAB>Administrator<TAB>1<TAB>1785600000
```

Trong `loginprobe`, batch chọn 10 hoặc 20 record đầu tiên theo thứ tự catalog nhúng. Nếu catalog ít hơn requested, chỉ chọn số đang có. Account đã active được đếm là `already_active`, không làm cả command thất bại.

## Authorization và freshness trong `loginprobe`

Parser chung chỉ kiểm tra `admin_account`/`admin_role` là text hợp lệ. `loginprobe` bổ sung:

### Role được phép

So sánh chính xác, phân biệt hoa/thường:

```text
Administrator
GameMaster
```

Các giá trị như `administrator`, `GM` hoặc whitespace thừa đều không hợp lệ.

### Cửa sổ timestamp

`issued_at_unix` phải nằm trong khoảng:

```text
now - 5 phút <= issued_at <= now + 5 phút
```

Mục đích là loại lệnh quá cũ và timestamp sai lệch quá xa trong tương lai. Cả máy phát và máy chạy `loginprobe` cần đồng bộ thời gian.

### Giới hạn xác thực hiện tại

`loginprobe` hiện chỉ dùng `admin_role` và timestamp để quyết định policy. Nó ghi `admin_account` vào log nhưng không đối chiếu account đó với session GameServer hoặc database. Tính xác thực của hai field phụ thuộc vào producer GameServer/Lua và quyền ghi thư mục queue.

Do đó cần bảo vệ filesystem ACL của thư mục `bot-control`; không coi TSV là input từ nguồn không tin cậy trên máy.

## Đối chiếu server ID

Một dòng trong `commands_gs_7.tsv` phải có field `server_id` bằng `7`. Nếu không, poller reject và vẫn tiến checkpoint qua dòng đó.

Việc đối chiếu ngăn producer vô tình ghi nhầm queue, nhưng không phải chữ ký bảo mật.

## Kết quả xử lý

### Reject cú pháp

Các lỗi sau được `controlqueue` gọi `OnReject`:

- Sai số field hoặc version.
- Request ID sai.
- Action/target sai.
- Admin field sai.
- Server ID/timestamp không phải số dương.
- Server ID không khớp tên file.
- Dòng quá dài.

Checkpoint tiến qua dòng; sửa dòng tại chỗ sau đó không tự làm nó chạy lại.

### Reject nghiệp vụ trong `loginprobe`

Các trường hợp sau được log `BOT_COMMAND_REJECT`, sau đó processor trả `nil` để checkpoint tiến:

- Admin role không được phép.
- Timestamp ngoài cửa sổ ±5 phút.
- Account/role không tồn tại.
- Account đã active.
- Action/batch conflict ở lớp controller.

Đây là reject cuối cùng, không retry.

### Lỗi hạ tầng

Lỗi khác từ controller được trả về poller. Checkpoint đứng trước dòng và lệnh được thử lại. `loginprobe` log `BOT_COMMAND_ERROR` cho lỗi poll tổng hợp.

## Cách producer nên ghi

Producer cần serialize writer theo từng file để hai command không xen byte. Quy trình an toàn tối thiểu:

1. Tạo request ID duy nhất.
2. Lấy Unix time theo giây.
3. Xác thực mọi field không chứa tab/newline/control byte.
4. Mở đúng file ở chế độ append binary.
5. Ghi cả record và newline trong một critical section.
6. Flush rồi đóng file nếu API không bảo đảm flush.

Ví dụ Lua tối giản:

```lua
local function append_command(path, fields)
    local line = table.concat(fields, "\t") .. "\n"
    local file, err = io.open(path, "ab")
    if not file then
        return nil, err
    end
    local ok, write_err = file:write(line)
    file:flush()
    file:close()
    if not ok then
        return nil, write_err
    end
    return true
end

append_command("bot-control/commands_gs_1.tsv", {
    "v1",
    "1:" .. tostring(os.time()) .. ":42",
    "LOGIN_ROLE",
    "BotRole001",
    "gm001",
    "GameMaster",
    "1",
    tostring(os.time()),
})
```

Đoạn mẫu chưa cung cấp mutex/file lock. Nếu runtime Lua có thể phát lệnh đồng thời, caller phải serialize `append_command`.

## Ví dụ record thực tế

Các dòng dưới đây minh họa bằng ký hiệu `\t`; file thật phải chứa byte TAB:

```text
v1\t1:1785600000:1\tLOGIN_ACCOUNT\tbot001\tgm001\tGameMaster\t1\t1785600000
v1\t1:1785600001:2\tLOGIN_ROLE\tBotRole001\tgm001\tAdministrator\t1\t1785600001
v1\t1:1785600002:3\tLOGIN_BATCH\t20\tgm001\tGameMaster\t1\t1785600002
```

## Các record không hợp lệ thường gặp

| Record/problem | Lý do |
| --- | --- |
| Version `V1` | Version phân biệt hoa/thường, chỉ `v1`. |
| Request ID chứa `/` hoặc space | Ngoài character set. |
| `LOGIN_ROLE` target có space cuối | Parser không tự trim. |
| `LOGIN_BATCH` target `010` | Chỉ literal `10` hoặc `20`. |
| `server_id=01` trong file server 1 | Integer parse được và bằng 1 nên field này thực tế được chấp nhận; quy tắc zero đầu chỉ áp cho tên file. Nên producer vẫn ghi canonical `1`. |
| Timestamp theo millisecond | Quá lớn và bị freshness policy từ chối. |
| Không có newline cuối | Chưa phải record hoàn chỉnh, consumer tiếp tục chờ. |
| Role `gamemaster` | Parser nhận nhưng policy `loginprobe` từ chối do case-sensitive. |

## Versioning

Parser hiện chỉ nhận `v1`; version khác bị reject và checkpoint tiến qua record. Khi thêm version mới:

- Không đổi nghĩa âm thầm của field v1.
- Thêm parser/dispatch rõ ràng.
- Triển khai consumer hỗ trợ trước khi producer bắt đầu phát version mới.
- Cân nhắc queue file riêng nếu rollout không đồng bộ.

## Checklist producer

1. File name đúng server ID và không có zero đầu.
2. Đúng 8 field, TAB thật, newline cuối record.
3. Request ID duy nhất toàn hệ thống queue.
4. Không có tab/newline/control byte trong field.
5. Target đúng action; ưu tiên `LOGIN_ACCOUNT`/`LOGIN_ROLE` thay `LOGIN`.
6. Timestamp Unix seconds, đồng hồ đã đồng bộ.
7. `admin_role` đúng `Administrator` hoặc `GameMaster` khi dùng với `loginprobe`.
8. Serialize thao tác append.
9. Giới hạn ACL quyền ghi thư mục queue.
10. Theo dõi log reject phía consumer để phát hiện lỗi contract.

