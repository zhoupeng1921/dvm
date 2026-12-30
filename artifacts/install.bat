@ECHO OFF
SETLOCAL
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
REM Expected SHA256 of dvm.exe, injected by package.ps1 at packaging time.
SET "DVM_SHA256=@DVM_EXE_SHA256@"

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

REM ---- verify dvm.exe SHA256 (skipped only if template placeholder was not replaced) ----
IF "%DVM_SHA256:~0,1%"=="@" GOTO :SHA_DONE
SET "ACTUAL_SHA256="
FOR /F "tokens=*" %%A IN ('certutil -hashfile "%DVM_DIR%\dvm.exe" SHA256 ^| findstr /R /C:"^[0-9a-fA-F][0-9a-fA-F ]*$"') DO (
    IF NOT DEFINED ACTUAL_SHA256 SET "ACTUAL_SHA256=%%A"
)
IF DEFINED ACTUAL_SHA256 SET "ACTUAL_SHA256=%ACTUAL_SHA256: =%"
IF /I "%ACTUAL_SHA256%"=="%DVM_SHA256%" GOTO :SHA_OK
ECHO   [ERROR] dvm.exe SHA256 mismatch - file may be corrupted or tampered.
ECHO   [ERROR] dvm.exe SHA256 mismatch (expected %DVM_SHA256%, got %ACTUAL_SHA256%) >> "%LOG%"
ECHO.
ECHO   Press any key to exit ...
PAUSE >nul
EXIT /B 1

:SHA_OK
ECHO   [OK] dvm.exe SHA256 verified.
ECHO   [OK] dvm.exe SHA256 verified >> "%LOG%"

:SHA_DONE
ECHO [2/4] Updating user PATH (PowerShell) ...
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%~dp0install_path.ps1"
IF ERRORLEVEL 1 GOTO :PATH_FAIL
ECHO   [OK] user PATH updated.
ECHO   [OK] user PATH updated >> "%LOG%"
GOTO :PATH_OK

:PATH_FAIL
ECHO   [ERROR] user PATH update failed (see install.log).
ECHO   [ERROR] user PATH update failed >> "%LOG%"
ECHO.
ECHO   Please run this file from an elevated PowerShell or set PATH manually:
ECHO     [Environment]::SetEnvironmentVariable("PATH", "%DVM_DIR%;%USERPROFILE%\.dvm\shims;" + [Environment]::GetEnvironmentVariable("PATH","User"), "User")
ECHO.
ECHO   Press any key to exit ...
PAUSE >nul
EXIT /B 1

:PATH_OK
ECHO [3/4] Copying built-in registry YAML into ~/.dvm/registry ...
IF NOT EXIST "%USERPROFILE%\.dvm\registry" (
    "%DVM_DIR%\dvm.exe" init >> "%LOG%" 2>&1
)
IF EXIST "%DVM_DIR%\registry\*.yaml" (
    COPY /Y "%DVM_DIR%\registry\*.yaml" "%USERPROFILE%\.dvm\registry\" >> "%LOG%" 2>&1
    IF ERRORLEVEL 1 (
        ECHO   [ERROR] failed to copy registry YAML files, see install.log.
        ECHO   [ERROR] failed to copy registry YAML files >> "%LOG%"
        PAUSE >nul
        EXIT /B 1
    )
)
ECHO   [OK] registry YAML files copied.

ECHO [4/4] Initializing DVM ...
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

>> "%LOG%" ECHO.
>> "%LOG%" ECHO ============================================================
>> "%LOG%" ECHO   DVM installed successfully!
>> "%LOG%" ECHO   Install dir : %DVM_DIR%
>> "%LOG%" ECHO   Shims dir   : %USERPROFILE%\.dvm\shims
>> "%LOG%" ECHO   Log file    : %LOG%
>> "%LOG%" ECHO ============================================================

ECHO.
ECHO ============================================================
ECHO   DVM installed successfully!
ECHO.
ECHO   Install dir : %DVM_DIR%
ECHO   Shims dir   : %USERPROFILE%\.dvm\shims
ECHO.
ECHO   IMPORTANT: Open a NEW command prompt / PowerShell window.
ECHO   Then start using it right away:
ECHO       dvm search jdk
ECHO       dvm install jdk@21
ECHO       dvm use jdk@21
ECHO.
ECHO   Uninstall: run uninstall.bat in this directory
ECHO ============================================================
ECHO.
ECHO   Press any key to close this window ...
PAUSE >nul
ENDLOCAL
EXIT /B 0
