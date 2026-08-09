@echo off
setlocal EnableExtensions DisableDelayedExpansion
chcp 65001 >nul

rem Profile soak chỉ ghi đè tham số quan sát. Packet payload và capture nhị phân
rem vẫn tắt; mọi file đều có quota để một lượt test không lấp đầy ổ đĩa.
if not defined BOT_SOAK_RUN_ID for /f "usebackq delims=" %%I in (`powershell.exe -NoLogo -NoProfile -Command "[DateTimeOffset]::Now.ToString('yyyyMMdd-HHmmss') + '-' + $env:COMPUTERNAME"`) do set "BOT_SOAK_RUN_ID=%%I"
if not defined BOT_SOAK_RUN_ROOT set "BOT_SOAK_RUN_ROOT=soak-runs"
set "BOT_SOAK_ENABLED=true"
set "BOT_FLEET_METRICS_ENABLED=true"
set "BOT_FLEET_MONITOR_SECONDS=5"
set "BOT_FLEET_STATUS_SECONDS=15"
set "BOT_FLEET_LOG_MAX_FILE_MB=16"
set "BOT_FLEET_LOG_MAX_TOTAL_MB=64"
set "BOT_FLEET_METRICS_MAX_FILE_MB=4"
set "BOT_FLEET_METRICS_MAX_TOTAL_MB=16"
set "BOT_FLEET_STDERR_MAX_FILE_MB=32"
set "BOT_FLEET_STDERR_MAX_TOTAL_MB=128"

set "BOT_LOG_MAX_FILE_MB=64"
set "BOT_LOG_MAX_TOTAL_MB=512"
set "BOT_LOG_QUEUE_LINES=32768"
set "BOT_LOG_CONSOLE=off"
set "BOT_LOG_TASK_TRANSITIONS=audit"
set "BOT_LOG_TASK=detail"
set "BOT_LOG_PACKET=summary"
set "BOT_LOG_COMBAT=detail"
set "BOT_LOG_ORG=detail"
set "BOT_LOG_ITEM=detail"
set "BOT_LOG_MOVEMENT=detail"
set "BOT_LOG_SAMPLE_SIZE=8"
set "BOT_LOG_SAMPLE_STATES=ANY"
set "BOT_NETWORK_SUMMARY_SECONDS=15"

rem Keep the 300 combat actions/s soak target above the old per-GS throttle.
rem The 480/s GS ceiling still remains below the bounded 600/s fleet ceiling.
set "BOT_GS_PACKETS_PER_SECOND=480"
set "BOT_GS_PACKET_BURST=36"

set "BOT_CAPTURE_PHASE6=false"
set "BOT_VERBOSE_LOG=false"

echo [SOAK] Run ID: %BOT_SOAK_RUN_ID%
echo [SOAK] Runtime log bounded 512 MB/fleet; packet payload và capture vẫn tắt.
call "%~dp0start-loginprobe-fleet.bat" %*
exit /b %ERRORLEVEL%
