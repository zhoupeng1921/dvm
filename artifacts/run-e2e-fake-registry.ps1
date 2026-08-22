# DVM end-to-end fake-registry test (PowerShell 5+ / Windows)
#
# What it does:
#   1. Pick a free localhost port, write a tiny fake _manifest.toml and a
#      real zip archive (fake JDK with bin/java.exe, bin/javac.exe stubs).
#   2. Start a local HttpListener on http://127.0.0.1:<port>/ that serves:
#        GET /manifest.toml   -> the TOML manifest bytes
#        GET /jdk-21.0.2.zip  -> the zip bytes (with SHA-256 in manifest)
#   3. In an isolated sandbox HOME, run `dvm init`,
#      `dvm registry set http://127.0.0.1:<port>/manifest.toml`,
#      then `dvm install jdk@21.0.2`.
#   4. Assert the full HTTP chain: manifest fetch -> zip download -> extract
#      to runtimes/jdk/jdk-21.0.2 (note prefixed directory name inside zip =>
#      Version normalization to 21.0.2) -> cache file present ->
#      binmap entries java/javac -> jdk -> shims generated ->
#      `dvm use jdk@21` resolves & writes state & prints ensure line.
#
# Total assertions: 10. Exit 0 = pass, non-zero = first failure.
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

# ---- 1. Sandbox + scratch dir ----
$SANDBOX = Join-Path $env:TEMP ("_dvm_e2e_" + [guid]::NewGuid().ToString("N").Substring(0, 10))
New-Item -ItemType Directory -Force $SANDBOX | Out-Null
$env:HOME = $SANDBOX
$env:USERPROFILE = $SANDBOX

$DVM_ROOT    = Join-Path $SANDBOX ".dvm"
$RUNTIMES    = Join-Path $DVM_ROOT "runtimes"
$SHIMS       = Join-Path $DVM_ROOT "shims"
$CACHE       = Join-Path $DVM_ROOT "cache"
$STATE_FILE  = Join-Path $DVM_ROOT "state.json"
$BINMAP_FILE = Join-Path $DVM_ROOT "binmap.json"

# Scratch files next to the listener (will be cleaned via sandbox on full pass)
$MANIFEST_PATH = Join-Path $SANDBOX "_manifest.toml"
$ZIP_PATH      = Join-Path $SANDBOX "_jdk.zip"
$LISTENER_PATH = Join-Path $SANDBOX "_listener.ps1"

$FAIL_COUNT = 0
$PASS_COUNT = 0

function Assert-Eq {
    param([string]$Name, [object]$Expected, [object]$Actual)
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
    param([string]$Name, [string]$Haystack, [string]$Needle)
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
function Assert-Exists {
    param([string]$Name, [string]$Path)
    if (Test-Path $Path) {
        $script:PASS_COUNT++
        Write-Host ("  [PASS #$script:PASS_COUNT] " + $Name) -ForegroundColor Green
        return
    }
    $script:FAIL_COUNT++
    Write-Host ("  [FAIL #" + $script:FAIL_COUNT + "] " + $Name) -ForegroundColor Red
    Write-Host ("       expected path to exist: $Path") -ForegroundColor Red
}
function Invoke-DVM {
    param([string[]]$CmdArgs)
    # Spawn dvm.exe through System.Diagnostics.Process with redirected,
    # independently UTF-8-decoded stdout/stderr streams.  PowerShell 5.1 on
    # CP936/GBK Chinese Windows cannot reliably decode Go's UTF-8 byte output
    # via `& dvm.exe 2>&1` because it uses the host Console.OutputEncoding
    # (= GBK) to interpret those bytes, yielding mojibake for any non-ASCII
    # character.  ProcessStartInfo.Standard{Output,Error}Encoding bypasses
    # that entire host-encoding layer and also avoids LASTEXITCODE pollution
    # from unrelated `chcp.com` side effects.
    #
    # Streams are drained with parallel ReadToEndAsync() tasks instead of
    # OutputDataReceived / ErrorDataReceived events, because
    # Register-ObjectEvent's -Action runs in a separate runspace on PS5.1
    # and captured state (-MessageData) is not reliably reflected back to
    # the caller (output silently comes back as "").
    $utf8 = New-Object System.Text.UTF8Encoding $false

    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName               = $DVM
    $psi.Arguments              = ($CmdArgs | ForEach-Object {
        if ($_ -match '[\s"]') { '"' + ($_ -replace '"', '\"') + '"' } else { $_ }
    }) -join ' '
    $psi.WorkingDirectory       = $SANDBOX
    $psi.UseShellExecute        = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError  = $true
    $psi.StandardOutputEncoding = $utf8
    $psi.StandardErrorEncoding  = $utf8
    $psi.CreateNoWindow         = $true

    $proc  = New-Object System.Diagnostics.Process
    $proc.StartInfo = $psi
    try {
        [void]$proc.Start()
        $outTask = $proc.StandardOutput.ReadToEndAsync()
        $errTask = $proc.StandardError.ReadToEndAsync()
        # E2E exercises HTTP loopback downloads; allow 120s per call.
        $done = $proc.WaitForExit(120000)
        if (-not $done) { try { $proc.Kill() } catch { } }
        $proc.WaitForExit()   # ensure stream state flushed post-signal
        try { [System.Threading.Tasks.Task]::WaitAll($outTask, $errTask, 5000) } catch { }
        $realExit = $proc.ExitCode
        $outText  = if ($outTask.IsCompleted) { $outTask.Result } else { '' }
        $errText  = if ($errTask.IsCompleted) { $errTask.Result } else { '' }
    } finally {
        if ($proc) { $proc.Dispose() }
    }
    $combined = ($outText + $errText).TrimEnd()
    if (-not $done) {
        throw "dvm invocation timed out after 120s: $($psi.Arguments)`n$combined"
    }
    return [pscustomobject]@{ ExitCode = $realExit; Out = $combined }
}

try {
    Write-Host ("[e2e] DVM     : " + $DVM) -ForegroundColor Cyan
    Write-Host ("[e2e] Sandbox : " + $SANDBOX) -ForegroundColor Cyan

    # =========================================================================
    # A) Build a real zip: root folder "jdk-21.0.2/bin/" with java.exe/javac.exe
    # =========================================================================
    Write-Host ""
    Write-Host "==== [setup] craft fake jdk zip + manifest ====" -ForegroundColor Cyan

    $ZipStageRoot = Join-Path $SANDBOX "_zip_stage"
    $ZipStageBin  = Join-Path $ZipStageRoot "jdk-21.0.2\bin"
    New-Item -ItemType Directory -Force $ZipStageBin | Out-Null
    $MZ = [byte[]](0x4D, 0x5A, 0x00, 0x00, 0x01, 0x02, 0x03, 0x04)
    [System.IO.File]::WriteAllBytes((Join-Path $ZipStageBin "java.exe"),  $MZ)
    [System.IO.File]::WriteAllBytes((Join-Path $ZipStageBin "javac.exe"), $MZ)

    # Use System.IO.Compression.ZipFile to produce a zip with a single top-level
    # directory entry (so extractor yields runtimes/jdk/jdk-21.0.2/).
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    if (Test-Path $ZIP_PATH) { Remove-Item $ZIP_PATH -Force }
    [System.IO.Compression.ZipFile]::CreateFromDirectory($ZipStageRoot, $ZIP_PATH)
    Remove-Item -Recurse -Force $ZipStageRoot

    $zipBytes = [System.IO.File]::ReadAllBytes($ZIP_PATH)
    $sha = [System.Security.Cryptography.SHA256]::Create()
    $hashBytes = $sha.ComputeHash($zipBytes)
    $shaHex = -join ($hashBytes | ForEach-Object { $_.ToString("x2") })
    Write-Host ("[e2e] zip size = " + $zipBytes.Length + " bytes, sha256 = " + $shaHex.Substring(0,16) + "...") -ForegroundColor DarkGray

    # =========================================================================
    # B) Pick a free TCP port & write manifest + listener
    # =========================================================================
    function Get-FreePort {
        $listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, 0)
        $listener.Start()
        $port = ([System.Net.IPEndPoint]$listener.LocalEndpoint).Port
        $listener.Stop()
        return $port
    }
    $PORT = Get-FreePort
    $BASE = "http://127.0.0.1:$PORT"
    Write-Host ("[e2e] listener base URL = " + $BASE) -ForegroundColor DarkGray

    $MANIFEST_TOML = @"
[[runtimes]]
tool    = "jdk"
version = "21.0.2"
url     = "$BASE/jdk-21.0.2.zip"
sha256  = "$shaHex"
archive = "zip"
"@
    [System.IO.File]::WriteAllText($MANIFEST_PATH, $MANIFEST_TOML, [System.Text.UTF8Encoding]::new($false))

    # The listener is a separate PowerShell process that reads _manifest.toml
    # and _jdk.zip bytes once at startup, then responds to two routes.
    $LISTENER_CODE = @"
`$ErrorActionPreference = 'Stop'
`$ManifestBytes = [System.IO.File]::ReadAllBytes('$MANIFEST_PATH')
`$ZipBytes      = [System.IO.File]::ReadAllBytes('$ZIP_PATH')
`$Base          = '$BASE/'
`$listener = New-Object System.Net.HttpListener
`$listener.Prefixes.Add(`$Base)
`$listener.Start()
Write-Host ('LISTENING ' + `$Base)
`$max = 32
for (`$i = 0; `$i -lt `$max; `$i++) {
    try {
        `$ctx = `$listener.GetContext()
    } catch { break }
    `$req = `$ctx.Request
    `$resp = `$ctx.Response
    try {
        `$p = `$req.Url.AbsolutePath
        switch -Exact (`$p) {
            '/manifest.toml' {
                `$resp.ContentType = 'application/toml; charset=utf-8'
                `$resp.ContentLength64 = `$ManifestBytes.Length
                `$resp.OutputStream.Write(`$ManifestBytes, 0, `$ManifestBytes.Length)
            }
            '/jdk-21.0.2.zip' {
                `$resp.ContentType = 'application/zip'
                `$resp.ContentLength64 = `$ZipBytes.Length
                `$resp.OutputStream.Write(`$ZipBytes, 0, `$ZipBytes.Length)
            }
            default {
                `$resp.StatusCode = 404
                `$msg = [Text.Encoding]::UTF8.GetBytes('not found')
                `$resp.ContentLength64 = `$msg.Length
                `$resp.OutputStream.Write(`$msg, 0, `$msg.Length)
            }
        }
    } catch {
        Write-Host ('[listener err] ' + `$_.Exception.Message)
        try { `$resp.StatusCode = 500 } catch {}
    } finally {
        try { `$resp.OutputStream.Close() } catch {}
        try { `$resp.Close() } catch {}
    }
}
try { `$listener.Stop() } catch {}
"@
    [System.IO.File]::WriteAllText($LISTENER_PATH, $LISTENER_CODE, [System.Text.UTF8Encoding]::new($false))

    $listenerProc = Start-Process `
        -FilePath powershell.exe `
        -ArgumentList @("-NoProfile", "-ExecutionPolicy", "Bypass", "-File", $LISTENER_PATH) `
        -NoNewWindow `
        -PassThru `
        -RedirectStandardOutput (Join-Path $SANDBOX "_listener.stdout.log") `
        -RedirectStandardError  (Join-Path $SANDBOX "_listener.stderr.log")

    # Wait until LISTENING line shows up or we time out
    $READY = $false
    $logPath = Join-Path $SANDBOX "_listener.stdout.log"
    for ($s = 0; $s -lt 60; $s++) {
        Start-Sleep -Milliseconds 250
        if ($listenerProc.HasExited) { break }
        if (Test-Path $logPath) {
            # Open with FileShare.ReadWrite because the listener child process
            # still holds an exclusive write handle via Start-Process
            # -RedirectStandardOutput; a plain ReadAllText fails with "file
            # being used by another process". A few retries smooth out race
            # windows where the child has just acquired the handle but has not
            # yet flushed the LISTENING banner.
            $txt = ""
            for ($r = 0; $r -lt 4; $r++) {
                try {
                    $fs = [System.IO.File]::Open($logPath, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Read, [System.IO.FileShare]::ReadWrite)
                    try {
                        $reader = New-Object System.IO.StreamReader($fs, [System.Text.Encoding]::UTF8)
                        $txt = $reader.ReadToEnd()
                    } finally {
                        if ($reader) { $reader.Dispose() }
                        $fs.Dispose()
                    }
                    break
                } catch {
                    Start-Sleep -Milliseconds 60
                }
            }
            if ($txt.Contains("LISTENING")) { $READY = $true; break }
        }
    }
    if (-not $READY) {
        throw "Fake registry listener did not become ready within 15s. Logs: " +
              (Join-Path $SANDBOX "_listener.stdout.log")
    }
    # Tiny idle wait to guarantee socket backlog is open
    Start-Sleep -Milliseconds 200

    # =========================================================================
    # C) Drive DVM: init -> registry set -> registry list -> install -> verify
    # =========================================================================
    Write-Host ""
    Write-Host "==== [drive] init / registry / install / use / on-disk checks ====" -ForegroundColor Cyan

    $r = Invoke-DVM @("init")
    Assert-Eq "e2e #1: dvm init exit=0" 0 $r.ExitCode

    $r = Invoke-DVM @("registry", "set", "$BASE/manifest.toml")
    Assert-Eq "e2e #2: registry set exit=0" 0 $r.ExitCode

    $r = Invoke-DVM @("registry", "list")
    Assert-Eq "e2e #3: registry list (HTTP GET /manifest.toml) exit=0" 0 $r.ExitCode
    Assert-Contains "e2e #3b: registry list shows jdk: 21.0.2" $r.Out "jdk: 21.0.2"

    $r = Invoke-DVM @("install", "jdk@21.0.2")
    Assert-Eq "e2e #4: dvm install jdk@21.0.2 exit=0" 0 $r.ExitCode
    Assert-Contains "e2e #4b: install prints Installed: jdk@21.0.2" $r.Out "Installed: jdk@21.0.2"

    # Installer creates version directory using DirName=21.0.2 (from tool@version)
    # OR uses the inner zip folder name jdk-21.0.2 depending on extractor logic.
    # We accept either: Exists() has dual-channel resolution, and Scan normalizes
    # both to Version=21.0.2.  Therefore assert runtime path exists via one of:
    $installedDir1 = Join-Path $RUNTIMES "jdk\21.0.2"
    $installedDir2 = Join-Path $RUNTIMES "jdk\jdk-21.0.2"
    $installedOK = (Test-Path $installedDir1) -or (Test-Path $installedDir2)
    $displayPath = if (Test-Path $installedDir1) { $installedDir1 } else { $installedDir2 }
    Assert-Eq "e2e #5: extracted runtime dir exists (jdk/21.0.2 OR jdk/jdk-21.0.2)" $true $installedOK
    Write-Host ("         resolved runtime dir = " + $displayPath) -ForegroundColor DarkGray

    # bin/java.exe must exist under the runtime tree (from zip bin/ entries)
    $javaRuntime = @(
        (Join-Path $installedDir1 "bin\java.exe"),
        (Join-Path $installedDir2 "bin\java.exe")
    ) | Where-Object { Test-Path $_ } | Select-Object -First 1
    Assert-Eq "e2e #6: runtime bin/java.exe present after unzip" $true ($null -ne $javaRuntime)

    # Cache file present (downloader caches by URL hash / remote filename)
    $cacheZips = Get-ChildItem $CACHE -Recurse -File -ErrorAction SilentlyContinue |
                    Where-Object { $_.Extension -eq ".zip" }
    Assert-Eq "e2e #7: cache/ contains at least one .zip artifact" $true ($cacheZips.Count -ge 1)

    # binmap + shims: install already registers executables, so they should exist
    $bmRaw = if (Test-Path $BINMAP_FILE) { Get-Content $BINMAP_FILE -Raw } else { "" }
    Assert-Contains "e2e #8a: binmap has java->jdk" $bmRaw '"java": "jdk"'
    Assert-Contains "e2e #8b: binmap has javac->jdk" $bmRaw '"javac": "jdk"'

    Assert-Exists "e2e #9a: shims/java.exe exists" (Join-Path $SHIMS "java.exe")
    Assert-Exists "e2e #9b: shims/javac.exe exists" (Join-Path $SHIMS "javac.exe")

    # Use via short version -> writes state + ensure (idempotent or added)
    $r = Invoke-DVM @("use", "jdk", "21")
    Assert-Eq "e2e #10a: dvm use jdk 21 exit=0" 0 $r.ExitCode
    Assert-Contains "e2e #10b: use resolves Now using: jdk 21.0.2" $r.Out "Now using: jdk 21.0.2"

    $stateRaw = Get-Content $STATE_FILE -Raw
    Assert-Contains "e2e #10c: state.json has jdk active = 21.0.2 (normalized, no prefix)" $stateRaw '"jdk": "21.0.2"'

    # =========================================================================
    # FINAL SUMMARY
    # =========================================================================
    Write-Host ""
    Write-Host "==================== E2E SUMMARY ====================" -ForegroundColor Cyan
    Write-Host ("  PASSED : $PASS_COUNT") -ForegroundColor Green
    Write-Host ("  FAILED : $FAIL_COUNT") -ForegroundColor $(if ($FAIL_COUNT -eq 0) {"Green"} else {"Red"})
    if ($FAIL_COUNT -eq 0) {
        Write-Host "ALL E2E TESTS PASSED." -ForegroundColor Green
        try {
            if (-not $listenerProc.HasExited) { Stop-Process -Id $listenerProc.Id -Force -ErrorAction SilentlyContinue }
        } catch {}
        Remove-Item -Recurse -Force $SANDBOX -ErrorAction SilentlyContinue
        exit 0
    } else {
        Write-Host ("SANDBOX KEPT FOR INSPECTION: " + $SANDBOX) -ForegroundColor Yellow
        try {
            if (-not $listenerProc.HasExited) { Stop-Process -Id $listenerProc.Id -Force -ErrorAction SilentlyContinue }
        } catch {}
        exit 1
    }
} catch {
    Write-Host ("FATAL: " + $_.Exception.Message) -ForegroundColor Red
    Write-Host $_.ScriptStackTrace -ForegroundColor DarkRed
    # Best-effort tear-down
    try {
        if ($listenerProc -and -not $listenerProc.HasExited) {
            Stop-Process -Id $listenerProc.Id -Force -ErrorAction SilentlyContinue
        }
    } catch {}
    Write-Host ("SANDBOX KEPT FOR INSPECTION: " + $SANDBOX) -ForegroundColor Yellow
    exit 2
}
