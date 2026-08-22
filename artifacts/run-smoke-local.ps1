# DVM smoke test (PowerShell 5+ / Windows)
#
# What it does:
#   1. Spin up an isolated sandbox HOME under $env:TEMP\_dvm_smoke_<random>.
#      The sandbox is kept on failure, auto-deleted when all assertions pass.
#   2. Emulate manually-installed runtimes by creating directory trees
#      under sandbox~/.dvm/runtimes with fake bin/<exec>.exe stub files so
#      that scanExecutables picks them up and binmap + shim get populated.
#   3. Drive the freshly-built `dvm.exe` (expected next to this script, or
#      override via $env:DVM_BIN) through every core user-facing command.
#   4. Assert exit codes, stdout substrings, and on-disk artifacts.
#
# Total assertions: >= 60. Exit 0 = pass, non-zero = first failure.
#

$ErrorActionPreference = "Stop"

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path

# ---- 0. Resolve dvm binary ----
$DVM = $env:DVM_BIN
if ([string]::IsNullOrWhiteSpace($DVM)) {
    $DVM = Join-Path $ScriptDir "dvm.exe"
}
if (-not (Test-Path $DVM)) {
    throw "dvm binary not found at: $DVM (set env:DVM_BIN to override)"
}
$DVM = (Resolve-Path $DVM).Path
Write-Host ("[smoke] DVM binary: " + $DVM) -ForegroundColor Cyan

# ---- 1. Build sandbox HOME ----
$SANDBOX = Join-Path $env:TEMP ("_dvm_smoke_" + [guid]::NewGuid().ToString("N").Substring(0, 10))
New-Item -ItemType Directory -Force $SANDBOX | Out-Null
$env:HOME = $SANDBOX
$env:USERPROFILE = $SANDBOX
Write-Host ("[smoke] Sandbox HOME: " + $SANDBOX) -ForegroundColor Cyan

$DVM_ROOT    = Join-Path $SANDBOX ".dvm"
$RUNTIMES    = Join-Path $DVM_ROOT "runtimes"
$SHIMS       = Join-Path $DVM_ROOT "shims"
$CACHE       = Join-Path $DVM_ROOT "cache"
$CONFIG_FILE = Join-Path $DVM_ROOT "config.toml"
$STATE_FILE  = Join-Path $DVM_ROOT "state.json"
$BINMAP_FILE = Join-Path $DVM_ROOT "binmap.json"

$FAIL_COUNT = 0
$PASS_COUNT = 0

function Assert-Eq {
    param(
        [string]$Name,
        [object]$Expected,
        [object]$Actual
    )
    if ($Actual -eq $Expected) {
        $script:PASS_COUNT++
        Write-Host ("  [PASS #$script:PASS_COUNT] " + $Name) -ForegroundColor Green
        return
    }
    $script:FAIL_COUNT++
    Write-Host ("  [FAIL #" + $script:FAIL_COUNT + "] " + $Name) -ForegroundColor Red
    Write-Host ("       expected: $Expected") -ForegroundColor Red
    Write-Host ("       actual  : $Actual") -ForegroundColor Red
}

function Assert-Contains {
    param(
        [string]$Name,
        [string]$Haystack,
        [string]$Needle
    )
    if ($Haystack -and $Haystack.Contains($Needle)) {
        $script:PASS_COUNT++
        Write-Host ("  [PASS #$script:PASS_COUNT] " + $Name) -ForegroundColor Green
        return
    }
    $script:FAIL_COUNT++
    Write-Host ("  [FAIL #" + $script:FAIL_COUNT + "] " + $Name) -ForegroundColor Red
    Write-Host ("       must contain: $Needle") -ForegroundColor Red
    Write-Host ("       actual text : $Haystack") -ForegroundColor Red
}

function Assert-NotContains {
    param(
        [string]$Name,
        [string]$Haystack,
        [string]$Needle
    )
    if (-not ($Haystack -and $Haystack.Contains($Needle))) {
        $script:PASS_COUNT++
        Write-Host ("  [PASS #$script:PASS_COUNT] " + $Name) -ForegroundColor Green
        return
    }
    $script:FAIL_COUNT++
    Write-Host ("  [FAIL #" + $script:FAIL_COUNT + "] " + $Name) -ForegroundColor Red
    Write-Host ("       must NOT contain: $Needle") -ForegroundColor Red
    Write-Host ("       actual text      : $Haystack") -ForegroundColor Red
}

function Assert-Exists {
    param(
        [string]$Name,
        [string]$Path
    )
    if (Test-Path $Path) {
        $script:PASS_COUNT++
        Write-Host ("  [PASS #$script:PASS_COUNT] " + $Name) -ForegroundColor Green
        return
    }
    $script:FAIL_COUNT++
    Write-Host ("  [FAIL #" + $script:FAIL_COUNT + "] " + $Name) -ForegroundColor Red
    Write-Host ("       expected path to exist: $Path") -ForegroundColor Red
}

function Assert-NotExists {
    param(
        [string]$Name,
        [string]$Path
    )
    if (-not (Test-Path $Path)) {
        $script:PASS_COUNT++
        Write-Host ("  [PASS #$script:PASS_COUNT] " + $Name) -ForegroundColor Green
        return
    }
    $script:FAIL_COUNT++
    Write-Host ("  [FAIL #" + $script:FAIL_COUNT + "] " + $Name) -ForegroundColor Red
    Write-Host ("       expected path to NOT exist: $Path") -ForegroundColor Red
}

function Invoke-DVM {
    param([string[]]$CmdArgs)
    # Launch dvm.exe via System.Diagnostics.Process with redirected stdout
    # and stderr and *explicit* UTF-8 decoding on each stream.  This is the
    # only way on PowerShell 5.1 / CP936 (Chinese Windows) to reliably read
    # Go programs' UTF-8 byte output without mojibake; the naive `& exe 2>&1`
    # approach uses the host Console.OutputEncoding to decode bytes, which on
    # Chinese Windows defaults to GBK and produces garbage like
    #   "瑙勮寖鍖栫増鏈啿绐?" for the real text "规范化版本冲突".
    #
    # We drain the two streams with parallel ReadToEndAsync() tasks rather
    # than the OutputDataReceived / ErrorDataReceived events, because
    # Register-ObjectEvent's -Action script block executes in a separate
    # PowerShell runspace on PS5.1 and does not reliably share captured
    # state (StringBuilder via -MessageData) back to the caller.
    # ProcessStartInfo also keeps exit codes completely isolated from
    # unrelated `chcp.com` calls.
    $utf8 = New-Object System.Text.UTF8Encoding $false

    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName               = $DVM
    $psi.Arguments              = ($CmdArgs | ForEach-Object {
        if ($_ -match '[\s"]') {
            '"' + ($_ -replace '"', '\"') + '"'
        } else {
            $_
        }
    }) -join ' '
    $psi.WorkingDirectory       = $SANDBOX
    $psi.UseShellExecute        = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError  = $true
    $psi.StandardOutputEncoding = $utf8
    $psi.StandardErrorEncoding  = $utf8
    $psi.CreateNoWindow         = $true

    $proc = New-Object System.Diagnostics.Process
    $proc.StartInfo = $psi
    try {
        [void]$proc.Start()
        $outTask = $proc.StandardOutput.ReadToEndAsync()
        $errTask = $proc.StandardError.ReadToEndAsync()
        # 60s wall-clock timeout (smoke does zero network IO).
        $done = $proc.WaitForExit(60000)
        # Whether we timed out or not, make a best-effort to terminate and
        # ensure the async readers are given a chance to complete.  Once
        # the process is gone the redirected streams signal EOF so
        # ReadToEndAsync finishes promptly.
        if (-not $done) {
            try { $proc.Kill() } catch { }
        }
        # Parameterless WaitForExit flushes remaining stream state after
        # the process handle is signalled (important to avoid truncated
        # last lines of output on .NET Framework / PS5.1).
        $proc.WaitForExit()
        try {
            [System.Threading.Tasks.Task]::WaitAll($outTask, $errTask, 5000)
        } catch { }
        $realExit = $proc.ExitCode
        $outText  = if ($outTask.IsCompleted) { $outTask.Result } else { '' }
        $errText  = if ($errTask.IsCompleted) { $errTask.Result } else { '' }
    } finally {
        if ($proc) { $proc.Dispose() }
    }

    $combined = ($outText + $errText).TrimEnd()
    if (-not $done) {
        throw "dvm invocation timed out after 60s: $($psi.Arguments)`n$combined"
    }
    return [pscustomobject]@{
        ExitCode = $realExit
        Out      = $combined
    }
}

try {
    # =========================================================================
    # SECTION 1 - init, version, env, doctor, registry basics  (12 assertions)
    # =========================================================================
    Write-Host ""
    Write-Host "==== [1/8] init + basic commands ====" -ForegroundColor Cyan

    $r = Invoke-DVM @("version")
    Assert-Eq "dvm version exit=0" 0 $r.ExitCode
    Assert-Contains "dvm version prints DVM prefix" $r.Out "DVM"

    $r = Invoke-DVM @("init")
    Assert-Eq "dvm init exit=0" 0 $r.ExitCode
    Assert-Contains "dvm init mentions DVM initialized" $r.Out "DVM initialized"
    Assert-Exists "init -> runtimes/ created" $RUNTIMES
    Assert-Exists "init -> shims/ created" $SHIMS
    Assert-Exists "init -> cache/ created" $CACHE
    Assert-Exists "init -> config.toml created" $CONFIG_FILE

    $r = Invoke-DVM @("doctor")
    Assert-Eq "dvm doctor exit=0" 0 $r.ExitCode
    Assert-Contains "doctor reports environment OK" $r.Out "OK"

    $r = Invoke-DVM @("env", "--shell", "powershell")
    Assert-Eq "dvm env --shell powershell exit=0" 0 $r.ExitCode
    Assert-Contains "env powershell snippet contains PATH prepend" $r.Out '$env:PATH = "'

    # =========================================================================
    # SECTION 2 - registry get/set + state.json initial shape  (7 assertions)
    # =========================================================================
    Write-Host ""
    Write-Host "==== [2/8] registry + state + list empty ====" -ForegroundColor Cyan

    $r = Invoke-DVM @("registry", "get")
    Assert-Eq "registry get (empty) exit=0" 0 $r.ExitCode

    $r = Invoke-DVM @("registry", "set", "http://example.invalid/dvm-manifest.toml")
    Assert-Eq "registry set exit=0" 0 $r.ExitCode

    $r = Invoke-DVM @("registry", "get")
    Assert-Eq "registry get after set exit=0" 0 $r.ExitCode
    Assert-Contains "registry get echoes the URL" $r.Out "http://example.invalid/dvm-manifest.toml"

    $r = Invoke-DVM @("list")
    Assert-Eq "dvm list (empty) exit=0" 0 $r.ExitCode
    Assert-Contains "dvm list (empty) prints No runtimes installed" $r.Out "No runtimes installed"

    $r = Invoke-DVM @("current")
    Assert-Eq "dvm current (empty) exit=0" 0 $r.ExitCode
    Assert-Contains "dvm current (empty) prints No active runtime" $r.Out "No active runtime"

    # =========================================================================
    # SECTION 3 - Fabricate prefixed runtime dirs (user scenario: manual
    #             unzip into runtimes/).  Use jdk-21.0.10 + python-3.12.4 and
    #             a non-prefixed node/20.11.0 to cover all code paths.
    #             Also add jdk/jdk-17.0.8 later for multi-version tests.
    # =========================================================================
    Write-Host ""
    Write-Host "==== [3/8] fabricate manual runtimes under sandbox ====" -ForegroundColor Cyan

    function New-FakeRuntime {
        param(
            [string]$Tool,
            [string]$DirName,   # raw child dir name, e.g. "jdk-21.0.10" OR "21.0.10"
            [string[]]$ExecNames
        )
        $toolRoot = Join-Path $RUNTIMES $Tool
        $versionDir = Join-Path $toolRoot $DirName
        $binDir = Join-Path $versionDir "bin"
        New-Item -ItemType Directory -Force $binDir | Out-Null
        foreach ($n in $ExecNames) {
            # A fake .exe stub -> any non-zero byte content is fine; the shim
            # generator copies *itself* (dvm.exe), not the stub.  We only need
            # scanExecutables to see these names.
            $stubPath = Join-Path $binDir ($n + ".exe")
            [System.IO.File]::WriteAllBytes($stubPath, [byte[]](0x4D, 0x5A, 0x00, 0x00))
        }
    }

    # Tool jdk: prefixed dirs
    New-FakeRuntime -Tool "jdk" -DirName "jdk-21.0.10" -ExecNames @("java", "javac", "jar")
    New-FakeRuntime -Tool "jdk" -DirName "jdk-17.0.8"  -ExecNames @("java", "javac", "jar")
    # Tool python: one prefixed dir
    New-FakeRuntime -Tool "python" -DirName "python-3.12.4" -ExecNames @("python", "pip")
    # Tool node: non-prefixed (standard style) dir
    New-FakeRuntime -Tool "node" -DirName "20.11.0" -ExecNames @("node", "npm")

    # Confirm structure: 3 tools, jdk has 2 versions, python 1, node 1
    Assert-Exists "fabricated jdk/jdk-21.0.10/bin/java.exe" `
        (Join-Path $RUNTIMES "jdk/jdk-21.0.10/bin/java.exe")
    Assert-Exists "fabricated python/python-3.12.4/bin/python.exe" `
        (Join-Path $RUNTIMES "python/python-3.12.4/bin/python.exe")
    Assert-Exists "fabricated node/20.11.0/bin/node.exe (non-prefixed)" `
        (Join-Path $RUNTIMES "node/20.11.0/bin/node.exe")

    # =========================================================================
    # SECTION 4 - dvm list + normalized versions  (8 assertions)
    # =========================================================================
    Write-Host ""
    Write-Host "==== [4/8] list + normalization ====" -ForegroundColor Cyan

    $r = Invoke-DVM @("list")
    Assert-Eq "dvm list exit=0" 0 $r.ExitCode
    Assert-Contains "list shows group jdk" $r.Out "jdk"
    Assert-Contains "list shows normalized 21.0.10 (no jdk- prefix)" $r.Out "21.0.10"
    Assert-Contains "list shows normalized 17.0.8" $r.Out "17.0.8"
    Assert-Contains "list shows group python" $r.Out "python"
    Assert-Contains "list shows normalized 3.12.4 (no python- prefix)" $r.Out "3.12.4"
    Assert-Contains "list shows group node" $r.Out "node"
    Assert-Contains "list shows 20.11.0 (non-prefixed kept as-is)" $r.Out "20.11.0"
    Assert-NotContains "list does NOT leak raw jdk-21.0.10 text" $r.Out "jdk-21.0.10"

    # =========================================================================
    # SECTION 5 - dvm use: 4-tier matching + short version prefix  (9 assertions)
    # =========================================================================
    Write-Host ""
    Write-Host "==== [5/8] use / current (4-tier resolve + shim ensure) ====" -ForegroundColor Cyan

    # 5a. use jdk@jdk-21 (DirName prefix priority 4) => resolves to 21.0.10
    $r = Invoke-DVM @("use", "jdk@jdk-21")
    Assert-Eq "use jdk@jdk-21 (DirName prefix) exit=0" 0 $r.ExitCode
    Assert-Contains "use prints Now using + normalized version 21.0.10" $r.Out "Now using: jdk 21.0.10"
    Assert-Contains "use prints Ensured binmap entries and shims (first-time ensure)" $r.Out "Ensured binmap entries and shims"

    # 5b. re-run use same target -> idempotent ensure
    $r = Invoke-DVM @("use", "jdk", "21")
    Assert-Eq "use jdk 21 (two-arg form, Version prefix) exit=0" 0 $r.ExitCode
    Assert-Contains "two-arg use resolves to 21.0.10" $r.Out "Now using: jdk 21.0.10"
    Assert-Contains "ensure reports already in sync (idempotent)" $r.Out "already in sync"

    # 5c. use exact normalized version
    $r = Invoke-DVM @("use", "jdk@17.0.8")
    Assert-Eq "use jdk@17.0.8 (Version exact) exit=0" 0 $r.ExitCode
    Assert-Contains "use resolves to exact 17.0.8" $r.Out "Now using: jdk 17.0.8"

    # 5d. use exact DirName jdk-17.0.8 -> resolves to 17.0.8 (priority 2)
    $r = Invoke-DVM @("use", "jdk@jdk-17.0.8")
    Assert-Eq "use jdk@jdk-17.0.8 (DirName exact) exit=0" 0 $r.ExitCode
    Assert-Contains "DirName exact yields normalized 17.0.8" $r.Out "Now using: jdk 17.0.8"

    # =========================================================================
    # SECTION 6 - dvm current + state.json + binmap + shims after use
    #            (12 assertions)
    # =========================================================================
    Write-Host ""
    Write-Host "==== [6/8] current / state / binmap / shims ====" -ForegroundColor Cyan

    $r = Invoke-DVM @("current", "jdk")
    Assert-Eq "current jdk exit=0" 0 $r.ExitCode
    Assert-Contains "current jdk shows tool + normalized version" $r.Out "jdk 17.0.8"

    # Activate node as well -> multi-tool state
    $r = Invoke-DVM @("use", "node", "20.11")
    Assert-Eq "use node 20.11 (prefix) exit=0" 0 $r.ExitCode
    Assert-Contains "node resolves to 20.11.0" $r.Out "Now using: node 20.11.0"

    $r = Invoke-DVM @("current")
    Assert-Eq "current (all) exit=0" 0 $r.ExitCode
    Assert-Contains "current all includes jdk" $r.Out "jdk 17.0.8"
    Assert-Contains "current all includes node" $r.Out "node 20.11.0"

    # state.json on disk
    $stateRaw = Get-Content $STATE_FILE -Raw
    Assert-Contains "state.json has jdk=17.0.8" $stateRaw '"jdk": "17.0.8"'
    Assert-Contains "state.json has node=20.11.0" $stateRaw '"node": "20.11.0"'

    # binmap.json has java/javac/jar -> jdk; node/npm -> node
    $bmRaw = Get-Content $BINMAP_FILE -Raw
    Assert-Contains "binmap java->jdk" $bmRaw '"java": "jdk"'
    Assert-Contains "binmap javac->jdk" $bmRaw '"javac": "jdk"'
    Assert-Contains "binmap jar->jdk"   $bmRaw '"jar": "jdk"'
    Assert-Contains "binmap node->node" $bmRaw '"node": "node"'
    Assert-Contains "binmap npm->node"  $bmRaw '"npm": "node"'

    # shims exist
    Assert-Exists "shim java.exe generated"  (Join-Path $SHIMS "java.exe")
    Assert-Exists "shim javac.exe generated" (Join-Path $SHIMS "javac.exe")
    Assert-Exists "shim jar.exe generated"   (Join-Path $SHIMS "jar.exe")
    Assert-Exists "shim node.exe generated"  (Join-Path $SHIMS "node.exe")
    Assert-Exists "shim npm.exe generated"   (Join-Path $SHIMS "npm.exe")

    # dvm shim list echoes them
    $r = Invoke-DVM @("shim", "list")
    Assert-Eq "shim list exit=0" 0 $r.ExitCode
    Assert-Contains "shim list includes java" $r.Out "java"
    Assert-Contains "shim list includes node" $r.Out "node"

    # =========================================================================
    # SECTION 7 - prune dry-run + force + clean  (9 assertions)
    # =========================================================================
    Write-Host ""
    Write-Host "==== [7/8] prune + clean ====" -ForegroundColor Cyan

    # jdk has 17.0.8 (active) + 21.0.10 (idle). keep=2 -> both kept, nothing to remove
    $r = Invoke-DVM @("prune", "jdk")
    Assert-Eq "prune jdk (dry-run, keep=2) exit=0" 0 $r.ExitCode
    Assert-Contains "prune jdk dry-run reports DRY-RUN" $r.Out "DRY-RUN"
    Assert-Contains "prune jdk: nothing to remove (keep=2 + active protects 17)" $r.Out "Nothing to remove"

    # keep=1 dry-run: 21.0.10 is idle older-newest? Actually 21.0.10 > 17.0.8,
    # so keep=1 keeps 21.0.10 (newest) PLUS 17.0.8 (active) => still nothing.
    # So drop python to make an unambiguous remove candidate first.
    # Activate jdk@21.0.10 to make 17.0.8 purely idle so keep=1 yields 1 remove.
    $null = Invoke-DVM @("use", "jdk@21.0.10")
    $r = Invoke-DVM @("prune", "jdk", "--keep", "1")
    Assert-Eq "prune jdk --keep 1 dry-run exit=0" 0 $r.ExitCode
    Assert-Contains "prune dry-run lists 17.0.8 WOULD REMOVE" $r.Out "jdk@17.0.8"
    Assert-Contains "prune dry-run still says DRY-RUN not APPLIED" $r.Out "DRY-RUN"

    $r = Invoke-DVM @("prune", "jdk", "--keep", "1", "--force")
    Assert-Eq "prune jdk --keep 1 --force exit=0" 0 $r.ExitCode
    Assert-Contains "prune force reports APPLIED" $r.Out "APPLIED"
    Assert-Contains "prune force lists jdk@17.0.8 REMOVED" $r.Out "jdk@17.0.8"
    Assert-NotExists "prune force really deleted jdk/jdk-17.0.8" `
        (Join-Path $RUNTIMES "jdk/jdk-17.0.8")

    # clean cache dry-run (empty cache -> nothing to do is acceptable)
    $r = Invoke-DVM @("clean", "cache")
    Assert-Eq "clean cache dry-run exit=0" 0 $r.ExitCode
    Assert-Contains "clean cache reports DRY-RUN" $r.Out "DRY-RUN"

    # clean shims force -> shims dir empty or file removed
    $r = Invoke-DVM @("clean", "shims", "-f")
    Assert-Eq "clean shims -f exit=0" 0 $r.ExitCode
    Assert-Contains "clean shims force APPLIED" $r.Out "APPLIED"
    # java shim (one of the 3 for jdk) should be gone
    Assert-NotExists "clean shims -f removed java.exe" (Join-Path $SHIMS "java.exe")

    # =========================================================================
    # SECTION 8 - collision detection (T6) + negative cases  (11 assertions)
    # =========================================================================
    Write-Host ""
    Write-Host "==== [8/8] collisions + negative paths ====" -ForegroundColor Cyan

    # 8a. Conflict: create both jdk/21.0.10 (normalized already) and jdk/jdk-21.0.10.
    #     After normalize both yield Version=21.0.10 -> scan must fail.
    New-FakeRuntime -Tool "jdk" -DirName "21.0.10" -ExecNames @("java", "javac", "jar")
    # Sanity: now we have both dirs
    Assert-Exists "collision setup: jdk/jdk-21.0.10 exists" (Join-Path $RUNTIMES "jdk/jdk-21.0.10")
    Assert-Exists "collision setup: jdk/21.0.10 exists"     (Join-Path $RUNTIMES "jdk/21.0.10")

    $r = Invoke-DVM @("list")
    Assert-Eq "dvm list under collision exits non-zero" 1 $r.ExitCode
    Assert-Contains "list error mentions conflict keywords" $r.Out "规范化版本冲突"

    $r = Invoke-DVM @("use", "jdk", "21")
    Assert-Eq "use under collision exits non-zero" 1 $r.ExitCode

    # 8b. Remove the conflicting dir and verify everything recovers
    Remove-Item -Recurse -Force (Join-Path $RUNTIMES "jdk/21.0.10")
    $r = Invoke-DVM @("list")
    Assert-Eq "after removing conflict, list works again (exit 0)" 0 $r.ExitCode
    Assert-Contains "post-conflict list still shows jdk group" $r.Out "jdk"

    # 8c. use with non-existent version errors
    $r = Invoke-DVM @("use", "jdk@99.99.99")
    Assert-Eq "use nonexistent version -> non-zero" 1 $r.ExitCode
    Assert-Contains "use nonexistent: message contains runtime not installed" $r.Out "运行时未安装"

    # 8d. install without registry set fails cleanly (we previously set one)
    #     -> use a new temporary config scenario: just ensure install tool@x
    #        without manifest path doesn't panic. We already have a registry, so
    #        we do a different negative: uninstall active version refusal.
    $r = Invoke-DVM @("current", "noSuchTool")
    Assert-Eq "current noSuchTool exit=0" 0 $r.ExitCode
    Assert-Contains "current noSuchTool -> No active version" $r.Out "No active version for noSuchTool"

    $r = Invoke-DVM @("prune", "jdk", "jdk@21", "--all")
    Assert-Eq "prune conflicting flags (tool + --all) -> non-zero" 1 $r.ExitCode

    # =========================================================================
    # FINAL SUMMARY
    # =========================================================================
    Write-Host ""
    Write-Host "==================== SMOKE SUMMARY ====================" -ForegroundColor Cyan
    Write-Host ("  PASSED : $PASS_COUNT") -ForegroundColor Green
    Write-Host ("  FAILED : $FAIL_COUNT") -ForegroundColor $(if ($FAIL_COUNT -eq 0) {"Green"} else {"Red"})
    if ($FAIL_COUNT -eq 0) {
        Write-Host "ALL SMOKE TESTS PASSED." -ForegroundColor Green
        # Remove sandbox on full pass
        Remove-Item -Recurse -Force $SANDBOX -ErrorAction SilentlyContinue
        exit 0
    } else {
        Write-Host ("SANDBOX KEPT FOR INSPECTION: " + $SANDBOX) -ForegroundColor Yellow
        exit 1
    }
} catch {
    Write-Host ("FATAL: " + $_.Exception.Message) -ForegroundColor Red
    Write-Host $_.ScriptStackTrace -ForegroundColor DarkRed
    Write-Host ("SANDBOX KEPT FOR INSPECTION: " + $SANDBOX) -ForegroundColor Yellow
    exit 2
}
