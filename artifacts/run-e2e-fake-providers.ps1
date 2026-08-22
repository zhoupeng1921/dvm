# DVM end-to-end YAML-provider test (PowerShell 5+ / Windows)
#
# What it does:
#   1. Build THREE real zip payloads in-memory, each mimicking a real release:
#        a) jdk:     jdk-21.0.2/bin/{java.exe,javac.exe}    (home=. means we accept the zip's nested dir)
#        b) maven:   apache-maven-3.9.16/bin/mvn.cmd        (home=apache-maven-3.9.16 offset)
#        c) go:      go/bin/{go.exe,gofmt.exe}              (home=go offset)
#   2. Write a LOCAL YAML provider directory (3 files) with URLs that
#      point to a localhost HTTP listener (no legacy TOML manifest, no registry.url).
#   3. Start an HttpListener on 127.0.0.1:<port> that serves the three zips
#      with 200 + correct bytes (sha256 present in YAML).
#   4. In an isolated sandbox HOME, run:
#        dvm init
#        dvm provider add <local-provider-dir>
#        dvm provider list --fetch          -> should aggregate 3 tools / versions
#        dvm registry list                  -> aggregator listing matches
#        dvm install jdk@21.0.2
#        dvm install maven@3.9.16
#        dvm install go@1.24.6
#        dvm list                           -> 3 tools with correct versions
#        cache/downloads/ contains 3 zips   (cache reuse layer)
#        shims + binmap entries present for java/mvn/go
#
# Total assertions: 9. Exit 0 = pass, non-zero = first failure.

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
$SANDBOX = Join-Path $env:TEMP ("_dvm_e2eprov_" + [guid]::NewGuid().ToString("N").Substring(0, 10))
New-Item -ItemType Directory -Force $SANDBOX | Out-Null
$env:HOME = $SANDBOX
$env:USERPROFILE = $SANDBOX

$DVM_ROOT    = Join-Path $SANDBOX ".dvm"
$RUNTIMES    = Join-Path $DVM_ROOT "runtimes"
$SHIMS       = Join-Path $DVM_ROOT "shims"
$CACHE       = Join-Path $DVM_ROOT "cache"
$DOWNLOADS   = Join-Path $CACHE "downloads"
$STATE_FILE  = Join-Path $DVM_ROOT "state.json"
$BINMAP_FILE = Join-Path $DVM_ROOT "binmap.json"

# Local YAML provider dir (absolute path, passed to `dvm provider add`)
$PROVIDER_DIR = Join-Path $SANDBOX "registry"
New-Item -ItemType Directory -Force $PROVIDER_DIR | Out-Null

# Scratch files (written here so the listener process can read them)
$JDK_ZIP   = Join-Path $SANDBOX "_jdk.zip"
$MVN_ZIP   = Join-Path $SANDBOX "_maven.zip"
$GO_ZIP    = Join-Path $SANDBOX "_go.zip"
$LISTENER_PATH = Join-Path $SANDBOX "_prov_listener.ps1"

$FAIL_COUNT = 0
$PASS_COUNT = 0

function Assert-Eq {
    param([string]$Name, [object]$Expected, [object]$Actual)
    if ($Actual -eq $Expected) {
        $script:PASS_COUNT++
        Write-Host ("  [PASS #" + $script:PASS_COUNT + "] " + $Name) -ForegroundColor Green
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
        Write-Host ("  [PASS #" + $script:PASS_COUNT + "] " + $Name) -ForegroundColor Green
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
        Write-Host ("  [PASS #" + $script:PASS_COUNT + "] " + $Name) -ForegroundColor Green
        return
    }
    $script:FAIL_COUNT++
    Write-Host ("  [FAIL #" + $script:FAIL_COUNT + "] " + $Name) -ForegroundColor Red
    Write-Host ("       expected path to exist: $Path") -ForegroundColor Red
}
function Invoke-DVM {
    param([string[]]$CmdArgs)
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
        $done = $proc.WaitForExit(120000)
        if (-not $done) { try { $proc.Kill() } catch { } }
        $proc.WaitForExit()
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

function New-ZipFromStage {
    param([string]$StageDir, [string]$OutZip)
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    if (Test-Path $OutZip) { Remove-Item $OutZip -Force }
    [System.IO.Compression.ZipFile]::CreateFromDirectory($StageDir, $OutZip)
    return [System.IO.File]::ReadAllBytes($OutZip)
}
function Get-Sha256Hex {
    param([byte[]]$Bytes)
    $sha = [System.Security.Cryptography.SHA256]::Create()
    $h = $sha.ComputeHash($Bytes)
    return -join ($h | ForEach-Object { $_.ToString("x2") })
}

try {
    Write-Host ("[e2e-providers] DVM     : " + $DVM) -ForegroundColor Cyan
    Write-Host ("[e2e-providers] Sandbox : " + $SANDBOX) -ForegroundColor Cyan

    Write-Host ""
    Write-Host "==== [setup] craft 3 fake zips ====" -ForegroundColor Cyan
    $MZ = [byte[]](0x4D, 0x5A, 0x00, 0x00, 0x01, 0x02, 0x03, 0x04)
    $BATCH_STUB = [byte[]](0x40, 0x65, 0x63, 0x68, 0x6F, 0x20, 0x6F, 0x66, 0x66)  # "@echo off" bytes, just bytes

    # --- JDK zip: jdk-21.0.2/bin/{java,javac}.exe (nested dir name matches release) ---
    $stage = Join-Path $SANDBOX "_zip_jdk"
    $binD  = Join-Path $stage "jdk-21.0.2\bin"
    New-Item -ItemType Directory -Force $binD | Out-Null
    [System.IO.File]::WriteAllBytes((Join-Path $binD "java.exe"), $MZ)
    [System.IO.File]::WriteAllBytes((Join-Path $binD "javac.exe"), $MZ)
    $jdkBytes = New-ZipFromStage -StageDir $stage -OutZip $JDK_ZIP
    Remove-Item -Recurse -Force $stage
    $jdkSha = Get-Sha256Hex $jdkBytes

    # --- Maven zip: apache-maven-3.9.16/bin/mvn.cmd + mvnDebug.cmd (home offset needed) ---
    $stage = Join-Path $SANDBOX "_zip_mvn"
    $binD  = Join-Path $stage "apache-maven-3.9.16\bin"
    New-Item -ItemType Directory -Force $binD | Out-Null
    [System.IO.File]::WriteAllBytes((Join-Path $binD "mvn.cmd"), $BATCH_STUB)
    [System.IO.File]::WriteAllBytes((Join-Path $binD "mvnDebug.cmd"), $BATCH_STUB)
    $mvnBytes = New-ZipFromStage -StageDir $stage -OutZip $MVN_ZIP
    Remove-Item -Recurse -Force $stage
    $mvnSha = Get-Sha256Hex $mvnBytes

    # --- Go zip: go/bin/go.exe, go/bin/gofmt.exe (home=go offset needed) ---
    $stage = Join-Path $SANDBOX "_zip_go"
    $binD  = Join-Path $stage "go\bin"
    New-Item -ItemType Directory -Force $binD | Out-Null
    [System.IO.File]::WriteAllBytes((Join-Path $binD "go.exe"), $MZ)
    [System.IO.File]::WriteAllBytes((Join-Path $binD "gofmt.exe"), $MZ)
    $goBytes = New-ZipFromStage -StageDir $stage -OutZip $GO_ZIP
    Remove-Item -Recurse -Force $stage
    $goSha = Get-Sha256Hex $goBytes

    Write-Host ("[e2e-providers] jdk sha256 head   = " + $jdkSha.Substring(0,12) + "...") -ForegroundColor DarkGray
    Write-Host ("[e2e-providers] maven sha256 head = " + $mvnSha.Substring(0,12) + "...") -ForegroundColor DarkGray
    Write-Host ("[e2e-providers] go sha256 head    = " + $goSha.Substring(0,12) + "...") -ForegroundColor DarkGray

    # =========================================================================
    # B) Free TCP port + write YAML providers + listener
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

    # Write YAML providers.  Binaries always use list form (- item) per schema.
    $jdkYAML = @"
name: jdk
versions:
  "21.0.2":
    platform:
      windows-x64:
        url: $BASE/jdk-21.0.2.zip
        sha256: $jdkSha
        archive: zip
        home: jdk-21.0.2
        bin:
          - bin/java.exe
          - bin/javac.exe
"@
    $mvnYAML = @"
name: maven
versions:
  "3.9.16":
    platform:
      windows-x64:
        url: $BASE/apache-maven-3.9.16-bin.zip
        sha256: $mvnSha
        archive: zip
        home: apache-maven-3.9.16
        bin:
          - bin/mvn.cmd
          - bin/mvnDebug.cmd
"@
    $goYAML = @"
name: go
versions:
  "1.24.6":
    platform:
      windows-x64:
        url: $BASE/go1.24.6.windows-amd64.zip
        sha256: $goSha
        archive: zip
        home: go
        bin:
          - bin/go.exe
          - bin/gofmt.exe
"@
    $utf8NoBom = New-Object System.Text.UTF8Encoding $false
    [System.IO.File]::WriteAllText((Join-Path $PROVIDER_DIR "jdk.yaml"),   $jdkYAML, $utf8NoBom)
    [System.IO.File]::WriteAllText((Join-Path $PROVIDER_DIR "maven.yaml"), $mvnYAML, $utf8NoBom)
    [System.IO.File]::WriteAllText((Join-Path $PROVIDER_DIR "go.yaml"),    $goYAML,  $utf8NoBom)
    Write-Host ("[e2e-providers] provider dir = " + $PROVIDER_DIR) -ForegroundColor DarkGray

    # Listener serves three zip routes only (YAML itself is on local disk, not HTTP).
    $LISTENER_CODE = @"
`$ErrorActionPreference = 'Stop'
`$JdkBytes  = [System.IO.File]::ReadAllBytes('$JDK_ZIP')
`$MvnBytes  = [System.IO.File]::ReadAllBytes('$MVN_ZIP')
`$GoBytes   = [System.IO.File]::ReadAllBytes('$GO_ZIP')
`$Base      = '$BASE/'
`$listener  = New-Object System.Net.HttpListener
`$listener.Prefixes.Add(`$Base)
`$listener.Start()
Write-Host ('LISTENING ' + `$Base)
for (`$i = 0; `$i -lt 64; `$i++) {
    try { `$ctx = `$listener.GetContext() } catch { break }
    `$req  = `$ctx.Request
    `$resp = `$ctx.Response
    try {
        `$p = `$req.Url.AbsolutePath
        switch -Exact (`$p) {
            '/jdk-21.0.2.zip' {
                `$resp.ContentType = 'application/zip'
                `$resp.ContentLength64 = `$JdkBytes.Length
                `$resp.OutputStream.Write(`$JdkBytes, 0, `$JdkBytes.Length)
            }
            '/apache-maven-3.9.16-bin.zip' {
                `$resp.ContentType = 'application/zip'
                `$resp.ContentLength64 = `$MvnBytes.Length
                `$resp.OutputStream.Write(`$MvnBytes, 0, `$MvnBytes.Length)
            }
            '/go1.24.6.windows-amd64.zip' {
                `$resp.ContentType = 'application/zip'
                `$resp.ContentLength64 = `$GoBytes.Length
                `$resp.OutputStream.Write(`$GoBytes, 0, `$GoBytes.Length)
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
    [System.IO.File]::WriteAllText($LISTENER_PATH, $LISTENER_CODE, $utf8NoBom)

    $listenerProc = Start-Process `
        -FilePath powershell.exe `
        -ArgumentList @("-NoProfile", "-ExecutionPolicy", "Bypass", "-File", $LISTENER_PATH) `
        -NoNewWindow `
        -PassThru `
        -RedirectStandardOutput (Join-Path $SANDBOX "_prov_listener.stdout.log") `
        -RedirectStandardError  (Join-Path $SANDBOX "_prov_listener.stderr.log")

    $logPath = Join-Path $SANDBOX "_prov_listener.stdout.log"
    $READY = $false
    for ($s = 0; $s -lt 60; $s++) {
        Start-Sleep -Milliseconds 250
        if ($listenerProc.HasExited) { break }
        if (Test-Path $logPath) {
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
        throw "Fake YAML provider HTTP listener did not become ready within 15s. Log: $logPath"
    }
    Start-Sleep -Milliseconds 200

    # =========================================================================
    # C) Drive DVM
    # =========================================================================
    Write-Host ""
    Write-Host "==== [drive] init -> provider add -> list/install 3 tools -> on-disk verify ====" -ForegroundColor Cyan

    $r = Invoke-DVM @("init")
    Assert-Eq "T8 #1: dvm init exit=0" 0 $r.ExitCode

    # Register the local YAML provider dir (absolute path, should be preserved as-is)
    $r = Invoke-DVM @("provider", "add", $PROVIDER_DIR)
    Assert-Eq "T8 #2: dvm provider add exit=0" 0 $r.ExitCode
    Assert-Contains "T8 #2b: output echoes Added provider" $r.Out "Added provider:"

    # Duplicate add must be rejected (dedup behaviour)
    $r = Invoke-DVM @("provider", "add", $PROVIDER_DIR)
    Assert-Eq "T8 #3: duplicate provider add fails (!=0)" 1 $r.ExitCode

    # provider list --fetch should aggregate jdk/maven/go
    $r = Invoke-DVM @("provider", "list", "--fetch")
    Assert-Eq "T8 #4: dvm provider list --fetch exit=0" 0 $r.ExitCode
    foreach ($needle in @("jdk:", "maven:", "go:")) {
        Assert-Contains ("T8 #4b: aggregated tools include " + $needle) $r.Out $needle
    }

    # registry list should produce same tool rows via aggregator
    $r = Invoke-DVM @("registry", "list")
    Assert-Eq "T8 #5: dvm registry list exit=0" 0 $r.ExitCode
    foreach ($needle in @("jdk: 21.0.2", "maven: 3.9.16", "go: 1.24.6")) {
        Assert-Contains ("T8 #5b: registry list includes " + $needle) $r.Out $needle
    }

    # Install three tools
    foreach ($spec in @("jdk@21.0.2", "maven@3.9.16", "go@1.24.6")) {
        $r = Invoke-DVM @("install", $spec)
        Assert-Eq ("T8 #" + (6 + $script:FAIL_COUNT) + ": dvm install $spec exit=0") 0 $r.ExitCode
        Assert-Contains ("T8 #" + (6 + $script:FAIL_COUNT) + "b: install prints Installed: " + $spec) $r.Out ("Installed: " + $spec)
    }

    # 9th block: runtime dirs exist at canonical paths (home offset yields flat home dirs)
    Assert-Exists "T8 #9a: runtimes/jdk/21.0.2 exists (home=jdk-21.0.2 -> bin/java.exe)" (Join-Path $RUNTIMES "jdk\21.0.2\bin\java.exe")
    Assert-Exists "T8 #9b: runtimes/maven/3.9.16/bin/mvn.cmd exists via home offset"         (Join-Path $RUNTIMES "maven\3.9.16\bin\mvn.cmd")
    Assert-Exists "T8 #9c: runtimes/go/1.24.6/bin/go.exe exists via home offset"             (Join-Path $RUNTIMES "go\1.24.6\bin\go.exe")

    # Cache/downloads should contain 3 zip files at the end of install chain
    if (Test-Path $DOWNLOADS) {
        $cacheZips = @(Get-ChildItem $DOWNLOADS -Recurse -File -ErrorAction SilentlyContinue | Where-Object { $_.Extension -eq ".zip" })
    } else {
        $cacheZips = @()
    }
    Assert-Eq "T8 #10: cache/downloads/ contains 3 zips (3 install calls)" 3 $cacheZips.Count

    # `dvm list` shows 3 tools with versions
    $r = Invoke-DVM @("list")
    Assert-Eq "T8 #11: dvm list exit=0" 0 $r.ExitCode
    foreach ($needle in @("jdk", "21.0.2", "maven", "3.9.16", "go", "1.24.6")) {
        Assert-Contains ("T8 #11b: dvm list includes " + $needle) $r.Out $needle
    }

    # shims + binmap: 6 executables total (jdk 2 + mvn 2 + go 2). DVM shims always produce .exe
    # regardless of original archive extension (mvn.cmd -> mvn.exe shim), so we assert .exe only.
    Assert-Exists "T8 #12a: shims/java.exe"     (Join-Path $SHIMS "java.exe")
    Assert-Exists "T8 #12b1: shims/javac.exe"    (Join-Path $SHIMS "javac.exe")
    Assert-Exists "T8 #12b2: shims/mvn.exe"      (Join-Path $SHIMS "mvn.exe")
    Assert-Exists "T8 #12b3: shims/mvnDebug.exe" (Join-Path $SHIMS "mvnDebug.exe")
    Assert-Exists "T8 #12c1: shims/go.exe"       (Join-Path $SHIMS "go.exe")
    Assert-Exists "T8 #12c2: shims/gofmt.exe"    (Join-Path $SHIMS "gofmt.exe")
    $bmRaw = if (Test-Path $BINMAP_FILE) { Get-Content $BINMAP_FILE -Raw } else { "" }
    foreach ($needle in @('"java": "jdk"', '"mvn": "maven"', '"go": "go"')) {
        Assert-Contains ("T8 #12d: binmap includes " + $needle) $bmRaw $needle
    }

    # =========================================================================
    # FINAL SUMMARY
    # =========================================================================
    Write-Host ""
    Write-Host "================ E2E (PROVIDERS) SUMMARY ================" -ForegroundColor Cyan
    Write-Host ("  PASSED : $PASS_COUNT") -ForegroundColor Green
    Write-Host ("  FAILED : $FAIL_COUNT") -ForegroundColor $(if ($FAIL_COUNT -eq 0) {"Green"} else {"Red"})
    if ($FAIL_COUNT -eq 0) {
        Write-Host "ALL E2E PROVIDER TESTS PASSED." -ForegroundColor Green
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
    try {
        if ($listenerProc -and -not $listenerProc.HasExited) {
            Stop-Process -Id $listenerProc.Id -Force -ErrorAction SilentlyContinue
        }
    } catch {}
    Write-Host ("SANDBOX KEPT FOR INSPECTION: " + $SANDBOX) -ForegroundColor Yellow
    exit 2
}
