@echo off
setlocal EnableExtensions

set "ROOT=%~dp0.."
set "BOT_PLATFORM=%ROOT%\bot-platform"
set "OUTPUT_DIR=%~dp0bot-platform"
set "OUTPUT=%OUTPUT_DIR%\loginprobe.exe"

if not exist "%BOT_PLATFORM%\go.mod" (
    echo [ERROR] Go module not found: "%BOT_PLATFORM%\go.mod"
    exit /b 1
)

where go >nul 2>&1
if errorlevel 1 (
    echo [ERROR] Go was not found in PATH.
    exit /b 1
)

pushd "%BOT_PLATFORM%" || exit /b 1

if not exist "%OUTPUT_DIR%" mkdir "%OUTPUT_DIR%"
if errorlevel 1 goto :FAILED

echo [TEST] go test ./tools/loginprobe
go test ./tools/loginprobe
if errorlevel 1 goto :FAILED

echo [VET] go vet ./tools/loginprobe
go vet ./tools/loginprobe
if errorlevel 1 goto :FAILED

echo [BUILD] %OUTPUT%
go build -o "%OUTPUT%" ./tools/loginprobe
if errorlevel 1 goto :FAILED

copy /Y "%ROOT%\docs\bot-ai\loginprobe-local-credentials.md" "%OUTPUT_DIR%\loginprobe.env" >nul
if errorlevel 1 goto :FAILED

popd
echo [OK] Built: "%OUTPUT%"
exit /b 0

:FAILED
set "RESULT=%ERRORLEVEL%"
popd
echo [ERROR] Build failed with exit code %RESULT%.
exit /b %RESULT%
