@ECHO OFF
SETLOCAL ENABLEDELAYEXPANSION
REM ============================================================
REM  DVM uninstall (PATH registration only, keeps ~/.dvm data)
REM  Log file is written next to this script: uninstall.log
REM
REM  To fully remove all installed runtimes, delete:
REM    %USERPROFILE%\.dvm
REM ============================================================

SET "DVM_DIR=%~dp0"
IF "%DVM_DIR:~-1%"=="\" SET "DVM_DIR=%DVM_DIR:~0,-1%"
SET "LOG=%~dp0uninstall.log"
IF EXIST "%LOG%" DEL /Q "%LOG%" >nul 2>&1

ECHO ============================================================
ECHO   DVM Uninstaller
ECHO   Time: %DATE% %TIME%
ECHO ============================================================
ECHO.
ECHO [1/2] Removing DVM entries from user PATH ...

powershell.exe -NoProfile -Command "$p=[Environment]::GetEnvironmentVariable('PATH','User'); $d='%DVM_DIR%'; $s=$env:USERPROFILE+'\.dvm\shims'; $parts=@($p -split ';' | Where-Object { $_ -and $_.Trim() -ne '' -and $_.ToLower() -ne $d.ToLower() -and $_.ToLower() -ne $s.ToLower() }); $new=$parts -join ';'; [Environment]::SetEnvironmentVariable('PATH',$new,'User'); Write-Output ('Removed: ' + $parts.Count)"
IF ERRORLEVEL 1 GOTO :FAIL
ECHO   [OK] DVM dir and shims dir removed from user PATH.
ECHO   [OK] DVM dir and shims dir removed from user PATH >> "%LOG%"

ECHO [2/2] Done.
ECHO.
ECHO ============================================================
ECHO   DVM PATH registration removed!
ECHO   Open a new command prompt window to apply changes.
ECHO   To fully clean up, manually delete:
ECHO     %USERPROFILE%\.dvm
ECHO     %DVM_DIR%
ECHO ============================================================
ECHO.
ECHO   Press any key to close this window ...
PAUSE >nul
ENDLOCAL
EXIT /B 0

:FAIL
ECHO   [ERROR] PATH cleanup FAILED (PATH kept unchanged).
ECHO   [ERROR] PATH cleanup FAILED >> "%LOG%"
ECHO.
ECHO   Press any key to exit ...
PAUSE >nul
ENDLOCAL
EXIT /B 1
