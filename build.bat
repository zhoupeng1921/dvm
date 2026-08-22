@ECHO OFF
REM =====================================================================
REM  DVM build launcher (CMD wrapper for build.ps1)
REM  All args are forwarded directly to build.ps1 as-is.
REM
REM  Supported flags:
REM    -Version <ver>       e.g. v0.6.1-phase7   (ldflags-injected)
REM    -GoRoot <path>       explicit GOROOT when auto-detect fails
REM    -GOOS   <os>         default: windows
REM    -GOARCH <arch>       default: amd64
REM    -OutDir <dir>        default: artifacts
REM    -Test                run "go test ./... -count=1" before build
REM    -Smoke               run run-smoke-local.ps1 after build
REM    -E2E                 run run-e2e-fake-registry.ps1 after build
REM    -TimeoutSeconds <N>  go test / overall timeout, default 180
REM
REM  Examples:
REM    build.bat
REM    build.bat -Version v0.6.1-phase7
REM    build.bat -Version v0.6.1-phase7 -Test -Smoke -E2E
REM    build.bat -GoRoot "G:\Program Files\DevSwitch-win10-x64-princess\data\sdks\go-1.26.2-X64\go"
REM    build.bat -OutDir "G:\MyReleases\dvm"
REM =====================================================================

SETLOCAL
SET "SCRIPT_DIR=%~dp0"
PUSHD "%SCRIPT_DIR%"
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%SCRIPT_DIR%build.ps1" %*
SET "EXIT_CODE=%ERRORLEVEL%"
POPD
ENDLOCAL & EXIT /B %EXIT_CODE%
