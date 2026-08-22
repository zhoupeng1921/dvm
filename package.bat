@ECHO OFF
REM =====================================================================
REM  DVM package launcher (CMD wrapper for package.ps1)
REM  One-click: build dvm.exe + pack portable zip into dist\
REM
REM  Supported flags (all optional):
REM    -SkipBuild         reuse existing artifacts\dvm.exe (pack only)
REM    -Version <ver>     e.g. v0.6.1     (ldflags-injected)
REM    -OutDir <dir>      output zip directory, default: dist
REM    -GoRoot <path>     explicit GOROOT when auto-detect fails
REM
REM  Examples:
REM    package.bat
REM    package.bat -SkipBuild
REM    package.bat -Version v0.6.1
REM =====================================================================

SETLOCAL
SET "SCRIPT_DIR=%~dp0"
PUSHD "%SCRIPT_DIR%"
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%SCRIPT_DIR%package.ps1" %*
SET "EXIT_CODE=%ERRORLEVEL%"
POPD
ENDLOCAL
IF "%EXIT_CODE%"=="0" (
  ECHO.
  ECHO ============================================================
  ECHO   PACKAGE SUCCESS!
  ECHO   See dist\*.zip for the portable package.
  ECHO ============================================================
)
EXIT /B %EXIT_CODE%
