# Tham chieu giao thuc mang Bishop va GameServer

Tai lieu nay la ban do wire-level cua code hien hanh trong `src-bot`. No tuyet doi khong dung `old_src` lam nguon. Moi truong hop source hien tai khong dat ten field hoac khong co parser day du deu duoc danh dau **chua xac minh**.

## 1. Mo hinh lop

```text
TCP byte stream
  -> security frame: WORD totalLength + payload
      -> frame handshake dau tien: plaintext, 42 byte payload
      -> cac frame sau: payload XOR-obfuscated theo send/recv key
          -> Bishop application packet
          -> hoac mot/nhieu/phan GS protocol packet
```

Hai ket noi deu dung cung lop security framing:

1. client -> Bishop;
2. client -> GameServer sau khi Bishop tra token va endpoint.

Security frame khong tu dat ranh gioi cho GS packet: mot frame GS co the chua nhieu packet, hoac mot packet co the bi tach qua nhieu frame. `gsProtocolStream` co buffer de ghep lai.

Nguon:

- [`secure.go`](../../bot-platform/tools/loginprobe/secure.go)
- [`public_keys_generated.go`](../../bot-platform/tools/loginprobe/public_keys_generated.go)
- [`gsprotocol.go`](../../bot-platform/tools/loginprobe/gsprotocol.go)
- [`hardware.go`](../../bot-platform/tools/loginprobe/hardware.go)
- [`main.go`](../../bot-platform/tools/loginprobe/main.go)
- [`bot-runtime/bishop`](../../bot-platform/bot-runtime/bishop)

## 2. Quy uoc endian va chuoi

| Khu vuc | Quy uoc |
| --- | --- |
| Security frame length | `uint16` little-endian |
| Handshake encoded keys | `uint32` little-endian truoc khi transform |
| Security XOR word | doc/ghi `uint32` little-endian |
| Bishop integer fields | little-endian |
| Role-list record | name la raw bytes; integer da biet dung little-endian |
| QQ-TEA block va key word | `uint32` big-endian |
| GS dynamic `wLength` | `uint16` little-endian |
| GS IDs/timestamp/code da parse | `uint32` little-endian |
| GS IPv4 trong Bishop response | 4 octet dung theo thu tu dia chi IP |

String duoc copy nhu raw Go string bytes. Khong co buoc UTF-8 validation, Unicode normalization, locale conversion hay code-page conversion.

## 3. Security frame

### 3.1 Framing

Moi frame tren TCP co:

| Offset | So byte | Kieu | Gia tri |
| ---: | ---: | --- | --- |
| 0 | 2 | `uint16` little-endian | tong kich thuoc frame, bao gom 2 byte header |
| 2 | `size-2` | byte array | payload |

Reader dung `io.ReadFull` cho ca header va payload, nen xu ly dung short-read cua TCP.

Dieu kien reader:

- `size < 2` -> `SECURITY_FRAME_LENGTH_INVALID`;
- `size` toi da ve ly thuyet la 65535 do field chi co 16 bit;
- payload toi da doc duoc la 65533 byte.

Nhanh `size > 65535` trong code khong the xay ra sau khi doc vao `uint16`.

Sender clone payload, ma hoa clone, tao buffer `len(payload)+2`, ghi length bang `uint16`, roi goi `conn.Write` mot lan. Sender khong tu kiem tra payload lon hon 65533; neu tai su dung voi payload qua lon, length se bi truncate modulo 65536.

Sender bo qua so byte `n` ma `conn.Write` tra ve va chi kiem tra `error`. `net.Conn` thong thuong phai tra loi khi short-write, nhung mot wrapper/implementation khong tuan thu day du co the lam frame bi ghi thieu ma caller khong phat hien.

### 3.2 Handshake dau ket noi

Frame dau tien tu server duoc doc nhu plaintext. Payload phai dung 42 byte va:

| Offset | So byte | Dieu kien/cach dung |
| ---: | ---: | --- |
| 0 | 1 | phai bang `0x20` |
| 1 | 1 | phai bang `0x00` |
| 2 | 6 | chua xac minh, bo qua |
| 8 | 4 | encoded client-send key, little-endian |
| 12 | 5 | chua xac minh, bo qua |
| 17 | 4 | encoded client-receive key, little-endian |
| 21 | 21 | chua xac minh, bo qua |

Tong frame tren wire cua handshake la 44 byte: 2 byte frame header + 42 byte payload.

Opcode-like byte `0x20` o day thuoc payload handshake truoc security. No khong duoc nham voi Bishop application login `0x20` sau khi security stream da duoc tao.

Neu size, byte 0 hoac byte 1 khong khop, `acceptSecurity` tra `SECURITY_HANDSHAKE_INVALID`.

### 3.3 Decode handshake key

Voi encoded `uint32 value`:

```text
value = NOT((value XOR 0x2E6D23CF) + 0xD192DC67) mod 2^32
key   = (value >> 24) OR (value << 24) OR (value AND 0x00FFFF00)
```

Phep cong, NOT va shift tuan theo wrap-around `uint32` cua Go. Cong thuc cuoi doi cho byte ngoai cung va giu hai byte giua.

Hai key doc lap duoc luu:

- `sendKey`: ma hoa payload client gui;
- `recvKey`: giai ma payload server gui.

### 3.4 `cryptBuffer`

Day la XOR stream theo frame, doi xung cho encrypt/decrypt.

Voi buffer dai `L`, initial state la key theo huong:

```text
words = floor(L / 4)
state = initialKey

for remaining = words down to 1:
    index = (remaining - 1 + int(state)) mod len(publicKeys)
    state = publicKeys[index] + 0x2E6D23C1 mod 2^32
    word[offset] = LE32(word[offset]) XOR state

tail = L mod 4
state = state XOR publicKeys[tail mod len(publicKeys)]
for each tail byte:
    byte = byte XOR low8(state)
    state = state >> 8
```

Khac voi `bishop.ReverseCrypt`, tail cua `cryptBuffer` dung toan bo low byte cua state, khong mask `0xAF`.

Code nhan con tro key nhung khong ghi state cuoi tro lai `*key`. Vi vay moi frame cua cung huong bat dau lai tu key handshake ban dau; state chi tien hoa ben trong mot payload.

### 3.5 Bang `publicKeys`

`public_keys_generated.go` chua 5.679 hang `uint32`, thu tu la mot phan bat buoc cua thuat toan. Snapshot tai thoi diem viet:

| Thuoc tinh | Gia tri |
| --- | --- |
| So phan tu | 5.679 |
| Phan tu dau | `0x853B9129` |
| Phan tu cuoi | `0x5B4D7C60` |
| SHA-256 file | `01DC5DACA39A738AE2312F74D4BCC3F981747299F9AF5AA4DBB005596B1A6430` |

File co comment generated va khong nen sua tay. Copy thieu, doi thu tu hay dung bang khac se lam moi payload sau handshake sai.

Tren kien truc `int` 32-bit, `int(state)` co the am sau conversion va co nguy co tao index am sau phep `%`. Code hien tai an toan theo cach nay tren target 64-bit dang duoc build, nhung chua portable ro rang sang 32-bit.

### 3.6 Tinh chat bao mat

Da xac nhan tu implementation:

- khong co MAC/authentication tag;
- khong co sequence number;
- khong co nonce/IV moi frame;
- key state duoc reset ve initial key o moi frame;
- bien doi la XOR, nen bit flip tren ciphertext se bit flip plaintext tuong ung;
- handshake khong co xac minh danh tinh server trong code nay.

Day la lop tuong thich legacy, khong nen xem la TLS hay dung de bao ve ket noi tren mang khong tin cay.

## 4. Bang tong hop Bishop application packet

Kich thuoc trong bang la payload **sau khi giai ma security frame**, khong bao gom 2 byte security header.

| Huong | Opcode | Kich thuoc | Packet |
| --- | ---: | ---: | --- |
| C -> Bishop | `0x20` | 203 | Old login request |
| Bishop -> C | `0x20` | >=115 | Login response |
| Bishop -> C | `0x21` | variable | Role-list response |
| C -> Bishop | `0x21` | 37 | Create-role request |
| Bishop -> C | `0x22` | >=39 | Create-role response |
| C -> Bishop | `0x23` | 25..57 | Select-role request |
| Bishop -> C | `0x23` | >=59 | Select-role/handoff response |

### 4.1 Login request `0x20`, 203 byte

```text
00       BYTE  protocol = 0x20
01..02   WORD  length = 202, LE
03..06   DWORD constant = 0x00050000, LE
07..38   CHAR  account[32], lowercase + trim, zero padded
39..102  CHAR  passwordDigestArea[64]
                39..70 = MD5(password) as 32 lowercase ASCII hex bytes
                71..102 = zero
103..106 DWORD unknown/reserved = zero
107..110 DWORD gameVersion, LE
111..114 DWORD bishopVersion, LE
115..202 BYTE  unknown/reserved[88] = zero
```

Vi du phan dau voi account `TestUser`, password `secret`, game version 79, Bishop version 3:

```text
20 CA 00 00 00 05 00 74 65 73 74 75 73 65 72 ...
```

MD5 hex duoc dat tai offset 39 la `5ebe2294ecd0e0f08eab7690d2a6ee69`.

### 4.2 Login response `0x20`

```text
00       BYTE  protocol = 0x20
01..02   WORD  field chua xac minh; parser khong doc
03..06   DWORD result container, LE; parser chi dung low byte
07..114  BYTE  chua xac minh; parser chi yeu cau ton tai
115+     BYTE  trailing duoc chap nhan
```

`result == 1` duoc tool coi la success. Cac ma khac chua co mapping xac nhan.

### 4.3 Role-list response `0x21`

```text
00       BYTE  protocol = 0x21
01..04   DWORD encryptedDataLength, LE
05..09   BYTE  unknown[5]
10..     BYTE  ReverseCrypt(roleData), dung encryptedDataLength byte
```

Sau `ReverseCrypt`:

```text
00       BYTE  roleCount
01..     ROLE_BASE_INFO[roleCount]
```

Moi record 54 byte; 32 byte dau la role name, 22 byte sau chua xac minh.

### 4.4 Create request `0x21`, 37 byte

```text
00       BYTE  protocol = 0x21
01       BYTE  gender (0 hoac 1)
02       BYTE  series = 0
03..04   WORD  nativePlace, LE
05..36   CHAR  roleName[32], zero padded
```

### 4.5 Create response `0x22`, toi thieu 39 byte

```text
00       BYTE  protocol = 0x22
01..04   BYTE  unknown[4]
05..36   CHAR  roleName[32]
37       BYTE  succeeded (0=false, nonzero=true)
38       BYTE  failReason
39+      BYTE  trailing duoc chap nhan
```

Fail reason co mapping 0..7 trong [`bishop-protocol.md`](../features/bishop-protocol.md#82-parsercreateroleresponse).

### 4.6 Select request `0x23`

```text
00       BYTE  protocol = 0x23
01..04   DWORD zero/reserved
05..08   DWORD encryptedRoleLength, LE
09..     BYTE  ReverseCrypt(QQ_TEA(rolePlain))
```

#### Key derivation

```text
digestASCII = lowercase hex(MD5(password))  // 32 byte
key         = ASCII("JxOnLiNeKinGSofT")    // 16 byte
for i = 31 down to 0:
    key[(-i) AND 0x0F] = key[...] OR NOT(digestASCII[i])
```

`BuildRoleSelectPacketWithDigest` khong ep lowercase. Digest uppercase tao ciphertext khac.

#### Role plaintext format

```text
padding     = (8 - ((roleByteLength + 10) mod 8)) mod 8
plainLength = padding + 3 + roleByteLength + 7

byte 0             = random high 5 bit + padding trong low 3 bit
byte 1..padding+2  = random
role               = bat dau tai offset padding+3
last 7 byte        = zero
```

#### TEA va QQ chaining

Moi block 8 byte duoc doc theo big-endian va TEA 16 round voi delta `0x9E3779B9`.

Cho block plaintext `P_i`, `C_-1 = 0`, `X_-1 = 0`:

```text
X_i = P_i XOR C_(i-1)
C_i = TEA16(X_i, key) XOR X_(i-1)
```

Implementation luu `previousPlain = X_i`, khong phai `P_i` goc. Sau QQ-TEA, toan bo ciphertext bi `ReverseCrypt`.

### 4.7 Select/handoff response `0x23`

```text
00       BYTE  protocol = 0x23
01..32   BYTE  unknown[32]
33..36   DWORD gameResult, LE; 1=success trong tool
37..52   BYTE  logicLoginToken[16]
53..56   BYTE  IPv4[4]
57..58   WORD  gameServerPort, LE
59+      BYTE  trailing duoc chap nhan
```

Code hien tai khong co type/parser rieng cho packet nay.

## 5. Handoff va logic login GameServer

Sau select success:

1. ket noi TCP toi IPv4/port nhan tu Bishop, timeout 3 giay;
2. nhan va decode security handshake y het Bishop;
3. gui logic-login payload 19 byte qua security stream.

Logic-login request:

```text
00       BYTE  protocol = 0x42
01..16   BYTE  token[16] lay tu Bishop response offset 37
17       BYTE  zero/reserved
18       BYTE  byte(gameVersion)
```

`gameVersion` cau hinh bi gioi han 0..255 nen conversion sang byte khong mat du lieu trong `loginprobe`. Package Bishop tu than khong ap gioi han nay.

Luu y direction: bang fixed-size cua parser inbound khai bao `0x42` dai 23 byte, trong khi client logic-login `0x42` dai 19 byte. Kich thuoc packet legacy co the khac theo huong.

## 6. Framing GS ben trong security payload

### 6.1 Fixed-size protocol

`loadProtocolSizes` tra bang fixed-size danh cho **packet GS inbound ma tool parse**. Kich thuoc da gom byte protocol.

| Decimal | Hex | Size | Field duoc tool hieu |
| ---: | ---: | ---: | --- |
| 66 | `0x42` | 23 | chua xac minh |
| 67 | `0x43` | 1 | `syncEnd = true` |
| 68 | `0x44` | 50 | `playerID = LE32(packet[1:5])` |
| 70 | `0x46` | 11 | chua xac minh |
| 73 | `0x49` | 34 | chua xac minh |
| 74 | `0x4A` | 43 | chua xac minh |
| 75 | `0x4B` | 7 | chua xac minh |
| 79 | `0x4F` | 17 | chua xac minh inbound |
| 81 | `0x51` | 9 | chua xac minh |
| 84 | `0x54` | 13 | chua xac minh |
| 88 | `0x58` | 5 | lock code tai `packet[1:5]` |
| 98 | `0x62` | 97 | chua xac minh |
| 99 | `0x63` | 5 | chua xac minh |
| 101 | `0x65` | 5 | chua xac minh |
| 123 | `0x7B` | 17 | chua xac minh |
| 124 | `0x7C` | 3 | chua xac minh |
| 129 | `0x81` | 2 | chua xac minh |
| 130 | `0x82` | 5 | server time tai `packet[1:5]` |
| 140 | `0x8C` | 6 | chua xac minh |
| 146 | `0x92` | 5 | chua xac minh |
| 151 | `0x97` | 5 | chua xac minh |
| 161 | `0xA1` | 5 | chua xac minh |
| 163 | `0xA3` | 9 | chua xac minh |
| 165 | `0xA5` | 1 | `loginEnd = true` |
| 166 | `0xA6` | 1 | chua xac minh |
| 170 | `0xAA` | 20 | chua xac minh |
| 178 | `0xB2` | 641 | chua xac minh |
| 186 | `0xBA` | 8 | chua xac minh |
| 201 | `0xC9` | 16 | chua xac minh |
| 202 | `0xCA` | 5 | chua xac minh |
| 203 | `0xCB` | 7 | chua xac minh |
| 205 | `0xCD` | 1 | chua xac minh |
| 217 | `0xD9` | 21 | chua xac minh |
| 220 | `0xDC` | 12 | chua xac minh |
| 231 | `0xE7` | 6 | chua xac minh |

Comment source noi bang nay danh cho version 79 va da map tu `kprotocolsizeinit.h` semantics/capture, nhung cac artifact do khong nam trong pham vi xac minh cua tai lieu. Vi vay chi chinh map literal va behavior parser o tren la da xac nhan.

### 6.2 Variable-size protocol

Moi opcode khong co trong fixed map duoc coi la packet variable:

```text
00       BYTE protocol
01..02   WORD wLength, LE
03..     BYTE body

totalPacketSize = 1 + wLength
```

Theo comment code, `wLength` la so byte **sau ProtocolType**, nen no bao gom chinh 2 byte length field.

Parser can it nhat 3 byte moi tinh duoc size. Size phai tu 1 den `1<<20`, va buffer phai co du byte. Do `wLength` chi 16 bit, dynamic total thuc te toi da 65536.

Packet malformed co `wLength = 0` tao total size 1; parser se an opcode va de hai byte length lai lam dau packet ke tiep, gay mat dong bo. Khong co validation `wLength >= 2`.

### 6.3 Streaming buffer

`gsProtocolStream.feed`:

- append payload frame moi vao buffer ton du;
- parse lap cho den khi buffer rong hoac packet cuoi chua du;
- giu phan packet chua du cho frame sau;
- co the tra nhieu event tu mot security frame.

Neu gap size invalid, ham tra error ma khong xoa/resync buffer. `runBot` khong dong session khi gap error, nhung cung khong reset buffer. Vi byte invalid van nam dau buffer, cac frame sau co the lap lai cung loi va khong parse duoc du lieu moi.

Khi co inspect error, `runBot` xoa `lockCode` va `ping` events da thu duoc trong lan feed do, nhung khong xoa `playerID`, `syncEnd`, `loginEnd` hay `gameCode`.

`inspectGSProtocols` la parser batch khong buffer. Source hien tai khong goi ham nay trong runtime path.

## 7. GS packet da duoc xu ly

### 7.1 Player ID: inbound `0x44`

Fixed size 50 byte. Tool chi doc:

```text
00       BYTE 0x44
01..04   DWORD playerID, LE
05..49   BYTE chua xac minh
```

Gia tri zero khong cap nhat state `playerID` cua session.

### 7.2 Sync-end: inbound `0x43`, outbound `0x43`

Inbound `0x43` co fixed size 1 va chi la tin hieu `syncEnd`.

Outbound acknowledgement cung opcode `0x43` nhung dai 17 byte. Day la vi du ro rang rang opcode/size phu thuoc huong.

Neu sync-end den khi chua co `playerID`, tool dung session voi `PLAYER_ID_MISSING`; no khong cho them frame de doi player ID.

### 7.3 Login-end: inbound `0xA5`

Fixed size 1. Tool danh dau dang nhap hoan tat ngay khi gap packet nay, khong bat buoc da gui sync acknowledgement.

Session cung duoc danh dau hoan tat ngay sau khi gui sync acknowledgement thanh cong. Hai bang chung login hop le trong logic hien tai la:

- `evidence=sync_ack`;
- `evidence=login_end`.

### 7.4 Lock code: inbound `0x58`, outbound `0x4F`

Challenge inbound:

```text
00       BYTE 0x58
01..04   DWORD code, LE
```

Reply:

```text
00       BYTE 0x4F
01..04   DWORD cung code, LE
```

Reply dai 5 byte, du fixed map inbound khai bao opcode `0x4F` dai 17 byte. Khong duoc dung inbound map de validate packet outbound.

### 7.5 Ping: inbound `0x82`, outbound `0x6C`

Challenge:

```text
00       BYTE 0x82
01..04   DWORD serverTime, LE
```

Reply 9 byte:

```text
00       BYTE 0x6C (decimal 108)
01..04   DWORD serverTime echo, LE
05..08   DWORD process uptime milliseconds, LE
```

Uptime duoc tinh tu luc bat dau `runBot` sau GS logic-login setup, cast sang `uint32`; no wrap sau xap xi 49,7 ngay.

### 7.6 Game code: inbound `0xDB`, outbound `0xB7`

`0xDB` (decimal 219) khong co trong fixed map, nen duoc parse theo dynamic framing. Tool can packet co it nhat 4 byte va doc type tai offset 3:

```text
00       BYTE 0xDB
01..02   WORD wLength, LE
03       BYTE gameCodeType
```

Chi type `0` duoc ho tro. Gia tri reply:

```text
s = "tt" + strings.ToLower(account)
value = int32(
    int64(s[len(s)-2]) * 45678
  + int64(s[len(s)-1]) * 56789 * 213
  - int64(len(s)) * 110
)
```

Index string trong cong thuc la byte index. Reply:

```text
00       BYTE 0xB7 (decimal 183)
01       BYTE gameCodeType
02..05   DWORD uint32(value), LE
```

Type khac 0 chi duoc log `unsupported`; tool khong gui response fallback.

## 8. Hardware/sync acknowledgement `0x43`

### 8.1 Dau vao runtime

`loginprobe` tao du lieu gia lap tu account:

```text
accountHash = MD5(strings.ToLower(account))
hardwareID  = LE32(accountHash[0:4])
seed        = LE32(accountHash[4:8])
timestamp   = 0
```

Account o day chi lowercase, khong trim nhu `BuildOldLoginPacket`. Neu credential co khoang trang dau/cuoi, account tren login packet va account dung tao hardware data co the khac nhau.

Hardware ID chi co 32 bit va duoc sinh quyet dinh, nen co the collision. No khong phai hardware fingerprint that duoc thu thap tu may.

### 8.2 `hardwareRand`

Voi `seed` la `uint32`, phep toan wrap theo 32 bit:

```text
hi = ((((seed >> 16) XOR (seed AND 0xFFFF)) * 65497 + 5242801) AND 0xFFFF)
lo = (((seed AND 0xFFFF) * 65497 + 5242801) AND 0xFFFF)
return (hi << 16) OR lo
```

### 8.3 Tao payload

```text
enc1 = hardwareRand(seed XOR 0x20080612)
enc2 = hardwareRand(enc1)
enc3 = hardwareRand(enc2)

values[0] = hardwareID XOR enc1
values[1] = hardwareID XOR timestamp XOR enc3
values[2] = seed
values[3] = timestamp XOR enc2

mask0 = (playerID AND 0xFFFF)^2
mask1 = hardwareRand(mask0)
mask2 = hardwareRand(mask1)
mask3 = hardwareRand(mask2)
mask4 = hardwareRand(mask3)
```

Packet 17 byte:

```text
00       BYTE 0x43
01..04   DWORD values[0] XOR mask1, LE
05..08   DWORD values[1] XOR mask2, LE
09..12   DWORD values[2] XOR mask3, LE
13..16   DWORD values[3] XOR mask4, LE
```

Tool chi gui mot lan cho moi session (`syncAckSent`).

## 9. Timeout va retry tren wire path

| Buoc | Timeout/deadline | Xu ly khi timeout/loi |
| --- | --- | --- |
| Dial Bishop | 5 giay | ket thuc attempt |
| Handshake Bishop | read 3 giay | ket thuc attempt |
| Gui login | write 3 giay | ket thuc attempt |
| Nhan login/role-list | read deadline tuyet doi 5 giay, max 16 frame | ket thuc attempt |
| Gui create | write 3 giay | ket thuc attempt |
| Nhan create response | read deadline tuyet doi 5 giay | skip opcode khac, ket thuc khi timeout |
| Gui select | write 3 giay | ket thuc attempt |
| Nhan select response | read deadline tuyet doi 5 giay, 1 frame | ket thuc attempt |
| Dial GS | 3 giay | ket thuc attempt |
| Handshake + logic-login GS | deadline chung 8 giay | ket thuc attempt |
| Doc GS sau do | rolling read deadline 2 giay | timeout bi bo qua, tiep tuc vo han |
| Gui ping reply | write deadline 3 giay | ket thuc neu loi |
| Gui lock/game-code/sync reply | khong dat write deadline rieng | co the block theo behavior socket/OS |
| Sau khi attempt ket thuc | 5 giay | controller khoi dong lai tu Dial Bishop |

Read deadline 5 giay o Bishop duoc dat mot lan cho ca vong doc, khong reset sau moi frame. Tuong tu, create response co so frame skip khong gioi han nhung van bi chan boi deadline tuyet doi 5 giay.

Khong co exponential backoff, jitter, max attempt hay phan loai loi permanent. Ca validation error va credential/server reject cung se bi worker thu lai toan bo sau 5 giay neu worker van active.

## 10. Loi va edge case wire-level

| Khu vuc | Hanh vi hien tai |
| --- | --- |
| Security handshake sai length/magic | `SECURITY_HANDSHAKE_INVALID` |
| Security frame size 0 hoac 1 | `SECURITY_FRAME_LENGTH_INVALID` |
| EOF giua frame | loi `io.ReadFull` duoc day len |
| Payload gui >65533 | sender khong chan; length 16-bit bi truncate |
| Security integrity | khong phat hien ciphertext bi sua neu plaintext van parse duoc |
| Login response trailing data | duoc bo qua |
| Role-list declared length nho hon payload | trailing data duoc bo qua |
| Role-list count vuot record | `ROLE_LIST_TRUNCATED` |
| Select response xen ke packet khac | bi coi la response sai, attempt dung |
| GS unknown opcode | mac dinh coi la dynamic, khong co registry direction-aware |
| GS malformed dynamic length 0/1 | co the lam parser mat dong bo |
| GS invalid size | buffer khong resync, session co the khong parse duoc nua |
| GS read timeout | bo qua vo han, khong heartbeat timeout tong |
| Sync-end den truoc player ID | dung session ngay |
| Game-code type khac 0 | log va khong reply |
| Shutdown controller | khong cancel truc tiep socket dang nam trong `runBot` |

## 11. Mau orchestration de tai su dung

Pseudo-code dung dung bien lop:

```go
conn := dialBishop()
secure := acceptSecurity(conn) // doc plaintext handshake frame

login, _ := bishop.BuildOldLoginPacket(account, password, 79, 3)
_ = secure.send(login)         // secure.send tu them frame header va obfuscation

for {
    payload, _ := secure.recv() // tra application payload da giai ma
    switch payload[0] {
    case bishop.LoginProtocol:
        result, _ := bishop.ParseLoginResponse(payload)
        _ = result
    case bishop.RoleListProtocol:
        roles, _ := bishop.ParseRoles(payload)
        _ = roles
    }
}
```

Khong dung `conn.Write(login)` truc tiep sau handshake: server dang cho security-framed ciphertext, khong phai raw Bishop payload.

Khi chuyen sang GS, phai tao **securityStream moi** tu handshake cua GS; khong tai su dung send/recv key cua Bishop.

## 12. Thanh phan nen dong goi de tai su dung

| Thanh phan | Hien tai | Huong tai su dung |
| --- | --- | --- |
| Bishop builders/parsers | package rieng `bishop` | dung truc tiep |
| Security framing | private trong `tools/loginprobe` | tach thanh `bot-runtime/...` va mang theo exact public key table |
| Bishop select response parser | inline trong `runBot` | tao struct `GameServerNotice` + parser co validation |
| GS stream parser | private, co buffer | tach package va truyen registry theo version/huong |
| GS event extraction | gan cung parser | tach packet framing khoi semantic decoder |
| Hardware acknowledgement | private, deterministic | tach package neu nhieu client can, ghi ro no la synthetic identity |
| Timeout/retry | hard-code trong orchestration | dua thanh policy/config va phan loai loi retryable |

Neu tach security stream, can them cac guard truoc khi coi la API tong quat:

- chan send payload >65533;
- xu ly short-write bang write-all ro rang;
- target 32-bit hoac index bang `uint32` an toan;
- context-aware read/write;
- test vector handshake, encryption va multi-frame;
- ghi ro day chi la legacy obfuscation, khong cung cap authenticity.

## 13. Cac diem chua xac minh

- Ten chinh thuc cua cac field handshake ngoai hai encoded key.
- Cach server sinh hai encoded key.
- Nguon/generator thuc te cua 5.679 `publicKeys` ngoai comment generated.
- Ten chinh thuc cua 35 fixed GS protocol trong map, tru cac semantic ma runtime dang su dung.
- Version GS khac 79 co cung table hay khong.
- Charset wire cua account/role.
- Y nghia cac reserved field Bishop.
- Mapping day du cua Bishop login result.
- `0xA5 loginEnd` va `0x43 syncEnd` co thu tu bat buoc hay khong.
- Server co chap nhan uppercase digest trong select key derivation hay khong; code chi cho thay no tao key khac.
- Cac packet GS outgoing co length field an hay fixed layout nao o server; source hien tai chi tao raw payload nhu da liet ke.

## 14. Kiem chung hien tai

Lenh sau build thanh cong tai thoi diem viet:

```text
go test ./bot-runtime/bishop ./tools/loginprobe
```

Ca hai package deu bao `no test files`. Tai lieu la phan anh chinh xac cua code hien tai, nhung chua co automated wire-vector tests de bao ve cac offset, key schedule va parser behavior khoi regression.
