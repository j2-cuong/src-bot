# Registration va Machine Protection

## 1. Tong quan

Hai package nay cung cap ha tang cho credential nhung:

- `bot-runtime/registration`: tao/kiem tra/doi mat khau account truc tiep trong MySQL va luu marker catalog da provision.
- `bot-runtime/machineprotect`: bao ve byte bi mat bang Windows DPAPI, machine scope.

`accountvault` noi hai phan lai: no dung `machineprotect` cho seed/journal, va `loginprobe` dung `registration` de dong bo credential voi database game.

## 2. Package `registration`

### 2.1 Muc dich

Package thao tac hai bang MySQL:

```text
account(loginName, password_hash, ...)
bot_runtime_state(state_key, state_value, updated_at)
```

No khong tao bang `account`. Bang nay phai co san trong database game. Bang `bot_runtime_state` duoc tao lazy neu chua ton tai va user DB co quyen `CREATE`.

Password duoc bam MD5 lowercase hex de tuong thich HomePage/game hien tai. Day la yeu cau legacy, khong phai thuat toan password hien dai.

### 2.2 Config va gia tri mac dinh

```go
type Config struct {
    Host     string
    Port     uint16
    User     string
    Password string
    Database string

    Timeout         time.Duration
    ReadTimeout     time.Duration
    WriteTimeout    time.Duration
    MaxOpenConns    int
    MaxIdleConns    int
    ConnMaxLifetime time.Duration
}
```

| Truong | Mac dinh khi zero/rong | Validation |
|---|---:|---|
| `Host` | `127.0.0.1` | Trim |
| `Port` | `3306` | Package chi thay zero; lop env gioi han 1..65535 |
| `User` | Khong co | Bat buoc, trim |
| `Password` | Chuoi rong | Package cho phep, tuy DB |
| `Database` | Khong co | Bat buoc, trim |
| `Timeout` | 5 giay | Khong am |
| `ReadTimeout` | 5 giay | Khong am |
| `WriteTimeout` | 5 giay | Khong am |
| `MaxOpenConns` | 10 | Khong am |
| `MaxIdleConns` | 5 | Khong am va khong lon hon max open |
| `ConnMaxLifetime` | 5 phut | Khong am |

`tools/loginprobe` anh xa environment:

| Bien | Bat buoc | Mac dinh |
|---|---|---|
| `BOT_DB_HOST` | Khong | `127.0.0.1` tai `registration` |
| `BOT_DB_PORT` | Khong | `3306` |
| `BOT_DB_USER` | Co | - |
| `BOT_DB_PASSWORD` | Co (full mode) | - |
| `BOT_DB_NAME` | Co | - |

Vi du PowerShell, dung placeholder:

```powershell
$env:BOT_DB_HOST = '127.0.0.1'
$env:BOT_DB_PORT = '3306'
$env:BOT_DB_USER = '<db-user>'
$env:BOT_DB_PASSWORD = '<db-password>'
$env:BOT_DB_NAME = '<account-database>'
go run ./tools/loginprobe
```

### 2.3 `New(config Config) (*Registrar, error)`

Trinh tu:

1. Trim/default/validate config.
2. Tao DSN `tcp` bang `go-sql-driver/mysql`.
3. Bat `AllowNativePasswords`.
4. Cau hinh pool.
5. `PingContext` voi timeout ket noi.

Neu ping that bai, pool duoc dong va loi co prefix `connect account database`.

Driver config khong cau hinh TLS. Voi default loopback, traffic o may cuc bo; neu tro `Host` den may tu xa, phai bo sung TLS truoc khi coi ket noi la duoc bao ve.

### 2.4 Kieu va loi cong khai

```go
type Status string

const (
    StatusCreated Status = "created"
    StatusExists  Status = "exists"
)
```

| Loi | Y nghia |
|---|---|
| `ErrAccountNotFound` | `loginName` khong ton tai |
| `ErrPasswordHashMismatch` | Account co ton tai nhung hash khac, hoac co concurrent update khac gia tri mong muon |

`Registrar` chi giu `*sql.DB`; mot instance duoc tai su dung dong thoi theo semantics cua `database/sql`.

### 2.5 `Ensure(ctx, username, password) (Status, error)`

Muc tieu: tao account neu chua co, nhung khong ghi de password cua account da ton tai.

Luong:

1. Kiem tra registrar da khoi tao; trim username; username/password khong rong.
2. Tinh `md5(password)` lowercase hex.
3. Query hash theo `loginName`.
4. Neu ton tai va hash khop case-insensitive: `StatusExists`.
5. Neu ton tai va hash khac: `ErrPasswordHashMismatch`.
6. Neu chua co: `INSERT INTO account (loginName, password_hash)` bang parameter.
7. Neu insert gap MySQL duplicate key `1062`, query lai de xu ly race giua hai writer.

Vi du:

```go
ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
defer cancel()

status, err := registrar.Ensure(ctx, credential.Username, credential.Password)
if err != nil {
    return err
}
log.Printf("account=%s status=%s", credential.Username, status)
```

Khong log password/hash. Ham nay chi validate khong rong, khong ap dung do dai/regex cua `accounts`; caller nen goi `accounts.ValidateCredentials` hoac lay du lieu tu vault da validate.

### 2.6 `MatchesPassword(ctx, username, password) (bool, error)`

- Account khong ton tai: tra `(false, nil)`.
- Account ton tai: so sanh stored hash va MD5 input bang `EqualFold`.
- Loi query/context: tra error.

Ham duoc dung de xac dinh ket qua cua mot password change bi loi mo ho va de reconcile pending luc startup.

### 2.7 `ChangePassword(ctx, username, currentPassword, newPassword) error`

Day la compare-and-swap cap DB:

```sql
UPDATE account
SET password_hash = <new-hash>
WHERE loginName = <username>
  AND password_hash = <stored-hash-da-doc>
```

Trinh tu:

1. Kiem tra input khong rong.
2. Doc stored hash; khong co account thi `ErrAccountNotFound`.
3. Xac minh `currentPassword`; sai thi `ErrPasswordHashMismatch`.
4. UPDATE co dieu kien de khong ghi de mot concurrent change.
5. `RowsAffected == 1`: thanh cong.
6. `RowsAffected > 1`: loi schema/data vi mot loginName da tac dong nhieu dong.
7. `RowsAffected == 0`: query lai; neu hash hien tai da bang new hash thi coi la idempotent success, nguoc lai mismatch.

Luu y: package khong validate new password theo quy tac 6..36 rune; `accountvault.Begin` lam viec do trong luong chuan.

### 2.8 Fingerprint catalog

#### `CatalogFingerprintMatches(ctx, fingerprint) (bool, error)`

- Yeu cau chuoi dung 64 ky tu `0-9a-f` lowercase.
- Query key co dinh `account_catalog_sha256` trong `bot_runtime_state`.
- Khong co row: cache miss `(false, nil)`.
- MySQL error `1146` (missing table): tao bang roi tra cache miss.
- So sanh fingerprint case-sensitive.

#### `StoreCatalogFingerprint(ctx, fingerprint) error`

Upsert idempotent. Neu table chua co, tao va thu upsert lai.

DDL hien tai:

```sql
CREATE TABLE IF NOT EXISTS bot_runtime_state (
    state_key VARCHAR(64) NOT NULL,
    state_value VARCHAR(255) NOT NULL,
    updated_at TIMESTAMP NOT NULL
        DEFAULT CURRENT_TIMESTAMP
        ON UPDATE CURRENT_TIMESTAMP,
    PRIMARY KEY (state_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8;
```

Quyen DB toi thieu theo tinh nang:

- `SELECT`, `INSERT`, `UPDATE` tren `account`.
- `SELECT`, `INSERT`, `UPDATE` tren `bot_runtime_state`.
- `CREATE` neu cho phep package tu tao `bot_runtime_state`.

### 2.9 Luong provision catalog trong `loginprobe`

```text
vault.Fingerprint
      |
      v
CatalogFingerprintMatches?
  | yes                         | no
  v                             v
skip all                 for vault.List order:
                              FindUsername
                              Ensure effective password
                                  |
                                  +-- bat ky loi -> khong luu fingerprint
                                  +-- tat ca OK -> StoreCatalogFingerprint
```

Dac tinh:

- Provision tung account, moi account co context timeout 8 giay.
- Partial success khong duoc rollback; lan khoi dong sau chay lai va `Ensure` lam no idempotent.
- Marker chi noi catalog da reconcile tai mot thoi diem. Neu admin xoa/sua account trong DB sau do ma fingerprint nhung khong doi, startup se skip va khong phat hien drift.
- Password journal override la password effective khi `Ensure`; fingerprint van la fingerprint seed.

### 2.10 `Close()`

Dong pool. Goi tren nil/uninitialized registrar la no-op. Nen `defer registrar.Close()` ngay sau `New` thanh cong.

### 2.11 Edge case va han che

- MD5 khong salt, rat yeu ve mat bao mat; chi giu vi schema/login legacy. Khong tai su dung cho he thong moi.
- Query dung `LIMIT 1`; schema nen co unique key tren `account.loginName`. Neu data bi trung, `ChangePassword` co the phat hien `RowsAffected > 1` nhung lookup ban dau van chi thay mot dong.
- Username trong SQL duoc trim nhung khong lowercase. Catalog chuan lowercase; caller ngoai catalog can tu quyet dinh canonicalization.
- Context timeout/cancel do caller chiu trach nhiem cho moi operation, tru `PingContext` trong `New`.
- Logic chi dac biet hoa MySQL error 1062 va 1146; loi permission/network/schema khac duoc boc va tra ve.
- Khong co transaction bao phu toan bo catalog; tinh an toan den tu idempotency va fingerprint chi ghi sau khi tat ca thanh cong.

## 3. Package `machineprotect`

### 3.1 API

```go
func Protect(plaintext, purpose []byte) ([]byte, error)
func Unprotect(ciphertext, purpose []byte) ([]byte, error)

var ErrUnsupported error
```

Tren Windows, package goi:

- `CryptProtectData` tu `crypt32.dll`.
- `CryptUnprotectData` tu `crypt32.dll`.
- `LocalFree` tu `kernel32.dll` de giai phong buffer do Windows cap.

Tren he dieu hanh khac, ca hai ham tra `ErrUnsupported` nho build tag `!windows`.

### 3.2 Semantics cua `purpose`

`purpose` la optional entropy, khong phai metadata tu mo ta va khong duoc luu kem blob boi package. Caller phai:

- Dung dung cung byte khi `Protect` va `Unprotect`.
- Gan version/domain rieng cho tung loai artifact.
- Khong tai su dung purpose mo ho nhu `secret` cho nhieu schema.

Vi du:

```go
purpose := []byte("kiemthe.example.token/v1")
blob, err := machineprotect.Protect(token, purpose)
if err != nil {
    return err
}

plain, err := machineprotect.Unprotect(blob, purpose)
if err != nil {
    return err
}
defer clear(plain)
```

### 3.3 Frame version

Truoc khi Protect, package tao:

```text
[1-byte version = 1][plaintext...]
```

Sau Unprotect, no kiem tra buffer khong rong va version bang `1`; neu sai tra `CryptUnprotectData returned an invalid secret frame`.

Frame giup phat hien blob tu protocol khac va cho phep version hoa sau nay. No khong thay the purpose/version migration o lop caller.

### 3.4 Co DPAPI duoc dung

Protect dung:

- `CRYPTPROTECT_UI_FORBIDDEN`: khong bat UI/prompt trong service.
- `CRYPTPROTECT_LOCAL_MACHINE`: blob rang buoc voi may Windows, khong rang buoc mot user cu the.

Unprotect dung UI-forbidden va cung optional entropy. DPAPI tu blob biet scope da bao ve.

### 3.5 Quan ly bo nho va gioi han

- Input phai vua `uint32` vi Windows `DATA_BLOB` dung size 32-bit.
- Buffer frame plaintext tam duoc `clear` sau Protect.
- Buffer decrypted do DPAPI cap duoc copy sang Go slice, wipe, roi `LocalFree`.
- Caller so huu slice plaintext tra ve va nen `clear` ngay khi dung xong.
- Go khong dam bao xoa moi ban sao cua secret (stack, string, GC, debugger), nen day la best-effort hygiene.

### 3.6 Loi va edge case

- Purpose sai, blob hong, blob tu may khac hoac DPAPI key khong kha dung: `CryptUnprotectData: <Windows error>`.
- Go syscall tra errno zero trong mot so truong hop; helper fallback sang `syscall.GetLastError`.
- Plaintext rong van bao ve duoc vi frame co mot byte version.
- Ciphertext rong/khong hop le se that bai tai DPAPI hoac validation frame.
- `ErrUnsupported` tren Linux/macOS co nghia cac binary phu thuoc `accountvault.Open/PackEmbedded` khong co tinh nang nay ngoai Windows.

### 3.7 Bao mat thuc te

- Machine scope bao ve khoi viec copy file/blob sang may khac, nhung khong phai user-scope isolation.
- Administrator, process co quyen cao hoac actor kiem soat may co the vuot qua boundary nay.
- DPAPI khong bao ve secret sau khi da giai ma trong process.
- DPAPI khong xac thuc code goi; integrity cua executable/deployment can co co che rieng.
- Luon ket hop ACL hep, service account phu hop, han che log/dump va bao ve backup.

## 4. Diem tai su dung

- `registration.Ensure` phu hop cho seed idempotent tren schema legacy co hash MD5.
- `registration.ChangePassword` la mau compare-and-swap chong lost update.
- Fingerprint marker phu hop voi du lieu provision bat bien, nhung can co che audit neu DB co the drift.
- `machineprotect` phu hop cho secret/checkpoint cuc bo chi chay tren mot Windows host; package `controlqueue` cung dung no cho checkpoint.
- Moi consumer `machineprotect` nen co purpose chua domain + artifact + version, va co gioi han kich thuoc/validation schema rieng sau decrypt.

## 5. Checklist thay doi

1. Neu doi schema `account`, cap nhat SQL va bo sung migration/test.
2. Neu doi cach bam password, xac nhan HomePage/game server cung doi dong bo.
3. Neu doi fingerprint format, version hoa state key hoac migration marker cu.
4. Neu doi frame/purpose DPAPI, lap ke hoach regenerate/migrate artifact cu.
5. Test race `Ensure` va `ChangePassword` tren MySQL that.
6. Test Windows cho blob cung may, sai purpose, blob hong va may khac.
7. Khong dua DB password, account password hay protected blob da giai ma vao log/test snapshot.
