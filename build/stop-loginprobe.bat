@echo off
setlocal EnableExtensions DisableDelayedExpansion
chcp 65001 >nul

if not defined SystemRoot (
    echo [ERROR] SystemRoot is unavailable; trusted Windows PowerShell cannot be resolved.
    exit /b 1
)
set "POWERSHELL_EXE=%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe"
if not exist "%POWERSHELL_EXE%" (
    echo [ERROR] Trusted Windows PowerShell was not found: "%POWERSHELL_EXE%"
    exit /b 1
)

"%POWERSHELL_EXE%" -NoLogo -NoProfile -ExecutionPolicy Bypass -File "%~dp0loginprobe-supervisor.ps1" -Stop %*
exit /b %ERRORLEVEL%
