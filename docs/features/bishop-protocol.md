# Tinh nang Bishop: dang nhap, quan ly nhan vat va chuyen sang GameServer

Tai lieu nay mo ta phan code hien hanh trong `bot-platform/bot-runtime/bishop` va cach no duoc dung boi `bot-platform/tools/loginprobe`. Thu muc `old_src` khong duoc dung lam nguon xac nhan.

## 1. Pham vi va muc tieu tai su dung

Package `bishop` phu trach tao va giai ma cac payload nghiep vu trao doi voi Bishop gateway truoc khi bot ket noi GameServer:

- tao goi dang nhap legacy;
- doc ket qua dang nhap;
- giai ma danh sach nhan vat;
- tao yeu cau tao nhan vat va doc ket qua;
- ma hoa ten nhan vat de tao yeu cau chon nhan vat.

Package nay khong tu mo TCP, khong thuc hien security handshake, khong quan ly deadline va khong ket noi GameServer. Cac viec do hien nam trong tool `loginprobe`.

Nguon chinh:

- [`protocol.go`](../../bot-platform/bot-runtime/bishop/protocol.go)
- [`login.go`](../../bot-platform/bot-runtime/bishop/login.go)
- [`role_list.go`](../../bot-platform/bot-runtime/bishop/role_list.go)
- [`role_create.go`](../../bot-platform/bot-runtime/bishop/role_create.go)
- [`role_select.go`](../../bot-platform/bot-runtime/bishop/role_select.go)
- [`main.go`](../../bot-platform/tools/loginprobe/main.go)
- [`secure.go`](../../bot-platform/tools/loginprobe/secure.go)
- [`controller.go`](../../bot-platform/tools/loginprobe/controller.go)

Chi tiet day du ve framing, endian, security stream va cac packet GS nam trong [`network-protocol.md`](../reference/network-protocol.md).

## 2. API cong khai cua package `bishop`

| API | Dau vao | Dau ra | Tac dung phu | Loi co the tra ve |
| --- | --- | --- | --- | --- |
| `BuildOldLoginPacket` | account, password, game version, Bishop version | payload 203 byte | Khong | `ACCOUNT_LENGTH` |
| `ParseLoginResponse` | payload server | ma ket qua 0..255 | Khong | `invalid response bytes=N` |
| `ParseRoles` | payload role-list | `[]string` theo thu tu server | Khong sua slice dau vao | `ROLE_LIST_INVALID`, `ROLE_LIST_LENGTH_INVALID`, `ROLE_LIST_TRUNCATED` |
| `ParseFirstRole` | payload role-list | role dau tien, so role da parse | Khong | Loi tu `ParseRoles` |
| `ReverseCrypt` | buffer tuy y | khong | Sua buffer tai cho | Khong tra loi |
| `BuildCreateRolePacket` | role name, gender, native place | payload 37 byte | Khong | `ROLE_NAME_LENGTH_INVALID`, `ROLE_GENDER_INVALID` |
| `ParseCreateRoleResponse` | payload server | `CreateRoleResult` | Khong | `ROLE_CREATE_RESPONSE_INVALID_bytes_N` |
| `RoleCreateFailureName` | reason byte | ten symbolic | Khong | Khong |
| `BuildRoleSelectPacket` | role name, password tho | payload 25..57 byte | Doc `crypto/rand.Reader` | validation error hoac loi random reader |
| `BuildRoleSelectPacketWithDigest` | role name, chuoi MD5 hex 32 ky tu | payload 25..57 byte | Doc `crypto/rand.Reader` | validation error hoac loi random reader |

Luu y ve ten va account: tat ca gioi han `1..31` trong code la so **byte cua Go string**, khong phai so ky tu Unicode. Package khong chuyen doi charset va khong xac nhan UTF-8.

## 3. Opcode va kich thuoc

| Huong | Opcode | Hang so | Kich thuoc payload | Chuc nang |
| --- | ---: | --- | ---: | --- |
| Client -> Bishop | `0x20` | `LoginProtocol` | 203 | Dang nhap legacy |
| Bishop -> Client | `0x20` | `LoginProtocol` | toi thieu 115 | Ket qua dang nhap |
| Bishop -> Client | `0x21` | `RoleListProtocol` | bien doi | Danh sach nhan vat |
| Client -> Bishop | `0x21` | `CreateRoleRequestProtocol` | 37 | Tao nhan vat |
| Bishop -> Client | `0x22` | `CreateRoleResponseProtocol` | toi thieu 39 | Ket qua tao nhan vat |
| Client -> Bishop | `0x23` | `SelectRoleProtocol` | 25..57 | Chon nhan vat |
| Bishop -> Client | `0x23` | khong co parser rieng | toi thieu 59 | Ket qua chon role va dia chi GS |

`0x21` co hai nghia tuy huong truyen. Khong duoc dispatch chi bang opcode neu code xu ly chung ca hai huong.

## 4. Chuoi xu ly dang nhap hien tai

```mermaid
sequenceDiagram
    participant C as loginprobe
    participant B as Bishop
    participant G as GameServer
    C->>B: TCP connect
    B-->>C: security handshake frame 42 byte
    C->>B: encrypted login payload 0x20
    B-->>C: login result 0x20
    B-->>C: role list 0x21
    alt Tai khoan chua co role
        C->>B: create role 0x21
        B-->>C: create result 0x22
    else Tai khoan da co role cau hinh
        C->>C: tim role bang so sanh chuoi chinh xac
    end
    C->>B: select role 0x23
    B-->>C: select result 0x23 + token + IP/port
    C->>G: TCP connect
    G-->>C: security handshake frame 42 byte
    C->>G: logic login 0x42 + token
    G-->>C: dong bo GS
    C->>G: sync acknowledgement 0x43
```

Luon co security handshake va security frame bao ngoai payload Bishop. Cac ham trong package `bishop` chi lam viec voi **payload da giai ma**, khong lam viec truc tiep voi byte stream TCP.

## 5. Dang nhap Bishop

### 5.1 `BuildOldLoginPacket`

Ham chuan hoa account bang:

```go
account = strings.ToLower(strings.TrimSpace(account))
```

Sau chuan hoa, account phai co 1..31 byte. Password khong duoc trim hay chuan hoa; MD5 duoc tinh tren dung chuoi password caller truyen vao. Digest duoc ghi duoi dang 32 byte ASCII hexadecimal chu thuong.

Layout payload 203 byte:

| Offset | So byte | Kieu | Gia tri |
| ---: | ---: | --- | --- |
| 0 | 1 | byte | opcode `0x20` |
| 1 | 2 | `uint16` little-endian | `202`, bang kich thuoc payload tru opcode |
| 3 | 4 | `uint32` little-endian | hang `0x00050000` |
| 7 | 32 | byte array | account da lowercase/trim, zero-padded |
| 39 | 64 | byte array | 32 byte MD5 hex lowercase, sau do 32 byte zero |
| 103 | 4 | zero/reserved | code hien tai khong gan |
| 107 | 4 | `uint32` little-endian | `uint32(gameVersion)` |
| 111 | 4 | `uint32` little-endian | `uint32(bishopVersion)` |
| 115 | 88 | zero/reserved | code hien tai khong gan |

Vi packet duoc tao bang `make([]byte, 203)`, moi vung khong gan deu bang zero.

Validation hien co:

- account rong hoac dai hon 31 byte bi tu choi;
- account co byte NUL noi bo **khong** bi tu choi;
- password rong van duoc bam va gui;
- `gameVersion` va `bishopVersion` la `int32` nhung duoc cast sang `uint32`, khong co kiem tra mien gia tri.

`loginprobe` goi ham voi game version cau hinh, mac dinh `79`, va Bishop version hard-code `3`.

### 5.2 `ParseLoginResponse`

Parser chi kiem tra:

- payload co it nhat 115 byte;
- byte 0 la `0x20`.

Ket qua duoc doc tu `uint32` little-endian tai offset `3..6`, sau do chi giu byte thap:

```go
result := binary.LittleEndian.Uint32(response[3:7]) & 0xff
```

`loginprobe` coi duy nhat `result == 1` la thanh cong. Y nghia cua cac ma khac chua duoc xac minh trong code hien tai.

Parser khong doi chieu length field tai offset `1..2`, khong yeu cau payload dung 203 byte va bo qua 24 bit cao cua result.

### 5.3 Thu tu response

Sau khi gui login, `loginprobe` doc toi da 16 security frame va tim hai opcode:

- `0x20`: parse login result;
- `0x21`: luu role-list.

Vong lap dung ngay khi da co role-list. Do do, neu role-list den truoc login-result, luong hien tai van tiep tuc ma khong bat buoc da xac nhan `result == 1`. Gioi han 16 la gioi han so frame duoc quet, khong phai retry gui login.

## 6. Danh sach nhan vat

### 6.1 Layout payload ben ngoai

| Offset | So byte | Kieu | Gia tri |
| ---: | ---: | --- | --- |
| 0 | 1 | byte | opcode `0x21` |
| 1 | 4 | `uint32` little-endian | do dai encrypted role-data |
| 5 | 5 | chua xac minh | parser bo qua |
| 10 | `dataLength` | byte array | role-data da `ReverseCrypt` |
| sau do | tuy chon | trailing bytes | parser cho phep va bo qua |

Payload toi thieu la 11 byte vi `dataLength` phai it nhat 1.

### 6.2 Layout sau `ReverseCrypt`

| Offset | So byte | Gia tri |
| ---: | ---: | --- |
| 0 | 1 | so role server bao cao |
| 1 | 54 | record role thu 0 |
| 55 | 54 | record role thu 1 |
| ... | ... | lap theo `1 + index*54` |

Moi record 54 byte:

| Offset trong record | So byte | Gia tri |
| ---: | ---: | --- |
| 0 | 32 | role name, dung o NUL dau tien neu co |
| 32 | 22 | chua duoc parse/chua xac minh |

Parser clone encrypted role-data truoc khi giai ma, nen slice caller khong bi sua.

Ket qua giu nguyen thu tu server. Neu name cua mot record rong, parser dung som va bo qua tat ca record sau, ngay ca khi byte count lon hon.

### 6.3 Kiem tra loi

- `ROLE_LIST_INVALID`: payload ngan hon 11 byte hoac sai opcode;
- `ROLE_LIST_LENGTH_INVALID`: `dataLength < 1` hoac vuot qua so byte con lai tu offset 10;
- `ROLE_LIST_TRUNCATED`: count lon hon so record 54-byte nam tron trong decrypted data.

Parser cho phep:

- `dataLength` nho hon phan payload con lai, tuc trailing bytes bi bo qua;
- name khong co NUL, khi do dung toan bo 32 byte;
- byte name bat ky, khong xac nhan encoding.

`ParseFirstRole` tra `len(roles)` sau khi parse, khong nhat thiet la byte count server bao cao. Comment hien tai goi gia tri nay la "reported role count", nhung implementation thuc te tra so role da append.

## 7. `ReverseCrypt`

`ReverseCrypt` la obfuscation XOR doi xung, khong phai ma hoa co xac thuc. Goi ham hai lan tren cung buffer voi cung do dai se khoi phuc du lieu ban dau.

Voi `N = len(data)`:

1. `key = uint32(N)`.
2. Chia buffer thanh `words = floor(N/4)` word little-endian.
3. Duyet word tu dau buffer; `remaining` giam tu `words` ve 1.
4. Moi word cap nhat `key += uint32(remaining-1) + 778232422` (`0x2E62E266`).
5. XOR word hien tai voi `key` va ghi lai little-endian.
6. Voi `tail = N % 4`, tinh `key ^= uint32(tail)`.
7. Moi byte duoi XOR voi `byte(key & 0xAF)`, sau do dich `key >>= 8`.

Ham sua slice tai cho va khong co gioi han kich thuoc. Khi tai su dung, caller phai clone truoc neu can giu ciphertext.

## 8. Tao nhan vat

### 8.1 `BuildCreateRolePacket`

Layout payload co dinh 37 byte:

| Offset | So byte | Kieu | Gia tri |
| ---: | ---: | --- | --- |
| 0 | 1 | byte | opcode `0x21` |
| 1 | 1 | byte | gender, chi chap nhan `0` hoac `1` |
| 2 | 1 | byte | `0`, comment code la `series_none` |
| 3 | 2 | `uint16` little-endian | native place |
| 5 | 32 | byte array | role name, zero-padded |

Role name phai co 1..31 byte va khong duoc chua NUL. API package khong gioi han `nativePlace`; rieng cau hinh cua `loginprobe` gioi han `1..8`, mac dinh `1`.

### 8.2 `ParseCreateRoleResponse`

Layout toi thieu 39 byte:

| Offset | So byte | Gia tri |
| ---: | ---: | --- |
| 0 | 1 | opcode `0x22` |
| 1 | 4 | chua xac minh, parser bo qua |
| 5 | 32 | role name, cat tai NUL dau tien |
| 37 | 1 | success; zero la that bai, moi gia tri khac zero la thanh cong |
| 38 | 1 | fail reason |

Parser chap nhan trailing bytes va khong kiem tra tinh nhat quan giua `Succeeded` va `FailReason`.

Bang fail reason da duoc dat ten trong code:

| Ma | Ten |
| ---: | --- |
| 0 | `NONE` |
| 1 | `PASSWORD_INVALID` |
| 2 | `NOT_ALLOWED` |
| 3 | `UNKNOWN` |
| 4 | `NAME_FILTERED` |
| 5 | `NAME_EXISTS` |
| 6 | `MAX_ROLES_GATEWAY` |
| 7 | `MAX_ROLES_ZONE` |
| khac | `UNRECOGNIZED` |

Ten tren la mapping cua source hien tai. Y nghia server-side chi duoc xac nhan den muc ten hang so, khong co tai lieu server trong pham vi nay.

### 8.3 Chinh sach tao role cua `loginprobe`

- Chi gui create request neu role-list rong.
- Neu role-list rong ma cau hinh khong co role name, luong dung.
- Neu tai khoan da co it nhat mot role, tool khong tao them role.
- Tool tim configured role bang so sanh chuoi phan biet hoa-thuong (`existingRole == record.RoleName`).
- Neu da co role nhung khong co dung configured role, luong dung tai `role_select`.
- Sau create thanh cong, neu response tra role name rong, tool fallback ve configured role name.

## 9. Chon nhan vat

### 9.1 Hai API dau vao password

`BuildRoleSelectPacket(roleName, password)` bam password tho bang MD5 va dung chuoi hex lowercase 32 byte.

`BuildRoleSelectPacketWithDigest(roleName, passwordDigest)` tranh bam lai khi caller da luu digest. Ham chi xac nhan 32 ky tu va decode duoc hex; chuoi uppercase van qua validation nhung tao key khac chuoi lowercase. Vi key duoc tao tu byte ASCII cua chuoi digest, caller phai dung lowercase de dong nhat voi API password tho.

### 9.2 Tao key 16 byte

Key bat dau bang ASCII:

```text
JxOnLiNeKinGSofT
```

Code duyet 32 byte ASCII digest tu cuoi ve dau va thuc hien:

```go
key[(-i)&0xf] |= ^passwordDigest[i]
```

Day la phep OR voi complement cua tung byte ASCII, khong phai dung 16 byte MD5 tho lam TEA key.

### 9.3 Plaintext QQ-TEA

Voi `n = len(roleName)`:

```text
padding = (8 - ((n + 10) mod 8)) mod 8
plainLength = padding + 3 + n + 7
```

`plainLength` luon chia het cho 8. Buffer ban dau duoc lap day bang `crypto/rand.Reader`, sau do:

- 3 bit thap cua byte 0 chua `padding`;
- role name duoc copy tu offset `padding + 3`;
- 7 byte cuoi bi dat zero;
- cac byte prefix/padding con lai giu random.

Bang kich thuoc:

| Do dai role name | Encrypted role | Payload select hoan chinh |
| --- | ---: | ---: |
| 1..6 | 16 | 25 |
| 7..14 | 24 | 33 |
| 15..22 | 32 | 41 |
| 23..30 | 40 | 49 |
| 31 | 48 | 57 |

Cipher xu ly block 8 byte bang TEA 16 round, doc block/key theo big-endian, va dung chaining QQ rieng. Ket qua QQ-TEA sau do con bi `ReverseCrypt` mot lan nua.

Vi co random prefix, cung role/password se sinh ciphertext khac nhau o moi lan goi.

### 9.4 Layout request `0x23`

| Offset | So byte | Kieu | Gia tri |
| ---: | ---: | --- | --- |
| 0 | 1 | byte | opcode `0x23` |
| 1 | 4 | zero/reserved | code hien tai khong gan |
| 5 | 4 | `uint32` little-endian | do dai encrypted role |
| 9 | bien doi | byte array | QQ-TEA ciphertext sau `ReverseCrypt` |

### 9.5 Response chon role va handoff GS

Package `bishop` chua co parser cong khai cho response nay. `loginprobe` doc truc tiep mot security frame va yeu cau payload co it nhat 59 byte, opcode `0x23`.

| Offset | So byte | Kieu | Gia tri dung boi tool |
| ---: | ---: | --- | --- |
| 0 | 1 | byte | opcode `0x23` |
| 1 | 32 | chua xac minh | bo qua |
| 33 | 4 | `uint32` little-endian | game result, `1` la thanh cong |
| 37 | 16 | byte array | logic-login token cho GS |
| 53 | 4 | raw IPv4 octets | dia chi GS |
| 57 | 2 | `uint16` little-endian | cong GS |
| 59+ | tuy chon | chua xac minh | bo qua |

Tool khong validate IP unspecified, multicast hay port zero. Tool cung khong bo qua packet khac trong luc cho response: security frame dau tien sau select phai la response `0x23` hop le.

## 10. Timeout, retry va trang thai

### 10.1 Deadline trong mot lan ket noi

| Giai doan | Gioi han hien tai |
| --- | --- |
| TCP connect Bishop | context timeout 5 giay |
| Doc security handshake Bishop | read deadline 3 giay |
| Gui login/create/select | write deadline 3 giay cho tung buoc |
| Cho login + role-list | mot read deadline tuyet doi 5 giay, toi da 16 frame |
| Cho create response | mot read deadline tuyet doi 5 giay, bo qua frame khac den khi gap `0x22` |
| Cho select response | mot read deadline tuyet doi 5 giay, chi doc mot frame |
| TCP connect GS | 3 giay |
| Security handshake + logic-login GS | deadline chung read/write 8 giay |
| Vong lap GS | read deadline duoc day them 2 giay moi lan doc; timeout bi bo qua |
| Tra ping GS | write deadline 3 giay, sau do xoa |

Khong co retry packet trong mot session Bishop. Khi `runBot` tra ve vi loi/disconnect, controller cho 5 giay roi khoi dong lai **toan bo** chuoi ket noi, lap vo han den khi worker context bi huy.

Context huy cua controller chi duoc kiem tra sau khi `runBot` da tra ve. No khong duoc truyen vao cac TCP loop dang chay, nen `Close` khong tu dong dong ngay mot GS connection dang song.

### 10.2 Trang thai quan ly

Controller chi cong khai hai trang thai account:

- `idle`: khong co worker dang so huu account;
- `active`: worker dang chay, ke ca dang ket noi, dang retry, da vao game hay dang cho socket.

Khong co state enum rieng cho `bishop_connect`, `bishop_login`, `role_create`, `role_select`, `gs_connect` hay `online`. Cac giai doan chi quan sat duoc qua log.

## 11. Ma loi va log stage

### Loi validation/parser cua package

| Nhom | Loi |
| --- | --- |
| Account | `ACCOUNT_LENGTH` |
| Role name | `ROLE_NAME_LENGTH_INVALID` |
| Gender | `ROLE_GENDER_INVALID` |
| Digest | `PASSWORD_DIGEST_INVALID` |
| Role list | `ROLE_LIST_INVALID`, `ROLE_LIST_LENGTH_INVALID`, `ROLE_LIST_TRUNCATED` |
| Create response | `ROLE_CREATE_RESPONSE_INVALID_bytes_N` |
| Login response | `invalid response bytes=N` |

### Prefix/stage log cua tool

- `BISHOP_LOGIN_ERROR`: `packet`, `send`, `receive`, `response`, `result`, `role_list`;
- `ROLE_CREATE_ERROR`: `config`, `build`, `send`, `response` hoac reason code server;
- `ROLE_SELECT_ERROR`: `build`, `send`, `response`, `result`;
- `GAME_ENTER_ERROR`: `connect`, `security`, `send`, `protocol_table`, `receive`, cac reply GS;
- `DISCONNECTED`: loi sau khi tool da danh dau login hoan tat;
- `LOGIN_ERROR`: cac loi tong hop hoac stage khong co prefix rieng.

Ham `clean` chuyen moi `net.Error` co `Timeout() == true` thanh chuoi `timeout`.

## 12. Vi du tai su dung API

### Tao payload login

```go
packet, err := bishop.BuildOldLoginPacket(" TestUser ", "secret", 79, 3)
if err != nil {
    return err
}
// packet co 203 byte; account tren wire la "testuser".
// Can gui packet qua securityStream, khong ghi truc tiep len TCP tru handshake.
```

### Doc danh sach va tao role khi rong

```go
roles, err := bishop.ParseRoles(roleListPayload)
if err != nil {
    return err
}

if len(roles) == 0 {
    createPacket, err := bishop.BuildCreateRolePacket("Bot001", 0, 1)
    if err != nil {
        return err
    }
    _ = createPacket // gui qua security stream
}
```

### Chon role bang digest da luu

```go
digest := "5ebe2294ecd0e0f08eab7690d2a6ee69" // MD5("secret"), lowercase
selectPacket, err := bishop.BuildRoleSelectPacketWithDigest("Bot001", digest)
if err != nil {
    return err
}
_ = selectPacket
```

Khong nen snapshot-test toan bo select packet vi prefix ngau nhien. Test nen tiem random reader co dinh vao helper noi bo, hoac chi kiem tra layout/round-trip voi decryptor tuong ung.

## 13. Thanh phan co the tai su dung

### Co the dung truc tiep

- Cac builder/parser trong package `bishop`: khong phu thuoc database, controller hay OS.
- `ReverseCrypt`: dung duoc cho role-data cung dinh dang, nhung phai truyen buffer co dung bien packet.
- `BuildRoleSelectPacketWithDigest`: phu hop voi credential vault da luu MD5 hex lowercase.
- `RoleCreateFailureName`: phu hop cho log, metrics va API response.

### Nen tach thanh package truoc khi tai su dung rong

- `securityStream`, `readFrame`, `cryptBuffer`: hien la symbol private trong package `main` va phu thuoc `publicKeys` generated cung package.
- Parser response select-role: hien nam inline trong `runBot`, nen de sai offset khi co them client khac.
- State machine Bishop -> GS: hien nam trong mot ham `runBot` dai, khong expose context hay event callback.
- Timeout policy: dang hard-code; nen dua vao config neu co nhieu moi truong server.

### Khong nen tai su dung nhu primitive bao mat hien dai

- MD5 password digest;
- `ReverseCrypt`;
- security stream XOR bang bang key co dinh;
- QQ-TEA 16 round khong authentication tag.

Chung chi nen dung de tuong thich giao thuc legacy trong kenh da duoc kiem soat.

## 14. Edge case va diem chua xac minh

### Da xac nhan tu code

- Account login cho phep NUL noi bo, role name thi khong.
- Uppercase MD5 hex qua validation cua `BuildRoleSelectPacketWithDigest` nhung tao key khac lowercase.
- Role-list co empty name se dung parse som.
- `ParseFirstRole` tra so role parse duoc, khong chac bang count server.
- Login flow co the tiep tuc khi role-list den truoc login-result.
- Create-response cho phep success khac zero cung fail reason khac zero.
- Select-response chi duoc doc mot frame, khong dispatch/skip packet xen ke.
- Moi gioi han ten/account la byte length.
- Tool chi tao role khi account khong co role nao.

### Chua xac minh tu source hien tai

- Y nghia cac byte reserved trong login request/response.
- Y nghia 22 byte con lai cua moi role record.
- Charset thuc te cua account va role name tren server.
- Danh sach day du login result code ngoai `1`.
- Y nghia server-side chinh xac cua moi create failure reason ngoai ten hang so.
- Y nghia offset `1..32` trong select response.
- Server co dam bao thu tu login-result truoc role-list hay khong.
- Server co the gui packet xen ke truoc select response hay khong.

## 15. Kiem chung

Tai thoi diem viet tai lieu:

```text
go test ./bot-runtime/bishop ./tools/loginprobe
```

build thanh cong, nhung hai package bao `no test files`. Vi vay cac layout tren duoc xac nhan tu implementation hien tai, chua phai tu bo test tu dong hay capture moi duoc kem trong repository.
