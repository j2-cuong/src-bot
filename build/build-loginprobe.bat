@echo off
setlocal EnableExtensions DisableDelayedExpansion
chcp 65001

rem Run the build as a subroutine so every exit path returns to the console
rem wrapper and keeps its diagnostics visible when launched by double-click.
set "SCRIPT_DIR=%~dp0"
rem [FIX_BUILD_PROFILE_MENU 2026-09-13] Khi click dup khong co shell nao de
rem nap BOT_BUILD_PROFILE, vi vay cho phep chon ro profile truoc khi build.
rem Van giu doi so dong lenh cho CI/PowerShell; khong tu dong chon diagnostic.
if not defined BOT_BUILD_PROFILE (
    if /I "%~1"=="diagnostic" set "BOT_BUILD_PROFILE=diagnostic"
    if /I "%~1"=="release" set "BOT_BUILD_PROFILE=release"
)
if not defined BOT_BUILD_PROFILE call :SELECT_BUILD_PROFILE
call :BUILD_ENTRY
set "BUILD_RESULT=%ERRORLEVEL%"
if not defined BUILD_RESULT set "BUILD_RESULT=1"
echo.
if "%BUILD_RESULT%"=="0" (
    echo [BUILD] Completed successfully. The output above is retained.
) else (
    echo [BUILD] Failed with exit code %BUILD_RESULT%. The error output above is retained.
)
if /I not "%BOT_BUILD_NO_PAUSE%"=="1" pause
endlocal & exit /b %BUILD_RESULT%

:SELECT_BUILD_PROFILE
echo.
echo ================================================================
echo   LOGINPROBE BUILD PROFILE
echo ================================================================
echo   [1] DEV / DIAGNOSTIC
echo       Build Go thuong, khong Garble, khong ma hoa mapdata,
echo       khong dong goi license production; runtime Dev bypass license.
echo       Output: bot-platform-diagnostic
echo   [2] PRODUCTION / RELEASE
echo       Build hardened + Garble + asset bao ve + license activation.
echo       Output: bot-platform
echo ================================================================
choice /C 12 /N /M "Chon profile [1=Dev, 2=Production]: "
if errorlevel 2 (
    set "BOT_BUILD_PROFILE=release"
    rem Lua chon release la y dinh ro rang; xoa gia tri legacy cu de
    rem phan release tu dat BOT_HARDENED_BUILD=1 o buoc kiem tra profile.
    set "BOT_HARDENED_BUILD="
    exit /b 0
)
if errorlevel 1 (
    set "BOT_BUILD_PROFILE=diagnostic"
    rem Khong de gia tri legacy BOT_HARDENED_BUILD tu shell cu lam menu
    rem diagnostic that bai sau khi nguoi dung da chon dung profile.
    set "BOT_HARDENED_BUILD="
    exit /b 0
)
exit /b 1

:BUILD_ENTRY

set "BUILD_DIR=%SCRIPT_DIR%"
for %%I in ("%BUILD_DIR%.") do set "BUILD_ROOT=%%~fI"
set "SOURCE_ROOT=%BUILD_DIR%.."
set "BOT_PLATFORM=%SOURCE_ROOT%\bot-platform"
set "BUILD_SECRET_SOURCE=%BOT_PLATFORM%\bot-runtime\buildsecret\secret_generated.go"
if not defined SystemRoot (
    echo [ERROR] SystemRoot is unavailable; trusted Windows PowerShell cannot be resolved.
    exit /b 1
)
set "POWERSHELL_EXE=%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe"
if not exist "%POWERSHELL_EXE%" (
    echo [ERROR] Trusted Windows PowerShell was not found: "%POWERSHELL_EXE%"
    exit /b 1
)
set "PATH=%SystemRoot%\System32\WindowsPowerShell\v1.0;%PATH%"
set "REQUIRED_GO_VERSION=go1.26.4"
set "REQUIRED_GO_MOD_VERSION=1.25.0"
set "REQUIRED_GARBLE_VERSION=mvdan.cc/garble v0.17.0"
set "TOOLCHAIN_LOCK=%BUILD_DIR%.tools\release-toolchain-lock.json"
set "GARBLE_EXE=%BUILD_DIR%.tools\garble.exe"
set "LOCAL_PYTHON_EXE="
if defined LOCALAPPDATA set "LOCAL_PYTHON_EXE=%LOCALAPPDATA%\Python\bin\python.exe"
set "BUILD_PROFILE=%BOT_BUILD_PROFILE%"
if not defined BUILD_PROFILE (
    echo [ERROR] BOT_BUILD_PROFILE is required; choose release or diagnostic explicitly.
    exit /b 1
)
set "OUTPUT_BASENAME="
set "STAGE_BASENAME="
set "PREVIOUS_BASENAME="
set "RUNTIME_ARCHIVE_BASENAME="
set "BUILD_LOCK_BASENAME="
if /I "%BUILD_PROFILE%"=="release" (
    if defined BOT_HARDENED_BUILD if /I not "%BOT_HARDENED_BUILD%"=="1" (
        echo [ERROR] Release is always hardened; BOT_HARDENED_BUILD cannot disable it.
        exit /b 1
    )
    set "BOT_HARDENED_BUILD=1"
    set "OUTPUT_BASENAME=bot-platform"
    set "STAGE_BASENAME=.loginprobe-stage"
    set "PREVIOUS_BASENAME=.loginprobe-previous"
    set "RUNTIME_ARCHIVE_BASENAME=runtime-private"
    set "BUILD_LOCK_BASENAME=.loginprobe-build.lock"
)
if /I "%BUILD_PROFILE%"=="diagnostic" (
    if defined BOT_HARDENED_BUILD (
        echo [ERROR] Diagnostic builds use BOT_BUILD_PROFILE=diagnostic only; clear BOT_HARDENED_BUILD.
        exit /b 1
    )
    set "BOT_HARDENED_BUILD=0"
    set "OUTPUT_BASENAME=bot-platform-diagnostic"
    set "STAGE_BASENAME=.loginprobe-diagnostic-stage"
    set "PREVIOUS_BASENAME=.loginprobe-diagnostic-previous"
    set "RUNTIME_ARCHIVE_BASENAME=runtime-private-diagnostic"
    set "BUILD_LOCK_BASENAME=.loginprobe-build.lock"
)
if not defined OUTPUT_BASENAME (
    echo [ERROR] BOT_BUILD_PROFILE must be release or diagnostic.
    exit /b 1
)
if /I "%BUILD_PROFILE%"=="diagnostic" echo [PROFILE] Dev local: no Garble, no protected-asset build key, no mapdata encryption, no activation license.
if /I "%BUILD_PROFILE%"=="release" echo [PROFILE] Production release: hardening, protected assets, and activation license are enabled.
set "OUTPUT_DIR=%BUILD_DIR%%OUTPUT_BASENAME%"
set "STAGE_DIR=%BUILD_DIR%%STAGE_BASENAME%"
set "LOCAL_ENV=%OUTPUT_DIR%\loginprobe.env"
set "ENV_TEMPLATE=%BUILD_DIR%loginprobe.env.example"
set "SCHEDULE_TEMPLATE=%BUILD_DIR%activity-schedule.json.example"
rem Ban lich mac dinh NHUNG vao exe - cai duy nhat con duoc kiem tra luc build.
set "SCHEDULE_SEED=%BOT_PLATFORM%\tools\loginprobe\activity-schedule.default.json"
set "LOCAL_WORLD_BOSS_SCHEDULE=%OUTPUT_DIR%\world-boss-schedule.json"
set "WORLD_BOSS_SCHEDULE_TEMPLATE=%BUILD_DIR%world-boss-schedule.json.example"
rem [FIX_PACKAGE_DROP_SUPERVISOR 2026-09-06] Khong dong goi fleet supervisor nua.
rem AutoStart chay THANG loginprobe.exe (BotController.StartDirectExe; xem chu thich
rem AutoStart/src/AppConfig.cs "khong con supervisor script"), khong con duong nao goi
rem file .ps1 do. Giu lai chi lam goi phat hanh nang them ~102 KB va tao an tuong sai
rem la con mot lop giam sat dang chay.
set "ACCOUNT_INPUT=%BOT_PLATFORM%\data_account\data.txt"
set "ASSET_VAULT=%SOURCE_ROOT%\..\private-assets"
set "RUNTIME_ARCHIVE_DIR=%BUILD_DIR%%RUNTIME_ARCHIVE_BASENAME%"
set "MAPDATA_SOURCE=%ASSET_VAULT%\mapdata.db"
set "LEGACY_PRIVATE_MAPDATA=%BUILD_DIR%private\mapdata.db"
set "LEGACY_MAPDATA_SOURCE=%OUTPUT_DIR%\mapdata.db"
set "SERVER_ROOT=%SOURCE_ROOT%\..\server"
set "SERVER_PACKAGE=%STAGE_DIR%\Sever"
set "PREVIOUS_OUTPUT=%BUILD_DIR%%PREVIOUS_BASENAME%"
set "BUILD_LOCK_DIR=%BUILD_DIR%%BUILD_LOCK_BASENAME%"
set "GO_WORK_DIR=%BUILD_ROOT%\.loginprobe-go-work"
set "GO_TEMP_DIR=%GO_WORK_DIR%\tmp"
rem [BUILD_CACHE 2026-09-07] Cache bien dich Go nam NGOAI thu muc bi xoa cuoi
rem build. Truoc day cache nam trong .loginprobe-go-work nen build nao cung dich
rem lai tu dau toan bo stdlib va phu thuoc: do duoc 81 giay so voi 3 giay khi con
rem cache. Cache cua Go danh dia chi theo noi dung dau vao nen khong the lay nham
rem ket qua cu; can xoa han thi dat BOT_BUILD_CLEAN_GO_CACHE=1.
set "GO_CACHE_DIR=%BUILD_ROOT%\.loginprobe-go-cache"
rem [BUILD_CACHE 2026-09-07] Danh muc tai khoan da nen/ma hoa duoc cat trong
rem private-assets, canh mapdata.db, dat ten theo SHA256 cua data.txt. Build sau
rem chi copy file do vao cay nguon: khong chay lai Python, khong nen lai.
rem Dat BOT_BUILD_REVALIDATE=1 khi muon lam lai tu dau.
set "ACCOUNT_VAULT_DIR=%ASSET_VAULT%\account-catalog"
set "MAPDATA_VERIFIED=%ASSET_VAULT%\mapdata.verified"
if not defined BOT_BUILD_REVALIDATE set "BOT_BUILD_REVALIDATE=0"
if not defined BOT_BUILD_CLEAN_GO_CACHE set "BOT_BUILD_CLEAN_GO_CACHE=0"
set "APPROVED_ISSUER_KEY_SOURCE=%BOT_PLATFORM%\bot-runtime\licenseguard\approved_issuer_key.go"
set "TRUSTED_ISSUER_KEY_SOURCE=%BOT_PLATFORM%\bot-runtime\licenseguard\trusted_key_generated.go"
set "RELEASE_MANIFEST_NAME=release-manifest.json"
set "HARDENING_HELPER=%BUILD_DIR%release-package-hardening.ps1"
set "ARCHIVE_MAX_ENTRIES=8"
set "ARCHIVE_MAX_BYTES=1073741824"

rem Parse the build-only helper before any generator or compiler can run.
if not exist "%HARDENING_HELPER%" (
    echo [ERROR] Release package hardening helper was not found: "%HARDENING_HELPER%"
    exit /b 1
)
"%POWERSHELL_EXE%" -NoProfile -NonInteractive -Command "$tokens = $null; $errors = $null; [void][Management.Automation.Language.Parser]::ParseFile($env:HARDENING_HELPER, [ref]$tokens, [ref]$errors); if ($errors.Count -gt 0) { $errors | ForEach-Object { Write-Error ('Release hardening helper syntax error at line ' + $_.Extent.StartLineNumber + ': ' + $_.Message) }; exit 1 }"
if errorlevel 1 exit /b 1

rem Thu muc GameServer chua setting item, dung de sinh bang dieu kien mac do.
rem Dat BOT_GAMESERVER_DIR de tro sang cho khac.
if defined BOT_GAMESERVER_DIR (
    set "GAMESERVER_SETTING=%BOT_GAMESERVER_DIR%"
) else (
    set "GAMESERVER_SETTING=%SOURCE_ROOT%\..\server\Gameserver"
)

if defined BOT_MAPDATA_SOURCE (
    set "MAPDATA_SOURCE=%BOT_MAPDATA_SOURCE%"
) else (
    if not exist "%MAPDATA_SOURCE%" (
        if exist "%LEGACY_PRIVATE_MAPDATA%" (
            if not exist "%ASSET_VAULT%" mkdir "%ASSET_VAULT%"
            if errorlevel 1 exit /b 1
            copy /B /Y "%LEGACY_PRIVATE_MAPDATA%" "%MAPDATA_SOURCE%" >nul
            if errorlevel 1 exit /b 1
            echo [MAPDATA] Copied the raw database from the legacy private build folder.
        ) else if exist "%LEGACY_MAPDATA_SOURCE%" (
            if not exist "%ASSET_VAULT%" mkdir "%ASSET_VAULT%"
            if errorlevel 1 exit /b 1
            copy /B /Y "%LEGACY_MAPDATA_SOURCE%" "%MAPDATA_SOURCE%" >nul
            if errorlevel 1 exit /b 1
            echo [MAPDATA] Preserved the raw database outside the client package.
        ) else if exist "%BOT_PLATFORM%\mapdata.db" (
            if not exist "%ASSET_VAULT%" mkdir "%ASSET_VAULT%"
            if errorlevel 1 exit /b 1
            copy /B /Y "%BOT_PLATFORM%\mapdata.db" "%MAPDATA_SOURCE%" >nul
            if errorlevel 1 exit /b 1
            echo [MAPDATA] Preserved the raw database from the source tree.
        )
    )
)
for %%I in ("%MAPDATA_SOURCE%") do set "MAPDATA_SOURCE=%%~fI"

"%POWERSHELL_EXE%" -NoProfile -Command "$source = [IO.Path]::GetFullPath('%MAPDATA_SOURCE%'); $output = [IO.Path]::GetFullPath('%OUTPUT_DIR%').TrimEnd('\'); if ($source.Equals($output, [StringComparison]::OrdinalIgnoreCase) -or $source.StartsWith(($output + '\'), [StringComparison]::OrdinalIgnoreCase)) { Write-Error 'Mapdata source must be outside the client output directory.'; exit 1 }"
if errorlevel 1 exit /b 1

if not exist "%MAPDATA_SOURCE%" (
    echo [ERROR] Private mapdata source was not found: "%MAPDATA_SOURCE%"
    echo [ERROR] Restore it at "%ASSET_VAULT%\mapdata.db" before building.
    exit /b 1
)

rem [FIX_BUILD 2026-09-06] Nạp tường minh module Utility vì Windows PowerShell có thể chỉ auto-load phần binary trước, làm mất hàm Get-FileHash sau khi cài lại máy.
"%POWERSHELL_EXE%" -NoProfile -Command "Import-Module Microsoft.PowerShell.Utility -ErrorAction Stop; $source = [IO.Path]::GetFullPath('%MAPDATA_SOURCE%'); $verified = '%MAPDATA_VERIFIED%'; if ('%BOT_BUILD_REVALIDATE%' -ne '1' -and (Test-Path -LiteralPath $verified -PathType Leaf) -and ((Get-Content -LiteralPath $verified -Raw).Trim() -eq (Get-FileHash -LiteralPath $source -Algorithm SHA256).Hash.ToLowerInvariant())) { Write-Host '[CACHE] Mapdata trong private-assets khong doi; chi copy, khong soat lai.'; exit 0 }; $vault = [IO.Path]::GetFullPath('%ASSET_VAULT%'); $backup = Join-Path $vault 'backup'; New-Item -ItemType Directory -Force -Path $backup | Out-Null; $candidates = @($source,'%LEGACY_PRIVATE_MAPDATA%','%LEGACY_MAPDATA_SOURCE%','%BOT_PLATFORM%\mapdata.db') | ForEach-Object { [IO.Path]::GetFullPath($_) } | Select-Object -Unique; foreach ($candidate in $candidates) { if (-not (Test-Path -LiteralPath $candidate -PathType Leaf)) { continue }; $candidateHash = (Get-FileHash -LiteralPath $candidate -Algorithm SHA256).Hash.ToLowerInvariant(); if ([string]::IsNullOrWhiteSpace($candidateHash)) { Write-Error ('Mapdata backup hash was empty: ' + $candidate); exit 1 }; $copy = Join-Path $backup ('mapdata-' + $candidateHash + '.db'); if (-not (Test-Path -LiteralPath $copy)) { Copy-Item -LiteralPath $candidate -Destination $copy -ErrorAction Stop }; if ((Get-FileHash -LiteralPath $copy -Algorithm SHA256).Hash.ToLowerInvariant() -ne $candidateHash) { Write-Error ('Mapdata backup checksum mismatch: ' + $candidate); exit 1 }; Write-Host ('[MAPDATA] Verified private backup: ' + $copy) }; $hash = (Get-FileHash -LiteralPath $source -Algorithm SHA256).Hash.ToLowerInvariant(); [IO.File]::WriteAllText((Join-Path $vault 'mapdata.sha256'), ($hash + '  mapdata.db' + [Environment]::NewLine), (New-Object Text.UTF8Encoding($false)))"
if errorlevel 1 exit /b 1

if not exist "%BOT_PLATFORM%\go.mod" (
    echo [ERROR] Go module not found: "%BOT_PLATFORM%\go.mod"
    exit /b 1
)
if not exist "%ACCOUNT_INPUT%" (
    echo [ERROR] Account source not found: "%ACCOUNT_INPUT%"
    exit /b 1
)
if not exist "%ENV_TEMPLATE%" (
    echo [ERROR] ENV template not found: "%ENV_TEMPLATE%"
    exit /b 1
)
if not exist "%SCHEDULE_TEMPLATE%" (
    echo [ERROR] Activity schedule template not found: "%SCHEDULE_TEMPLATE%"
    exit /b 1
)
if not exist "%WORLD_BOSS_SCHEDULE_TEMPLATE%" (
    echo [ERROR] World Boss schedule template not found: "%WORLD_BOSS_SCHEDULE_TEMPLATE%"
    exit /b 1
)
if defined GOOS if /I not "%GOOS%"=="windows" (
    echo [ERROR] GOOS must be unset or windows for this Windows release pipeline.
    exit /b 1
)
if defined GOARCH if /I not "%GOARCH%"=="amd64" (
    echo [ERROR] GOARCH must be unset or amd64; loginprobe is a 64-bit client tool.
    exit /b 1
)
if defined GOAMD64 if /I not "%GOAMD64%"=="v1" (
    echo [ERROR] GOAMD64 must be unset or v1 so the release keeps the documented CPU baseline.
    exit /b 1
)
if defined GOTOOLCHAIN if /I not "%GOTOOLCHAIN%"=="local" (
    echo [ERROR] GOTOOLCHAIN must be unset or local; release builds never auto-download another Go toolchain.
    exit /b 1
)
if defined GOEXPERIMENT (
    echo [ERROR] GOEXPERIMENT must be empty for a release build.
    exit /b 1
)
if defined GOFLAGS (
    echo [ERROR] GOFLAGS must be empty; inherited Go flags can change release tags, linker flags, or module resolution.
    exit /b 1
)
if defined GOWORK if /I not "%GOWORK%"=="off" (
    echo [ERROR] GOWORK must be unset or off; release builds cannot use an external Go workspace.
    exit /b 1
)
if defined GOROOT (
    echo [ERROR] GOROOT must be empty; an inherited Go root can replace compiler and standard-library inputs.
    exit /b 1
)
if defined GOCACHEPROG (
    echo [ERROR] GOCACHEPROG must be empty; external cache helpers are not allowed in release builds.
    exit /b 1
)
set "GOENV=off"
set "GOWORK=off"
set "GOFLAGS="
set "GOTOOLCHAIN=local"
set "GOOS=windows"
set "GOARCH=amd64"
set "GOAMD64=v1"
set "CGO_ENABLED=0"
set "GOROOT="
set "GOCACHEPROG="
set "GO_EXE="
for %%I in (go.exe) do set "GO_EXE=%%~$PATH:I"
if not defined GO_EXE (
    echo [ERROR] Go was not found in PATH.
    exit /b 1
)
for %%I in ("%GO_EXE%") do set "GO_EXE=%%~fI"
for %%I in ("%GO_EXE%") do set "GO_BIN=%%~dpI"
set "PATH=%SystemRoot%\System32\WindowsPowerShell\v1.0;%GO_BIN%;%PATH%"
set "BUILD_GO_VERSION="
for /f "usebackq delims=" %%V in (`"%GO_EXE%" env GOVERSION`) do if not defined BUILD_GO_VERSION set "BUILD_GO_VERSION=%%V"
if not defined BUILD_GO_VERSION (
    echo [ERROR] Could not read the installed Go version.
    exit /b 1
)
if not exist "%GO_TEMP_DIR%" mkdir "%GO_TEMP_DIR%"
if errorlevel 1 exit /b 1
if /I "%BOT_BUILD_CLEAN_GO_CACHE%"=="1" (
    echo [CLEAN] Xoa cache bien dich Go theo yeu cau BOT_BUILD_CLEAN_GO_CACHE=1.
    "%POWERSHELL_EXE%" -NoProfile -NonInteractive -Command "$ErrorActionPreference = 'Stop'; $build = [IO.Path]::GetFullPath($env:BUILD_ROOT).TrimEnd('\'); $expected = [IO.Path]::GetFullPath((Join-Path $build '.loginprobe-go-cache')); $target = [IO.Path]::GetFullPath($env:GO_CACHE_DIR); if (-not $target.Equals($expected, [StringComparison]::OrdinalIgnoreCase)) { Write-Error 'Refusing to clean an unexpected Go cache path.'; exit 1 }; if (Test-Path -LiteralPath $target) { Remove-Item -LiteralPath $target -Recurse -Force -ErrorAction Stop }"
    if errorlevel 1 exit /b 1
)
if not exist "%GO_CACHE_DIR%" mkdir "%GO_CACHE_DIR%"
if errorlevel 1 exit /b 1
rem Keep compiler, Garble, and Go build-cache files off the system drive.
set "TEMP=%GO_TEMP_DIR%"
set "TMP=%GO_TEMP_DIR%"
set "GOTMPDIR=%GO_TEMP_DIR%"
set "GOCACHE=%GO_CACHE_DIR%"
rem [FIX_BUILD 2026-09-06] Diagnostic dùng được Go mới hơn directive của module; release vẫn phải khớp toolchain đã khóa để tái lập và chống thay compiler.
"%POWERSHELL_EXE%" -NoProfile -NonInteractive -Command "$ErrorActionPreference = 'Stop'; $item = Get-Item -LiteralPath $env:GO_EXE; if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) { Write-Error 'Resolved go.exe is not a regular non-reparse file.'; exit 1 }; $observed = ((@(& $env:GO_EXE env GOVERSION) -join '').Trim()); if ($LASTEXITCODE -ne 0 -or $observed -cne $env:BUILD_GO_VERSION) { Write-Error ('Could not verify installed Go version: ' + $observed); exit 1 }; $versionMatch = [regex]::Match($observed, '^go(?<major>\d+)\.(?<minor>\d+)(?:\.(?<patch>\d+))?$'); if (-not $versionMatch.Success) { Write-Error ('Unsupported Go version format: ' + $observed); exit 1 }; $patch = if ($versionMatch.Groups['patch'].Success) { $versionMatch.Groups['patch'].Value } else { '0' }; $actualVersion = [version]::new([int]$versionMatch.Groups['major'].Value, [int]$versionMatch.Groups['minor'].Value, [int]$patch); $moduleVersion = [version]::Parse($env:REQUIRED_GO_MOD_VERSION); if ($env:BUILD_PROFILE -eq 'release') { if ($observed -cne $env:REQUIRED_GO_VERSION) { Write-Error ('Release requires ' + $env:REQUIRED_GO_VERSION + '; observed ' + $observed); exit 1 } } elseif ($actualVersion -lt $moduleVersion) { Write-Error ('Diagnostic build requires Go ' + $env:REQUIRED_GO_MOD_VERSION + ' or newer; observed ' + $observed); exit 1 }; $module = Get-Content -Raw -LiteralPath (Join-Path $env:BOT_PLATFORM 'go.mod') -Encoding UTF8; if ($module -notmatch ('(?m)^go\s+' + [regex]::Escape($env:REQUIRED_GO_MOD_VERSION) + '\s*$')) { Write-Error ('go.mod must declare exactly go ' + $env:REQUIRED_GO_MOD_VERSION); exit 1 }"
if errorlevel 1 exit /b 1
set "PYTHON_EXE="
if defined LOCAL_PYTHON_EXE if exist "%LOCAL_PYTHON_EXE%" set "PYTHON_EXE=%LOCAL_PYTHON_EXE%"
if not defined PYTHON_EXE for %%I in (python.exe) do set "PYTHON_EXE=%%~$PATH:I"
if not defined PYTHON_EXE (
    echo [ERROR] Python was not found at "%LOCAL_PYTHON_EXE%" or in PATH.
    exit /b 1
)
for %%I in ("%PYTHON_EXE%") do set "PYTHON_EXE=%%~fI"
if /I "%BUILD_PROFILE%"=="release" (
    call :VERIFY_RELEASE_TOOLCHAIN
    if errorlevel 1 exit /b 1
)
if /I "%BOT_HARDENED_BUILD%"=="1" if /I "%BOT_PACKAGE_KEEP_ENV%"=="1" (
    echo [ERROR] Hardened releases never package the machine-specific ENV. Remove BOT_PACKAGE_KEEP_ENV=1.
    exit /b 1
)
if /I "%BOT_HARDENED_BUILD%"=="1" (
    "%POWERSHELL_EXE%" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%HARDENING_HELPER%" -Action VerifyIssuer -TrustedIssuerSource "%TRUSTED_ISSUER_KEY_SOURCE%" -ApprovedIssuerSource "%APPROVED_ISSUER_KEY_SOURCE%"
    if errorlevel 1 exit /b 1
)
if not exist "%OUTPUT_DIR%" mkdir "%OUTPUT_DIR%"
if errorlevel 1 exit /b 1

if not exist "%LOCAL_ENV%" (
    copy /Y "%ENV_TEMPLATE%" "%LOCAL_ENV%" >nul
    if errorlevel 1 exit /b 1
    echo [NOTICE] Created "%LOCAL_ENV%". Set the DB connection before running loginprobe.exe.
)
rem [FIX_SCHEDULE_FROM_DB 2026-09-06] Khong sinh activity-schedule.json trong goi
rem nua: lich hoat dong nam trong bang activity_schedule cua DB state, ban mac dinh
rem de gieo hat da nhung thang vao loginprobe.exe (tools\loginprobe\
rem activity-schedule.default.json). Sua gio giac bang menu LICH HOAT DONG cua
rem AutoStart chu khong sua file nua.
if not exist "%LOCAL_WORLD_BOSS_SCHEDULE%" (
    copy /Y "%WORLD_BOSS_SCHEDULE_TEMPLATE%" "%LOCAL_WORLD_BOSS_SCHEDULE%" >nul
    if errorlevel 1 exit /b 1
    echo [NOTICE] Created "%LOCAL_WORLD_BOSS_SCHEDULE%" from the current World Boss schedule template.
)

rem The revision is the migration boundary. A lower-revision packaged calendar
rem is upgraded before validation so an old event handoff cannot survive a build.
"%POWERSHELL_EXE%" -NoProfile -Command "$local = [IO.Path]::GetFullPath('%SCHEDULE_SEED%'); $template = [IO.Path]::GetFullPath('%SCHEDULE_TEMPLATE%'); if (-not (Test-Path -LiteralPath $local -PathType Leaf)) { exit 0 }; $localJson = Get-Content -LiteralPath $local -Raw -Encoding UTF8 | ConvertFrom-Json; $templateJson = Get-Content -LiteralPath $template -Raw -Encoding UTF8 | ConvertFrom-Json; $localRevision = [uint64]$localJson.revision; $templateRevision = [uint64]$templateJson.revision; if ($templateRevision -gt $localRevision) { Copy-Item -LiteralPath $template -Destination $local -Force; Write-Host ('[NOTICE] Upgraded activity schedule revision ' + $localRevision + ' -> ' + $templateRevision) } elseif ($localRevision -gt $templateRevision) { Write-Host ('[NOTICE] Preserving newer deployment activity schedule revision ' + $localRevision + '; template revision is ' + $templateRevision) }"
if errorlevel 1 exit /b 1

rem Giu nguyen gia tri va bi mat rieng cua may trien khai, dong thoi bo sung
rem ca khoa dang bat lan khoa tuy chon duoc comment trong mau cau hinh moi.
"%POWERSHELL_EXE%" -NoProfile -Command "$local = '%LOCAL_ENV%'; $template = '%ENV_TEMPLATE%'; $keys = New-Object 'System.Collections.Generic.HashSet[string]' ([StringComparer]::OrdinalIgnoreCase); foreach ($raw in Get-Content -LiteralPath $local -Encoding UTF8) { $line = $raw.Trim(); if (-not $line) { continue }; $candidate = $line; if ($candidate.StartsWith('#')) { $candidate = $candidate.Substring(1).Trim() }; if ($candidate -notmatch '^BOT_[A-Z0-9_]+\s*=') { continue }; [void]$keys.Add(($candidate -split '=', 2)[0].Trim()) }; $missing = New-Object 'System.Collections.Generic.List[string]'; $pending = New-Object 'System.Collections.Generic.List[string]'; foreach ($raw in Get-Content -LiteralPath $template -Encoding UTF8) { $line = $raw.Trim(); $candidate = $line; if ($candidate.StartsWith('#')) { $candidate = $candidate.Substring(1).Trim() }; if ($candidate -match '^BOT_[A-Z0-9_]+\s*=') { $key = ($candidate -split '=', 2)[0].Trim(); if ($keys.Add($key)) { foreach ($comment in $pending) { [void]$missing.Add($comment) }; [void]$missing.Add($raw) }; $pending.Clear(); continue }; if (-not $line -or $line.StartsWith('#')) { [void]$pending.Add($raw) } else { $pending.Clear() } }; if ($missing.Count -gt 0) { $utf8 = New-Object Text.UTF8Encoding($false); [IO.File]::AppendAllText($local, [Environment]::NewLine + '# --- Tu dong bo sung tu mau cau hinh hien tai ---' + [Environment]::NewLine + ($missing -join [Environment]::NewLine) + [Environment]::NewLine, $utf8); Write-Host ('[NOTICE] Da bo sung cac khoa ENV con thieu: ' + $missing.Count) }"
if errorlevel 1 exit /b 1

"%POWERSHELL_EXE%" -NoProfile -Command "$root = [IO.Path]::GetFullPath('%SERVER_ROOT%'); $files = @('Gameserver\setting\lifeskill\recipe.txt','Gameserver\setting\lifeskill\skills_compose.txt','Gameserver\setting\shop\buysell.txt','Gameserver\setting\shop\goods.txt','Gameserver\setting\item\001\other\stuffitem.txt','Gameserver\setting\player\task_def.txt','Gameserver\setting\namewordfilter.txt','Gameserver\setting\worldset.txt','Gameserver\setting\misc\charactersetting.ini','Gamecenter\setting\namewordfilter.txt','Gamecenter\setting\worldset.txt','Gamecenter\setting\misc\charactersetting.ini','Gamecenter\setting\role\create_role_limit.ini','Goddess\kg_goddess_namewordfilter.txt','Goddess\kg_goddess_create_role_limit.ini','Gameserver\script\preload\preload_gs.lua','Gameserver\script\player\playerevent.lua','Gameserver\script\player\player.lua','Gameserver\script\player\playerhonor.lua','Gamecenter\script\player\playerhonor.lua','Gameserver\script\relation\relation_gs.lua','Gamecenter\script\relation\relation_gc.lua','Gameserver\script\botai\bot_item_grant.lua','Gameserver\script\botai\bot_operations.lua','Gameserver\script\botai\bot_activity_ledger.lua','Gameserver\script\botai\bot_activity_buyback.lua','Gameserver\script\botai\bot_youlong.lua','Gameserver\script\event\youlongmibao\youlongmibao_def.lua','Gameserver\script\event\youlongmibao\youlongmibao_gs.lua','Gameserver\script\event\youlongmibao\youlongmibao_mapmgr.lua','Gameserver\script\event\youlongmibao\youlongmibao_npc.lua','Gameserver\script\CODE_HNC\Event\HoaSonLuanKiem\Npc\npc.lua','Gameserver\script\botai\bot_tongkim.lua','Gameserver\script\botai\bot_baihutang.lua','Gameserver\script\botai\bot_worldboss.lua','Gameserver\script\botai\bot_selfdefense.lua','Gameserver\script\event\minievent\newplayergift.lua','Gameserver\script\CauHinh\hotrotanthu7x.lua','Gameserver\script\mission\battle\define.lua','Gameserver\script\mission\battle\battle.lua','Gameserver\script\mission\battle\mission.lua','Gameserver\script\mission\battle\npc\mubingxiaowei.lua','Gameserver\script\item\function\repairequip.lua','Gameserver\script\iDoctor\BuaCuongHoa\RutCuongHoa.lua','Gameserver\script\MrKent\BuaCuongHoa\RutCuongHoa.lua','Gameserver\script\item\class\chuansongfu.lua','Gameserver\script\item\class\admincard.lua','Gameserver\script\kin\kindef.lua','Gameserver\script\kin\kinnpc.lua','Gameserver\script\kin\kinlogic_gs.lua','Gameserver\script\tong\tonglogic_gs.lua','Gameserver\script\tong\tongnpc.lua','Gamecenter\script\kin\kindef.lua','Gamecenter\script\kin\kinlogic_gc.lua','Gamecenter\script\tong\tongdef.lua'); $missing = @($files | Where-Object { -not (Test-Path -LiteralPath (Join-Path $root $_) -PathType Leaf) }); if ($missing) { Write-Error ('Missing server runtime file(s): ' + ($missing -join ', ')); exit 1 }"
if errorlevel 1 exit /b 1

"%POWERSHELL_EXE%" -NoProfile -Command "$allowed = New-Object 'System.Collections.Generic.HashSet[string]' ([StringComparer]::OrdinalIgnoreCase); foreach ($raw in Get-Content -LiteralPath '%ENV_TEMPLATE%' -Encoding UTF8) { $line = $raw.Trim(); if ($line.StartsWith('#')) { $line = $line.Substring(1).Trim() }; if ($line -match '^BOT_[A-Z0-9_]+\s*=') { [void]$allowed.Add(($line -split '=', 2)[0].Trim()) } }; $unsupported = @(); $lineNumber = 0; foreach ($raw in Get-Content -LiteralPath '%LOCAL_ENV%' -Encoding UTF8) { $lineNumber++; $line = $raw.Trim(); if (-not $line -or $line.StartsWith('#')) { continue }; $key = ($line -split '=', 2)[0].Trim(); if (-not $allowed.Contains($key)) { $unsupported += $lineNumber } }; if ($unsupported.Count -gt 0) { Write-Error ('ENV contains unsupported entries at line(s): ' + ($unsupported -join ', ') + '. Values are suppressed.'); exit 1 }"
if errorlevel 1 exit /b 1

"%POWERSHELL_EXE%" -NoProfile -Command "$stage = [IO.Path]::GetFullPath('%STAGE_DIR%'); $lock = [IO.Path]::GetFullPath('%BUILD_LOCK_DIR%'); $build = [IO.Path]::GetFullPath('%BUILD_DIR%').TrimEnd('\'); foreach ($path in @($stage,$lock)) { if (-not [IO.Path]::GetDirectoryName($path).TrimEnd('\').Equals($build, [StringComparison]::OrdinalIgnoreCase)) { Write-Error ('Unsafe build lock/staging path: ' + $path); exit 1 }; if (Test-Path -LiteralPath $path) { Write-Error ('Another build is running, or an interrupted build left a lock path: ' + $path); exit 1 } }"
if errorlevel 1 exit /b 1
mkdir "%BUILD_LOCK_DIR%"
if errorlevel 1 exit /b 1
mkdir "%STAGE_DIR%"
if errorlevel 1 goto :FAILED_AFTER_POP
rem The shared build lock serializes both profiles, so cleanup cannot race
rem another build. Archive pruning is likewise serialized behind this lock.
call :PRUNE_RUNTIME_ARCHIVE
if errorlevel 1 goto :FAILED_AFTER_POP
rem A fresh secret generated later remains through final published-map verify.
call :CLEAN_BUILD_SECRET
if errorlevel 1 goto :FAILED_AFTER_POP

pushd "%BOT_PLATFORM%" || goto :FAILED_AFTER_POP

rem [BUILD_CACHE 2026-09-07] Da co ban danh muc nen san cho dung data.txt nay
rem trong private-assets\account-catalog thi khong soat lai: bo qua ca Python lan
rem accountpack, build sau chi viec copy file da nen vao cay nguon.
"%POWERSHELL_EXE%" -NoProfile -Command "Import-Module Microsoft.PowerShell.Utility -ErrorAction Stop; $hash = (Get-FileHash -LiteralPath '%ACCOUNT_INPUT%' -Algorithm SHA256).Hash.ToLowerInvariant(); $cached = Join-Path '%ACCOUNT_VAULT_DIR%' ('account-catalog-' + $hash + '.go'); if ('%BOT_BUILD_REVALIDATE%' -ne '1' -and (Test-Path -LiteralPath $cached -PathType Leaf)) { Write-Host ('[CACHE] Danh muc tai khoan da nen san: ' + $cached); exit 2 }; exit 0"
if errorlevel 2 goto :ACCOUNT_CATALOG_READY
if errorlevel 1 goto :FAILED

echo [DATA] Validating the canonical 960-account generator and server constraints...
"%PYTHON_EXE%" -I -S data_account/generate_accounts.py
if errorlevel 1 goto :FAILED

echo [DATA] Validating the account parser without reading or replacing build secrets...
"%GO_EXE%" run ./tools/accountpack -check-only -input data_account/data.txt
if errorlevel 1 goto :FAILED
:ACCOUNT_CATALOG_READY

echo [SCHEDULE] Validating deployment-specific activity calendar...
"%GO_EXE%" run ./tools/schedulecheck -file "%SCHEDULE_SEED%" -event-rollout -timezone "Asia/Bangkok"
if errorlevel 1 goto :FAILED
echo [TONG_KIM] Verifying native signup and battle timers...
"%POWERSHELL_EXE%" -NoProfile -NonInteractive -Command "$define = Get-Content -LiteralPath (Join-Path '%SERVER_ROOT%' 'Gameserver\script\mission\battle\define.lua') -Raw; if ($define -notmatch 'Battle\.TIMER_SIGNUP\s*=\s*Env\.GAME_FPS\s*\*\s*60\s*\*\s*10\s*;') { Write-Error 'Tong Kim signup timer must remain 10 minutes.'; exit 1 }; if ($define -notmatch 'Battle\.TIMER_GAME\s*=\s*Env\.GAME_FPS\s*\*\s*60\s*\*\s*45\s*;') { Write-Error 'Tong Kim PK timer must be 45 minutes.'; exit 1 }; $tasks = Get-Content -LiteralPath (Join-Path '%SERVER_ROOT%' 'Gamecenter\setting\scheduletask\tasklist.ini') -Raw; $block = [regex]::Match($tasks, '(?ms)^\[Task_09\]\s*.*?(?=^\[Task_)').Value; if (-not $block) { Write-Error 'Tong Kim GameCenter schedule block Task_09 is missing.'; exit 1 }; foreach ($entry in @('TaskTime_01=1050','TaskTime_02=2050','TaskTime_03=2250')) { if ($block -notmatch ('(?m)^' + [regex]::Escape($entry) + '\s*$')) { Write-Error ('Tong Kim native signup is missing: ' + $entry); exit 1 } }; Write-Host '[TONG_KIM] Native windows: 10:50, 20:50, 22:50; signup 10m; PK 45m.'"
if errorlevel 1 goto :FAILED
echo [TRAIN] Verifying server-side talisman destinations...
"%POWERSHELL_EXE%" -NoProfile -NonInteractive -Command "$path = Join-Path '%SERVER_ROOT%' 'Gameserver\script\item\class\chuansongfu.lua'; $lua = Get-Content -LiteralPath $path -Raw; $block = [regex]::Match($lua, '(?ms)tbChuangsongfu\.tbBotTrainMap\s*=\s*\{(?<body>.*?)\};'); if (-not $block.Success) { Write-Error 'tbBotTrainMap is missing from chuansongfu.lua.'; exit 1 }; $entries = @([regex]::Matches($block.Groups['body'].Value, '\[(\d+)\]\s*=\s*1') | ForEach-Object { [int]$_.Groups[1].Value }); $actual = @($entries | Sort-Object -Unique); $required = @(100..123) + @(125..137); if ($entries.Count -ne $actual.Count) { Write-Error 'tbBotTrainMap contains duplicate map IDs.'; exit 1 }; if ($actual -contains 124 -or @(Compare-Object -ReferenceObject $required -DifferenceObject $actual).Count -ne 0) { Write-Error ('tbBotTrainMap must contain exactly 100-123 and 125-137; actual: ' + ($actual -join ',')); exit 1 }; Write-Host ('[TRAIN] Talisman allowlist verified: ' + $actual.Count + ' maps; map 124 excluded.')"
if errorlevel 1 goto :FAILED
"%POWERSHELL_EXE%" -NoProfile -NonInteractive -Command "$config = Get-Content -LiteralPath '%LOCAL_WORLD_BOSS_SCHEDULE%' -Raw -Encoding UTF8 | ConvertFrom-Json; if (-not $config.timezone -or @($config.bosses).Count -lt 1) { Write-Error 'World Boss schedule is incomplete.'; exit 1 }; foreach ($boss in @($config.bosses)) { if ([int]$boss.level -notin @(55,75,95) -or @($boss.times).Count -lt 1 -or -not $boss.duration) { Write-Error 'World Boss schedule contains an invalid tier.'; exit 1 } }"
if errorlevel 1 goto :FAILED

echo [protocolgen] sinh lai bang kich thuoc protocol tu old_src
rem Cong cu chay luc build: doc header trong old_src va xuat ra file .go.
rem Khong file header nao duoc dong goi vao binary hay dua len server.
"%GO_EXE%" run ./tools/protocolgen -old-src ../old_src -out bot-runtime/gsprotocol/sizes_generated.go
if errorlevel 1 goto :FAILED

if exist "..\docs\phase6\data" (
    echo [fightplangen] validate and freeze canonical Phase 6 combat data
    "%GO_EXE%" run ./tools/fightplangen -data ../docs/phase6/data -out bot-runtime/gsfightplan/data_generated.go
    if errorlevel 1 goto :FAILED
) else (
    echo [NOTICE] Phase 6 source data was not found; using the committed generated combat table.
)

rem Bang dieu kien mac trang bi, doc tu setting cua GameServer dang chay.
rem Chi sinh lai khi may build co san thu muc setting; may khong co thi dung
rem bang da commit truoc do.
if exist "%GAMESERVER_SETTING%\setting\item\001\equip" (
    echo [equipgen] sinh lai bang dieu kien mac trang bi tu setting GameServer
    "%GO_EXE%" run ./tools/equipgen -gs "%GAMESERVER_SETTING%" -output bot-runtime/gsequip/table_generated.go
    if errorlevel 1 goto :FAILED
) else (
    echo [NOTICE] Khong thay setting GameServer tai "%GAMESERVER_SETTING%"; dung bang trang bi da commit.
)

rem [BUILD_CACHE 2026-09-07] Ma thoat 2 = mapdata giu nguyen SHA256 tu ban build
rem truoc, tuc da qua kiem tra header lan quet SQLite (~16 giay); khong lam lai.
echo [MAPDATA] Validating the private terrain database...
"%POWERSHELL_EXE%" -NoProfile -Command "Import-Module Microsoft.PowerShell.Utility -ErrorAction Stop; $path = [IO.Path]::GetFullPath('%MAPDATA_SOURCE%'); $hash = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant(); $verified = '%MAPDATA_VERIFIED%'; if ('%BOT_BUILD_REVALIDATE%' -ne '1' -and (Test-Path -LiteralPath $verified -PathType Leaf) -and ((Get-Content -LiteralPath $verified -Raw).Trim() -eq $hash)) { Write-Host ('[CACHE] Mapdata da soat o ban build truoc (' + $hash.Substring(0, 12) + '); bo qua quet lai 27 MB.'); exit 2 }; $stream = [IO.File]::Open($path, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read); try { $header = New-Object byte[] 16; if ($stream.Read($header, 0, $header.Length) -lt 16 -or [Text.Encoding]::ASCII.GetString($header, 0, 15) -ne 'SQLite format 3') { Write-Error ('Invalid mapdata SQLite file: ' + $path); exit 1 } } finally { $stream.Dispose() }; foreach ($suffix in @('-wal','-shm')) { if (Test-Path -LiteralPath ($path + $suffix)) { Write-Error ('Refusing to pack mapdata while SQLite sidecar exists: ' + $path + $suffix); exit 1 } }; exit 0"
if errorlevel 2 goto :MAPDATA_SOURCE_READY
if errorlevel 1 goto :FAILED
"%GO_EXE%" run ./tools/mapdatapack -verify-raw -db "%MAPDATA_SOURCE%"
if errorlevel 1 goto :FAILED

"%POWERSHELL_EXE%" -NoProfile -Command "Import-Module Microsoft.PowerShell.Utility -ErrorAction Stop; $hash = (Get-FileHash -LiteralPath '%MAPDATA_SOURCE%' -Algorithm SHA256).Hash.ToLowerInvariant(); [IO.File]::WriteAllText('%MAPDATA_VERIFIED%', $hash, (New-Object Text.UTF8Encoding($false)))"
if errorlevel 1 goto :FAILED

:MAPDATA_SOURCE_READY

if /I "%BUILD_PROFILE%"=="release" goto :PACK_RELEASE_ACCOUNTS

rem [FIX_PACKAGE_DROP_ACCOUNT_TXT 2026-09-07] Ban chan doan cung nhung danh muc tai
rem khoan vao exe (gzip, khong khoa build - xem embedded_protector_diagnostic.go),
rem nen goi phat hanh khong con data_account.txt dat canh exe. File do vua la ban sao
rem thua cua bot-platform\data_account\data.txt, vua la mat khau dang van ban thuan
rem nam trong thu muc trien khai. Ket qua nhung chi phu thuoc noi dung data.txt nen
rem chi nen lai khi file do doi.
"%POWERSHELL_EXE%" -NoProfile -Command "Import-Module Microsoft.PowerShell.Utility -ErrorAction Stop; $hash = (Get-FileHash -LiteralPath '%ACCOUNT_INPUT%' -Algorithm SHA256).Hash.ToLowerInvariant(); $cached = Join-Path '%ACCOUNT_VAULT_DIR%' ('account-catalog-' + $hash + '.go'); $target = '%BOT_PLATFORM%\bot-runtime\accountvault\embedded_data_generated.go'; if ('%BOT_BUILD_REVALIDATE%' -ne '1' -and (Test-Path -LiteralPath $cached -PathType Leaf)) { Copy-Item -LiteralPath $cached -Destination $target -Force -ErrorAction Stop; Write-Host ('[CACHE] Copy danh muc da nen tu ' + $cached); exit 2 }; exit 0"
if errorlevel 2 goto :ACCOUNT_EMBED_DONE
if errorlevel 1 goto :FAILED
echo [DEV] Packing the account catalog once, then keeping it in private-assets...
"%GO_EXE%" run ./tools/accountpack -input data_account/data.txt -output bot-runtime/accountvault/embedded_data_generated.go
if errorlevel 1 goto :FAILED
"%POWERSHELL_EXE%" -NoProfile -Command "Import-Module Microsoft.PowerShell.Utility -ErrorAction Stop; $hash = (Get-FileHash -LiteralPath '%ACCOUNT_INPUT%' -Algorithm SHA256).Hash.ToLowerInvariant(); $cached = Join-Path '%ACCOUNT_VAULT_DIR%' ('account-catalog-' + $hash + '.go'); New-Item -ItemType Directory -Force -Path '%ACCOUNT_VAULT_DIR%' | Out-Null; Copy-Item -LiteralPath '%BOT_PLATFORM%\bot-runtime\accountvault\embedded_data_generated.go' -Destination $cached -Force -ErrorAction Stop; Write-Host ('[PACK] Da cat ban nen vao ' + $cached)"
if errorlevel 1 goto :FAILED
goto :ACCOUNT_EMBED_DONE

:PACK_RELEASE_ACCOUNTS
echo [KEY] Atomically generating the per-build protected-asset secret...
"%GO_EXE%" run ./tools/mapkeygen -output bot-runtime/buildsecret/secret_generated.go
if errorlevel 1 goto :FAILED
echo [PACK] Encrypting and embedding the validated portable account catalog...
"%GO_EXE%" run -tags release ./tools/accountpack -input data_account/data.txt -output bot-runtime/accountvault/embedded_data_generated.go
if errorlevel 1 goto :FAILED
rem Ban release nhung lai moi lan vi khoa bao ve sinh theo tung build, khong dung
rem chung duoc ban nen cua ban chan doan. File sinh ra trong cay nguon o day chi
rem ton tai het ban build nay; ban chan doan sau do copy lai tu private-assets.

:ACCOUNT_EMBED_DONE

rem The runtime license guard fails closed when the trusted issuer key is absent.
rem Keep builds independent from deployment-time key and license provisioning.
if /I "%BOT_HARDENED_BUILD%"=="1" goto :BUILD_HARDENED_LOGINPROBE
echo [BUILD] Explicit unhardened diagnostic executable; production output is not touched.
"%GO_EXE%" build -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "%STAGE_DIR%\loginprobe.exe" ./tools/loginprobe
goto :BUILD_LOGINPROBE_DONE

:BUILD_HARDENED_LOGINPROBE
call :VERIFY_RELEASE_TOOLCHAIN
if errorlevel 1 goto :FAILED
echo [BUILD] Hardened Windows executable with identifier and literal obfuscation...
"%GARBLE_EXE%" -literals -seed=random build -tags release -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "%STAGE_DIR%\loginprobe.exe" ./tools/loginprobe

:BUILD_LOGINPROBE_DONE
if errorlevel 1 goto :FAILED

if /I "%BUILD_PROFILE%"=="release" (
    echo [MAPDATA] Compressing and protecting mapdata inside loginprobe.exe...
    "%GO_EXE%" run -tags release ./tools/mapdatapack -db "%MAPDATA_SOURCE%" -exe "%STAGE_DIR%\loginprobe.exe"
    if errorlevel 1 goto :FAILED
    "%GO_EXE%" run -tags release ./tools/mapdatapack -verify -exe "%STAGE_DIR%\loginprobe.exe"
    if errorlevel 1 goto :FAILED
) else (
    echo [DEV] Copying raw mapdata.db beside loginprobe.exe without encryption...
    copy /B /Y "%MAPDATA_SOURCE%" "%STAGE_DIR%\mapdata.db" >nul
    if errorlevel 1 goto :FAILED
    "%POWERSHELL_EXE%" -NoProfile -Command "if ((Get-FileHash -LiteralPath '%MAPDATA_SOURCE%' -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath '%STAGE_DIR%\mapdata.db' -Algorithm SHA256).Hash) { Write-Error 'Local mapdata copy checksum mismatch.'; exit 1 }"
    if errorlevel 1 goto :FAILED
    rem Ban sao da doi chieu SHA256 voi nguon vua quet o tren, khong quet lai lan hai.
)

if /I "%BOT_PACKAGE_KEEP_ENV%"=="1" (
    copy /Y "%LOCAL_ENV%" "%STAGE_DIR%\loginprobe.env" >nul
    if errorlevel 1 goto :FAILED
    echo [NOTICE] Packaging the current machine-specific ENV by explicit request.
) else (
    copy /Y "%ENV_TEMPLATE%" "%STAGE_DIR%\loginprobe.env" >nul
    if errorlevel 1 goto :FAILED
    echo [NOTICE] Packaging a sanitized ENV template; configure DB and local paths on the client.
    "%POWERSHELL_EXE%" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%HARDENING_HELPER%" -Action AssertSanitizedEnv -EnvironmentPath "%STAGE_DIR%\loginprobe.env"
    if errorlevel 1 goto :FAILED
)
copy /Y "%LOCAL_WORLD_BOSS_SCHEDULE%" "%STAGE_DIR%\world-boss-schedule.json" >nul
if errorlevel 1 goto :FAILED

"%POWERSHELL_EXE%" -NoProfile -Command "$stage = [IO.Path]::GetFullPath('%STAGE_DIR%'); $package = [IO.Path]::GetFullPath('%SERVER_PACKAGE%'); if (-not $package.StartsWith(($stage.TrimEnd('\') + '\'), [StringComparison]::OrdinalIgnoreCase)) { Write-Error 'Unsafe staged server package path.'; exit 1 }; $source = [IO.Path]::GetFullPath('%SERVER_ROOT%'); $files = @('Gameserver\setting\lifeskill\recipe.txt','Gameserver\setting\lifeskill\skills_compose.txt','Gameserver\setting\shop\buysell.txt','Gameserver\setting\shop\goods.txt','Gameserver\setting\item\001\other\stuffitem.txt','Gameserver\setting\player\task_def.txt','Gameserver\setting\namewordfilter.txt','Gameserver\setting\worldset.txt','Gameserver\setting\misc\charactersetting.ini','Gamecenter\setting\namewordfilter.txt','Gamecenter\setting\worldset.txt','Gamecenter\setting\misc\charactersetting.ini','Gamecenter\setting\role\create_role_limit.ini','Goddess\kg_goddess_namewordfilter.txt','Goddess\kg_goddess_create_role_limit.ini','Gameserver\script\preload\preload_gs.lua','Gameserver\script\player\playerevent.lua','Gameserver\script\player\player.lua','Gameserver\script\player\playerhonor.lua','Gamecenter\script\player\playerhonor.lua','Gameserver\script\relation\relation_gs.lua','Gamecenter\script\relation\relation_gc.lua','Gameserver\script\botai\bot_item_grant.lua','Gameserver\script\botai\bot_operations.lua','Gameserver\script\botai\bot_activity_ledger.lua','Gameserver\script\botai\bot_activity_buyback.lua','Gameserver\script\botai\bot_youlong.lua','Gameserver\script\event\youlongmibao\youlongmibao_def.lua','Gameserver\script\event\youlongmibao\youlongmibao_gs.lua','Gameserver\script\event\youlongmibao\youlongmibao_mapmgr.lua','Gameserver\script\event\youlongmibao\youlongmibao_npc.lua','Gameserver\script\CODE_HNC\Event\HoaSonLuanKiem\Npc\npc.lua','Gameserver\script\botai\bot_tongkim.lua','Gameserver\script\botai\bot_baihutang.lua','Gameserver\script\botai\bot_worldboss.lua','Gameserver\script\botai\bot_selfdefense.lua','Gameserver\script\event\minievent\newplayergift.lua','Gameserver\script\CauHinh\hotrotanthu7x.lua','Gameserver\script\mission\battle\define.lua','Gameserver\script\mission\battle\battle.lua','Gameserver\script\mission\battle\mission.lua','Gameserver\script\mission\battle\npc\mubingxiaowei.lua','Gameserver\script\item\function\repairequip.lua','Gameserver\script\iDoctor\BuaCuongHoa\RutCuongHoa.lua','Gameserver\script\MrKent\BuaCuongHoa\RutCuongHoa.lua','Gameserver\script\item\class\chuansongfu.lua','Gameserver\script\item\class\admincard.lua','Gameserver\script\kin\kindef.lua','Gameserver\script\kin\kinnpc.lua','Gameserver\script\kin\kinlogic_gs.lua','Gameserver\script\tong\tonglogic_gs.lua','Gameserver\script\tong\tongnpc.lua','Gamecenter\script\kin\kindef.lua','Gamecenter\script\kin\kinlogic_gc.lua','Gamecenter\script\tong\tongdef.lua'); foreach ($relative in $files) { $from = Join-Path $source $relative; $targetRelative = $relative -replace '^Gameserver\\setting\\lifeskill\\','Gameserver\bot-data\lifeskill\'; $targetRelative = $targetRelative -replace '^Gameserver\\setting\\shop\\','Gameserver\bot-data\shop\'; $targetRelative = $targetRelative -replace '^Gameserver\\setting\\item\\001\\other\\stuffitem\.txt$','Gameserver\bot-data\item\stuffitem.txt'; $to = Join-Path $package $targetRelative; New-Item -ItemType Directory -Force -Path ([IO.Path]::GetDirectoryName($to)) | Out-Null; Copy-Item -LiteralPath $from -Destination $to -Force -ErrorAction Stop; if ((Get-FileHash -LiteralPath $from -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath $to -Algorithm SHA256).Hash) { Write-Error ('Staged server file checksum mismatch: ' + $relative); exit 1 } }"
if errorlevel 1 goto :FAILED

"%POWERSHELL_EXE%" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%HARDENING_HELPER%" -Action WriteManifest -StageDirectory "%STAGE_DIR%" -ManifestName "%RELEASE_MANIFEST_NAME%" -BuildProfile "%BUILD_PROFILE%" -TrustedIssuerSource "%TRUSTED_ISSUER_KEY_SOURCE%" -ApprovedIssuerSource "%APPROVED_ISSUER_KEY_SOURCE%" -ToolchainLock "%TOOLCHAIN_LOCK%" -GoExecutable "%GO_EXE%" -GarbleExecutable "%GARBLE_EXE%" -PythonExecutable "%PYTHON_EXE%" -GoVersion "%BUILD_GO_VERSION%" -GarbleVersion "%REQUIRED_GARBLE_VERSION%"
if errorlevel 1 goto :FAILED

"%POWERSHELL_EXE%" -NoProfile -Command "$stage = [IO.Path]::GetFullPath('%STAGE_DIR%'); $files = @(Get-ChildItem -LiteralPath $stage -Force -File); $names = @($files.Name | Sort-Object); $expected = @('world-boss-schedule.json','loginprobe.env','loginprobe.exe','release-manifest.json'); if ('%BUILD_PROFILE%' -eq 'diagnostic') { $expected += @('mapdata.db') }; $expected = @($expected | Sort-Object); if (Compare-Object $names $expected) { Write-Error ('Unexpected build artifact(s): ' + ($names -join ', ') + '.'); exit 1 }; $forbiddenExtensions = @('.pdb','.lib','.dll','.go'); if ('%BUILD_PROFILE%' -eq 'release') { $forbiddenExtensions += @('.txt','.db') }; $forbidden = $files | Where-Object { $forbiddenExtensions -contains $_.Extension.ToLowerInvariant() }; if ($forbidden) { $forbidden | ForEach-Object { Write-Error ('Forbidden artifact: ' + $_.FullName) }; exit 1 }; $directories = @(Get-ChildItem -LiteralPath $stage -Force -Directory); if ($directories.Count -ne 1 -or $directories[0].Name -ne 'Sever') { Write-Error ('Unexpected staged directories: ' + ($directories.Name -join ', ')); exit 1 }; $expectedScripts = @('Sever\Gameserver\bot-data\lifeskill\recipe.txt','Sever\Gameserver\bot-data\lifeskill\skills_compose.txt','Sever\Gameserver\bot-data\shop\buysell.txt','Sever\Gameserver\bot-data\shop\goods.txt','Sever\Gameserver\bot-data\item\stuffitem.txt','Sever\Gameserver\setting\player\task_def.txt','Sever\Gameserver\setting\namewordfilter.txt','Sever\Gameserver\setting\worldset.txt','Sever\Gameserver\setting\misc\charactersetting.ini','Sever\Gamecenter\setting\namewordfilter.txt','Sever\Gamecenter\setting\worldset.txt','Sever\Gamecenter\setting\misc\charactersetting.ini','Sever\Gamecenter\setting\role\create_role_limit.ini','Sever\Goddess\kg_goddess_namewordfilter.txt','Sever\Goddess\kg_goddess_create_role_limit.ini','Sever\Gameserver\script\preload\preload_gs.lua','Sever\Gameserver\script\player\playerevent.lua','Sever\Gameserver\script\player\player.lua','Sever\Gameserver\script\player\playerhonor.lua','Sever\Gamecenter\script\player\playerhonor.lua','Sever\Gameserver\script\relation\relation_gs.lua','Sever\Gamecenter\script\relation\relation_gc.lua','Sever\Gameserver\script\botai\bot_item_grant.lua','Sever\Gameserver\script\botai\bot_operations.lua','Sever\Gameserver\script\botai\bot_activity_ledger.lua','Sever\Gameserver\script\botai\bot_activity_buyback.lua','Sever\Gameserver\script\botai\bot_youlong.lua','Sever\Gameserver\script\event\youlongmibao\youlongmibao_def.lua','Sever\Gameserver\script\event\youlongmibao\youlongmibao_gs.lua','Sever\Gameserver\script\event\youlongmibao\youlongmibao_mapmgr.lua','Sever\Gameserver\script\event\youlongmibao\youlongmibao_npc.lua','Sever\Gameserver\script\CODE_HNC\Event\HoaSonLuanKiem\Npc\npc.lua','Sever\Gameserver\script\botai\bot_tongkim.lua','Sever\Gameserver\script\botai\bot_baihutang.lua','Sever\Gameserver\script\botai\bot_worldboss.lua','Sever\Gameserver\script\botai\bot_selfdefense.lua','Sever\Gameserver\script\event\minievent\newplayergift.lua','Sever\Gameserver\script\CauHinh\hotrotanthu7x.lua','Sever\Gameserver\script\mission\battle\define.lua','Sever\Gameserver\script\mission\battle\battle.lua','Sever\Gameserver\script\mission\battle\mission.lua','Sever\Gameserver\script\mission\battle\npc\mubingxiaowei.lua','Sever\Gameserver\script\item\function\repairequip.lua','Sever\Gameserver\script\iDoctor\BuaCuongHoa\RutCuongHoa.lua','Sever\Gameserver\script\MrKent\BuaCuongHoa\RutCuongHoa.lua','Sever\Gameserver\script\item\class\chuansongfu.lua','Sever\Gameserver\script\item\class\admincard.lua','Sever\Gameserver\script\kin\kindef.lua','Sever\Gameserver\script\kin\kinnpc.lua','Sever\Gameserver\script\kin\kinlogic_gs.lua','Sever\Gameserver\script\tong\tonglogic_gs.lua','Sever\Gameserver\script\tong\tongnpc.lua','Sever\Gamecenter\script\kin\kindef.lua','Sever\Gamecenter\script\kin\kinlogic_gc.lua','Sever\Gamecenter\script\tong\tongdef.lua') | Sort-Object; $actualScripts = @(Get-ChildItem -LiteralPath (Join-Path $stage 'Sever') -Recurse -Force -File | ForEach-Object { $_.FullName.Substring($stage.Length + 1) } | Sort-Object); if (Compare-Object $actualScripts $expectedScripts) { Write-Error ('Staged server package does not match the manifest. Actual: ' + ($actualScripts -join ', ') + '.'); exit 1 }; $reparse = @(Get-ChildItem -LiteralPath $stage -Recurse -Force | Where-Object { ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0 }); if ($reparse) { $reparse | ForEach-Object { Write-Error ('Deployment package must not contain reparse points: ' + $_.FullName) }; exit 1 }"
if errorlevel 1 goto :FAILED

"%POWERSHELL_EXE%" -NoProfile -NonInteractive -Command "$ErrorActionPreference = 'Stop'; $executable = Join-Path $env:STAGE_DIR 'loginprobe.exe'; $output = @(& $env:GO_EXE tool buildid $executable); if ($LASTEXITCODE -ne 0) { Write-Error 'Could not inspect the Go build ID.'; exit 1 }; if (-not [string]::IsNullOrWhiteSpace(($output -join '').Trim())) { Write-Error 'Executable still has a Go build ID.'; exit 1 }"
if errorlevel 1 goto :FAILED

"%POWERSHELL_EXE%" -NoProfile -Command "$latin1 = [Text.Encoding]::GetEncoding(28591); $binary = $latin1.GetString([IO.File]::ReadAllBytes('%STAGE_DIR%\loginprobe.exe')); $hits = 0; Get-Content -LiteralPath '%ACCOUNT_INPUT%' -Encoding UTF8 | ForEach-Object { $line = $_.Trim(); if (-not $line.StartsWith('|')) { return }; $fields = @($line.Trim('|').Split('|') | ForEach-Object { $_.Trim() }); if ($fields.Count -lt 12 -or $fields[9] -eq 'Username') { return }; foreach ($index in 9..10) { $value = $fields[$index]; if ($value) { $needle = $latin1.GetString([Text.Encoding]::UTF8.GetBytes($value)); if ($binary.Contains($needle)) { $hits++ } } } }; if ($hits -gt 0) { Write-Error ('Plaintext account credentials detected in EXE (' + $hits + ' hit(s)); values are suppressed.'); exit 1 }"
if errorlevel 1 goto :FAILED

popd
goto :PUBLISH_ATOMIC

:PUBLISH_ATOMIC
"%POWERSHELL_EXE%" -NoProfile -Command "$build = [IO.Path]::GetFullPath('%BUILD_DIR%'); $stage = [IO.Path]::GetFullPath('%STAGE_DIR%'); $output = [IO.Path]::GetFullPath('%OUTPUT_DIR%'); $previous = [IO.Path]::GetFullPath('%PREVIOUS_OUTPUT%'); $archiveRoot = [IO.Path]::GetFullPath('%RUNTIME_ARCHIVE_DIR%'); foreach ($path in @($stage,$output,$previous)) { if (-not $path.StartsWith($build, [StringComparison]::OrdinalIgnoreCase)) { Write-Error ('Unsafe publish path: ' + $path); exit 1 } }; if (-not (Test-Path -LiteralPath $stage -PathType Container)) { Write-Error 'Staged package is missing.'; exit 1 }; if (Test-Path -LiteralPath $previous) { New-Item -ItemType Directory -Force -Path $archiveRoot | Out-Null; $stale = Join-Path $archiveRoot ('stale-package-' + [DateTime]::Now.ToString('yyyyMMdd-HHmmss-fffffff')); Move-Item -LiteralPath $previous -Destination $stale -ErrorAction Stop; Write-Warning ('Archived a previous interrupted deployment: ' + $stale) }; $hadOutput = Test-Path -LiteralPath $output; try { if ($hadOutput) { Move-Item -LiteralPath $output -Destination $previous -ErrorAction Stop }; try { Move-Item -LiteralPath $stage -Destination $output -ErrorAction Stop } catch { if ($hadOutput -and (Test-Path -LiteralPath $previous) -and -not (Test-Path -LiteralPath $output)) { Move-Item -LiteralPath $previous -Destination $output -ErrorAction Stop }; throw } } catch { $holders = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object { $_.ProcessId -ne $PID -and $_.CommandLine -and $_.CommandLine.IndexOf($output, [StringComparison]::OrdinalIgnoreCase) -ge 0 } | ForEach-Object { $_.Name + ' (pid ' + $_.ProcessId + ')' }); if ($holders.Count -gt 0) { Write-Warning ('Dang co tien trinh mo file trong goi, phai dong truoc khi build: ' + ($holders -join ', ')) } else { Write-Warning 'Thu muc goi dang bi giu handle (Explorer, terminal dang cd trong do, hoac trinh soan thao dang mo file ben trong). Dong roi build lai.' }; Write-Error ('Atomic package publish failed: ' + $_.Exception.Message); exit 1 }"
if errorlevel 1 goto :FAILED_AFTER_POP
call :PRUNE_RUNTIME_ARCHIVE
if errorlevel 1 goto :ROLLBACK_PUBLISHED

if /I "%BUILD_PROFILE%"=="release" (
    "%GO_EXE%" -C "%BOT_PLATFORM%" run -tags release ./tools/mapdatapack -verify -exe "%OUTPUT_DIR%\loginprobe.exe"
    if errorlevel 1 goto :ROLLBACK_PUBLISHED
) else (
    rem Chi doi chieu SHA256 voi nguon da quet o dau build: bang nhau la du chung
    rem minh ban da xuat ban con nguyen, khong can quet lai SQLite hay parse lai
    rem danh muc (moi lan ton them ~28 giay ma khong the phat hien them loi nao).
    "%POWERSHELL_EXE%" -NoProfile -Command "Import-Module Microsoft.PowerShell.Utility -ErrorAction Stop; if ((Get-FileHash -LiteralPath '%MAPDATA_SOURCE%' -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath '%OUTPUT_DIR%\mapdata.db' -Algorithm SHA256).Hash) { Write-Error 'Published local mapdata checksum mismatch.'; exit 1 }"
    if errorlevel 1 goto :ROLLBACK_PUBLISHED
)
call :CLEAN_BUILD_SECRET
if errorlevel 1 goto :ROLLBACK_PUBLISHED

"%POWERSHELL_EXE%" -NoProfile -Command "$output = [IO.Path]::GetFullPath('%OUTPUT_DIR%'); $allowed = @('loginprobe.env','loginprobe.exe','world-boss-schedule.json','release-manifest.json'); if ('%BUILD_PROFILE%' -eq 'diagnostic') { $allowed += @('mapdata.db') }; $files = @(Get-ChildItem -LiteralPath $output -Force -File); $names = @($files.Name); $unexpected = @($files | Where-Object { $allowed -notcontains $_.Name }); $missing = @($allowed | Where-Object { $names -notcontains $_ }); $directories = @(Get-ChildItem -LiteralPath $output -Force -Directory); if ($unexpected.Count -gt 0 -or $missing.Count -gt 0 -or $directories.Count -ne 1 -or $directories[0].Name -ne 'Sever') { Write-Error 'Published package manifest changed during the atomic rename.'; exit 1 }; $artifact = $files | Sort-Object Name; Write-Output '[ARTIFACTS]'; $artifact | ForEach-Object { Write-Output ('ARTIFACT name={0} bytes={1}' -f $_.Name, $_.Length) }; $hash = (Get-FileHash -LiteralPath (Join-Path $output 'loginprobe.exe') -Algorithm SHA256).Hash.ToLowerInvariant(); Write-Output ('SHA256 loginprobe.exe=' + $hash)"
if errorlevel 1 goto :ROLLBACK_PUBLISHED

echo [SERVER] Verifying every published server file against its source checksum...
"%POWERSHELL_EXE%" -NoProfile -Command "$source = [IO.Path]::GetFullPath('%SERVER_ROOT%'); $output = [IO.Path]::GetFullPath('%OUTPUT_DIR%'); $package = Join-Path $output 'Sever'; if (-not (Test-Path -LiteralPath $package -PathType Container)) { Write-Error 'Published Sever directory is missing.'; exit 1 }; $files = @('Gameserver\setting\lifeskill\recipe.txt','Gameserver\setting\lifeskill\skills_compose.txt','Gameserver\setting\shop\buysell.txt','Gameserver\setting\shop\goods.txt','Gameserver\setting\item\001\other\stuffitem.txt','Gameserver\setting\player\task_def.txt','Gameserver\setting\namewordfilter.txt','Gameserver\setting\worldset.txt','Gameserver\setting\misc\charactersetting.ini','Gamecenter\setting\namewordfilter.txt','Gamecenter\setting\worldset.txt','Gamecenter\setting\misc\charactersetting.ini','Gamecenter\setting\role\create_role_limit.ini','Goddess\kg_goddess_namewordfilter.txt','Goddess\kg_goddess_create_role_limit.ini','Gameserver\script\preload\preload_gs.lua','Gameserver\script\player\playerevent.lua','Gameserver\script\player\player.lua','Gameserver\script\player\playerhonor.lua','Gamecenter\script\player\playerhonor.lua','Gameserver\script\relation\relation_gs.lua','Gamecenter\script\relation\relation_gc.lua','Gameserver\script\botai\bot_item_grant.lua','Gameserver\script\botai\bot_operations.lua','Gameserver\script\botai\bot_activity_ledger.lua','Gameserver\script\botai\bot_activity_buyback.lua','Gameserver\script\botai\bot_youlong.lua','Gameserver\script\event\youlongmibao\youlongmibao_def.lua','Gameserver\script\event\youlongmibao\youlongmibao_gs.lua','Gameserver\script\event\youlongmibao\youlongmibao_mapmgr.lua','Gameserver\script\event\youlongmibao\youlongmibao_npc.lua','Gameserver\script\CODE_HNC\Event\HoaSonLuanKiem\Npc\npc.lua','Gameserver\script\botai\bot_tongkim.lua','Gameserver\script\botai\bot_baihutang.lua','Gameserver\script\botai\bot_worldboss.lua','Gameserver\script\botai\bot_selfdefense.lua','Gameserver\script\event\minievent\newplayergift.lua','Gameserver\script\CauHinh\hotrotanthu7x.lua','Gameserver\script\mission\battle\define.lua','Gameserver\script\mission\battle\battle.lua','Gameserver\script\mission\battle\mission.lua','Gameserver\script\mission\battle\npc\mubingxiaowei.lua','Gameserver\script\item\function\repairequip.lua','Gameserver\script\iDoctor\BuaCuongHoa\RutCuongHoa.lua','Gameserver\script\MrKent\BuaCuongHoa\RutCuongHoa.lua','Gameserver\script\item\class\chuansongfu.lua','Gameserver\script\item\class\admincard.lua','Gameserver\script\kin\kindef.lua','Gameserver\script\kin\kinnpc.lua','Gameserver\script\kin\kinlogic_gs.lua','Gameserver\script\tong\tonglogic_gs.lua','Gameserver\script\tong\tongnpc.lua','Gamecenter\script\kin\kindef.lua','Gamecenter\script\kin\kinlogic_gc.lua','Gamecenter\script\tong\tongdef.lua'); $expectedTargets = New-Object 'System.Collections.Generic.List[string]'; foreach ($relative in $files) { $targetRelative = $relative -replace '^Gameserver\\setting\\lifeskill\\','Gameserver\bot-data\lifeskill\'; $targetRelative = $targetRelative -replace '^Gameserver\\setting\\shop\\','Gameserver\bot-data\shop\'; $targetRelative = $targetRelative -replace '^Gameserver\\setting\\item\\001\\other\\stuffitem\.txt$','Gameserver\bot-data\item\stuffitem.txt'; [void]$expectedTargets.Add($targetRelative); $from = Join-Path $source $relative; $to = Join-Path $package $targetRelative; if (-not (Test-Path -LiteralPath $from -PathType Leaf) -or -not (Test-Path -LiteralPath $to -PathType Leaf)) { Write-Error ('Published server checksum target is missing: ' + $relative); exit 1 }; try { $sourceHash = (Get-FileHash -LiteralPath $from -Algorithm SHA256 -ErrorAction Stop).Hash; $publishedHash = (Get-FileHash -LiteralPath $to -Algorithm SHA256 -ErrorAction Stop).Hash } catch { Write-Error ('Could not hash published server file ' + $relative + ': ' + $_.Exception.Message); exit 1 }; if ($sourceHash -ne $publishedHash) { Write-Error ('Published server checksum mismatch: ' + $relative); exit 1 } }; $expected = @($expectedTargets | Sort-Object); $actual = @(Get-ChildItem -LiteralPath $package -Recurse -Force -File | ForEach-Object { $_.FullName.Substring($package.Length + 1) } | Sort-Object); if (Compare-Object $actual $expected) { Write-Error ('Published server manifest changed after rename. Actual: ' + ($actual -join ', ')); exit 1 }; Write-Host ('[SERVER] Published checksums verified: ' + $files.Count + ' files')"
if errorlevel 1 goto :ROLLBACK_PUBLISHED

"%POWERSHELL_EXE%" -NoProfile -Command "$previous = [IO.Path]::GetFullPath('%PREVIOUS_OUTPUT%'); $archiveRoot = [IO.Path]::GetFullPath('%RUNTIME_ARCHIVE_DIR%'); if (-not (Test-Path -LiteralPath $previous)) { exit 0 }; $statePattern = '^loginprobe\.(?:credentials|queue-state\.bin|desired-active\.bin)(?:\.shard-\d{2}-of-\d{2})?$'; $privateNames = @('license.lic','license.install','license.state','activation-request.ktact','loginprobe.queue-state.json'); $files = @(Get-ChildItem -LiteralPath $previous -Force -File | Where-Object { $_.Name -match $statePattern -or $privateNames -contains $_.Name }); $archiveDiagnostics = '%BOT_PACKAGE_ARCHIVE_DIAGNOSTICS%' -eq '1'; $directories = if ($archiveDiagnostics) { @('logs','captures','soak-runs') | ForEach-Object { Join-Path $previous $_ } | Where-Object { Test-Path -LiteralPath $_ } } else { @() }; $localEnv = Join-Path $previous 'loginprobe.env'; $template = [IO.Path]::GetFullPath('%ENV_TEMPLATE%'); $preserveEnv = '%BOT_PACKAGE_KEEP_ENV%' -ne '1' -and (Test-Path -LiteralPath $localEnv) -and ((Get-FileHash -LiteralPath $localEnv -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath $template -Algorithm SHA256).Hash); if ($files.Count -gt 0 -or @($directories).Count -gt 0 -or $preserveEnv) { $backup = Join-Path $archiveRoot ('runtime-backup-' + [DateTime]::Now.ToString('yyyyMMdd-HHmmss-fffffff')); New-Item -ItemType Directory -Force -Path $backup | Out-Null; foreach ($file in $files) { Copy-Item -LiteralPath $file.FullName -Destination (Join-Path $backup $file.Name) -Force -ErrorAction Stop }; foreach ($directory in $directories) { Copy-Item -LiteralPath $directory -Destination (Join-Path $backup ([IO.Path]::GetFileName($directory))) -Recurse -Force -ErrorAction Stop }; if ($preserveEnv) { Copy-Item -LiteralPath $localEnv -Destination (Join-Path $backup 'loginprobe.local.env') -Force -ErrorAction Stop }; Write-Host ('[CLEAN] Archived local runtime state/config: ' + $backup) }"
if errorlevel 1 goto :ROLLBACK_PUBLISHED
call :PRUNE_RUNTIME_ARCHIVE
if errorlevel 1 goto :ROLLBACK_PUBLISHED
"%POWERSHELL_EXE%" -NoProfile -Command "$previous = [IO.Path]::GetFullPath('%PREVIOUS_OUTPUT%'); if (-not (Test-Path -LiteralPath $previous)) { exit 0 }; for ($attempt = 1; $attempt -le 5; $attempt++) { try { Remove-Item -LiteralPath $previous -Recurse -Force -ErrorAction Stop; exit 0 } catch { if ($attempt -eq 5) { Write-Warning ('New package is valid, but the old package could not be removed: ' + $previous); exit 0 }; Start-Sleep -Milliseconds 250 } }"
if errorlevel 1 goto :ROLLBACK_PUBLISHED
call :RELEASE_BUILD_LOCK
if errorlevel 1 exit /b 1
call :CLEAN_GO_WORK
echo [OK] Atomically published a clean loginprobe client package; local state is under build\%RUNTIME_ARCHIVE_BASENAME%.
exit /b 0

:ROLLBACK_PUBLISHED
set "RESULT=%ERRORLEVEL%"
if "%RESULT%"=="0" set "RESULT=1"
"%POWERSHELL_EXE%" -NoProfile -Command "$build = [IO.Path]::GetFullPath('%BUILD_DIR%'); $output = [IO.Path]::GetFullPath('%OUTPUT_DIR%'); $previous = [IO.Path]::GetFullPath('%PREVIOUS_OUTPUT%'); $archiveRoot = [IO.Path]::GetFullPath('%RUNTIME_ARCHIVE_DIR%'); foreach ($path in @($output,$previous)) { if (-not $path.StartsWith($build, [StringComparison]::OrdinalIgnoreCase)) { Write-Error ('Unsafe rollback path: ' + $path); exit 1 } }; New-Item -ItemType Directory -Force -Path $archiveRoot | Out-Null; if (Test-Path -LiteralPath $output) { $failed = Join-Path $archiveRoot ('failed-package-' + [DateTime]::Now.ToString('yyyyMMdd-HHmmss-fffffff')); Move-Item -LiteralPath $output -Destination $failed -ErrorAction Stop }; if (Test-Path -LiteralPath $previous) { Move-Item -LiteralPath $previous -Destination $output -ErrorAction Stop }; Write-Error 'Published package verification failed; the prior deployment was restored when available.'"
call :CLEAN_BUILD_SECRET
call :PRUNE_RUNTIME_ARCHIVE
call :RELEASE_BUILD_LOCK
call :CLEAN_GO_WORK
echo [ERROR] Build failed after publish; rollback exit code %RESULT%.
exit /b %RESULT%

:FAILED
set "RESULT=%ERRORLEVEL%"
if "%RESULT%"=="0" set "RESULT=1"
popd
:FAILED_AFTER_POP
if not defined RESULT set "RESULT=%ERRORLEVEL%"
if "%RESULT%"=="0" set "RESULT=1"
call :CLEAN_BUILD_SECRET
call :PRUNE_RUNTIME_ARCHIVE
"%POWERSHELL_EXE%" -NoProfile -Command "$stage = [IO.Path]::GetFullPath('%STAGE_DIR%'); $build = [IO.Path]::GetFullPath('%BUILD_DIR%'); if ($stage.StartsWith($build, [StringComparison]::OrdinalIgnoreCase) -and (Test-Path -LiteralPath $stage)) { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue }"
call :RELEASE_BUILD_LOCK
call :CLEAN_GO_WORK
echo [ERROR] Build failed with exit code %RESULT%.
exit /b %RESULT%

:VERIFY_RELEASE_TOOLCHAIN
if not exist "%TOOLCHAIN_LOCK%" (
    echo [ERROR] Release toolchain lock is missing: "%TOOLCHAIN_LOCK%"
    echo [ERROR] Run build\install-hardening-tools.ps1 with the pinned Go toolchain first.
    exit /b 1
)
if not exist "%GARBLE_EXE%" (
    echo [ERROR] Pinned Garble executable is missing: "%GARBLE_EXE%"
    exit /b 1
)
"%POWERSHELL_EXE%" -NoProfile -NonInteractive -Command "$ErrorActionPreference = 'Stop'; $lockItem = Get-Item -LiteralPath $env:TOOLCHAIN_LOCK; $goItem = Get-Item -LiteralPath $env:GO_EXE; $garbleItem = Get-Item -LiteralPath $env:GARBLE_EXE; $pythonItem = Get-Item -LiteralPath $env:PYTHON_EXE; foreach ($item in @($lockItem,$goItem,$garbleItem,$pythonItem)) { if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) { Write-Error ('Release toolchain path is not a regular non-reparse file: ' + $item.FullName); exit 1 } }; $lock = Get-Content -Raw -LiteralPath $lockItem.FullName -Encoding UTF8 | ConvertFrom-Json; if ($lock.format -ne 'KT_RELEASE_TOOLCHAIN2' -or $lock.go_version -ne $env:REQUIRED_GO_VERSION -or $lock.garble_version -ne $env:REQUIRED_GARBLE_VERSION -or [string]::IsNullOrWhiteSpace([string]$lock.python_identity)) { Write-Error 'Release toolchain lock has an unsupported format or version.'; exit 1 }; foreach ($value in @([string]$lock.go_sha256,[string]$lock.garble_sha256,[string]$lock.python_sha256)) { if ($value -notmatch '^[0-9a-f]{64}$') { Write-Error 'Release toolchain lock contains an invalid SHA-256 digest.'; exit 1 } }; $lockedGo = [IO.Path]::GetFullPath([string]$lock.go_executable); $lockedPython = [IO.Path]::GetFullPath([string]$lock.python_executable); if (-not $lockedGo.Equals($goItem.FullName, [StringComparison]::OrdinalIgnoreCase) -or -not $lockedPython.Equals($pythonItem.FullName, [StringComparison]::OrdinalIgnoreCase)) { Write-Error 'A release tool path differs from the approved toolchain lock.'; exit 1 }; $goHash = (Get-FileHash -LiteralPath $goItem.FullName -Algorithm SHA256).Hash.ToLowerInvariant(); $garbleHash = (Get-FileHash -LiteralPath $garbleItem.FullName -Algorithm SHA256).Hash.ToLowerInvariant(); $pythonHash = (Get-FileHash -LiteralPath $pythonItem.FullName -Algorithm SHA256).Hash.ToLowerInvariant(); if ($goHash -ne $lock.go_sha256 -or $garbleHash -ne $lock.garble_sha256 -or $pythonHash -ne $lock.python_sha256) { Write-Error 'Release toolchain executable hash does not match the approved local lock.'; exit 1 }; $goOutput = @(& $goItem.FullName env GOVERSION); $goCode = $LASTEXITCODE; $garbleOutput = @(& $garbleItem.FullName version); $garbleCode = $LASTEXITCODE; $pythonOutput = @(& $pythonItem.FullName -I -S -c 'import platform,sys;print(sys.implementation.name+chr(32)+platform.python_version())'); $pythonCode = $LASTEXITCODE; $observedGo = (($goOutput -join '').Trim()); $observedGarble = ([string]($garbleOutput | Select-Object -First 1)).Trim(); $observedPython = (($pythonOutput -join '').Trim()); if ($goCode -ne 0 -or $observedGo -ne $env:REQUIRED_GO_VERSION) { Write-Error ('Pinned Go version mismatch: ' + $observedGo); exit 1 }; if ($garbleCode -ne 0 -or $observedGarble -ne $env:REQUIRED_GARBLE_VERSION) { Write-Error ('Pinned Garble version mismatch: ' + $observedGarble); exit 1 }; if ($pythonCode -ne 0 -or $observedPython -ne [string]$lock.python_identity -or $observedPython -notmatch '^cpython 3\.[0-9]+\.[0-9]+$') { Write-Error ('Pinned Python identity mismatch: ' + $observedPython); exit 1 }"
exit /b %ERRORLEVEL%

:PRUNE_RUNTIME_ARCHIVE
"%POWERSHELL_EXE%" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%HARDENING_HELPER%" -Action PruneArchive -BuildDirectory "%BUILD_ROOT%" -ArchiveDirectory "%RUNTIME_ARCHIVE_DIR%" -OutputDirectory "%OUTPUT_DIR%" -StageDirectory "%STAGE_DIR%" -PreviousOutput "%PREVIOUS_OUTPUT%" -ArchiveMaxEntries %ARCHIVE_MAX_ENTRIES% -ArchiveMaxBytes %ARCHIVE_MAX_BYTES%
exit /b %ERRORLEVEL%

:CLEAN_BUILD_SECRET
"%POWERSHELL_EXE%" -NoProfile -NonInteractive -Command "$ErrorActionPreference = 'Stop'; $platform = [IO.Path]::GetFullPath($env:BOT_PLATFORM).TrimEnd('\'); $expected = [IO.Path]::GetFullPath((Join-Path $platform 'bot-runtime\buildsecret\secret_generated.go')); $target = [IO.Path]::GetFullPath($env:BUILD_SECRET_SOURCE); if (-not $target.Equals($expected, [StringComparison]::OrdinalIgnoreCase)) { Write-Error 'Refusing to clean an unexpected build-secret path.'; exit 1 }; if (-not (Test-Path -LiteralPath $target)) { exit 0 }; $item = Get-Item -LiteralPath $target -Force; if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) { Write-Error 'Build secret source must be a regular non-reparse file.'; exit 1 }; Remove-Item -LiteralPath $target -Force -ErrorAction Stop; if (Test-Path -LiteralPath $target) { Write-Error 'Build secret source remained after cleanup.'; exit 1 }; Write-Host '[CLEAN] Removed transient build-secret source.'"
exit /b %ERRORLEVEL%

:CLEAN_GO_WORK
"%POWERSHELL_EXE%" -NoProfile -NonInteractive -Command "$ErrorActionPreference = 'Stop'; $build = [IO.Path]::GetFullPath($env:BUILD_ROOT).TrimEnd('\'); $expected = [IO.Path]::GetFullPath((Join-Path $build '.loginprobe-go-work')); $target = [IO.Path]::GetFullPath($env:GO_WORK_DIR); if (-not $target.Equals($expected, [StringComparison]::OrdinalIgnoreCase)) { Write-Error 'Refusing to clean an unexpected Go work path.'; exit 1 }; if (-not (Test-Path -LiteralPath $target)) { exit 0 }; for ($attempt = 1; $attempt -le 5; $attempt++) { try { Remove-Item -LiteralPath $target -Recurse -Force -ErrorAction Stop; break } catch { if ($attempt -eq 5) { Write-Warning ('Could not remove local Go work directory: ' + $_.Exception.Message); exit 0 }; Start-Sleep -Milliseconds 250 } }; if (-not (Test-Path -LiteralPath $target)) { Write-Host '[CLEAN] Removed local Go/Garble temporary workspace.' }"
exit /b %ERRORLEVEL%

:RELEASE_BUILD_LOCK
"%POWERSHELL_EXE%" -NoProfile -NonInteractive -Command "$ErrorActionPreference = 'Stop'; $build = [IO.Path]::GetFullPath($env:BUILD_DIR).TrimEnd('\'); $expected = [IO.Path]::GetFullPath((Join-Path $build $env:BUILD_LOCK_BASENAME)); $target = [IO.Path]::GetFullPath($env:BUILD_LOCK_DIR); if (-not $target.Equals($expected, [StringComparison]::OrdinalIgnoreCase)) { Write-Error 'Refusing to release an unexpected build lock.'; exit 1 }; if (-not (Test-Path -LiteralPath $target)) { exit 0 }; $item = Get-Item -LiteralPath $target -Force; if (-not $item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) { Write-Error 'Build lock must be a regular non-reparse directory.'; exit 1 }; if (@(Get-ChildItem -LiteralPath $target -Force).Count -ne 0) { Write-Error 'Refusing to remove a non-empty build lock directory.'; exit 1 }; Remove-Item -LiteralPath $target -Force -ErrorAction Stop; if (Test-Path -LiteralPath $target) { Write-Error 'Build lock remained after release.'; exit 1 }"
exit /b %ERRORLEVEL%
