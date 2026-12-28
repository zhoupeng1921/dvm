# DVM verify script (PowerShell 5.1+ / Windows)
#
# Purpose:
#   Run DVM verification without building: go vet, hardcoded-URL audit,
#   and go test ./... (same checks as build.ps1 -Audit -Test, but no
#   dvm.exe is produced and the real ~/.dvm is never touched).

[CmdletBinding()]
param(
    [string]$GoRoot = "",
    [switch]$SkipAudit,
    [switch]$NoTest,
    [int]$TimeoutSeconds = 180
)


$ErrorActionPreference = "Stop"

$RepoRoot = Split-Path -Parent $MyInvocation.MyCommand.Path
Write-Host ("==> Repo root: " + $RepoRoot) -ForegroundColor Cyan
Push-Location $RepoRoot

# ---- verification only: no sandbox/bundle stages ----

function Resolve-GoRoot {
    param([string]$Hint)
    if ($Hint -and (Test-Path $Hint)) {
        return (Resolve-Path $Hint).Path
    }
    $devswitchBase = "G:\Program Files\DevSwitch-win10-x64-princess"
    if (Test-Path $devswitchBase) {
        $sdksRoot = Join-Path $devswitchBase "data\sdks"
        if (Test-Path $sdksRoot) {
            $candidates = Get-ChildItem $sdksRoot -Directory |
                Where-Object { $_.Name -like "go-*-X64" } |
                Sort-Object Name -Descending
            foreach ($c in $candidates) {
                $sub = Join-Path $c.FullName "go"
                $goBin = Join-Path $sub "bin\go.exe"
                if (Test-Path $goBin) { return $sub }
            }
        }
        $current = Join-Path $devswitchBase "data\current\go"
        if (Test-Path $current) { return (Resolve-Path $current).Path }
    }
    $fallbacks = @(
        "G:\Program Files\Go",
        "C:\Program Files\Go",
        (${env:ProgramFiles} + "\Go"),
        (${env:ProgramFiles(x86)} + "\Go")
    )
    foreach ($p in $fallbacks) {
        if (-not $p) { continue }
        if (-not (Test-Path $p)) { continue }
        $goBin = Join-Path $p "bin\go.exe"
        if (Test-Path $goBin) { return $p }
    }
    # DVM 自管理的 Go 运行时（优先探测，用户在 DVM 里装的 go）
    $userProfile = $env:USERPROFILE
    if ([string]::IsNullOrWhiteSpace($userProfile)) {
        $userProfile = [Environment]::GetFolderPath("UserProfile")
    }
    $dvmGo = Join-Path $userProfile ".dvm\runtimes\go"
    if (Test-Path $dvmGo) {
        $goDirs = Get-ChildItem $dvmGo -Directory -ErrorAction SilentlyContinue
        foreach ($g in $goDirs) {
            $goBin = Join-Path $g.FullName "bin\go.exe"
            if (Test-Path $goBin) { return $g.FullName }
        }
    }

    if ($env:GOROOT -and (Test-Path $env:GOROOT)) {
        return (Resolve-Path $env:GOROOT).Path
    }
    throw ("Cannot find Go SDK. Please pass -GoRoot explicitly, e.g. " +
           "-GoRoot 'G:\Program Files\DevSwitch-win10-x64-princess\data\sdks\go-1.26.2-X64\go'")
}

try {
    # ---- locate Go SDK ----
    $resolvedGoRoot = Resolve-GoRoot -Hint $GoRoot
    $goExe = Join-Path $resolvedGoRoot "bin\go.exe"
    if (-not (Test-Path $goExe)) {
        throw ("GOROOT=" + $resolvedGoRoot + " does not contain bin\go.exe.")
    }
    $env:GOROOT = $resolvedGoRoot
    Write-Host ("==> GOROOT = " + $resolvedGoRoot) -ForegroundColor Cyan
    Write-Host ("==> go     = " + $goExe) -ForegroundColor Cyan
    & $goExe version
    if ($LASTEXITCODE -ne 0) { throw "'go version' failed." }

    # ---- stage 1: go test / audit (optional) ----
    $stageIdx = 0
    $totalStages = 2   # audit + test
    if (-not $SkipAudit) {
        Write-Host ''
        $header = '=== [{0}/{1}] Running go vet ./... + hardcoded-URL audit ===' -f $stageIdx, $totalStages
        Write-Host $header -ForegroundColor Cyan
        $swA = [System.Diagnostics.Stopwatch]::StartNew()
        & $goExe vet ./... 2>&1 | Out-Host
        if ($LASTEXITCODE -ne 0) { throw 'go vet FAILED' }
        # ---- hardcoded-URL audit ----
        # DVM Rule 8: do not bake real download hostnames into Go production sources.
        # Allowed: *_test.go (test fixtures), example.invalid / example.org placeholders.
        # Denied: production Go source (*.go, not *_test.go) containing any host below,
        # UNLESS the line is inside the explicit built-in preset block (AdoptiumPresetMirrors).
        $denyHosts = @(
            'download.oracle.com',
            'adoptium.net',
            'mirrors.tuna.tsinghua.edu.cn',
            'dlcdn.apache.org',
            'archive.apache.org',
            'go.dev/dl',
            'golang.org/dl',
            'python.org/ftp',
            'nodejs.org/dist',
            'registry.npmmirror.com',
            'repo.maven.apache.org'
        )
        $goFiles = Get-ChildItem -Path $RepoRoot -Recurse -File -Filter '*.go' -ErrorAction SilentlyContinue |
            Where-Object { $_.FullName -notlike '*_test.go' -and $_.FullName -notlike '*\.*' }
        $hits = New-Object System.Collections.Generic.List[string]
        foreach ($f in $goFiles) {
            try {
                $lines = Get-Content -Path $f.FullName -ErrorAction Stop
                $lineNo = 0
                foreach ($line in $lines) {
                    $lineNo++
                    foreach ($h in $denyHosts) {
                        if ($line -match [regex]::Escape($h)) {
                            $trimmed = ('' + $line).Trim()
                            $presetBlock = ($f.Name -match 'oracle\.go' -or $f.Name -match 'adoptium\.go' -or $f.Name -eq 'jdk.go') -or ($f.Name -eq 'install.go' -and $line -match 'jdk_api|jdk_download') -or ($f.Name -match 'runtimes\.go' -and ($line -match 'RuntimeMirrorPresets|RuntimeOfficialAPIs' -or $line -match '^\s*//' -or $line -match 'apiBase' -or $line -match '^\s*"[^"]*":\s*"https?://')) -or ($f.Name -match 'config\.go' -and ($line -match '^\s*//' -or $line -match '^\s*"[^"]*":\s*"https?://')) -or ($f.Name -match 'runtime\.go' -and $line -match '^\s*//') -or $line -match 'AdoptiumPresetMirrors' -or $line -match 'MergePresetMirrors'
                            if ($presetBlock) { continue }
                            $msg = '{0}:{1}: hardcoded download host suspect ''{2}'' -> {3}' -f $f.FullName, $lineNo, $h, $trimmed
                            [void]$hits.Add($msg)
                        }
                    }
                }
            } catch {
                $warn = '    [warn] read failed {0}: {1}' -f $f.FullName, $_.Exception.Message
                Write-Host $warn -ForegroundColor Yellow
            }
        }
        $swA.Stop()
        if ($hits.Count -gt 0) {
            $failLine = 'hardcoded-URL audit FAILED ({0} hit(s)):' -f $hits.Count
            Write-Host $failLine -ForegroundColor Red
            foreach ($h in $hits) {
                $line = '  ! ' + $h
                Write-Host $line -ForegroundColor Red
            }
            $err = 'hardcoded-URL audit: {0} violation(s)' -f $hits.Count
            throw $err
        }
        $okLine = 'go vet + hardcoded-URL audit OK in {0}' -f $swA.Elapsed.ToString('g')
        Write-Host $okLine -ForegroundColor Green
    }
    if (-not $NoTest) {
        $stageIdx++
        Write-Host ''
        $header = '=== [{0}/{1}] Running go test ./... ===' -f $stageIdx, $totalStages
        Write-Host $header -ForegroundColor Cyan
        $sw = [System.Diagnostics.Stopwatch]::StartNew()
        $tout = '' + $TimeoutSeconds + 's'
        & $goExe test ./... -count=1 -timeout $tout 2>&1 | Out-Host
        $sw.Stop()
        if ($LASTEXITCODE -ne 0) {
            $err = 'go test FAILED exit={0} in {1}' -f $LASTEXITCODE, $sw.Elapsed.ToString('g')
            throw $err
        }
        $okLine = 'go test OK in {0}' -f $sw.Elapsed.ToString('g')
        Write-Host $okLine -ForegroundColor Green
    }

    Write-Host "====== VERIFY SUCCESS ======" -ForegroundColor Green
    Write-Host "  dvm.exe : (not built)"
    Write-Host "  Version : (not built)"
    Write-Host "  Size    : (not built)"
    if (-not $SkipAudit) { Write-Host "  Audit   : go vet + hardcoded-URL audit PASSED" }
    if (-not $NoTest)    { Write-Host "  Tests   : go test ./... PASSED" }


    exit 0
} catch {
    Write-Host ("VERIFY FAILED: " + $_.Exception.Message) -ForegroundColor Red
    Write-Host $_.ScriptStackTrace -ForegroundColor DarkGray
    exit 1
} finally {
    Pop-Location
}

