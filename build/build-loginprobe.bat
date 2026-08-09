@echo off
setlocal EnableExtensions DisableDelayedExpansion
chcp 65001 >nul

set "BUILD_DIR=%~dp0"
set "SOURCE_ROOT=%BUILD_DIR%.."
set "BOT_PLATFORM=%SOURCE_ROOT%\bot-platform"
set "OUTPUT_DIR=%BUILD_DIR%bot-platform"
set "STAGE_DIR=%BUILD_DIR%.loginprobe-stage"
set "LOCAL_ENV=%OUTPUT_DIR%\loginprobe.env"
set "ENV_TEMPLATE=%BUILD_DIR%loginprobe.env.example"
set "LOCAL_SCHEDULE=%OUTPUT_DIR%\activity-schedule.json"
set "SCHEDULE_TEMPLATE=%BUILD_DIR%activity-schedule.json.example"
set "SUPERVISOR_TEMPLATE=%BUILD_DIR%loginprobe-supervisor.ps1"
set "FLEET_LAUNCHER_TEMPLATE=%BUILD_DIR%start-loginprobe-fleet.bat"
set "SOAK_LAUNCHER_TEMPLATE=%BUILD_DIR%start-loginprobe-soak.bat"
set "SOAK_RUNBOOK_TEMPLATE=%BUILD_DIR%SOAK-TEST.md"
set "ACCOUNT_INPUT=%BOT_PLATFORM%\data_account\data.txt"
set "MAPDATA_SOURCE=%BUILD_DIR%bot-platform\mapdata.db"
set "SERVER_ROOT=%SOURCE_ROOT%\..\Sever"
set "SERVER_PACKAGE=%OUTPUT_DIR%\Sever"
set "MAPDATA_IN_PLACE="

rem Thu muc GameServer chua setting item, dung de sinh bang dieu kien mac do.
rem Dat BOT_GAMESERVER_DIR de tro sang cho khac.
if defined BOT_GAMESERVER_DIR (
    set "GAMESERVER_SETTING=%BOT_GAMESERVER_DIR%"
) else (
    set "GAMESERVER_SETTING=%SOURCE_ROOT%\..\Sever\Gameserver"
)

if defined BOT_MAPDATA_SOURCE (
    set "MAPDATA_SOURCE=%BOT_MAPDATA_SOURCE%"
) else if not exist "%MAPDATA_SOURCE%" if exist "%BOT_PLATFORM%\mapdata.db" (
    set "MAPDATA_SOURCE=%BOT_PLATFORM%\mapdata.db"
)
for %%I in ("%MAPDATA_SOURCE%") do set "MAPDATA_SOURCE=%%~fI"
for %%I in ("%OUTPUT_DIR%\mapdata.db") do set "OUTPUT_MAPDATA=%%~fI"
if /I "%MAPDATA_SOURCE%"=="%OUTPUT_MAPDATA%" set "MAPDATA_IN_PLACE=1"

if defined BOT_MAPDATA_SOURCE if not exist "%MAPDATA_SOURCE%" (
    echo [ERROR] BOT_MAPDATA_SOURCE was not found: "%MAPDATA_SOURCE%"
    exit /b 1
)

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
if not exist "%SUPERVISOR_TEMPLATE%" (
    echo [ERROR] Fleet supervisor was not found: "%SUPERVISOR_TEMPLATE%"
    exit /b 1
)
if not exist "%FLEET_LAUNCHER_TEMPLATE%" (
    echo [ERROR] Fleet launcher was not found: "%FLEET_LAUNCHER_TEMPLATE%"
    exit /b 1
)
if not exist "%SOAK_LAUNCHER_TEMPLATE%" (
    echo [ERROR] Soak launcher was not found: "%SOAK_LAUNCHER_TEMPLATE%"
    exit /b 1
)
if not exist "%SOAK_RUNBOOK_TEMPLATE%" (
    echo [ERROR] Soak runbook was not found: "%SOAK_RUNBOOK_TEMPLATE%"
    exit /b 1
)
powershell -NoProfile -Command "$tokens = $null; $errors = $null; [void][Management.Automation.Language.Parser]::ParseFile('%SUPERVISOR_TEMPLATE%', [ref]$tokens, [ref]$errors); if ($errors.Count -gt 0) { $errors | ForEach-Object { Write-Error ('Fleet supervisor syntax error at line ' + $_.Extent.StartLineNumber + ': ' + $_.Message) }; exit 1 }"
if errorlevel 1 exit /b 1
where go >nul 2>&1
if errorlevel 1 (
    echo [ERROR] Go was not found in PATH.
    exit /b 1
)

if not exist "%OUTPUT_DIR%" mkdir "%OUTPUT_DIR%"
if errorlevel 1 exit /b 1

if not exist "%LOCAL_ENV%" (
    copy /Y "%ENV_TEMPLATE%" "%LOCAL_ENV%" >nul
    if errorlevel 1 exit /b 1
    echo [NOTICE] Created "%LOCAL_ENV%". Set the DB connection before running loginprobe.exe.
)
if not exist "%LOCAL_SCHEDULE%" (
    copy /Y "%SCHEDULE_TEMPLATE%" "%LOCAL_SCHEDULE%" >nul
    if errorlevel 1 exit /b 1
    echo [NOTICE] Created "%LOCAL_SCHEDULE%". All sample activities remain disabled.
)

rem Giữ nguyên giá trị và bí mật riêng của máy triển khai, đồng thời bổ sung
rem cả khóa đang bật lẫn khóa tùy chọn được comment trong mẫu cấu hình mới.
powershell -NoProfile -Command "$local = '%LOCAL_ENV%'; $template = '%ENV_TEMPLATE%'; $keys = New-Object 'System.Collections.Generic.HashSet[string]' ([StringComparer]::OrdinalIgnoreCase); foreach ($raw in Get-Content -LiteralPath $local -Encoding UTF8) { $line = $raw.Trim(); if (-not $line) { continue }; $candidate = $line; if ($candidate.StartsWith('#')) { $candidate = $candidate.Substring(1).Trim() }; if ($candidate -notmatch '^BOT_[A-Z0-9_]+\s*=') { continue }; [void]$keys.Add(($candidate -split '=', 2)[0].Trim()) }; $missing = New-Object 'System.Collections.Generic.List[string]'; $pending = New-Object 'System.Collections.Generic.List[string]'; foreach ($raw in Get-Content -LiteralPath $template -Encoding UTF8) { $line = $raw.Trim(); $candidate = $line; if ($candidate.StartsWith('#')) { $candidate = $candidate.Substring(1).Trim() }; if ($candidate -match '^BOT_[A-Z0-9_]+\s*=') { $key = ($candidate -split '=', 2)[0].Trim(); if ($keys.Add($key)) { foreach ($comment in $pending) { [void]$missing.Add($comment) }; [void]$missing.Add($raw) }; $pending.Clear(); continue }; if (-not $line -or $line.StartsWith('#')) { [void]$pending.Add($raw) } else { $pending.Clear() } }; if ($missing.Count -gt 0) { $utf8 = New-Object Text.UTF8Encoding($false); [IO.File]::AppendAllText($local, [Environment]::NewLine + '# --- Tự động bổ sung từ mẫu cấu hình hiện tại ---' + [Environment]::NewLine + ($missing -join [Environment]::NewLine) + [Environment]::NewLine, $utf8); Write-Host ('[NOTICE] Đã bổ sung các khóa ENV còn thiếu: ' + $missing.Count) }"
if errorlevel 1 exit /b 1

powershell -NoProfile -Command "$root = [IO.Path]::GetFullPath('%SERVER_ROOT%'); $files = @('Gameserver\setting\lifeskill\recipe.txt','Gameserver\setting\lifeskill\skills_compose.txt','Gameserver\setting\shop\buysell.txt','Gameserver\setting\shop\goods.txt','Gameserver\setting\item\001\other\stuffitem.txt','Gameserver\script\preload\preload_gs.lua','Gameserver\script\botai\bot_item_grant.lua','Gameserver\script\botai\bot_operations.lua','Gameserver\script\event\minievent\newplayergift.lua','Gameserver\script\item\function\repairequip.lua','Gameserver\script\iDoctor\BuaCuongHoa\RutCuongHoa.lua','Gameserver\script\item\class\admincard.lua','Gameserver\script\kin\kindef.lua','Gameserver\script\kin\kinnpc.lua','Gameserver\script\kin\kinlogic_gs.lua','Gamecenter\script\kin\kindef.lua','Gamecenter\script\kin\kinlogic_gc.lua','Gamecenter\script\tong\tongdef.lua'); $missing = @($files | Where-Object { -not (Test-Path -LiteralPath (Join-Path $root $_) -PathType Leaf) }); if ($missing) { Write-Error ('Missing server runtime file(s): ' + ($missing -join ', ')); exit 1 }"
if errorlevel 1 exit /b 1

powershell -NoProfile -Command "$allowed = @('BOT_DB_HOST','BOT_DB_PORT','BOT_DB_USER','BOT_DB_PASSWORD','BOT_DB_NAME','BOT_BISHOP_PORT','BOT_HANDSHAKE_ONLY','BOT_GAME_PROTOCOL_VERSION','BOT_NATIVE_PLACE','BOT_GAMESERVER_DIR','BOT_LICENSE_DIR','BOT_LICENSE_CHECK_SECONDS','BOT_LOGIN_MAX_CONCURRENT','BOT_LOGIN_START_INTERVAL_MS','BOT_GAME_ENTER_TIMEOUT_SECONDS','BOT_GS_MAX_HANDOFFS','BOT_GS_HANDOFF_TIMEOUT_SECONDS','BOT_GS_HANDOFF_MAX_CONCURRENT','BOT_GS_HANDOFF_START_INTERVAL_MS','BOT_GS_PROTOCOL_ANOMALY_THRESHOLD','BOT_GS_PROTOCOL_ANOMALY_WINDOW_SECONDS','BOT_NETWORK_SUMMARY_SECONDS','BOT_RECONNECT_MIN_SECONDS','BOT_RECONNECT_MAX_SECONDS','BOT_RECONNECT_STABLE_SECONDS','BOT_SHARD_COUNT','BOT_SHARD_INDEX','BOT_SHARD_AFFINITY','BOT_ADMIN_BASE_PORT','BOT_FLEET_SHARD_COUNT','BOT_FLEET_START_INTERVAL_SECONDS','BOT_FLEET_SHARD0_SETTLE_SECONDS','BOT_FLEET_MONITOR_SECONDS','BOT_FLEET_STATUS_SECONDS','BOT_FLEET_RESTART_MIN_SECONDS','BOT_FLEET_RESTART_MAX_SECONDS','BOT_FLEET_RESTART_STABLE_SECONDS','BOT_FLEET_RESTART_WINDOW_SECONDS','BOT_FLEET_RESTART_MAX_PER_WINDOW','BOT_FLEET_PRESSURE_RETRY_SECONDS','BOT_FLEET_PRESSURE_CLEAR_SECONDS','BOT_FLEET_MEMORY_RESERVE_MB','BOT_FLEET_START_CPU_MAX_PERCENT','BOT_FLEET_PROCESS_MEMORY_WARN_MB','BOT_FLEET_TOTAL_MEMORY_WARN_MB','BOT_FLEET_ALLOW_UNBOUNDED','BOT_FLEET_METRICS_ENABLED','BOT_FLEET_LOG_MAX_FILE_MB','BOT_FLEET_LOG_MAX_TOTAL_MB','BOT_FLEET_METRICS_MAX_FILE_MB','BOT_FLEET_METRICS_MAX_TOTAL_MB','BOT_FLEET_STDERR_MAX_FILE_MB','BOT_FLEET_STDERR_MAX_TOTAL_MB','BOT_SOAK_ENABLED','BOT_SOAK_RUN_ID','BOT_SOAK_RUN_ROOT','BOT_SOAK_OBSERVED_PROCESSES','BOT_GOMAXPROCS','BOT_GOMEMLIMIT_MB','BOT_P7_CLOCK_ENABLED','BOT_P7_SCHEDULE_FILE','BOT_P7_SCHEDULE_TIMEZONE','BOT_P7_SCHEDULE_CONFIG_REVISION','BOT_P7_ACCEPT_UNSCHEDULED_ROLE_EVIDENCE','BOT_P7_CLOCK_REFRESH_SECONDS','BOT_P7_CLOCK_STALE_SECONDS','BOT_P7_CLOCK_DISCONTINUITY_SECONDS','BOT_P7_WORLD_BOSS_ENABLED','BOT_P7_TONG_KIM_ENABLED','BOT_P7_QIN_ENABLED','BOT_P7_BHD_ENABLED','BOT_P7_TERRITORY_ENABLED','BOT_P7_SIEGE_ENABLED','BOT_MAPDATA_PATH','BOT_MAP_CACHE','BOT_FOLLOW_DISTANCE','BOT_FOLLOW_SPACING','BOT_FOLLOW_REPATH','BOT_FOLLOW_RECHECK_SECONDS','BOT_FOLLOW_RECALL_DISTANCE','BOT_FOLLOW_RECALL_MIN_GAP','BOT_TELEPORT_COOLDOWN_SECONDS','BOT_TELEPORT_RETRY_COOLDOWN_SECONDS','BOT_VERBOSE_LOG','BOT_LOG_DIR','BOT_LOG_MAX_FILE_MB','BOT_LOG_MAX_TOTAL_MB','BOT_LOG_QUEUE_LINES','BOT_LOG_CONSOLE','BOT_LOG_TASK','BOT_LOG_PACKET','BOT_LOG_COMBAT','BOT_LOG_ORG','BOT_LOG_ITEM','BOT_LOG_MOVEMENT','BOT_LOG_TASK_TRANSITIONS','BOT_LOG_SAMPLE_SIZE','BOT_LOG_SAMPLE_STATES','BOT_CAPTURE_PHASE6','BOT_CAPTURE_SLOTS','BOT_CAPTURE_MAX_MB','BOT_CAPTURE_MAX_TOTAL_MB','BOT_CAPTURE_STATES','BOT_CAPTURE_DIR','BOT_TEAM_WHITELIST','BOT_GRANT_COUNT','BOT_MAX_NEW_REGIONS_PER_MINUTE','BOT_IDLE_MIN_SECONDS','BOT_IDLE_MAX_SECONDS','BOT_SPREAD_SPACING','BOT_HANGOUT_SPACING','BOT_ITEM_ACTIONS_PER_SECOND','BOT_ITEM_ACTION_BURST','BOT_ORG_FRIEND_PACKETS_PER_SECOND','BOT_ORG_FRIEND_PACKET_BURST','BOT_PACKETS_PER_SECOND','BOT_PACKET_BURST','BOT_GS_PACKETS_PER_SECOND','BOT_GS_PACKET_BURST','BOT_LOGIN_SNAPSHOT_SETTLE_SECONDS','BOT_COMBAT_SHADOW','BOT_COMBAT_CAST','BOT_COMBAT_BUFF','BOT_COMBAT_ALLOCATE','BOT_SKILL_RESET_STARTS_PER_SECOND','BOT_SKILL_RESET_START_BURST','BOT_COMBAT_BOOK','BOT_COMBAT_FORMATION','BOT_COMBAT_VIEWEQUIP','BOT_COMBAT_CANDIDATE_CAP','BOT_COMBAT_PROPOSAL_TTL_MS','BOT_COMBAT_REVIVE_SETTLE_MS','BOT_COMBAT_CAST_TIMEOUT_MS','BOT_COMBAT_CAST_QUARANTINE_MS','BOT_COMBAT_CAST_FLOOR_MS','BOT_COMBAT_CANARY_PARTY_MAX','BOT_COMBAT_AURA_DAMAGE_QUOTA','BOT_COMBAT_MAX_CONCURRENT_ENGAGED','BOT_COMBAT_BUDGET_PER_SECOND','BOT_MOVEMENT_BUDGET_PER_SECOND','BOT_DIALOG_BUDGET_PER_SECOND','BOT_ITEM_BUDGET_PER_SECOND','BOT_SNAPSHOT_BUDGET_PER_SECOND','BOT_GOVERNOR_BURST'); $unsupported = @(); $lineNumber = 0; foreach ($raw in Get-Content -LiteralPath '%LOCAL_ENV%' -Encoding UTF8) { $lineNumber++; $line = $raw.Trim(); if (-not $line -or $line.StartsWith('#')) { continue }; $key = ($line -split '=', 2)[0].Trim(); if ($allowed -notcontains $key) { $unsupported += $lineNumber } }; if ($unsupported.Count -gt 0) { Write-Error ('ENV contains unsupported entries at line(s): ' + ($unsupported -join ', ') + '. Values are suppressed.'); exit 1 }"
if errorlevel 1 exit /b 1

powershell -NoProfile -Command "$stage = [IO.Path]::GetFullPath('%STAGE_DIR%'); $build = [IO.Path]::GetFullPath('%BUILD_DIR%'); if (-not $stage.StartsWith($build, [StringComparison]::OrdinalIgnoreCase)) { Write-Error 'Unsafe staging path.'; exit 1 }; if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction Stop }"
if errorlevel 1 exit /b 1
mkdir "%STAGE_DIR%"
if errorlevel 1 exit /b 1

pushd "%BOT_PLATFORM%" || exit /b 1

echo [SCHEDULE] Validating deployment-specific activity calendar...
go run ./tools/schedulecheck -file "%LOCAL_SCHEDULE%"
if errorlevel 1 goto :FAILED

echo [PACK] Encrypting and embedding account catalog for this Windows machine...
go run ./tools/accountpack -input data_account/data.txt -output bot-runtime/accountvault/embedded_data_generated.go
if errorlevel 1 goto :FAILED

echo [protocolgen] sinh lai bang kich thuoc protocol tu old_src
rem Cong cu chay luc build: doc header trong old_src va xuat ra file .go.
rem Khong file header nao duoc dong goi vao binary hay dua len server.
go run ./tools/protocolgen -old-src ../old_src -out bot-runtime/gsprotocol/sizes_generated.go
if errorlevel 1 goto :FAILED

echo [fightplangen] validate and freeze canonical Phase 6 combat data
go run ./tools/fightplangen -data ../docs/phase6/data -out bot-runtime/gsfightplan/data_generated.go
if errorlevel 1 goto :FAILED

rem Bang dieu kien mac trang bi, doc tu setting cua GameServer dang chay.
rem Chi sinh lai khi may build co san thu muc setting; may khong co thi dung
rem bang da commit truoc do.
if exist "%GAMESERVER_SETTING%\setting\item\001\equip" (
    echo [equipgen] sinh lai bang dieu kien mac trang bi tu setting GameServer
    go run ./tools/equipgen -gs "%GAMESERVER_SETTING%" -output bot-runtime/gsequip/table_generated.go
    if errorlevel 1 goto :FAILED
) else (
    echo [NOTICE] Khong thay setting GameServer tai "%GAMESERVER_SETTING%"; dung bang trang bi da commit.
)

if exist "%MAPDATA_SOURCE%" (
    echo [MAPDATA] Validating native terrain database...
    powershell -NoProfile -Command "$path = [IO.Path]::GetFullPath('%MAPDATA_SOURCE%'); $share = [IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete; $stream = [IO.File]::Open($path, [IO.FileMode]::Open, [IO.FileAccess]::Read, $share); try { $header = New-Object byte[] 16; if ($stream.Read($header, 0, $header.Length) -lt 16 -or [Text.Encoding]::ASCII.GetString($header, 0, 15) -ne 'SQLite format 3') { Write-Error ('Invalid mapdata SQLite file: ' + $path); exit 1 }; if ('%MAPDATA_IN_PLACE%' -ne '1') { $stream.Position = 0; $destination = [IO.File]::Open('%STAGE_DIR%\mapdata.db', [IO.FileMode]::Create, [IO.FileAccess]::Write, [IO.FileShare]::None); try { $stream.CopyTo($destination) } finally { $destination.Dispose() } } } finally { $stream.Dispose() }"
    if errorlevel 1 goto :FAILED
    if defined MAPDATA_IN_PLACE echo [MAPDATA] Preserving live deployment database in place.
) else (
    echo [NOTICE] mapdata.db was not found. Team follow falls back to straight-line movement with no obstacle avoidance.
    echo [NOTICE] Expected source: "%MAPDATA_SOURCE%"
    echo [NOTICE] Build it with: go run ./tools/mapdb -assets ..\build\map-assets-extracted -out ..\build\bot-platform\mapdata.db
)

set "CGO_ENABLED=0"
powershell -NoProfile -Command "$source = Get-Content -LiteralPath 'bot-runtime\licenseguard\trusted_key_generated.go' -Raw; $matches = [regex]::Matches($source, '0x([0-9a-fA-F]{2})'); if ($matches.Count -ne 32) { Write-Error 'Trusted issuer public key is not installed. Open issuer-ui, install the runtime key, then rebuild.'; exit 1 }; $nonZero = @($matches | Where-Object { [Convert]::ToByte($_.Groups[1].Value, 16) -ne 0 }); if ($nonZero.Count -eq 0) { Write-Error 'Trusted issuer public key is all zero.'; exit 1 }"
if errorlevel 1 goto :FAILED
echo [BUILD] Stripped static Windows executable...
go build -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "%STAGE_DIR%\loginprobe.exe" ./tools/loginprobe
if errorlevel 1 goto :FAILED

copy /Y "%LOCAL_ENV%" "%STAGE_DIR%\loginprobe.env" >nul
if errorlevel 1 goto :FAILED
copy /Y "%LOCAL_SCHEDULE%" "%STAGE_DIR%\activity-schedule.json" >nul
if errorlevel 1 goto :FAILED
copy /Y "%SUPERVISOR_TEMPLATE%" "%STAGE_DIR%\loginprobe-supervisor.ps1" >nul
if errorlevel 1 goto :FAILED
copy /Y "%FLEET_LAUNCHER_TEMPLATE%" "%STAGE_DIR%\start-loginprobe-fleet.bat" >nul
if errorlevel 1 goto :FAILED
copy /Y "%SOAK_LAUNCHER_TEMPLATE%" "%STAGE_DIR%\start-loginprobe-soak.bat" >nul
if errorlevel 1 goto :FAILED
copy /Y "%SOAK_RUNBOOK_TEMPLATE%" "%STAGE_DIR%\SOAK-TEST.md" >nul
if errorlevel 1 goto :FAILED

powershell -NoProfile -Command "$files = Get-ChildItem -LiteralPath '%STAGE_DIR%' -File; $names = @($files.Name | Sort-Object); $expected = @('activity-schedule.json','loginprobe-supervisor.ps1','loginprobe.env','loginprobe.exe','SOAK-TEST.md','start-loginprobe-fleet.bat','start-loginprobe-soak.bat'); if (Test-Path -LiteralPath '%STAGE_DIR%\mapdata.db') { $expected += 'mapdata.db' }; $expected = @($expected | Sort-Object); if (Compare-Object $names $expected) { Write-Error ('Unexpected build artifact(s): ' + ($names -join ', ') + '.'); exit 1 }; $forbiddenExtensions = @('.pdb','.lib','.dll','.txt','.go'); $forbidden = $files | Where-Object { $forbiddenExtensions -contains $_.Extension.ToLowerInvariant() }; if ($forbidden) { $forbidden | ForEach-Object { Write-Error ('Forbidden artifact: ' + $_.FullName) }; exit 1 }"
if errorlevel 1 goto :FAILED

set "BUILD_ID="
for /f "usebackq delims=" %%I in (`go tool buildid "%STAGE_DIR%\loginprobe.exe"`) do set "BUILD_ID=%%I"
if defined BUILD_ID (
    echo [ERROR] Executable still has a Go build ID.
    goto :FAILED
)

powershell -NoProfile -Command "$latin1 = [Text.Encoding]::GetEncoding(28591); $binary = $latin1.GetString([IO.File]::ReadAllBytes('%STAGE_DIR%\loginprobe.exe')); $hits = 0; Get-Content -LiteralPath '%ACCOUNT_INPUT%' -Encoding UTF8 | ForEach-Object { $line = $_.Trim(); if (-not $line.StartsWith('|')) { return }; $fields = @($line.Trim('|').Split('|') | ForEach-Object { $_.Trim() }); if ($fields.Count -lt 12 -or $fields[9] -eq 'Username') { return }; foreach ($index in 9..11) { $value = $fields[$index]; if ($value) { $needle = $latin1.GetString([Text.Encoding]::UTF8.GetBytes($value)); if ($binary.Contains($needle)) { $hits++ } } } }; if ($hits -gt 0) { Write-Error ('Plaintext account catalog data detected in EXE (' + $hits + ' hit(s)); values are suppressed.'); exit 1 }"
if errorlevel 1 goto :FAILED

popd
if not exist "%OUTPUT_DIR%" mkdir "%OUTPUT_DIR%"
if errorlevel 1 exit /b 1
copy /Y "%STAGE_DIR%\loginprobe.exe" "%OUTPUT_DIR%\loginprobe.exe" >nul
if errorlevel 1 exit /b 1
copy /Y "%STAGE_DIR%\loginprobe.env" "%OUTPUT_DIR%\loginprobe.env" >nul
if errorlevel 1 exit /b 1
copy /Y "%STAGE_DIR%\activity-schedule.json" "%OUTPUT_DIR%\activity-schedule.json" >nul
if errorlevel 1 exit /b 1
copy /Y "%STAGE_DIR%\loginprobe-supervisor.ps1" "%OUTPUT_DIR%\loginprobe-supervisor.ps1" >nul
if errorlevel 1 exit /b 1
copy /Y "%STAGE_DIR%\start-loginprobe-fleet.bat" "%OUTPUT_DIR%\start-loginprobe-fleet.bat" >nul
if errorlevel 1 exit /b 1
copy /Y "%STAGE_DIR%\start-loginprobe-soak.bat" "%OUTPUT_DIR%\start-loginprobe-soak.bat" >nul
if errorlevel 1 exit /b 1
copy /Y "%STAGE_DIR%\SOAK-TEST.md" "%OUTPUT_DIR%\SOAK-TEST.md" >nul
if errorlevel 1 exit /b 1
if exist "%STAGE_DIR%\mapdata.db" (
    copy /Y "%STAGE_DIR%\mapdata.db" "%OUTPUT_DIR%\mapdata.db" >nul
    if errorlevel 1 exit /b 1
) else if defined MAPDATA_IN_PLACE (
    rem The source is the live deployment file itself. It was validated above;
    rem do not overwrite or delete it while a running process may hold it open.
) else if exist "%OUTPUT_DIR%\mapdata.db" (
    del /F /Q "%OUTPUT_DIR%\mapdata.db" >nul
    if exist "%OUTPUT_DIR%\mapdata.db" (
        echo [ERROR] Could not remove stale mapdata.db from deployment output.
        exit /b 1
    )
)
powershell -NoProfile -Command "$output = [IO.Path]::GetFullPath('%OUTPUT_DIR%'); $package = [IO.Path]::GetFullPath('%SERVER_PACKAGE%'); if (-not $package.StartsWith(($output.TrimEnd('\') + '\'), [StringComparison]::OrdinalIgnoreCase)) { Write-Error 'Unsafe server package path.'; exit 1 }; if (Test-Path -LiteralPath $package) { Remove-Item -LiteralPath $package -Recurse -Force -ErrorAction Stop }; $source = [IO.Path]::GetFullPath('%SERVER_ROOT%'); $files = @('Gameserver\setting\lifeskill\recipe.txt','Gameserver\setting\lifeskill\skills_compose.txt','Gameserver\setting\shop\buysell.txt','Gameserver\setting\shop\goods.txt','Gameserver\setting\item\001\other\stuffitem.txt','Gameserver\script\preload\preload_gs.lua','Gameserver\script\botai\bot_item_grant.lua','Gameserver\script\botai\bot_operations.lua','Gameserver\script\event\minievent\newplayergift.lua','Gameserver\script\item\function\repairequip.lua','Gameserver\script\iDoctor\BuaCuongHoa\RutCuongHoa.lua','Gameserver\script\item\class\admincard.lua','Gameserver\script\kin\kindef.lua','Gameserver\script\kin\kinnpc.lua','Gameserver\script\kin\kinlogic_gs.lua','Gamecenter\script\kin\kindef.lua','Gamecenter\script\kin\kinlogic_gc.lua','Gamecenter\script\tong\tongdef.lua'); foreach ($relative in $files) { $from = Join-Path $source $relative; $targetRelative = $relative -replace '^Gameserver\\setting\\lifeskill\\','Gameserver\bot-data\lifeskill\'; $targetRelative = $targetRelative -replace '^Gameserver\\setting\\shop\\','Gameserver\bot-data\shop\'; $targetRelative = $targetRelative -replace '^Gameserver\\setting\\item\\001\\other\\stuffitem\.txt$','Gameserver\bot-data\item\stuffitem.txt'; $to = Join-Path $package $targetRelative; New-Item -ItemType Directory -Force -Path ([IO.Path]::GetDirectoryName($to)) | Out-Null; Copy-Item -LiteralPath $from -Destination $to -Force }"
if errorlevel 1 exit /b 1
powershell -NoProfile -Command "$stage = [IO.Path]::GetFullPath('%STAGE_DIR%'); $build = [IO.Path]::GetFullPath('%BUILD_DIR%'); if (-not $stage.StartsWith($build, [StringComparison]::OrdinalIgnoreCase)) { Write-Error 'Unsafe staging path.'; exit 1 }; for ($attempt = 1; $attempt -le 5; $attempt++) { try { if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction Stop }; exit 0 } catch { if ($attempt -eq 5) { throw }; Start-Sleep -Milliseconds 200 } }"
if errorlevel 1 exit /b 1

if exist "%OUTPUT_DIR%\loginprobe.queue-state.json" (
    del /F /Q "%OUTPUT_DIR%\loginprobe.queue-state.json" >nul
    if exist "%OUTPUT_DIR%\loginprobe.queue-state.json" (
        echo [ERROR] Could not remove legacy plaintext queue state.
        exit /b 1
    )
)

powershell -NoProfile -Command "$output = [IO.Path]::GetFullPath('%OUTPUT_DIR%'); $allowed = @('loginprobe.env','loginprobe.exe','loginprobe.credentials','loginprobe.queue-state.bin','loginprobe.desired-active.bin','mapdata.db','activity-schedule.json','loginprobe-supervisor.ps1','start-loginprobe-fleet.bat','start-loginprobe-soak.bat','SOAK-TEST.md','license.lic','license.install','license.state','activation-request.ktact'); $statePattern = '^loginprobe\.(?:credentials|queue-state\.bin|desired-active\.bin)\.shard-\d{2}-of-\d{2}$'; $files = @(Get-ChildItem -LiteralPath $output -Force -File); $names = @($files.Name); $unexpected = @($files | Where-Object { $allowed -notcontains $_.Name -and $_.Name -notmatch $statePattern }); if ($unexpected) { $unexpected | ForEach-Object { Write-Error ('Unexpected deployment file: ' + $_.Name) }; exit 1 }; $missing = @('activity-schedule.json','loginprobe-supervisor.ps1','loginprobe.env','loginprobe.exe','start-loginprobe-fleet.bat','start-loginprobe-soak.bat','SOAK-TEST.md') | Where-Object { $names -notcontains $_ }; if ($missing) { Write-Error ('Missing required deployment file(s): ' + ($missing -join ', ')); exit 1 }; $allowedDirectories = @('Sever','logs','captures','soak-runs'); $unexpectedDirectories = @(Get-ChildItem -LiteralPath $output -Force -Directory | Where-Object { $allowedDirectories -notcontains $_.Name }); if ($unexpectedDirectories) { $unexpectedDirectories | ForEach-Object { Write-Error ('Unexpected deployment directory: ' + $_.Name) }; exit 1 }; $expectedScripts = @('Sever\Gameserver\bot-data\lifeskill\recipe.txt','Sever\Gameserver\bot-data\lifeskill\skills_compose.txt','Sever\Gameserver\bot-data\shop\buysell.txt','Sever\Gameserver\bot-data\shop\goods.txt','Sever\Gameserver\bot-data\item\stuffitem.txt','Sever\Gameserver\script\preload\preload_gs.lua','Sever\Gameserver\script\botai\bot_item_grant.lua','Sever\Gameserver\script\botai\bot_operations.lua','Sever\Gameserver\script\event\minievent\newplayergift.lua','Sever\Gameserver\script\item\function\repairequip.lua','Sever\Gameserver\script\iDoctor\BuaCuongHoa\RutCuongHoa.lua','Sever\Gameserver\script\item\class\admincard.lua','Sever\Gameserver\script\kin\kindef.lua','Sever\Gameserver\script\kin\kinnpc.lua','Sever\Gameserver\script\kin\kinlogic_gs.lua','Sever\Gamecenter\script\kin\kindef.lua','Sever\Gamecenter\script\kin\kinlogic_gc.lua','Sever\Gamecenter\script\tong\tongdef.lua') | Sort-Object; $actualScripts = @(Get-ChildItem -LiteralPath (Join-Path $output 'Sever') -Recurse -Force -File | ForEach-Object { $_.FullName.Substring($output.Length + 1) } | Sort-Object); if (Compare-Object $actualScripts $expectedScripts) { Write-Error ('Server runtime package does not match the manifest. Actual: ' + ($actualScripts -join ', ') + '.'); exit 1 }; $reparse = @(Get-ChildItem -LiteralPath $output -Recurse -Force | Where-Object { ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0 }); if ($reparse) { $reparse | ForEach-Object { Write-Error ('Deployment package must not contain reparse points: ' + $_.FullName) }; exit 1 }"
if errorlevel 1 exit /b 1

powershell -NoProfile -Command "$statePattern = '^loginprobe\.(?:credentials|queue-state\.bin|desired-active\.bin)(?:\.shard-\d{2}-of-\d{2})?$'; $stateFiles = @(Get-ChildItem -LiteralPath '%OUTPUT_DIR%' -Force -File | Where-Object { $_.Name -match $statePattern }); if ($stateFiles.Count -gt 0) { $latin1 = [Text.Encoding]::GetEncoding(28591); $needles = @(); Get-Content -LiteralPath '%ACCOUNT_INPUT%' -Encoding UTF8 | ForEach-Object { $line = $_.Trim(); if (-not $line.StartsWith('|')) { return }; $fields = @($line.Trim('|').Split('|') | ForEach-Object { $_.Trim() }); if ($fields.Count -lt 12 -or $fields[9] -eq 'Username') { return }; foreach ($index in 9..11) { if ($fields[$index]) { $needles += $latin1.GetString([Text.Encoding]::UTF8.GetBytes($fields[$index])) } } }; $hits = 0; foreach ($stateFile in $stateFiles) { $binary = $latin1.GetString([IO.File]::ReadAllBytes($stateFile.FullName)); foreach ($needle in $needles) { if ($needle -and $binary.Contains($needle)) { $hits++ } } }; if ($hits -gt 0) { Write-Error ('Plaintext account catalog data detected in encrypted runtime state (' + $hits + ' hit(s)); values are suppressed.'); exit 1 } }"
if errorlevel 1 exit /b 1

powershell -NoProfile -Command "$artifact = Get-ChildItem -LiteralPath '%OUTPUT_DIR%' -Force -File | Sort-Object Name; Write-Output '[ARTIFACTS]'; $artifact | ForEach-Object { Write-Output ('ARTIFACT name={0} bytes={1}' -f $_.Name, $_.Length) }; foreach ($name in @('loginprobe.exe','mapdata.db')) { $path = Join-Path '%OUTPUT_DIR%' $name; if (Test-Path -LiteralPath $path) { $hash = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant(); Write-Output ('SHA256 ' + $name + '=' + $hash) } }"
if errorlevel 1 exit /b 1
echo [OK] Refreshed loginprobe runtime artifacts; encrypted runtime state was preserved.
exit /b 0

:FAILED
set "RESULT=%ERRORLEVEL%"
if "%RESULT%"=="0" set "RESULT=1"
popd
powershell -NoProfile -Command "$stage = [IO.Path]::GetFullPath('%STAGE_DIR%'); $build = [IO.Path]::GetFullPath('%BUILD_DIR%'); if ($stage.StartsWith($build, [StringComparison]::OrdinalIgnoreCase) -and (Test-Path -LiteralPath $stage)) { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue }"
echo [ERROR] Build failed with exit code %RESULT%.
exit /b %RESULT%
