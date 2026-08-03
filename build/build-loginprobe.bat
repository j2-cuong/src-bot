@echo off
setlocal EnableExtensions DisableDelayedExpansion

set "BUILD_DIR=%~dp0"
set "SOURCE_ROOT=%BUILD_DIR%.."
set "BOT_PLATFORM=%SOURCE_ROOT%\bot-platform"
set "OUTPUT_DIR=%BUILD_DIR%bot-platform"
set "STAGE_DIR=%BUILD_DIR%.loginprobe-stage"
set "LOCAL_ENV=%BUILD_DIR%loginprobe.env"
set "ENV_TEMPLATE=%BUILD_DIR%loginprobe.env.example"
set "ACCOUNT_INPUT=%BOT_PLATFORM%\data_account\data.txt"
set "MAPDATA_SOURCE=%BUILD_DIR%bot-platform\mapdata.db"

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
where go >nul 2>&1
if errorlevel 1 (
    echo [ERROR] Go was not found in PATH.
    exit /b 1
)

if not exist "%LOCAL_ENV%" (
    copy /Y "%ENV_TEMPLATE%" "%LOCAL_ENV%" >nul
    if errorlevel 1 exit /b 1
    echo [NOTICE] Created "%LOCAL_ENV%". Set the DB connection before running loginprobe.exe.
)

powershell -NoProfile -Command "$allowed = @('BOT_DB_HOST','BOT_DB_PORT','BOT_DB_USER','BOT_DB_PASSWORD','BOT_DB_NAME','BOT_BISHOP_PORT','BOT_HANDSHAKE_ONLY','BOT_GAME_PROTOCOL_VERSION','BOT_NATIVE_PLACE','BOT_MAPDATA_PATH','BOT_MAP_CACHE','BOT_FOLLOW_DISTANCE','BOT_FOLLOW_SPACING','BOT_FOLLOW_REPATH','BOT_FOLLOW_RECHECK_SECONDS','BOT_FOLLOW_RECALL_DISTANCE','BOT_FOLLOW_RECALL_MIN_GAP','BOT_TELEPORT_COOLDOWN_SECONDS','BOT_TELEPORT_RETRY_COOLDOWN_SECONDS','BOT_VERBOSE_LOG','BOT_TEAM_AUTO_ACCEPT','BOT_TEAM_WHITELIST','BOT_MOVEMENT','BOT_MOUNT','BOT_SPREAD','BOT_SPREAD_SPACING','BOT_FOLLOW_LEADER','BOT_TELEPORT_ITEM','BOT_ITEM_GRANT','BOT_GRANT_COUNT','BOT_MAX_NEW_REGIONS_PER_MINUTE','BOT_IDLE_MIN_SECONDS','BOT_IDLE_MAX_SECONDS','BOT_ONBOARD','BOT_ONBOARD_EXISTING_ROLE','BOT_ONBOARD_HORSE','BOT_ONBOARD_HORSE_NAME','BOT_AUTO_EQUIP'); $unsupported = @(); $lineNumber = 0; foreach ($raw in Get-Content -LiteralPath '%LOCAL_ENV%') { $lineNumber++; $line = $raw.Trim(); if (-not $line -or $line.StartsWith('#')) { continue }; $key = ($line -split '=', 2)[0].Trim(); if ($allowed -notcontains $key) { $unsupported += $lineNumber } }; if ($unsupported.Count -gt 0) { Write-Error ('ENV contains unsupported entries at line(s): ' + ($unsupported -join ', ') + '. Values are suppressed.'); exit 1 }"
if errorlevel 1 exit /b 1

powershell -NoProfile -Command "$stage = [IO.Path]::GetFullPath('%STAGE_DIR%'); $build = [IO.Path]::GetFullPath('%BUILD_DIR%'); if (-not $stage.StartsWith($build, [StringComparison]::OrdinalIgnoreCase)) { Write-Error 'Unsafe staging path.'; exit 1 }; if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction Stop }"
if errorlevel 1 exit /b 1
mkdir "%STAGE_DIR%"
if errorlevel 1 exit /b 1

pushd "%BOT_PLATFORM%" || exit /b 1

echo [PACK] Encrypting and embedding account catalog for this Windows machine...
go run ./tools/accountpack -input data_account/data.txt -output bot-runtime/accountvault/embedded_data_generated.go
if errorlevel 1 goto :FAILED

echo [protocolgen] sinh lai bang kich thuoc protocol tu old_src
rem Cong cu chay luc build: doc header trong old_src va xuat ra file .go.
rem Khong file header nao duoc dong goi vao binary hay dua len server.
go run ./tools/protocolgen -old-src ../old_src -out bot-runtime/gsprotocol/sizes_generated.go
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
    echo [MAPDATA] Staging native terrain database...
    powershell -NoProfile -Command "$path = [IO.Path]::GetFullPath('%MAPDATA_SOURCE%'); $bytes = [IO.File]::ReadAllBytes($path); if ($bytes.Length -lt 16 -or [Text.Encoding]::ASCII.GetString($bytes, 0, 15) -ne 'SQLite format 3') { Write-Error ('Invalid mapdata SQLite file: ' + $path); exit 1 }; Copy-Item -LiteralPath $path -Destination '%STAGE_DIR%\mapdata.db' -Force"
    if errorlevel 1 goto :FAILED
) else (
    echo [NOTICE] mapdata.db was not found. Team follow falls back to straight-line movement with no obstacle avoidance.
    echo [NOTICE] Expected source: "%MAPDATA_SOURCE%"
    echo [NOTICE] Build it with: go run ./tools/mapdb -assets ..uild\map-assets-extracted -out ..uildot-platform\mapdata.db
)

set "CGO_ENABLED=0"
echo [BUILD] Stripped static Windows executable...
go build -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "%STAGE_DIR%\loginprobe.exe" ./tools/loginprobe
if errorlevel 1 goto :FAILED

copy /Y "%LOCAL_ENV%" "%STAGE_DIR%\loginprobe.env" >nul
if errorlevel 1 goto :FAILED

powershell -NoProfile -Command "$files = Get-ChildItem -LiteralPath '%STAGE_DIR%' -File; $names = @($files.Name | Sort-Object); $expected = @('loginprobe.env','loginprobe.exe'); if (Test-Path -LiteralPath '%STAGE_DIR%\mapdata.db') { $expected += 'mapdata.db' }; $expected = @($expected | Sort-Object); if (Compare-Object $names $expected) { Write-Error ('Unexpected build artifact(s): ' + ($names -join ', ')); exit 1 }; $forbiddenExtensions = @('.pdb','.lib','.dll','.json','.txt','.go'); $forbidden = $files | Where-Object { $forbiddenExtensions -contains $_.Extension.ToLowerInvariant() }; if ($forbidden) { $forbidden | ForEach-Object { Write-Error ('Forbidden artifact: ' + $_.FullName) }; exit 1 }"
if errorlevel 1 goto :FAILED

set "BUILD_ID="
for /f "usebackq delims=" %%I in (`go tool buildid "%STAGE_DIR%\loginprobe.exe"`) do set "BUILD_ID=%%I"
if defined BUILD_ID (
    echo [ERROR] Executable still has a Go build ID.
    goto :FAILED
)

powershell -NoProfile -Command "$latin1 = [Text.Encoding]::GetEncoding(28591); $binary = $latin1.GetString([IO.File]::ReadAllBytes('%STAGE_DIR%\loginprobe.exe')); $hits = 0; Get-Content -LiteralPath '%ACCOUNT_INPUT%' -Encoding UTF8 | ForEach-Object { $line = $_.Trim(); if (-not $line.StartsWith('|')) { return }; $fields = @($line.Trim('|').Split('|') | ForEach-Object { $_.Trim() }); if ($fields.Count -lt 9 -or $fields[5] -eq 'Username') { return }; foreach ($index in 5..7) { $value = $fields[$index]; if ($value) { $needle = $latin1.GetString([Text.Encoding]::UTF8.GetBytes($value)); if ($binary.Contains($needle)) { $hits++ } } } }; if ($hits -gt 0) { Write-Error ('Plaintext account catalog data detected in EXE (' + $hits + ' hit(s)); values are suppressed.'); exit 1 }"
if errorlevel 1 goto :FAILED

popd
if not exist "%OUTPUT_DIR%" mkdir "%OUTPUT_DIR%"
if errorlevel 1 exit /b 1
copy /Y "%STAGE_DIR%\loginprobe.exe" "%OUTPUT_DIR%\loginprobe.exe" >nul
if errorlevel 1 exit /b 1
copy /Y "%STAGE_DIR%\loginprobe.env" "%OUTPUT_DIR%\loginprobe.env" >nul
if errorlevel 1 exit /b 1
if exist "%STAGE_DIR%\mapdata.db" (
    copy /Y "%STAGE_DIR%\mapdata.db" "%OUTPUT_DIR%\mapdata.db" >nul
    if errorlevel 1 exit /b 1
) else if exist "%OUTPUT_DIR%\mapdata.db" (
    del /F /Q "%OUTPUT_DIR%\mapdata.db" >nul
    if exist "%OUTPUT_DIR%\mapdata.db" (
        echo [ERROR] Could not remove stale mapdata.db from deployment output.
        exit /b 1
    )
)
powershell -NoProfile -Command "$stage = [IO.Path]::GetFullPath('%STAGE_DIR%'); $build = [IO.Path]::GetFullPath('%BUILD_DIR%'); if (-not $stage.StartsWith($build, [StringComparison]::OrdinalIgnoreCase)) { Write-Error 'Unsafe staging path.'; exit 1 }; for ($attempt = 1; $attempt -le 5; $attempt++) { try { if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction Stop }; exit 0 } catch { if ($attempt -eq 5) { throw }; Start-Sleep -Milliseconds 200 } }"
if errorlevel 1 exit /b 1

if exist "%OUTPUT_DIR%\loginprobe.queue-state.json" (
    del /F /Q "%OUTPUT_DIR%\loginprobe.queue-state.json" >nul
    if exist "%OUTPUT_DIR%\loginprobe.queue-state.json" (
        echo [ERROR] Could not remove legacy plaintext queue state.
        exit /b 1
    )
)

powershell -NoProfile -Command "$allowed = @('loginprobe.env','loginprobe.exe','loginprobe.credentials','loginprobe.queue-state.bin','mapdata.db'); $files = @(Get-ChildItem -LiteralPath '%OUTPUT_DIR%' -Force -File); $names = @($files.Name); $unexpected = @($files | Where-Object { $allowed -notcontains $_.Name }); if ($unexpected) { $unexpected | ForEach-Object { Write-Error ('Unexpected deployment file: ' + $_.Name) }; exit 1 }; $missing = @('loginprobe.env','loginprobe.exe') | Where-Object { $names -notcontains $_ }; if ($missing) { Write-Error ('Missing required deployment file(s): ' + ($missing -join ', ')); exit 1 }; $directories = @(Get-ChildItem -LiteralPath '%OUTPUT_DIR%' -Force -Directory); if ($directories) { $directories | ForEach-Object { Write-Error ('Unexpected deployment directory: ' + $_.Name) }; exit 1 }"
if errorlevel 1 exit /b 1

powershell -NoProfile -Command "$stateFiles = @(Get-Item -LiteralPath '%OUTPUT_DIR%\loginprobe.credentials','%OUTPUT_DIR%\loginprobe.queue-state.bin' -ErrorAction SilentlyContinue); if ($stateFiles.Count -gt 0) { $latin1 = [Text.Encoding]::GetEncoding(28591); $needles = @(); Get-Content -LiteralPath '%ACCOUNT_INPUT%' -Encoding UTF8 | ForEach-Object { $line = $_.Trim(); if (-not $line.StartsWith('|')) { return }; $fields = @($line.Trim('|').Split('|') | ForEach-Object { $_.Trim() }); if ($fields.Count -lt 9 -or $fields[5] -eq 'Username') { return }; foreach ($index in 5..7) { if ($fields[$index]) { $needles += $latin1.GetString([Text.Encoding]::UTF8.GetBytes($fields[$index])) } } }; $hits = 0; foreach ($stateFile in $stateFiles) { $binary = $latin1.GetString([IO.File]::ReadAllBytes($stateFile.FullName)); foreach ($needle in $needles) { if ($needle -and $binary.Contains($needle)) { $hits++ } } }; if ($hits -gt 0) { Write-Error ('Plaintext account catalog data detected in encrypted runtime state (' + $hits + ' hit(s)); values are suppressed.'); exit 1 } }"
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
