@ECHO OFF
SETLOCAL ENABLEDELAYEXPANSION
REM ============================================================
REM  DVM one-click install (portable zip)
REM  1) Register this directory into user PATH
REM  2) Register %USERPROFILE%\.dvm\shims into user PATH
REM  3) Run dvm init automatically
REM  4) Write a log file next to this script: install.log
REM
REM  Uninstall: run uninstall.bat in this directory
REM ============================================================

SET "DVM_DIR=%~dp0"
IF "%DVM_DIR:~-1%"=="\" SET "DVM_DIR=%DVM_DIR:~0,-1%"
SET "LOG=%~dp0install.log"
IF EXIST "%LOG%" DEL /Q "%LOG%" >nul 2>&1

ECHO ============================================================
ECHO   DVM Installer
ECHO   Time: %DATE% %TIME%
ECHO ============================================================
ECHO.
ECHO [1/4] Checking dvm.exe ...
IF NOT EXIST "%DVM_DIR%\dvm.exe" (
    ECHO   [ERROR] dvm.exe not found in %DVM_DIR%
    ECHO   [ERROR] dvm.exe not found >> "%LOG%"
    ECHO.
    ECHO   Press any key to exit ...
    PAUSE >nul
    EXIT /B 1
)
ECHO   [OK] dvm.exe found.
ECHO   [OK] dvm.exe found >> "%LOG%"

ECHO [2/4] Updating user PATH ...
SET "USER_PATH="
FOR /F "skip=2 tokens=1,2,*" %%A IN ('REG QUERY "HKCU\Environment" /v PATH 2^>nul') DO SET "USER_PATH=%%C"
IF "!USER_PATH!"=="" SET "USER_PATH="

SET "SHIMS=%USERPROFILE%\.dvm\shims"
SET "NEW_PATH=!USER_PATH!"
ECHO !USER_PATH! | findstr /I /C:"!DVM_DIR!" >nul
IF ERRORLEVEL 1 (
    SET "NEW_PATH=!DVM_DIR!;!NEW_PATH!"
    ECHO   [PATH] add install dir: !DVM_DIR!
    ECHO   [PATH] add install dir: !DVM_DIR! >> "%LOG%"
) ELSE (
    ECHO   [PATH] install dir already present, skipped.
    ECHO   [PATH] install dir already present, skipped >> "%LOG%"
)
ECHO !USER_PATH! | findstr /I /C:"!SHIMS!" >nul
IF ERRORLEVEL 1 (
    SET "NEW_PATH=!SHIMS!;!NEW_PATH!"
    ECHO   [PATH] add shims dir: !SHIMS!
    ECHO   [PATH] add shims dir: !SHIMS! >> "%LOG%"
) ELSE (
    ECHO   [PATH] shims dir already present, skipped.
    ECHO   [PATH] shims dir already present, skipped >> "%LOG%"
)
IF "!NEW_PATH!"=="!USER_PATH!" (
    ECHO   [PATH] nothing to change.
    ECHO   [PATH] nothing to change >> "%LOG%"
) ELSE (
    SETX PATH "!NEW_PATH!" >nul
    IF ERRORLEVEL 1 (
        ECHO   [ERROR] SETX PATH failed.
        ECHO   [ERROR] SETX PATH failed >> "%LOG%"
        ECHO.
        ECHO   Press any key to exit ...
        PAUSE >nul
        EXIT /B 1
    )
    ECHO   [OK] user PATH updated.
    ECHO   [OK] user PATH updated >> "%LOG%"
)

ECHO [3/4] Initializing DVM ...
"%DVM_DIR%\dvm.exe" init >> "%LOG%" 2>&1
IF ERRORLEVEL 1 (
    ECHO   [ERROR] dvm init failed, see install.log.
    ECHO   [ERROR] dvm init failed >> "%LOG%"
    ECHO.
    ECHO   Press any key to exit ...
    PAUSE >nul
    EXIT /B 1
)
ECHO   [OK] dvm init done.
ECHO   [OK] dvm init done >> "%LOG%"

REM ---- write summary into log ----
>> "%LOG%" ECHO.
>> "%LOG%" ECHO ============================================================
>> "%LOG%" ECHO   DVM installed successfully!
>> "%LOG%" ECHO   Install dir : %DVM_DIR%
>> "%LOG%" ECHO   Shims dir   : %SHIMS%
>> "%LOG%" ECHO   Log file    : %LOG%
>> "%LOG%" ECHO ============================================================

ECHO [4/4] Done.
ECHO.
ECHO ============================================================
ECHO   DVM installed successfully!
ECHO.
ECHO   Install dir : %DVM_DIR%
ECHO   Shims dir   : %SHIMS%
ECHO   Log file    : %LOG%
ECHO.
ECHO   Next steps:
ECHO     1) Open a NEW command prompt / PowerShell window.
ECHO     2) Start using it right away:
ECHO          dvm search jdk
ECHO          dvm install jdk@21
ECHO          dvm use jdk@21
ECHO     3) Uninstall: run uninstall.bat in this directory
ECHO ============================================================
ECHO.
ECHO   Press any key to close this window ...
PAUSE >nul
ENDLOCAL
EXIT /B 0
