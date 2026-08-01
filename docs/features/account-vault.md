# Account Vault: danh muc credential nhung va journal doi mat khau

## 1. Muc dich va pham vi

Package `bot-runtime/accountvault` quan ly hai lop du lieu:

1. **Seed catalog**: danh muc account ban dau duoc `accountpack` nen, bao ve bang Windows DPAPI va nhung vao executable.
2. **Password journal**: file cuc bo duoc DPAPI bao ve, luu mat khau da doi va giao dich doi mat khau dang cho xu ly.

Muc tieu la khong ghi mat khau plaintext vao file runtime, cung cap lookup an toan hon cho API quan tri, va cho phep khoi phuc khi process dung giua luc cap nhat MySQL va cap nhat credential noi bo.

Nguon chinh:

- `bot-runtime/accountvault/accountvault.go`
- `bot-runtime/accountvault/embedded_data.go`
- `bot-runtime/accountvault/embedded_data_generated.go` (sinh tu dong, khong sua tay)
- `tools/loginprobe/application.go` va `controller.go` (noi tich hop thuc te)

## 2. Kien truc du lieu

```text
data_account/data.txt (plaintext)
        |
        | accounts.LoadFile + accountvault.PackEmbedded
        v
compact JSON -> gzip -> Windows DPAPI (machine scope)
        |
        v
embedded_data_generated.go -> executable
        |
        | accountvault.Open
        v
Vault in memory <---- DPAPI-protected password journal
        |
        +---- List: metadata, khong password
        +---- Find*: credential cho luong tin cay
        +---- Begin/Commit/Rollback: giao dich doi password
```

Du lieu JSON seed noi bo dung key ngan:

```json
[{"u":"account_01","p":"<REDACTED>","r":"NhanVatDemo","g":0}]
```

Day chi la schema minh hoa, khong phai noi dung that.

## 3. Hang so va loi cong khai

| Loi | Khi xay ra | Cach xu ly thuong dung |
|---|---|---|
| `ErrAccountNotFound` | Username khong co trong catalog | Tra 404/not found cho lop API |
| `ErrPendingNotFound` | `Commit`/`Rollback` voi ID khong ton tai | Xem lai tinh idempotent cua caller; lookup `Pending` truoc neu can |
| `ErrPendingExists` | Mot account da co giao dich doi password dang cho | Tra conflict, khong bat dau giao dich song song |
| `ErrPasswordUnchanged` | Password moi giong password dang co hieu luc | Tra conflict/no-op |
| `ErrEmbeddedDataMissing` | Chua co blob/count do `accountpack` sinh | Chay `tools/accountpack` truoc khi build |

Hang so noi bo quan trong:

- Purpose seed: `kiemthe/bot-platform/account-seed/v1`.
- Purpose journal: `kiemthe/bot-platform/account-journal/v1` kem entropy theo catalog.
- Journal version hien tai: `1`.
- JSON seed sau giai nen toi da: 4 MiB.

Purpose la optional entropy cua DPAPI. Bao ve va giai ma phai dung dung cung byte purpose.

## 4. Kieu du lieu cong khai

### `Account`

```go
type Account struct {
    Username           string `json:"username"`
    RoleName           string `json:"role_name"`
    Gender             byte   `json:"gender"`
    PasswordOverridden bool   `json:"password_overridden"`
}
```

DTO nay co the dua vao danh sach quan tri vi khong chua password/hash. `PasswordOverridden` chi phan anh override da `Commit`; pending change khong lam co nay thanh `true`.

### `Credential`

```go
type Credential struct {
    Account
    Password string `json:"-"`
}
```

Chi dung trong luong Go tin cay de dang nhap/dang ky. Tag `json:"-"` ngan encoder JSON mac dinh xuat password, nhung khong ngan viec log struct bang `%+v`, debugger hay memory dump.

### `PendingChange` va `PendingCredential`

```go
type PendingChange struct {
    ID        string    `json:"id"`
    Username  string    `json:"username"`
    CreatedAt time.Time `json:"created_at"`
}

type PendingCredential struct {
    PendingChange
    Password string `json:"-"`
}
```

`PendingChange` phu hop de liet ke/tracking ma khong lo password. `PendingCredential` chi nen dung trong startup reconciliation.

## 5. Khoi tao va dong goi

### `Open(journalPath string) (*Vault, error)`

Trinh tu:

1. Kiem tra `embeddedAccountData` va `embeddedAccountCount` da duoc sinh.
2. Chuyen `journalPath` thanh duong dan tuyet doi; path rong la loi.
3. DPAPI-unprotect blob nhung voi purpose seed.
4. Giai nen gzip, gioi han output 4 MiB.
5. Decode JSON voi `DisallowUnknownFields`; cam du lieu JSON du thua phia sau.
6. So sanh so record voi `embeddedAccountCount`.
7. Validate tung record va chan username/role trung khong phan biet hoa thuong.
8. Tao index username va role.
9. Tinh fingerprint catalog va entropy rieng cho journal.
10. Doc, giai ma va validate journal neu file ton tai.

Vi du tich hop:

```go
journalPath := filepath.Join(filepath.Dir(executable), "loginprobe.credentials")
vault, err := accountvault.Open(journalPath)
if err != nil {
    return fmt.Errorf("open embedded account catalog: %w", err)
}
```

Trong `loginprobe`, journal nam cung thu muc executable voi ten `loginprobe.credentials`.

### `PackEmbedded(records []accounts.Account) ([]byte, error)`

API cho tool build:

1. Yeu cau catalog khong rong.
2. Goi `accounts.Validate` cho moi record.
3. Chan username va role trung theo lowercase.
4. Chuyen username ve lowercase; giu role, password va thu tu.
5. Marshal compact JSON.
6. Nen gzip muc `BestCompression`.
7. DPAPI-protect voi machine scope va purpose seed.

Blob ket qua chi giai ma duoc tren may Windows da pack no. Xem them `docs/tools/accountpack.md`.

## 6. Lookup va metadata

### `List() []Account`

- Tra metadata theo thu tu seed source.
- Khong tra password/hash.
- Tra slice moi, caller khong sua state noi bo.
- Duoc bao ve boi read lock.

Thu tu nay duoc `loginprobe.StartBatch` dung de chon N account dau tien.

### `Fingerprint() string`

Tra SHA-256 lowercase hex, 64 ky tu. Hash bao gom theo dung thu tu:

- Do dai + byte username.
- Do dai + byte password seed.
- Do dai + byte role.
- Mot byte gender.

Fingerprint thay doi khi credential, role, gender hoac thu tu seed thay doi. No dai dien **catalog nhung ban dau**, khong thay doi khi journal co password override.

`registration` luu fingerprint vao `bot_runtime_state` de bo qua lan provision lai neu catalog nay da duoc xu ly thanh cong.

### `Find(query string) (Credential, bool)`

- Trim va lowercase query.
- Tim username truoc, neu khong co moi tim role.
- Username co quyen uu tien neu mot username trung text voi role cua account khac.

### `FindUsername(username string)` va `FindRole(roleName string)`

Hai ham lookup ro nghia, trim/case-insensitive:

- Dung `FindUsername` cho thao tac DB/doi password.
- Dung `FindRole` cho lua/API chon nhan vat.
- Dung `Find` chi khi endpoint co chu y chap nhan ca hai loai target.

Credential tra ve dung password override da commit neu co; neu khong thi dung password seed.

## 7. Giao dich doi mat khau

Vault dung mau **durable intent** de giam cua so mat dong bo giua file credential va MySQL.

### `Begin(username, newPassword) (PendingChange, error)`

1. Lowercase/trim username va lookup trong catalog.
2. Validate password bang `accounts.ValidateCredentials`.
3. So sanh voi password dang co hieu luc.
4. Chan pending thu hai cho cung username.
5. Sinh ID 128-bit ngau nhien, encode thanh 32 ky tu hex.
6. Ghi pending vao state.
7. Save journal ma hoa bang file tam + sync + rename.
8. Neu save loi, phuc hoi state in-memory truoc do.

### `Commit(changeID) error`

- Yeu cau ID dang nam trong pending map.
- Chuyen password pending thanh override, luu `ChangeID` va `UpdatedAt` UTC.
- Xoa pending va save atomic.
- Neu save loi, rollback state in-memory.

### `Rollback(changeID) error`

- Xoa pending ma khong tao override.
- Save atomic; phuc hoi in-memory neu save loi.

### `Pending() []PendingChange`

Tra danh sach pending khong password, sort tang dan theo `CreatedAt`, sau do theo ID neu trung timestamp.

### `FindPending(changeID) (PendingCredential, bool)`

Tra password de luong khoi phuc so sanh voi DB. Khong dua gia tri nay ra HTTP/log.

## 8. Luong doi mat khau thuc te trong `loginprobe`

```text
API yeu cau doi password
        |
        v
vault.Begin(new password) -- ghi pending ben vung truoc
        |
        v
registration.ChangePassword(current -> new, compare-and-swap)
        |
        +-- thanh cong --------------------> vault.Commit
        |
        +-- loi ro rang not found/mismatch -> vault.Rollback
        |
        +-- loi mo ho ---------------------> verify DB
                                                |
                                                +-- new da hieu luc -> Commit
                                                +-- verify loi/khong chac -> giu pending
```

Khi khoi dong, `reconcilePasswordChanges` chay **truoc** provision catalog:

1. Liet ke pending.
2. Lay `PendingCredential`.
3. Goi `registration.MatchesPassword` voi password moi.
4. Neu DB khop, `Commit`; neu khong khop, `Rollback`.
5. Loi DB hoac loi ghi journal lam startup dung, tranh tiep tuc voi credential khong chac chan.

## 9. Dinh dang va bao ve journal

Plaintext logic cua journal co schema noi bo:

```json
{
  "v": 1,
  "o": {
    "account_01": {
      "p": "<REDACTED>",
      "id": "<32-hex-change-id>",
      "at": "<UTC timestamp>"
    }
  },
  "p": {
    "<change-id>": {
      "u": "account_02",
      "p": "<REDACTED>",
      "at": "<UTC timestamp>"
    }
  }
}
```

Truoc khi ghi file, JSON duoc DPAPI-protect voi entropy gom:

- Chuoi purpose journal va byte NUL.
- SHA-256 cua username, role, gender theo thu tu catalog.

He qua:

- Doi password **seed** ma khong doi identity/order van co the mo journal cu, vi entropy journal khong chua password.
- Doi username, role, gender hoac thu tu catalog lam entropy thay doi; journal cu khong giai ma duoc.
- Journal cua catalog/may khac khong nen copy sang.

Khi load, vault chan:

- Version khac `1`.
- Unknown JSON field hoac trailing JSON.
- Override/pending tham chieu account khong ton tai hay sai canonical lowercase.
- Password khong qua `ValidateCredentials`.
- Metadata ID/timestamp rong.
- Hai pending cho cung mot username.

Khong co co che tu dong quarantine/repair journal hong; `Open` tra loi va startup dung.

## 10. Dong bo va do ben

- Tat ca method state dung `sync.RWMutex`; lookup/list co the chay song song, mutation duoc serialize.
- Moi mutation clone journal truoc khi save de khoi phuc state neu I/O that bai.
- Ghi qua file tam trong cung thu muc, `Write`, `Sync`, `Close`, roi `Rename` den path dich.
- Thu muc duoc tao voi mode `0o700`, file tam `0o600`. Tren Windows, ACL/semantics thuc te phu thuoc OS; khong coi Unix mode la lop bao mat duy nhat.
- Chua co lock lien process. Khong mo hai process ghi cung mot `journalPath`; last writer hoac rename conflict co the lam mat cap nhat.
- Khong sync directory sau rename, nen durability truoc mat dien van phu thuoc filesystem/OS.

## 11. Edge case va han che bao mat

- DPAPI dung `CRYPTPROTECT_LOCAL_MACHINE`: rang buoc theo may, khong theo user. Process/user co quyen phu hop tren cung may co the la mot phan cua threat model; van can ACL va han che truy cap executable/journal.
- Credential ton tai dang Go `string` trong memory suot thoi gian vault song; `clear` chi duoc dung cho mot so buffer tam, khong bien vault thanh secure enclave.
- `json:"-"` khong ngan lo qua log formatting, panic dump, debugger hay telemetry tuy bien.
- Blob nhung khong chong binary bi thay the; DPAPI bao mat du lieu, khong cung cap chu ky phan phoi executable.
- Fingerprint bao gom password seed. Du la SHA-256, khong nen dung no nhu mot public identifier neu password co entropy thap.
- `Find` cho phep namespace username/role giao nhau. Endpoint nhay cam nen dung lookup ro loai.
- File journal khong ton tai duoc coi la state rong. File rong/hong/tu may khac la loi, khong duoc bo qua.
- Thay generated blob ma quen thay `embeddedAccountCount` se gay count mismatch luc `Open`.

## 12. Diem tai su dung

- Pattern `protector` noi bo tach ma hoa khoi logic vault, thuan loi de viet test bang fake protector trong cung package.
- Pattern `Begin -> external side effect -> Commit/Rollback` co the tai su dung cho state cuc bo can dong bo voi DB, mien la co luong startup reconciliation.
- `catalogFingerprint` + bang runtime-state phu hop cho provision idempotent cac catalog bat bien.
- `List`/`Credential` tach DTO public va secret-bearing DTO la mau nen giu cho API khac.
- `machineprotect` co the dung rieng cho checkpoint/token cuc bo; moi loai du lieu phai co purpose version rieng.

## 13. Checklist van hanh

1. Chay `accountpack` tren dung may Windows se chay bot.
2. Build executable co `embedded_data_generated.go` moi.
3. Dat executable va journal trong thu muc chi service account/admin duoc doc/ghi.
4. Bao dam chi mot instance dung mot journal path.
5. Khong xoa pending bang tay sau crash; de startup reconciliation quyet dinh.
6. Neu thay identity/order catalog, lap ke hoach xu ly journal cu truoc khi deploy.
7. Khong in `Credential.Password` hoac `PendingCredential.Password`.
