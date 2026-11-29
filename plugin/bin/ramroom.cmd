@echo off
rem ramroom launcher for cmd / PowerShell on Windows (Git Bash uses bin/ramroom).
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0ramroom-launch.ps1" %*
exit /b %ERRORLEVEL%
