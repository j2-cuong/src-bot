# Release hardening

Production builds can obfuscate Go identifiers and string/byte literals with a
pinned Garble toolchain and a fresh random seed per build. This raises reverse-engineering cost but does not turn
a customer-controlled offline machine into a trusted environment.

Install and locally approve the build-only toolchain once. The installer
requires exactly Go `1.25.0`, disables automatic toolchain downloads, installs
Garble into `build/.tools`, and records the approved path, identity, and SHA-256
for Go, Garble, and the CPython 3 interpreter used by the account validator:

```powershell
.\install-hardening-tools.ps1
```

Build a local development package explicitly. `diagnostic` uses a normal Go
build, packages raw `mapdata.db`, embeds the account catalog inside the
executable without a build key, and bypasses activation licensing in the
diagnostic binary itself. It publishes only to `build/bot-platform-diagnostic`:

```powershell
$env:BOT_BUILD_PROFILE = 'diagnostic'
.\build-loginprobe.bat
```

Both profiles keep two caches under `build/`, and neither ever reaches a package:
`.loginprobe-go-cache` (the Go compile cache, kept between builds instead of being
deleted every time) and `.build-cache` (SHA-256 stamps of the heavy inputs already
validated: `mapdata.db`, the account catalog, and the server settings the account
validator reads). An input that still matches its stamp is not scanned again.
Force a full re-validation with `$env:BOT_BUILD_REVALIDATE = '1'`; drop the Go
cache with `$env:BOT_BUILD_CLEAN_GO_CACHE = '1'`.

Build a customer release only by selecting it explicitly. `release` cannot be
downgraded through the legacy `BOT_HARDENED_BUILD` variable:

```powershell
$env:BOT_BUILD_PROFILE = 'release'
.\build-loginprobe.bat
```

Khi click đúp `build-loginprobe.bat` mà chưa có `BOT_BUILD_PROFILE`, script sẽ
hiện menu chọn **Dev/Diagnostic** hoặc **Production/Release** và mô tả rõ
đầu ra của từng loại. Lệnh tự động vẫn nên đặt biến môi trường hoặc truyền đối
số tường minh, ví dụ `build-loginprobe.bat diagnostic`.

## Issuer trust root

Hardened mode requires two independent records of the issuer public key. Use
the offline issuer's **Ghim public key** action to populate
`licenseguard/trusted_key_generated.go`, then manually provision the full,
lowercase SHA-256 fingerprint of the raw Ed25519 public key in
`licenseguard/approved_issuer_key.go` as `approvedIssuerPublicKeySHA256`. The
issuer must never create or overwrite this approval lock automatically.

The build fails closed before compilation when the generated key is still the
all-zero placeholder, the approval is empty/unconfigured or malformed, or the
approved fingerprint differs from `issuerExpectedPublicKeyDigest`. The runtime
also reconstructs the embedded public key, hashes it, and uses a constant-time
comparison against the independently approved fingerprint before accepting the
trust root. The issuer private key is never read or packaged by this build.

## Hermetic build environment

The release script pins `GOOS=windows`, `GOARCH=amd64`, `GOAMD64=v1`,
`CGO_ENABLED=0`, `GOTOOLCHAIN=local`, Go `1.25.0`, and Garble `v0.17.0`.
It verifies the approved executable paths and hashes before generators run and
again immediately before obfuscation. Python runs with `-I -S`, so inherited
Python paths, user-site hooks, and startup customizations cannot execute inside
the release build. The script also disables external Go workspaces and
persistent Go environment flags, rejects inherited `GOFLAGS`, `GOEXPERIMENT`,
`GOROOT`, and `GOCACHEPROG`, and refuses `BOT_PACKAGE_KEEP_ENV=1`.

Both release and diagnostic packages reject a staged ENV containing a non-empty
sensitive field. The case-insensitive name policy covers `PASSWORD`, `PASS`,
`PASSPHRASE`, `SECRET`, `TOKEN`, `PRIVATE_KEY`, `API_KEY`, `AUTH`, `CREDENTIAL`,
`COOKIE`, and `DSN`; error messages report names only and never values. The
supervisor applies the same policy before persisting effective `BOT_*` settings
in a run manifest.

Release binaries also carry the `release` build tag. The runtime rejects
`BOT_FLEET_ALLOW_UNBOUNDED` and clamps fleet, per-GS packet, and combat-cost
budgets so environment changes cannot silently remove the x86 GS address-space
guard. The diagnostic profile keeps those controls tunable for investigation.

License monitoring also performs jittered checkpoints with site-specific input
in the license layer. These checkpoints deliberately do not enter the bot FSM;
on failure they stop admitting new slots and leave existing sessions untouched.

The local diagnostic package is intentionally separate from production output:

```powershell
.\build-loginprobe.bat
```

Both profiles keep `-trimpath`, strip DWARF/symbol data, and clear the Go build
ID. Only release generates a fresh protected-asset key, encrypts the account
catalog, and embeds the authenticated map payload. The temporary
`bot-runtime/buildsecret/secret_generated.go` remains available only until the
final release-map verification completes. It is removed after successful
publication and on every handled failure or rollback exit; it is never an
intended release artifact.

## Archive retention

Rollback archives are bounded across `runtime-backup-*`, `stale-package-*`, and
`failed-package-*`. The default limit is eight entries and 1 GiB in aggregate,
with the oldest entries pruned first. Pruning is allowed only inside the exact,
fully resolved archive root and must never target the live output, staging
directory, previous output, or workspace root.

Normal builds archive only private runtime state and a locally customized ENV.
Logs, captures, and soak-run output are discarded with the replaced package so
the build directory does not duplicate hundreds of megabytes on every build.
Set `BOT_PACKAGE_ARCHIVE_DIAGNOSTICS=1` only when a specific investigation needs
those diagnostic directories preserved in the bounded runtime archive.

## Release evidence and signing

Every staged package contains `release-manifest.json` before atomic publication.
It records the manifest schema/version, build profile, UTC creation time,
`amd64` architecture, full issuer SHA-256 fingerprint and short key ID when the
diagnostic profile has been provisioned (release requires both), and the
Go, Garble, and Python identities (versions and approved executable SHA-256
hashes). It also records each packaged artifact's relative path, byte size, and
SHA-256 hash. The manifest excludes itself from the artifact hash list to avoid
an undefined self-hash. Diagnostic manifests identify their profile explicitly
and mark Garble as unused.

The generated manifest is integrity evidence, not a signature. Authenticode and
a detached signature over the release manifest remain mandatory external
release gates before delivery. They require a real signing certificate or
independently protected signing key; the build cannot and must not synthesize
either. On a customer-administered offline machine, TPM-backed keys or a remote
trust boundary can raise assurance but cannot make client-side checks
unbreakable.

Never ship the issuer application, issuer user-data directory, raw account
catalog, generated build secret, or raw `mapdata.db` with a production release.
