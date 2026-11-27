@echo off
REM Start Cloudflare Manager web service as a detached process.
REM
REM Why this script exists:
REM   Launching via a shell background task ties the process to that session;
REM   when the session ends or is reclaimed the service dies (seen repeatedly).
REM   Start-Process creates a truly independent process that survives its parent.
REM
REM NOTE: keep this file free of non-ASCII text.
REM   cmd.exe reads .cmd files using the system ANSI codepage (GBK on zh-CN),
REM   so UTF-8 Chinese comments get mangled into garbage commands.

setlocal
cd /d "%~dp0"

if not exist ".tmp" mkdir ".tmp"

REM Refuse to start twice: port 8787 already bound means it is running.
netstat -ano | findstr ":8787" | findstr "LISTENING" >nul 2>&1
if %ERRORLEVEL%==0 (
    echo Service is already running on port 8787.
    echo Run stop-service.cmd first if you want to restart it.
        exit /b 0
)

echo Starting Cloudflare Manager...
powershell -NoProfile -Command "Start-Process -FilePath '.\cloudflare-manager.exe' -WorkingDirectory (Get-Location).Path -WindowStyle Hidden -RedirectStandardError '.tmp\service.err.log' -RedirectStandardOutput '.tmp\service.out.log'"


netstat -ano | findstr ":8787" | findstr "LISTENING" >nul 2>&1
if %ERRORLEVEL%==0 (
    echo Started: http://127.0.0.1:8787
) else (
    echo Failed to start. Check .tmp\service.err.log
)

endlocal
