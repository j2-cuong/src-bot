# Runbook khóa license/X25519

`[FIX_LICENSE_X25519 2026-09-12]` Tài liệu này là checklist trước khi build,
để tránh thay nhầm khóa runtime với khóa phát hành.

## Các khóa và nơi quản lý

| Khóa | Nơi sinh/lưu | Có đưa vào binary không? | Khi nào thay |
|---|---|---:|---|
| Issuer Ed25519 private | Web `data/issuer-key.json`, bảo vệ bởi `KT_ISSUER_SECRET` | Không | Chỉ khi rotate issuer có kế hoạch; phải pin public key mới vào Go |
| Issuer Ed25519 public/shards | `bot-runtime/licenseguard/trusted_key_generated.go` + `approved_issuer_key.go` | Có (public) | Mỗi lần rotate issuer; đối chiếu SHA-256 trước build |
| Installation Ed25519 private | `license.install`, DPAPI LocalMachine | Không export | Tự sinh một lần trên từng máy; không copy giữa máy |
| Installation X25519 private | `license.install`, DPAPI LocalMachine | Không export | Tự sinh một lần trên từng máy; không tự thay khi gia hạn |
| Installation X25519 public | `activation-request.ktact` và payload license | Có trong metadata | Sinh lại chỉ khi tạo installation mới |
| Diagnostic bypass | Build tag `!release` + file `license_bypass_diagnostic.go` | Chỉ diagnostic | Giữ tách biệt build tag; release dùng stub license bắt buộc |
| `S_build`/asset material v5 | Chưa bật; cần registry cấp riêng và pipeline pack account/map | Chưa có | Chỉ triển khai cùng migration license v5, không tự thêm trường giả |

## Quy trình build phát hành

1. Không build bằng profile diagnostic để phát hành production; profile release
   luôn biên dịch stub bypass và bắt buộc license.
2. Nếu rotate issuer: sinh key trên web, backup private key ngoài repo, tải lại
   hai file public/shards vào `licenseguard/`, rồi đối chiếu digest độc lập.
3. Giữ nguyên `license.install` của máy khách khi gia hạn; không xóa để “reset”.
4. License mới cho installation có X25519 dùng envelope `KTLIC2`; không sửa
   thủ công các trường public key hoặc ciphertext.
5. Chỉ cấp `S_build` sau khi đã có endpoint audit một-lần và account/map pack
   cùng build ID. Hiện build vẫn dùng cơ chế v4/buildsecret cũ.
6. Ghi `issuer_key_id`, digest public key, build profile và ngày phát hành vào
   manifest bên ngoài artifact.

## Giao thức KTLIC2 (để đối chiếu web ↔ bot)

- Request mới là `KTACT2`, payload `format_version=2`, thêm
  `installation_encryption_public_key` (raw X25519 32 byte, base64url).
- License nghiệp vụ vẫn là payload v4 đã ký Ed25519 (`KTLIC1`); khi request có
  X25519, website phát file ngoài `KTLIC2`.
- `KTLIC2.payload` là ciphertext AES-256-GCM (kèm tag 16 byte); metadata gồm
  `ephemeral_public_key`, `recipient_public_key`, `installation_public_key`,
  `nonce`.
- Khóa AES: X25519(ephemeral private, recipient public) → HKDF-SHA256, salt
  `ephemeral‖recipient`, info `kiemthe-license-wrap-v1\0`.
- AAD: `kiemthe-license-sealed-v1\0‖ephemeral‖recipient‖installation-ed25519`.
  Chữ ký issuer phủ domain + bốn metadata raw + nonce + ciphertext.
- Bot xác minh chữ ký ngoài trước, giải mã xong mới xác minh payload KTLIC1 và
  machine binding. Sau khi chấp nhận KTLIC2, installation từ chối hạ xuống
  KTLIC1.

## Kiểm tra sau khi thay khóa

- License cũ phải bị từ chối nếu issuer đã rotate (trừ khi có kế hoạch trust
  root chuyển tiếp rõ ràng).
- Copy `license.lic` sang installation khác phải lỗi mismatch/decrypt.
- Copy cả thư mục `license.install` sang Windows khác phải lỗi DPAPI.
- Không log private key, secret môi trường, hardware signal thô hoặc plaintext
  asset material.
