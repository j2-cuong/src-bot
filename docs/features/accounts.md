# Accounts: doc va kiem tra danh muc tai khoan

## 1. Pham vi

Tai lieu nay mo ta package `bot-runtime/accounts`. Package chiu trach nhiem doc bang tai khoan dang pipe-delimited, chuyen tung dong thanh du lieu Go va kiem tra cac rang buoc ma luong dang ky/dang nhap bot can dung.

Package nay **khong** ket noi co so du lieu, **khong** ma hoa du lieu va **khong** tu tao nhan vat. No la lop dau vao dung chung cho `tools/accountpack`, `accountvault` va cac luong khoi tao bot.

Nguon chinh:

- `bot-runtime/accounts/accounts.go`
- `data_account/data.txt` (chi mo ta cau truc; tai lieu khong sao chep credential that)

## 2. Kieu du lieu va hang so cong khai

```go
const (
    GenderMale   byte = 0
    GenderFemale byte = 1
)

type Account struct {
    SourceLine int
    Username   string
    Password   string
    RoleName   string
    Gender     byte
}
```

Y nghia:

| Truong | Y nghia | Luu y |
|---|---|---|
| `SourceLine` | So dong 1-based trong file nguon | Dung de bao loi/doi chieu; bang `0` neu tu khoi tao struct bang code |
| `Username` | Ten dang nhap game | Parser chuyen ve chu thuong |
| `Password` | Mat khau plaintext can cho dang ky/dang nhap | Khong duoc dua vao log, JSON hay tai lieu |
| `RoleName` | Ten nhan vat khoi tao/gan voi bot | Gioi han theo **byte**, khong phai so ky tu Unicode |
| `Gender` | Gia tri protocol `0` hoac `1` | Nen dung hai hang so thay vi magic number |

## 3. Schema file `data_account/data.txt`

File hien tai la bang 9 cot. Vi tri mac dinh khi file khong co header:

| Vi tri 1-based | Cot | Parser co dung khong? |
|---:|---|---|
| 1 | STT | Khong |
| 2 | Nhom | Khong |
| 3 | Tac pham | Khong |
| 4 | Phe | Khong |
| 5 | Bang hoi | Khong |
| 6 | Username | Co |
| 7 | Password | Co |
| 8 | Ten nhan vat/role | Co |
| 9 | Gioi tinh | Co |

Vi du **gia lap, khong phai credential that**:

```text
| STT | Nhom | Tac pham | Phe | Bang hoi | Username | Password | Ten nhan vat | Gioi tinh |
| 1 | demo | demo | demo | demo | account_01 | <REDACTED> | NhanVatDemo | Nam |
```

Quy tac dinh dang:

- Moi dong du lieu phai bat dau bang `|`.
- Dau `|` o cuoi dong la tuy chon; khoang trang quanh moi o duoc cat bo.
- Dong trong va dong ma sau khi trim bat dau bang `#` se bi bo qua.
- Ky tu `|` khong co co che escape, vi vay khong the nam trong password hay role khi doc tu file.
- Scanner chap nhan toi da 1 MiB cho mot dong; vuot qua gioi han se tra loi scanner.
- Neu khong co header, dong du lieu dau tien phai co dung 9 cot va parser dung co dinh cac cot 6-9.
- Neu co header, co the them/doi thu tu cac cot khong lien quan; parser tim cot theo ten chuan hoa.

Ten header duoc nhan dang:

| Truong | Ten chap nhan, khong phan biet hoa/thuong |
|---|---|
| Username | `Username` |
| Password | `Password` |
| Role | `Role`, `Role Name`, `Ten nhan vat`, ban co dau tuong ung (`t\u00ean nh\u00e2n v\u1eadt` trong source Go) |
| Gender | `Gender`, `Gioi tinh`, ban co dau tuong ung (`gi\u1edbi t\u00ednh` trong source Go) |

Mot dong bi xem la header neu co `Username` hoac `Password`. Khi da bi xem la header, no bat buoc phai co du ca username, password, role va gender; neu thieu parser dung ngay voi loi.

## 4. API cong khai

### `LoadFile(path string) ([]Account, error)`

Mo file, goi `Parse`, sau do dong file.

- Loi mo file duoc tra truc tiep.
- Loi parse duoc boc boi thong diep `parse account data: ...`.
- Neu parse thanh cong nhung dong file loi, loi dong file duoc tra ve.
- Ham doc toan bo danh muc vao slice; thu tu dong hop le duoc giu nguyen.

Vi du:

```go
records, err := accounts.LoadFile("data_account/data.txt")
if err != nil {
    return fmt.Errorf("load accounts: %w", err)
}
for _, record := range records {
    fmt.Printf("line=%d username=%s role=%s\n",
        record.SourceLine, record.Username, record.RoleName)
}
```

Khong in `record.Password`.

### `Parse(reader io.Reader) ([]Account, error)`

Dung khi du lieu den tu file, resource nhung, bo nho hoac test fixture.

Luong xu ly cua tung dong:

1. Trim ca dong; bo qua dong trong/comment.
2. Kiem tra dong bat dau bang `|`.
3. Tach cot va trim tung gia tri.
4. Phat hien/cap nhat layout neu la header.
5. Doc username, password, role va gender theo layout.
6. Chuyen username ve chu thuong, parse gender.
7. Goi `Validate`.
8. Chan trung username va role, khong phan biet hoa/thuong.
9. Them vao ket qua va ghi `SourceLine`.

Parser dung ngay tai loi dau tien. Neu khong tim thay dong tai khoan nao, ham tra `no account rows found`.

### `ParseGender(value string) (byte, error)`

Bang anh xa:

| Dau vao sau trim/lowercase | Ket qua |
|---|---:|
| `nam`, `male`, `0` | `GenderMale` (`0`) |
| `nu`, `female`, `1`, hoac `n\u1eef` trong source Go | `GenderFemale` (`1`) |
| Gia tri khac | Loi `unsupported gender ...` |

### `GenderName(gender byte) string`

Tra `female` neu gia tri bang `GenderFemale`; moi gia tri khac tra `male`. Ham nay phu hop de log du lieu da duoc validate. No khong tu bao loi voi byte bat hop le, nen khong dung no thay cho `Validate`.

### `Validate(account Account) error`

Kiem tra day du credential va thong tin role:

- Goi `ValidateCredentials`.
- `RoleName` phai dai 1..31 **byte**.
- `RoleName` khong duoc chua byte NUL (`\x00`).
- `Gender` chi duoc `0` hoac `1`.

### `ValidateCredentials(username, password string) error`

Dung cho dang ky/dang nhap/doi mat khau khi khong can role:

- Username dai 6..16 byte.
- Username chi gom ASCII `A-Z`, `a-z`, `0-9`, `_`.
- Password dai 6..36 ky tu Unicode, tinh bang rune (`utf8.RuneCountInString`).
- Ham khong trim dau vao. Goi truc tiep bang code voi username/password co khoang trang se khac voi `Parse`, vi parser da trim tung cot truoc.

## 5. Validation va tinh duy nhat

| Dieu kien | Muc so sanh | Hanh vi |
|---|---|---|
| Username trung | Khong phan biet hoa/thuong | Bao dong hien tai va dong xuat hien truoc |
| Role trung | Khong phan biet hoa/thuong | Bao dong hien tai va dong xuat hien truoc |
| Username trung role cua account khac | Khong duoc chan tai package nay | `accountvault.Find` se uu tien username; nen dung `FindUsername`/`FindRole` neu can ro nghia |
| Password trung | Khong kiem tra | Nhieu account co the dung cung password |
| Header lap lai | Duoc phep | Layout duoc cap nhat va dong header bi bo qua |

## 6. Cac loi va edge case quan trong

- File co header sai encoding co the lam alias tieng Viet khong duoc nhan dang. Dung `Username`, `Password`, `Role`, `Gender` la cach on dinh nhat khi sinh file tu he thong khac.
- `RoleName` dem theo byte: chu co dau UTF-8 co the dat gioi han 31 byte som hon 31 ky tu.
- `Password` dem theo rune, nhung khong kiem tra byte NUL hay tap ky tu. He thong dich (game protocol/DB) co the co rang buoc hep hon.
- Parser trim password trong bang. Do do password co chu y bat dau/ket thuc bang khoang trang khong the bieu dien bang format nay.
- Mot dong khong bat dau bang `|` luon la loi, ke ca khi noi dung trong giong CSV/TSV.
- Parser khong tra ket qua mot phan; bat ky dong loi nao cung lam ca lan doc that bai.
- `SourceLine` la dong vat ly, bao gom ca comment/header da bo qua, rat huu ich khi sua file.

## 7. Diem tai su dung

- Dung `Parse(io.Reader)` de validate du lieu import truoc khi ghi DB hay tao artifact.
- Dung `ValidateCredentials` trong API doi mat khau de dong bo quy tac voi account seed.
- Dung `ParseGender` khi nhan text tu CLI/config; luu byte protocol sau khi parse.
- Giu `Account` la DTO noi bo; khi tra qua HTTP, tao DTO khac khong co `Password` nhu `accountvault.Account`.
- Neu can them cot metadata, uu tien header co ten cot thay vi dua vao layout 9 cot co dinh.

## 8. Han che va luu y bao mat

- `data_account/data.txt` chua plaintext credential. `accounts` chi parse/validate, khong bao ve file nay.
- Khong commit, log, gui bug report hay dua noi dung that cua file vao tai lieu.
- Package khong bam mat khau; viec bam MD5 tuong thich game nam trong `registration`.
- Regex username la quy tac cua bot hien tai, khong tu dong chung minh server game chap nhan moi gia tri da qua validate.
- Chua co test tu dong trong package; khi thay doi parser, nen bo sung test cho header, Unicode, duplicate, dong qua dai va malformed row.

## 9. Checklist khi sua schema

1. Them alias cot trong `canonicalColumnName` neu can.
2. Cap nhat layout fallback neu so/vi tri 9 cot thay doi.
3. Giu thong bao loi kem `SourceLine`.
4. Chay `go test ./bot-runtime/accounts ./bot-runtime/accountvault ./tools/accountpack`.
5. Chay lai `accountpack` tren dung may Windows dich neu du lieu seed thay doi.
6. Khong dua credential that vao output test, log hoac tai lieu.
