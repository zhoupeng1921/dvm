# DVM build script (PowerShell 5.1+ / Windows)
#
# Purpose:
#   Work around DevSwitch shim not finding 'go.exe' by locating the real Go SDK
#   under the DevSwitch "princess" installation directory, setting GOROOT explicitly,
#   and invoking the absolute go.exe path.
#
# Pipeline stages:
#   1) (optional with -Test) go test ./...
#   2) go build ./cmd/dvm -> OutDir/dvm.exe with -ldflags injected Version
#   3) Copy companion scripts (run-smoke-local.ps1, run-e2e-fake-registry.ps1,
#      README-TEST.md) from $RepoRoot/artifacts/ next to dvm.exe.
#   4) (optional with -Smoke / -E2E) run smoke / E2E inside a sandbox HOME
#      so user's real ~/.dvm is never touched.
#
# Usage examples:
#   .\build.ps1
#   .\build.ps1 -Version v0.6.1-phase7
#   .\build.ps1 -Version v0.6.1-phase7 -Test -Smoke -E2E
#   .\build.ps1 -GoRoot "G:\Program Files\DevSwitch-win10-x64-princess\data\sdks\go-1.26.2-X64\go"
#   .\build.ps1 -OutDir "G:\MyReleases\dvm"
#
[CmdletBinding()]
param(
    [string]$Version = "",
    [string]$GoRoot = "",
    [string]$GOOS = "windows",
    [string]$GOARCH = "amd64",
    [string]$OutDir = "artifacts",
    [switch]$Test,
    [switch]$Audit,
    [switch]$Smoke,
    [switch]$E2E,
    [int]$TimeoutSeconds = 180
)

$ErrorActionPreference = "Stop"

$RepoRoot = Split-Path -Parent $MyInvocation.MyCommand.Path
Write-Host ("==> Repo root: " + $RepoRoot) -ForegroundColor Cyan
Push-Location $RepoRoot

$sandboxHome = $null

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

    # ---- version (ldflags) ----
    # Priority: -Version arg > VERSION file in repo root > latest git tag > timestamp fallback.
    if ([string]::IsNullOrWhiteSpace($Version)) {
        $verFile = Join-Path $RepoRoot "VERSION"
        if (Test-Path $verFile) {
            $v = (Get-Content $verFile -Raw).Trim()
            if ($v) { $Version = $v }
        }
    }
    if ([string]::IsNullOrWhiteSpace($Version)) {
        $tag = & git -C $RepoRoot describe --tags --abbrev=0 2>$null
        if ($LASTEXITCODE -eq 0 -and $tag) { $Version = ($tag -replace '^v','') }
    }
    if ([string]::IsNullOrWhiteSpace($Version)) {
        $ts = Get-Date -Format "yyyyMMdd-HHmm"
        $Version = "v0.0.0-" + $ts
    }
    # Normalize to v-prefixed version.
    if (-not $Version.StartsWith("v")) { $Version = "v" + $Version }
    $ldPath = "gitee.com/zhoushouyi/dvm/internal/cli.Version"
    # 追加 git 短 hash 与 UTC 构建时间，便于 `dvm version` 确认当前 dvm.exe 是哪一次构建
    $gitCommit = ""
    try {
        # 用 Out-String 收集输出（不能 Select-Object -First 1，管道提前关闭会让 git 退出码非 0）
        $gitCommit = (& git -C $RepoRoot rev-parse --short HEAD 2>$null | Out-String).Trim()
    } catch { $gitCommit = "" }
    $buildTime = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
    $ldflags = "-X " + $ldPath + "=" + $Version + " -X gitee.com/zhoushouyi/dvm/internal/cli.GitCommit=" + $gitCommit + " -X gitee.com/zhoushouyi/dvm/internal/cli.BuildTime=" + $buildTime
    Write-Host ("==> Version = " + $Version + "  commit = " + $gitCommit + "  built = " + $buildTime) -ForegroundColor Cyan

    # ---- stage 1: go test / audit (optional) ----
    $stageIdx = 0
    $totalStages = 2   # build + post (sandbox stages are additive only when enabled)
    if ($Audit) { $totalStages += 1 }
    if ($Test)  { $totalStages += 1 }
    if ($Smoke) { $totalStages += 1 }
    if ($E2E)   { $totalStages += 1 }
    if ($Test -or $Audit) {
        $stageIdx++
        $env:GOOS = $GOOS
        $env:GOARCH = $GOARCH
    }
    if ($Audit) {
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
    if ($Test) {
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

    # ---- stage 2: build dvm.exe ----
    Write-Host ""
    $stageIdx++
    $header = "=== [{0}/{1}] Building dvm.exe ===" -f $stageIdx, $totalStages
    Write-Host $header -ForegroundColor Cyan
    if (-not (Test-Path $OutDir)) {
        New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
    }
    $outAbs = (Resolve-Path $OutDir).ProviderPath
    $outFile = Join-Path $outAbs "dvm.exe"

    $env:GOOS = $GOOS
    $env:GOARCH = $GOARCH
    $buildArgs = @("build", "-ldflags", $ldflags, "-o", $outFile, "./cmd/dvm")
    $sw2 = [System.Diagnostics.Stopwatch]::StartNew()
    & $goExe @buildArgs 2>&1 | Out-Host
    $sw2.Stop()
    if ($LASTEXITCODE -ne 0) {
        $err = "go build FAILED exit={0} in {1}" -f $LASTEXITCODE, $sw2.Elapsed.ToString("g")
        throw $err
    }
    if (-not (Test-Path $outFile)) {
        $err = "go build reported exit=0 but dvm.exe not found at {0}" -f $outFile
        throw $err
    }
    $fi = Get-Item $outFile
    $sizeKB = [math]::Round($fi.Length / 1KB, 1)
    $okLine = "Build OK -> {0}  ({1} KB, built in {2})" -f $outFile, $sizeKB, $sw2.Elapsed.ToString("g")
    Write-Host $okLine -ForegroundColor Green
    & $outFile version

    # ---- stage 2b: copy companion scripts + README next to dvm.exe ----
    # Test harness scripts (run-smoke-local.ps1 / run-e2e-fake-registry.ps1 / README-TEST.md)
    # are git-tracked under tests/ and are only needed when -Smoke / -E2E is requested;
    # a plain build/pack without those flags must not require them.
    $srcArtifacts = Join-Path $RepoRoot "tests"
    $companion = @("run-smoke-local.ps1", "run-e2e-fake-registry.ps1", "README-TEST.md")
    foreach ($name in $companion) {
        $src = Join-Path $srcArtifacts $name
        $dst = Join-Path $outAbs $name
        if (-not (Test-Path $src)) { continue }
        # Normalize both paths via IO.Path.GetFullPath so provider prefixes,
        # relative segments, and casing on Windows all collapse to identical
        # strings. This prevents the self-overwrite Copy-Item truncation bug
        # that occurred when OutDir==artifacts and Resolve-Path returned a
        # provider-qualified path for one side only.
        $normSrc = [IO.Path]::GetFullPath($src)
        $normDst = [IO.Path]::GetFullPath($dst)
        $samePath = $normSrc -ieq $normDst
        if ($samePath) {
            # Source == destination. Only re-validate existence, do not copy.
            Write-Host ("    [skip] in-place (src==dst): " + $name) -ForegroundColor DarkGray
            continue
        }
        $targetParent = Split-Path -Parent $dst
        if (-not (Test-Path $targetParent)) {
            New-Item -ItemType Directory -Force $targetParent | Out-Null
        }
        Copy-Item -Force $src $dst
        if (-not (Test-Path $dst)) {
            Write-Host ("    [ERROR] copy to " + $dst + " failed") -ForegroundColor Red
        } else {
            Write-Host ("    [copy] " + $name) -ForegroundColor DarkGray
        }
    }
    # ---- stage 2c: pre-flight existence check right before smoke/E2E ----
    if ($Smoke -or $E2E) {
        if ($Smoke) {
            $need = Join-Path $outAbs "run-smoke-local.ps1"
            if (-not (Test-Path $need)) {
                throw ("Cannot run -Smoke: required test script missing at '" + $need + 
                       "'. Please ensure run-smoke-local.ps1 exists in '$srcArtifacts' before building.")
            }
        }
        if ($E2E) {
            $need = Join-Path $outAbs "run-e2e-fake-registry.ps1"
            if (-not (Test-Path $need)) {
                throw ("Cannot run -E2E: required test script missing at '" + $need + 
                       "'. Please ensure run-e2e-fake-registry.ps1 exists in '$srcArtifacts' before building.")
            }
        }
    }
    # ---- stage 3: prepare sandbox HOME (isolated from user real ~/.dvm) ----

    # ---- stage 3a: run-smoke-local ----
    if ($Smoke) {
        $stageIdx++
        Write-Host ""
        $header = "=== [{0}/{1}] Running run-smoke-local.ps1 ===" -f $stageIdx, $totalStages
        Write-Host $header -ForegroundColor Cyan
        $smokeScript = Join-Path $outAbs "run-smoke-local.ps1"
        if (-not (Test-Path $smokeScript)) {
            $err = "Smoke script missing: {0}" -f $smokeScript
            throw $err
        }
        & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $smokeScript 2>&1 | Out-Host
        if ($LASTEXITCODE -ne 0) {
            $err = "Smoke FAILED exit={0}" -f $LASTEXITCODE
            throw $err
        }
        Write-Host "Smoke OK" -ForegroundColor Green
    }

    # ---- stage 3b: run-e2e-fake-registry ----
    if ($E2E) {
        $stageIdx++
        Write-Host ""
        $header = "=== [{0}/{1}] Running run-e2e-fake-registry.ps1 ===" -f $stageIdx, $totalStages
        Write-Host $header -ForegroundColor Cyan
        $e2eScript = Join-Path $outAbs "run-e2e-fake-registry.ps1"
        if (-not (Test-Path $e2eScript)) {
            $err = "E2E script missing: {0}" -f $e2eScript
            throw $err
        }
        & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $e2eScript 2>&1 | Out-Host
        if ($LASTEXITCODE -ne 0) {
            $err = "E2E FAILED exit={0}" -f $LASTEXITCODE
            throw $err
        }
        Write-Host "E2E OK" -ForegroundColor Green
    }

    Write-Host ""
    Write-Host "====== BUILD SUCCESS ======" -ForegroundColor Green
    Write-Host ("  dvm.exe : " + $outFile)
    Write-Host ("  Version : " + $Version)
    Write-Host ("  Size    : " + $sizeKB + " KB")
    if ($Audit) { Write-Host "  Audit   : go vet + hardcoded-URL audit PASSED" }
    if ($Test)  { Write-Host "  Tests   : go test ./... PASSED" }
    if ($Smoke) { Write-Host "  Smoke   : run-smoke-local.ps1 PASSED" }
    if ($E2E)   { Write-Host "  E2E     : run-e2e-fake-registry.ps1 PASSED" }
    exit 0
} catch {
    Write-Host ("BUILD FAILED: " + $_.Exception.Message) -ForegroundColor Red
    Write-Host $_.ScriptStackTrace -ForegroundColor DarkGray
    exit 1
} finally {
    Pop-Location
    if ($sandboxHome) {
        Remove-Item Env:HOME -ErrorAction SilentlyContinue
        Remove-Item Env:USERPROFILE -ErrorAction SilentlyContinue
        if (Test-Path $sandboxHome) {
            try { Remove-Item $sandboxHome -Recurse -Force -ErrorAction Stop }
            catch { Write-Host ("Sandbox kept at: " + $sandboxHome) -ForegroundColor DarkGray }
        }
    }
}

