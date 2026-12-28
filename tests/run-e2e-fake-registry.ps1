# DVM 端到端测试：本地 HTTP 假 registry（离线，沙箱 HOME，不触碰真实 ~/.dvm）
#
# 流程：
#   1) 用 PowerShell 现场生成两个 maven 假 zip（3.9.16 / 3.8.9）与一个坏校验 zip（9.9.9）
#   2) 起一个本地 HttpListener（http://localhost:<port>/）提供 registry/maven.yaml 与文件下载
#   3) 沙箱 config.toml 只挂这个远程 YAML provider（关掉其它实时源）
#   4) 验证：前缀安装 maven@3 → 3.9.16、目录必须精确命名、shim 生成（m2.conf 黑名单）、
#      binmap、dvm use + shim 路由（.cmd 参数透传）、安装第二个版本并切换、
#      校验和不匹配被拒绝、dvm ui 的 overview / remove 端点
#
# 用法：
#   powershell -NoProfile -ExecutionPolicy Bypass -File tests\run-e2e-fake-registry.ps1
#   powershell -NoProfile -ExecutionPolicy Bypass -File tests\run-e2e-fake-registry.ps1 -DvmExe G:\path\to\dvm.exe
param(
    [string]$DvmExe = ""
)

$ErrorActionPreference = "Stop"
Add-Type -AssemblyName System.IO.Compression.FileSystem

if (-not $DvmExe) {
    if ($env:DVM_EXE) { $DvmExe = $env:DVM_EXE }
    elseif (Test-Path (Join-Path $PSScriptRoot "dvm.exe")) { $DvmExe = Join-Path $PSScriptRoot "dvm.exe" }
    else { $DvmExe = Join-Path (Split-Path -Parent $PSScriptRoot) "artifacts\dvm.exe" }
}
if (-not (Test-Path $DvmExe)) { Write-Host ("[FATAL] dvm.exe not found: " + $DvmExe) -ForegroundColor Red; exit 1 }
$DvmExe = (Resolve-Path $DvmExe).Path
$DvmDir = Split-Path -Parent $DvmExe

$script:Passed = 0
$script:Failed = 0
function Pass([string]$m) { $script:Passed++; Write-Host ("[PASS] " + $m) -ForegroundColor Green }
function Fail([string]$m) { $script:Failed++; Write-Host ("[FAIL] " + $m) -ForegroundColor Red }
function Assert-True([string]$name, [bool]$cond, [string]$detail = "") {
    if ($cond) { Pass $name } else { Fail ($name + $(if ($detail) { " :: " + $detail } else { "" })) }
}
function Assert-Contains([string]$name, [string]$text, [string]$needle) {
    if ($text -and $text.Contains($needle)) { Pass $name } else { Fail ("$name (缺少 '$needle')") }
}
function Assert-NotContains([string]$name, [string]$text, [string]$needle) {
    if ($text -and -not $text.Contains($needle)) { Pass $name } else { Fail ("$name (不应包含 '$needle')") }
}
function Assert-Exists([string]$name, [string]$path) {
    if (Test-Path -LiteralPath $path) { Pass $name } else { Fail ($name + " (不存在: " + $path + ")") }
}
function Assert-NotExists([string]$name, [string]$path) {
    if (-not (Test-Path -LiteralPath $path)) { Pass $name } else { Fail ($name + " (不应存在: " + $path + ")") }
}

# ---------- 沙箱 ----------
$tag = [guid]::NewGuid().ToString("N").Substring(0, 8)
$Sandbox = Join-Path $DvmDir (".e2e-home-" + $tag)
New-Item -ItemType Directory -Force -Path $Sandbox | Out-Null
$HomeDir = Join-Path $Sandbox "home"
$SrvRoot = Join-Path $Sandbox "srv"
$Stage = Join-Path $Sandbox "stage"
New-Item -ItemType Directory -Force -Path $HomeDir, $SrvRoot, (Join-Path $SrvRoot "registry"), $SrvRoot, $Stage | Out-Null
$DvmRoot = Join-Path $HomeDir ".dvm"
$Shims = Join-Path $DvmRoot "shims"
$Runtimes = Join-Path $DvmRoot "runtimes"

$OldUserProfile = $env:USERPROFILE
$OldHome = $env:HOME
$env:USERPROFILE = $HomeDir
$env:HOME = $HomeDir

$ServerProc = $null
$UiProc = $null

function Cleanup {
    if ($UiProc -and -not $UiProc.HasExited) { try { $UiProc.Kill() } catch {} }
    if ($ServerProc -and -not $ServerProc.HasExited) { try { $ServerProc.Kill() } catch {} }
    $env:USERPROFILE = $OldUserProfile
    $env:HOME = $OldHome
    if ([string]::IsNullOrWhiteSpace($Sandbox)) { return }
    $t = [System.IO.Path]::GetFullPath($Sandbox)
    if ($t -eq [System.IO.Path]::GetPathRoot($t)) { return }
    if (Test-Path -LiteralPath $t) { Remove-Item -LiteralPath $t -Recurse -Force -ErrorAction SilentlyContinue }
}

function Invoke-Dvm {
    param([string[]]$CmdArgs)
    $old = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $out = & $DvmExe @CmdArgs 2>&1 | Out-String
        $code = $LASTEXITCODE
        return @{ Out = $out; Code = $code }
    } finally {
        $ErrorActionPreference = $old
    }
}

function Invoke-Exe {
    param([string]$Path, [string[]]$Argv = @())
    $old = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $out = & $Path @Argv 2>&1 | Out-String
        $code = $LASTEXITCODE
        return @{ Out = $out; Code = $code }
    } finally {
        $ErrorActionPreference = $old
    }
}

function Http-Req {
    param([string]$Method = "GET", [string]$Url, [hashtable]$Headers = @{}, [string]$Body = "")
    try {
        # PS5 的 Invoke-WebRequest 在 GET 下传 -Body 会直接抛异常，所以仅 POST 才带 Body
        $splat = @{ Uri = $Url; Method = $Method; Headers = $Headers; UseBasicParsing = $true; TimeoutSec = 15 }
        if ($Method -eq "POST") { $splat["Body"] = $Body; $splat["ContentType"] = "application/json" }
        $r = Invoke-WebRequest @splat
        return @{ Status = [int]$r.StatusCode; Body = [string]$r.Content }
    } catch {
        $code = 0
        if ($_.Exception.Response) { try { $code = [int]$_.Exception.Response.StatusCode } catch {} }
        return @{ Status = $code; Body = "" }
    }
}

# 生成一个假 maven zip：根目录 apache-maven-<ver>/bin/{mvn.cmd,mvnDebug.cmd,m2.conf}
function New-FakeMavenZip {
    param([string]$Ver, [string]$OutZip)
    $folder = "apache-maven-" + $Ver
    $stageParent = Join-Path $Stage ("pkg-" + $Ver)
    $root = Join-Path $stageParent $folder
    $bin = Join-Path $root "bin"
    New-Item -ItemType Directory -Force -Path $bin | Out-Null
    Set-Content -Path (Join-Path $bin "mvn.cmd") -Value ("@echo E2E-MVN " + $Ver + " %*") -Encoding Ascii
    Set-Content -Path (Join-Path $bin "mvnDebug.cmd") -Value ("@echo E2E-MVNDEBUG " + $Ver + " %*") -Encoding Ascii
    Set-Content -Path (Join-Path $bin "m2.conf") -Value "conf" -Encoding Ascii
    Set-Content -Path (Join-Path $root "README.txt") -Value ("fake maven " + $Ver) -Encoding Ascii
    if (Test-Path $OutZip) { Remove-Item -LiteralPath $OutZip -Force }
    [System.IO.Compression.ZipFile]::CreateFromDirectory($stageParent, $OutZip)
}

try {
    Write-Host ("==> dvm.exe : " + $DvmExe)
    Write-Host ("==> sandbox : " + $HomeDir)

    # ===== 1. 生成假 zip 与 YAML =====
    $filesDir = Join-Path $SrvRoot "files"
    New-Item -ItemType Directory -Force -Path $filesDir | Out-Null
    $zip3916 = Join-Path $filesDir "apache-maven-3.9.16-bin.zip"
    $zip389 = Join-Path $filesDir "apache-maven-3.8.9-bin.zip"
    $zip999 = Join-Path $filesDir "apache-maven-9.9.9-bin.zip"
    New-FakeMavenZip -Ver "3.9.16" -OutZip $zip3916
    New-FakeMavenZip -Ver "3.8.9" -OutZip $zip389
    New-FakeMavenZip -Ver "9.9.9" -OutZip $zip999
    $sha3916 = (Get-FileHash -Algorithm SHA512 -Path $zip3916).Hash.ToLower()
    $sha389 = (Get-FileHash -Algorithm SHA512 -Path $zip389).Hash.ToLower()

    $port = Get-Random -Minimum 20000 -Maximum 40000
    $baseUrl = "http://localhost:$port"

    # 坏校验条目：sha512 故意写错，用于验证校验和不匹配会被拒绝
    $badHash = ("0" * 128)
    $yaml = @"
name: maven

versions:
  "3.9.16":
    platform:
      windows-x64:
        url: $baseUrl/files/apache-maven-3.9.16-bin.zip
        sha512: $sha3916
        archive: zip
        home: apache-maven-3.9.16
        bin:
          - bin/mvn.cmd
          - bin/mvnDebug.cmd
  "3.8.9":
    platform:
      windows-x64:
        url: $baseUrl/files/apache-maven-3.8.9-bin.zip
        sha512: $sha389
        archive: zip
        home: apache-maven-3.8.9
        bin:
          - bin/mvn.cmd
          - bin/mvnDebug.cmd
  "9.9.9":
    platform:
      windows-x64:
        url: $baseUrl/files/apache-maven-9.9.9-bin.zip
        sha512: $badHash
        archive: zip
        home: apache-maven-9.9.9
        bin:
          - bin/mvn.cmd
"@
    Set-Content -Path (Join-Path $SrvRoot "registry\maven.yaml") -Value $yaml -Encoding Ascii

    # ===== 2. 起本地 HTTP 文件服务 =====
    $serverPs1 = Join-Path $Sandbox "server.ps1"
    $serverCode = @'
param([int]$Port, [string]$Root)
$l = New-Object System.Net.HttpListener
$l.Prefixes.Add("http://localhost:" + $Port + "/")
$l.Start()
while ($l.IsListening) {
    $ctx = $l.GetContext()
    try {
        $rel = $ctx.Request.Url.AbsolutePath.TrimStart("/")
        $file = Join-Path $Root ($rel -replace "/", "\")
        if (Test-Path -LiteralPath $file -PathType Leaf) {
            $bytes = [System.IO.File]::ReadAllBytes($file)
            $ctx.Response.ContentLength64 = $bytes.Length
            $ctx.Response.StatusCode = 200
            $ctx.Response.OutputStream.Write($bytes, 0, $bytes.Length)
        } else {
            $ctx.Response.StatusCode = 404
        }
    } catch {
        try { $ctx.Response.StatusCode = 500 } catch {}
    } finally {
        try { $ctx.Response.Close() } catch {}
    }
}
'@
    Set-Content -Path $serverPs1 -Value $serverCode -Encoding Ascii
    $serverLog = Join-Path $Sandbox "server.log"
    $serverErr = Join-Path $Sandbox "server.err"
    $ServerProc = Start-Process -FilePath "powershell.exe" `
        -ArgumentList @("-NoProfile", "-ExecutionPolicy", "Bypass", "-File", $serverPs1, "-Port", $port, "-Root", $SrvRoot) `
        -PassThru -WindowStyle Hidden -RedirectStandardOutput $serverLog -RedirectStandardError $serverErr

    $ready = $false
    for ($i = 0; $i -lt 40; $i++) {
        Start-Sleep -Milliseconds 250
        $probe = Http-Req -Url ($baseUrl + "/registry/maven.yaml")
        if ($probe.Status -eq 200) { $ready = $true; break }
        if ($ServerProc.HasExited) { break }
    }
    if (-not $ready) {
        $errText = Get-Content $serverErr -Raw -ErrorAction SilentlyContinue
        Fail ("本地假 registry 服务未就绪: " + $errText)
        throw "fake registry server not ready"
    }
    Pass "本地 HTTP 假 registry 已就绪 ($baseUrl)"

    # ===== 3. 沙箱 config.toml：只挂这个远程 YAML provider，关闭其它实时源 =====
    $cfg = @"
[registry]
jdk_api = ""
provider_paths = ["$baseUrl/registry/maven.yaml"]

[registry.runtime_api]
go = ""
node = ""
python = ""
rust = ""
yarn = ""
pnpm = ""
uv = ""

[registry.runtime_download]
uv = ""
"@
    New-Item -ItemType Directory -Force -Path $DvmRoot | Out-Null
    Set-Content -Path (Join-Path $DvmRoot "config.toml") -Value $cfg -Encoding Ascii

    # ===== 4. 前缀安装 maven@3 → 3.9.16 =====
    $r = Invoke-Dvm @("install", "maven@3")
    Assert-True "install maven@3 退出码 0" ($r.Code -eq 0) ("code=" + $r.Code + " out=" + $r.Out)
    Assert-Contains "install maven@3 解析到 3.9.16" $r.Out "Installed: maven@3.9.16"
    Assert-NotContains "install maven@3 不会装 3.8.9" $r.Out "Installed: maven@3.8.9"
    Assert-Exists "解压目录为精确版本 3.9.16" (Join-Path $Runtimes "maven\3.9.16")
    Assert-NotExists "不产生前缀目录 maven\3" (Join-Path $Runtimes "maven\3")
    Assert-NotExists "不产生前缀目录 maven\3.9" (Join-Path $Runtimes "maven\3.9")

    Assert-Exists "生成 shim mvn.exe" (Join-Path $Shims "mvn.exe")
    Assert-Exists "生成 shim mvnDebug.exe" (Join-Path $Shims "mvnDebug.exe")
    Assert-NotExists "不生成 m2.conf 的 shim" (Join-Path $Shims "m2.conf.exe")

    $binmapRaw = Get-Content (Join-Path $DvmRoot "binmap.json") -Raw
    Assert-Contains "binmap 登记 mvn" $binmapRaw '"mvn": "maven"'
    Assert-Contains "binmap 登记 mvnDebug" $binmapRaw '"mvnDebug": "maven"'
    Assert-NotContains "binmap 不含 m2.conf" $binmapRaw "m2.conf"

    # ===== 5. use + shim 路由 =====
    $r = Invoke-Dvm @("use", "maven@3")
    Assert-Contains "use maven@3 → 3.9.16" $r.Out "Now using: maven 3.9.16"
    $r = Invoke-Exe (Join-Path $Shims "mvn.exe") @("-v")
    Assert-Contains "shim mvn -v 路由到 3.9.16 的 bin\mvn.cmd" $r.Out "E2E-MVN 3.9.16 -v"
    $r = Invoke-Exe (Join-Path $Shims "mvnDebug.exe") @("-X")
    Assert-Contains "shim mvnDebug -X 路由正确" $r.Out "E2E-MVNDEBUG 3.9.16 -X"

    # ===== 6. 再装 3.8.9 并切换 =====
    $r = Invoke-Dvm @("install", "maven@3.8.9")
    Assert-Contains "install maven@3.8.9 成功" $r.Out "Installed: maven@3.8.9"
    $r = Invoke-Dvm @("list")
    Assert-Contains "list 含 3.9.16" $r.Out "3.9.16"
    Assert-Contains "list 含 3.8.9" $r.Out "3.8.9"

    $r = Invoke-Dvm @("use", "maven@3.8.9")
    Assert-Contains "use maven@3.8.9 成功" $r.Out "Now using: maven 3.8.9"
    $r = Invoke-Exe (Join-Path $Shims "mvn.exe") @("-v")
    Assert-Contains "切到 3.8.9 后 shim 路由随之变化" $r.Out "E2E-MVN 3.8.9 -v"
    $r = Invoke-Dvm @("use", "maven@3")
    Assert-Contains "use 前缀重新选最高 3.9.16" $r.Out "Now using: maven 3.9.16"

    # ===== 7. 校验和不匹配 → 拒绝安装 =====
    $r = Invoke-Dvm @("install", "maven@9.9.9")
    Assert-True "校验和不匹配时退出码非 0" ($r.Code -ne 0) ("code=" + $r.Code + " out=" + $r.Out)
    Assert-NotContains "校验失败不会报告 Installed" $r.Out "Installed: maven@9.9.9"
    Assert-NotExists "校验失败不留 9.9.9 目录" (Join-Path $Runtimes "maven\9.9.9")

    # ===== 8. dvm ui：overview 与 remove =====
    $uiPort = Get-Random -Minimum 20000 -Maximum 40000
    $uiOut = Join-Path $Sandbox "ui.out"
    $uiErr = Join-Path $Sandbox "ui.err"
    $UiProc = Start-Process -FilePath $DvmExe -ArgumentList @("ui", "--no-open", "--addr", ("127.0.0.1:" + $uiPort)) `
        -PassThru -WindowStyle Hidden -RedirectStandardOutput $uiOut -RedirectStandardError $uiErr
    $token = $null
    for ($i = 0; $i -lt 60; $i++) {
        Start-Sleep -Milliseconds 250
        $t = Get-Content $uiOut -Raw -Encoding UTF8 -ErrorAction SilentlyContinue
        if ($t -and $t -match 'token=([0-9a-f]{16,})') { $token = $Matches[1]; break }
        if ($UiProc.HasExited) { break }
    }
    Assert-True "dvm ui 启动成功" ([bool]$token)
    if ($token) {
        $uiBase = "http://127.0.0.1:$uiPort"
        $uiHdr = @{ "X-DVM-Token" = $token }
        $ov = Http-Req -Url ($uiBase + "/api/overview") -Headers $uiHdr
        Assert-True "overview 返回 200" ($ov.Status -eq 200) ("status=" + $ov.Status)
        Assert-Contains "overview 含 3.9.16" $ov.Body "3.9.16"
        Assert-Contains "overview 含 3.8.9" $ov.Body "3.8.9"
        Assert-Contains "overview 标注激活 3.9.16" $ov.Body '"active":"3.9.16"'

        $rm = Http-Req -Method "POST" -Url ($uiBase + "/api/remove") -Headers $uiHdr -Body '{"tool":"maven","version":"3.8.9"}'
        Assert-True "POST /api/remove 返回 200" ($rm.Status -eq 200) ("status=" + $rm.Status)
        Assert-NotExists "remove 删除 3.8.9 目录" (Join-Path $Runtimes "maven\3.8.9")
        $ov2 = Http-Req -Url ($uiBase + "/api/overview") -Headers $uiHdr
        Assert-NotContains "remove 后 overview 不含 3.8.9" $ov2.Body "3.8.9"
        Assert-Contains "remove 后 overview 仍有 3.9.16" $ov2.Body "3.9.16"
    }
} finally {
    Cleanup
}

Write-Host ""
Write-Host ("PASSED: " + $script:Passed + " / FAILED: " + $script:Failed)
if ($script:Failed -gt 0) {
    Write-Host "E2E TESTS FAILED." -ForegroundColor Red
    exit 1
}
Write-Host "ALL E2E FAKE-REGISTRY TESTS PASSED." -ForegroundColor Green
exit 0
