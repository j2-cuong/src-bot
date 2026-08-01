# Danh mục mã nguồn và nơi tra tài liệu

Mục đích của bảng này là bảo đảm mọi file hiện có ngoài `old_src` đều có chỗ giải thích. Các file binary không được reverse-engineer; chúng được xem là artifact của source/build script hiện tại.

## Root và build

| File | Vai trò | Tài liệu chính |
|---|---|---|
| `.gitignore` | Bỏ qua bin/log/generated, `old_src`, env secret và runtime state | [Build và vận hành](build-and-run.md) |
| `build/build-loginprobe.bat` | Pipeline pack, hardened build, plaintext scan, artifact allowlist | [Build và vận hành](build-and-run.md) |
| `build/loginprobe.env.example` | Template năm biến DB | [Cấu hình](configuration.md) |
| `build/bot-platform/loginprobe.env` | Bản env triển khai local; có dữ liệu nhạy cảm | [Cấu hình](configuration.md) |
| `build/bot-platform/loginprobe.exe` | Binary build từ `tools/loginprobe` | [Build và vận hành](build-and-run.md) |

## Go module và dữ liệu

| File | Vai trò | Tài liệu chính |
|---|---|---|
| `bot-platform/go.mod` | Module Go 1.22 và MySQL driver | [Build và vận hành](build-and-run.md) |
| `bot-platform/go.sum` | Checksum dependency | [Build và vận hành](build-and-run.md) |
| `bot-platform/data_account/data.txt` | Bảng account nguồn, chứa credential thật | [Accounts](features/accounts.md), [Định dạng dữ liệu](reference/data-formats.md) |

## `bot-runtime/accounts`

| File | Vai trò | Tài liệu chính |
|---|---|---|
| `accounts/accounts.go` | Parse table, nhận diện header, normalize username, validate credential/role/gender và duplicate | [Accounts](features/accounts.md) |

## `bot-runtime/accountvault`

| File | Vai trò | Tài liệu chính |
|---|---|---|
| `accountvault/accountvault.go` | Pack/unpack catalog, lookup, fingerprint, password override journal và transaction recovery | [Account vault](features/account-vault.md) |
| `accountvault/embedded_data.go` | Khai báo placeholder cho generated catalog | [Accountpack](tools/accountpack.md) |
| `accountvault/embedded_data_generated.go` | Ciphertext catalog và record count do `accountpack` sinh | [Accountpack](tools/accountpack.md), [Định dạng dữ liệu](reference/data-formats.md) |

## `bot-runtime/adminapi`

| File | Vai trò | Tài liệu chính |
|---|---|---|
| `adminapi/adminapi.go` | HTTP routes, Basic Auth, JSON validation, security headers và error mapping | [Admin API](features/admin-api.md), [Command API](reference/command-api.md) |

## `bot-runtime/bishop`

| File | Vai trò | Tài liệu chính |
|---|---|---|
| `bishop/protocol.go` | Opcode và packet-size constants | [Bishop protocol](features/bishop-protocol.md) |
| `bishop/login.go` | Build old login packet và parse login result | [Bishop protocol](features/bishop-protocol.md) |
| `bishop/role_list.go` | ReverseCrypt và parse role list | [Bishop protocol](features/bishop-protocol.md) |
| `bishop/role_create.go` | Build create-role, parse response và failure mapping | [Bishop protocol](features/bishop-protocol.md) |
| `bishop/role_select.go` | Password digest, QQ/TEA encryption và select-role packet | [Bishop protocol](features/bishop-protocol.md), [Network protocol](reference/network-protocol.md) |

## `bot-runtime/controlqueue`

| File | Vai trò | Tài liệu chính |
|---|---|---|
| `controlqueue/command.go` | TSV command schema, action và validation | [Control queue](features/control-queue.md), [Command API](reference/command-api.md) |
| `controlqueue/poller.go` | Scan file, partial-line handling, duplicate cache, processor và checkpoint contract | [Control queue](features/control-queue.md) |
| `controlqueue/checkpoint_file.go` | Durable DPAPI checkpoint, validation và temp-file write | [Control queue](features/control-queue.md) |
| `controlqueue/checkpoint_replace_windows.go` | Atomic replace bằng `MoveFileExW` | [Control queue](features/control-queue.md) |
| `controlqueue/checkpoint_replace_other.go` | Rename + directory sync cho non-Windows | [Control queue](features/control-queue.md) |

## `bot-runtime/machineprotect`

| File | Vai trò | Tài liệu chính |
|---|---|---|
| `machineprotect/machineprotect.go` | Sentinel error chung | [Registration và machine protection](features/registration-and-machine-protection.md) |
| `machineprotect/protect_windows.go` | DPAPI LocalMachine frame/protect/unprotect và memory cleanup | [Registration và machine protection](features/registration-and-machine-protection.md) |
| `machineprotect/protect_unsupported.go` | Stub trả `ErrUnsupported` ngoài Windows | [Kiểm thử và giới hạn](testing-and-limitations.md) |

## `bot-runtime/registration`

| File | Vai trò | Tài liệu chính |
|---|---|---|
| `registration/registration.go` | MySQL connection pool, ensure account, password CAS, catalog fingerprint state | [Registration và machine protection](features/registration-and-machine-protection.md) |

## `tools/accountpack`

| File | Vai trò | Tài liệu chính |
|---|---|---|
| `tools/accountpack/main.go` | CLI parse account, DPAPI pack, render generated Go và atomic write | [Accountpack](tools/accountpack.md) |

## `tools/loginprobe`

| File | Vai trò | Tài liệu chính |
|---|---|---|
| `tools/loginprobe/main.go` | Entry point, Bishop/GS session, protocol replies và structured logs | [Loginprobe](tools/loginprobe.md), [Network protocol](reference/network-protocol.md) |
| `tools/loginprobe/application.go` | Composition root, startup order, provision, service goroutines và shutdown | [Kiến trúc](architecture.md), [Loginprobe](tools/loginprobe.md) |
| `tools/loginprobe/config.go` | Env parse, state path và Gameserver discovery | [Cấu hình](configuration.md) |
| `tools/loginprobe/controller.go` | Account active set, worker/reconnect, batch, password change và Lua command authorization | [Loginprobe](tools/loginprobe.md), [Command API](reference/command-api.md) |
| `tools/loginprobe/secure.go` | Security handshake, frame và XOR keystream | [Network protocol](reference/network-protocol.md) |
| `tools/loginprobe/gsprotocol.go` | Version-79 packet sizes, stream buffer và event extraction | [Network protocol](reference/network-protocol.md) |
| `tools/loginprobe/hardware.go` | Build sync-end/hardware acknowledgement | [Network protocol](reference/network-protocol.md) |
| `tools/loginprobe/public_keys_generated.go` | Lookup table cho keystream, generated bởi `tools/keygen` | [Network protocol](reference/network-protocol.md) |

`tools/keygen` được ghi trong header generated nhưng source generator không có trong tree hiện tại. Khi cần tái sinh bảng `publicKeys`, phải khôi phục tool hoặc xác định nguồn chuẩn trước; không sửa bảng thủ công mà không có test vector.

## File không còn trong source hiện tại

Git worktree tại thời điểm lập tài liệu có một số tracked file đang ở trạng thái deleted, ví dụ test, migration, Ghidra helper và replay fixture. Vì chúng không tồn tại trong source hiện tại, bộ tài liệu không mô tả chúng như tính năng đang có. `old_src` cũng bị loại hoàn toàn theo yêu cầu.

