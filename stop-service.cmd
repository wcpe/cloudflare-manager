@echo off
REM Stop the Cloudflare Manager web service.
REM Locates the process by port so it cannot kill an unrelated process
REM that happens to share the executable name.
REM
REM NOTE: keep this file free of non-ASCII text (see start-service.cmd).

setlocal

set FOUND=0
for /f "tokens=5" %%a in ('netstat -ano ^| findstr ":8787" ^| findstr "LISTENING"') do (
    echo Stopping PID=%%a
    taskkill /PID %%a /F >nul 2>&1
    set FOUND=1
)


if %FOUND%==0 (
    echo Service is not running.
    exit /b 0
)

netstat -ano | findstr ":8787" | findstr "LISTENING" >nul 2>&1
if %ERRORLEVEL%==0 (
    echo Failed to stop: port 8787 is still listening.
) else (
    echo Stopped.
)

endlocal
