@echo off
setlocal EnableExtensions DisableDelayedExpansion
chcp 65001 >nul

powershell.exe -NoLogo -NoProfile -ExecutionPolicy Bypass -File "%~dp0loginprobe-supervisor.ps1" %*
exit /b %ERRORLEVEL%
