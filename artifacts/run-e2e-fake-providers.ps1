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
function Assert-NotContains {
    param([string]$Name, [string]$Haystack, [string]$Needle)
    if (-not $Haystack -or -not $Haystack.Contains($Needle)) {
        $script:PASS_COUNT++
        Write-Host ("  [PASS #" + $script:PASS_COUNT + "] " + $Name) -ForegroundColor Green
        return
    }
    $script:FAIL_COUNT++
    Write-Host ("  [FAIL #" + $script:FAIL_COUNT + "] " + $Name) -ForegroundColor Red
    Write-Host ("       must NOT contain: $Needle") -ForegroundColor Red
    Write-Host ("       actual text   : $Haystack") -ForegroundColor Red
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
    Write-Host ("       path missing: $Path") -ForegroundColor Red
}
function Assert-NotExists {
    param([string]$Name, [string]$Path)
    if (-not (Test-Path $Path)) {
        $script:PASS_COUNT++
        Write-Host ("  [PASS #" + $script:PASS_COUNT + "] " + $Name) -ForegroundColor Green
        return
    }
    $script:FAIL_COUNT++
    Write-Host ("  [FAIL #" + $script:FAIL_COUNT + "] " + $Name) -ForegroundColor Red
    Write-Host ("       path unexpectedly exists: $Path") -ForegroundColor Red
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

# Invoke-Shim: 直接跑 shims/<name>.exe 这个 dvm 自拷贝；入口 basename != "dvm"
# 时 dvm.exe 会走 internal/shim.Router 路由分支而不是 CLI 子命令。
function Invoke-Shim {
    param(
        [string]$ExecName,
        [string[]]$ShimArgs = @()
    )
    $shimPath = Join-Path $SHIMS ($ExecName + ".exe")
    $utf8 = New-Object System.Text.UTF8Encoding $false
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName               = $shimPath
    $psi.Arguments              = ($ShimArgs | ForEach-Object {
        if ($_ -match '[\s"]') { '"' + ($_ -replace '"', '\"') + '"' } else { $_ }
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
        $done = $proc.WaitForExit(60000)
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
        throw "shim invocation timed out after 60s: $ExecName $($psi.Arguments)`n$combined"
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
    Write-Host "==== [setup] craft 4 fake zips (jdk / mvn 3.9 / mvn 3.8 / go) ====" -ForegroundColor Cyan
    $MZ = [byte[]](0x4D, 0x5A, 0x00, 0x01, 0x02, 0x03, 0x04, 0x05)
    $utf8NoBomLocal = New-Object System.Text.UTF8Encoding $false
    # Real batch scripts that emit deterministic banners when shim router calls cmd.exe /c.
    $mvn3916  = "@echo off`r`necho E2E-FAKE-MVN-3.9.16 args=%*`r`nexit /b 0`r`n"
    $mvn389   = "@echo off`r`necho E2E-FAKE-MVN-3.8.9  args=%*`r`nexit /b 0`r`n"
    $mvnDbg   = "@echo off`r`necho E2E-FAKE-MVNDEBUG`r`nexit /b 0`r`n"
    $m2Conf   = "# This is m2.conf - it is NOT an executable and MUST be excluded from scanExecutables`r`nclassworlds 2.0 launcher conf"
    $settings = "<?xml version=`"1.0`" encoding=`"UTF-8`"?><settings/>"

    # --- JDK zip: jdk-21.0.2/bin/{java,javac}.exe (nested dir name matches release) ---
    $stage = Join-Path $SANDBOX "_zip_jdk"
    $binD  = Join-Path $stage "jdk-21.0.2\bin"
    New-Item -ItemType Directory -Force $binD | Out-Null
    [System.IO.File]::WriteAllBytes((Join-Path $binD "java.exe"), $MZ)
    [System.IO.File]::WriteAllBytes((Join-Path $binD "javac.exe"), $MZ)
    $jdkBytes = New-ZipFromStage -StageDir $stage -OutZip $JDK_ZIP
    Remove-Item -Recurse -Force $stage
    $jdkSha = Get-Sha256Hex $jdkBytes

    # --- Maven 3.9.16 zip: apache-maven-3.9.16/bin/{mvn,mvnDebug}.cmd + m2.conf + mvnyjp (bare)
    #     We deliberately include bin/m2.conf here - it must NOT appear in binmap/shims.
    $MVN_ZIP_3916 = $MVN_ZIP
    $MVN_ZIP_389  = Join-Path $SANDBOX "_maven389.zip"
    $stage = Join-Path $SANDBOX "_zip_mvn39"
    $binD  = Join-Path $stage "apache-maven-3.9.16\bin"
    New-Item -ItemType Directory -Force $binD | Out-Null
    [System.IO.File]::WriteAllText((Join-Path $binD "mvn.cmd"),      $mvn3916, $utf8NoBomLocal)
    [System.IO.File]::WriteAllText((Join-Path $binD "mvnDebug.cmd"), $mvnDbg,  $utf8NoBomLocal)
    [System.IO.File]::WriteAllText((Join-Path $binD "m2.conf"),      $m2Conf,   $utf8NoBomLocal)
    [System.IO.File]::WriteAllBytes((Join-Path $binD "mvnyjp"), [byte[]][char[]]"#!/bin/sh`necho E2E-FAKE-MVNYJP`n")
    $confD = Join-Path $stage "apache-maven-3.9.16\conf"
    New-Item -ItemType Directory -Force $confD | Out-Null
    [System.IO.File]::WriteAllText((Join-Path $confD "settings.xml"), $settings, $utf8NoBomLocal)
    $mvn39Bytes = New-ZipFromStage -StageDir $stage -OutZip $MVN_ZIP_3916
    Remove-Item -Recurse -Force $stage
    $mvn39Sha = Get-Sha256Hex $mvn39Bytes

    # --- Maven 3.8.9 zip: apache-maven-3.8.9/bin/mvn.cmd + mvnDebug.cmd + m2.conf
    $stage = Join-Path $SANDBOX "_zip_mvn38"
    $binD  = Join-Path $stage "apache-maven-3.8.9\bin"
    New-Item -ItemType Directory -Force $binD | Out-Null
    [System.IO.File]::WriteAllText((Join-Path $binD "mvn.cmd"),      $mvn389, $utf8NoBomLocal)
    [System.IO.File]::WriteAllText((Join-Path $binD "mvnDebug.cmd"), $mvnDbg, $utf8NoBomLocal)
    [System.IO.File]::WriteAllText((Join-Path $binD "m2.conf"),      $m2Conf,  $utf8NoBomLocal)
    $mvn38Bytes = New-ZipFromStage -StageDir $stage -OutZip $MVN_ZIP_389
    Remove-Item -Recurse -Force $stage
    $mvn38Sha = Get-Sha256Hex $mvn38Bytes

    # --- Go zip: go/bin/go.exe, go/bin/gofmt.exe (home=go offset needed) ---
    $stage = Join-Path $SANDBOX "_zip_go"
    $binD  = Join-Path $stage "go\bin"
    New-Item -ItemType Directory -Force $binD | Out-Null
    [System.IO.File]::WriteAllBytes((Join-Path $binD "go.exe"), $MZ)
    [System.IO.File]::WriteAllBytes((Join-Path $binD "gofmt.exe"), $MZ)
    $goBytes = New-ZipFromStage -StageDir $stage -OutZip $GO_ZIP
    Remove-Item -Recurse -Force $stage
    $goSha = Get-Sha256Hex $goBytes

    Write-Host ("[e2e-providers] jdk sha256 head     = " + $jdkSha.Substring(0,12) + "...") -ForegroundColor DarkGray
    Write-Host ("[e2e-providers] maven 3.9 sha256 head = " + $mvn39Sha.Substring(0,12) + "...") -ForegroundColor DarkGray
    Write-Host ("[e2e-providers] maven 3.8 sha256 head = " + $mvn38Sha.Substring(0,12) + "...") -ForegroundColor DarkGray
    Write-Host ("[e2e-providers] go sha256 head        = " + $goSha.Substring(0,12) + "...") -ForegroundColor DarkGray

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
        sha256: $mvn39Sha
        archive: zip
        home: apache-maven-3.9.16
        bin:
          - bin/mvn.cmd
          - bin/mvnDebug.cmd
  "3.8.9":
    platform:
      windows-x64:
        url: $BASE/apache-maven-3.8.9-bin.zip
        sha256: $mvn38Sha
        archive: zip
        home: apache-maven-3.8.9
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

    # Listener serves FOUR zip routes only (YAML itself is on local disk, not HTTP).
    $LISTENER_CODE = @"
`$ErrorActionPreference = 'Stop'
`$JdkBytes   = [System.IO.File]::ReadAllBytes('$JDK_ZIP')
`$Mvn39Bytes = [System.IO.File]::ReadAllBytes('$MVN_ZIP_3916')
`$Mvn38Bytes = [System.IO.File]::ReadAllBytes('$MVN_ZIP_389')
`$GoBytes    = [System.IO.File]::ReadAllBytes('$GO_ZIP')
`$Base      = '$BASE/'
`$listener  = New-Object System.Net.HttpListener
`$listener.Prefixes.Add(`$Base)
`$listener.Start()
Write-Host ('LISTENING ' + `$Base)
for (`$i = 0; `$i -lt 96; `$i++) {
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
                `$resp.ContentLength64 = `$Mvn39Bytes.Length
                `$resp.OutputStream.Write(`$Mvn39Bytes, 0, `$Mvn39Bytes.Length)
            }
            '/apache-maven-3.8.9-bin.zip' {
                `$resp.ContentType = 'application/zip'
                `$resp.ContentLength64 = `$Mvn38Bytes.Length
                `$resp.OutputStream.Write(`$Mvn38Bytes, 0, `$Mvn38Bytes.Length)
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

    # registry list should produce same tool rows via aggregator.
    # NEW T16: maven now publishes BOTH 3.9.16 AND 3.8.9 (so prefix maven@3 has 2 candidates).
    $r = Invoke-DVM @("registry", "list")
    Assert-Eq "T8 #5: dvm registry list exit=0" 0 $r.ExitCode
    # aggregator prints "maven: 3.8.9, 3.9.16" on single line, so both version numbers still
    # appear as substrings alongside the "maven:" label.
    foreach ($needle in @("jdk: 21.0.2", "go: 1.24.6", "maven:", "3.9.16", "3.8.9")) {
        Assert-Contains ("T8 #5b: registry list includes " + $needle) $r.Out $needle
    }

    # Install four tools - note maven goes via VERSION PREFIX (maven@3 -> highest 3.x = 3.9.16)
    $installOrder = @("jdk@21.0.2", "maven@3", "go@1.24.6", "maven@3.8.9")
    foreach ($spec in $installOrder) {
        $r = Invoke-DVM @("install", $spec)
        Assert-Eq ("T8 #6/9: dvm install $spec exit=0") 0 $r.ExitCode
        if ($spec -eq "maven@3") {
            # Key regression: prefix input -> installer resolved to exact, dir named 3.9.16.
            Assert-Contains ("T8 #6/9b: install maven@3 echoed Installed: maven@3.9.16 exact") $r.Out "Installed: maven@3.9.16"
        } else {
            Assert-Contains ("T8 #6/9b: install prints Installed: $spec") $r.Out ("Installed: " + $spec)
        }
    }

    # Block runtime dirs exist at canonical paths (home offset yields flat home dirs)
    Assert-Exists "T8 #10a: runtimes/jdk/21.0.2/bin/java.exe"              (Join-Path $RUNTIMES "jdk\21.0.2\bin\java.exe")
    Assert-Exists "T8 #10b: runtimes/maven/3.9.16/bin/mvn.cmd (from maven@3 prefix -> exact 3.9.16 dir)" (Join-Path $RUNTIMES "maven\3.9.16\bin\mvn.cmd")
    Assert-Exists "T8 #10c: runtimes/maven/3.8.9/bin/mvn.cmd (separate exact installed)"        (Join-Path $RUNTIMES "maven\3.8.9\bin\mvn.cmd")
    Assert-Exists "T8 #10d: runtimes/go/1.24.6/bin/go.exe"                 (Join-Path $RUNTIMES "go\1.24.6\bin\go.exe")
    Assert-Exists "T8 #10e: runtimes/maven/3.9.16/bin/m2.conf PRESENT on disk (for blacklist check)" (Join-Path $RUNTIMES "maven\3.9.16\bin\m2.conf")

    # ---- T16 PREFIX NAMING ASSERTION: must NOT have maven/3/ or maven/3.9/ folder ----
    Assert-NotExists "T8 #10f: NO maven/3/ dir created by maven@3 (must always use EXACT resolved name)" (Join-Path $RUNTIMES "maven\3")
    Assert-NotExists "T8 #10g: NO maven/3.9/ dir created by maven@3"                                       (Join-Path $RUNTIMES "maven\3.9")

    # Cache/downloads should contain 4 zip files (jdk / mvn 39 / mvn 38 / go)
    if (Test-Path $DOWNLOADS) {
        $cacheZips = @(Get-ChildItem $DOWNLOADS -Recurse -File -ErrorAction SilentlyContinue | Where-Object { $_.Extension -eq ".zip" })
    } else {
        $cacheZips = @()
    }
    Assert-Eq "T8 #11: cache/downloads/ contains 4 zips (4 install calls: jdk/mvn39/mvn38/go)" 4 $cacheZips.Count

    # `dvm list` shows 3 tools with 4 versions (maven has 2)
    $r = Invoke-DVM @("list")
    Assert-Eq "T8 #12: dvm list exit=0" 0 $r.ExitCode
    foreach ($needle in @("jdk", "21.0.2", "maven", "3.9.16", "3.8.9", "go", "1.24.6")) {
        Assert-Contains ("T8 #12b: dvm list includes " + $needle) $r.Out $needle
    }

    # activate jdk + maven (prefix resolve use maven 3.9) + go -> so shims route later
    $r = Invoke-DVM @("use", "jdk@21.0.2")
    Assert-Eq "T8 #12c: dvm use jdk@21.0.2 exit=0" 0 $r.ExitCode
    $r = Invoke-DVM @("use", "maven@3")
    Assert-Eq "T8 #12d: dvm use maven@3 (prefix) exit=0" 0 $r.ExitCode
    Assert-Contains "T8 #12e: use maven@3 resolves to 3.9.16 (latest)" $r.Out "Now using: maven 3.9.16"
    $r = Invoke-DVM @("use", "go@1.24.6")
    Assert-Eq "T8 #12f: dvm use go@1.24.6 exit=0" 0 $r.ExitCode

    # shims + binmap: jdk 2 (.exe) + mvn 3 (mvn/mvnDebug.cmd → strip ext, mvnyjp bare) + go 2 = 7 total
    # DVM shims always produce .exe regardless of original archive extension (mvn.cmd -> mvn.exe shim).
    Assert-Exists "T8 #13a: shims/java.exe"       (Join-Path $SHIMS "java.exe")
    Assert-Exists "T8 #13b1: shims/javac.exe"      (Join-Path $SHIMS "javac.exe")
    Assert-Exists "T8 #13b2: shims/mvn.exe"        (Join-Path $SHIMS "mvn.exe")
    Assert-Exists "T8 #13b3: shims/mvnDebug.exe"   (Join-Path $SHIMS "mvnDebug.exe")
    Assert-Exists "T8 #13b4: shims/mvnyjp.exe"     (Join-Path $SHIMS "mvnyjp.exe")
    Assert-Exists "T8 #13c1: shims/go.exe"         (Join-Path $SHIMS "go.exe")
    Assert-Exists "T8 #13c2: shims/gofmt.exe"      (Join-Path $SHIMS "gofmt.exe")
    # ---- T16 BLACKLIST REGRESSION ----
    Assert-NotExists "T8 #13d: NO shims/m2.conf.exe (bin/m2.conf in zip = non-executable, MUST skip)" (Join-Path $SHIMS "m2.conf.exe")
    Assert-NotExists "T8 #13e: NO shims/settings.exe (conf/settings.xml at nested path)"            (Join-Path $SHIMS "settings.exe")

    $bmRaw = if (Test-Path $BINMAP_FILE) { Get-Content $BINMAP_FILE -Raw } else { "" }
    foreach ($needle in @('"java": "jdk"', '"mvn": "maven"', '"mvnDebug": "maven"', '"mvnyjp": "maven"', '"go": "go"')) {
        Assert-Contains ("T8 #13f: binmap includes " + $needle) $bmRaw $needle
    }
    # T16 BLACKLIST BINMAP
    if ($bmRaw.Contains('"m2.conf"') -or $bmRaw.Contains('settings.xml')) {
        $script:FAIL_COUNT++
        Write-Host ("  [FAIL #" + $script:FAIL_COUNT + "] T8 #13g: binmap contains non-executable key (m2.conf / settings.xml)") -ForegroundColor Red
    } else {
        $script:PASS_COUNT++
        Write-Host ("  [PASS #" + $script:PASS_COUNT + "] T8 #13g: binmap has no m2.conf / settings.xml keys (blacklist works)") -ForegroundColor Green
    }

    # =========================================================================
    # BLOCK 14 - SHIM ROUTING (T16 .cmd route through cmd.exe /c)
    # =========================================================================
    Write-Host ""
    Write-Host "==== [drive block 14] shim route .cmd mvn.exe -> bin/mvn.cmd ====" -ForegroundColor Cyan

    $r = Invoke-Shim -ExecName "mvn"
    Assert-Eq "T8 #14a: mvn shim exit=0" 0 $r.ExitCode
    Assert-Contains "T8 #14b: mvn shim routed to maven 3.9.16 banner (E2E-FAKE-MVN-3.9.16)" $r.Out "E2E-FAKE-MVN-3.9.16"

    $r = Invoke-Shim -ExecName "mvn" -ShimArgs @("clean", "install", "-DskipTests")
    Assert-Eq "T8 #14c: mvn shim with args exit=0" 0 $r.ExitCode
    Assert-Contains "T8 #14d: mvn shim forwards args as batch %*: contains clean install -DskipTests" $r.Out "clean install -DskipTests"

    $r = Invoke-Shim -ExecName "mvnDebug"
    Assert-Eq "T8 #14e: mvnDebug shim exit=0" 0 $r.ExitCode
    Assert-Contains "T8 #14f: mvnDebug shim banner E2E-FAKE-MVNDEBUG" $r.Out "E2E-FAKE-MVNDEBUG"

    # Switch to maven 3.8.9 -> shim reroutes to 3.8.9 banner through current state
    $r = Invoke-DVM @("use", "maven@3.8.9")
    Assert-Eq "T8 #14g: use maven@3.8.9 exit=0" 0 $r.ExitCode
    $r = Invoke-Shim -ExecName "mvn"
    Assert-Eq "T8 #14h: after 3.8.9 switch mvn shim exit=0" 0 $r.ExitCode
    Assert-Contains    "T8 #14i: after 3.8.9 switch mvn routes to 3.8.9 banner"     $r.Out "E2E-FAKE-MVN-3.8.9"
    Assert-NotContains "T8 #14j: after 3.8.9 switch mvn no longer echoes 3.9 banner" $r.Out "E2E-FAKE-MVN-3.9.16"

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
