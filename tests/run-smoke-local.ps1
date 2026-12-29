# DVM 本地冒烟测试（离线，沙箱 HOME，不触碰真实 ~/.dvm）
#
# 覆盖：
#   - version / init / doctor / list / current / shim list / env / clean
#   - 伪造 maven runtime：前缀 use（maven@3 → 3.9.16）、state.json、binmap.json
#   - shim 生成：.cmd 路由、m2.conf 黑名单、binmap 大小写不敏感、mvnDebug 路由
#   - shim 硬链接瘦身：Generate / RelinkAll 后 shim 与 dvm.exe 共享同一文件（fsutil hardlink list）
#   - 幽灵激活自愈：state.json 指向不存在目录 → dvm ui 启动时清除并打印「已自愈」
#   - dvm ui 端点：无 token 403 / 有 token 200 / overview / mirror / 404
#   - uninstall（保留/清理 shim）、clean dry-run 与 --force
#
# 用法：
#   powershell -NoProfile -ExecutionPolicy Bypass -File tests\run-smoke-local.ps1
#   powershell -NoProfile -ExecutionPolicy Bypass -File tests\run-smoke-local.ps1 -DvmExe G:\path\to\dvm.exe
param(
    [string]$DvmExe = ""
)

$ErrorActionPreference = "Stop"

# ---------- 定位 dvm.exe ----------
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

# ---------- 沙箱 HOME（尽量与 dvm.exe 同卷，便于验证硬链接） ----------
$SameVolume = $true
$tag = [guid]::NewGuid().ToString("N").Substring(0, 8)
$Sandbox = Join-Path $DvmDir (".smoke-home-" + $tag)
try {
    New-Item -ItemType Directory -Force -Path $Sandbox | Out-Null
} catch {
    $SameVolume = $false
    $Sandbox = Join-Path $env:TEMP (".dvm-smoke-" + $tag)
    New-Item -ItemType Directory -Force -Path $Sandbox | Out-Null
}
$HomeDir = Join-Path $Sandbox "home"
New-Item -ItemType Directory -Force -Path $HomeDir | Out-Null
$DvmRoot = Join-Path $HomeDir ".dvm"
$Shims = Join-Path $DvmRoot "shims"
$Runtimes = Join-Path $DvmRoot "runtimes"

$OldUserProfile = $env:USERPROFILE
$OldHome = $env:HOME
$env:USERPROFILE = $HomeDir
$env:HOME = $HomeDir

$UiProc = $null

function Remove-Sandbox {
    if ($UiProc -and -not $UiProc.HasExited) { try { $UiProc.Kill() } catch {} }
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

# fsutil hardlink list <path>：输出所有共享同一文件（inode）的路径
function Get-Hardlinks {
    param([string]$Path)
    $old = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try { return (& fsutil hardlink list $Path 2>$null | Out-String) } finally { $ErrorActionPreference = $old }
}

function Http-Get {
    param([string]$Url, [hashtable]$Headers = @{})
    try {
        $r = Invoke-WebRequest -Uri $Url -Headers $Headers -UseBasicParsing -TimeoutSec 10
        return @{ Status = [int]$r.StatusCode; Body = [string]$r.Content }
    } catch {
        $code = 0
        if ($_.Exception.Response) { try { $code = [int]$_.Exception.Response.StatusCode } catch {} }
        return @{ Status = $code; Body = "" }
    }
}

function Http-Post {
    param([string]$Url, [string]$Json, [hashtable]$Headers = @{})
    try {
        $r = Invoke-WebRequest -Uri $Url -Method Post -Headers $Headers -Body $Json -ContentType "application/json" -UseBasicParsing -TimeoutSec 30
        return @{ Status = [int]$r.StatusCode; Body = [string]$r.Content }
    } catch {
        $code = 0
        if ($_.Exception.Response) { try { $code = [int]$_.Exception.Response.StatusCode } catch {} }
        return @{ Status = $code; Body = "" }
    }
}

try {
    Write-Host ("==> dvm.exe : " + $DvmExe)
    Write-Host ("==> sandbox : " + $HomeDir + "  (sameVolume=" + $SameVolume + ")")

    # ===== 1. 基础命令 =====
    $r = Invoke-Dvm @("version")
    Assert-Contains "version 输出 DVM v" $r.Out "DVM v"

    $r = Invoke-Dvm @("init")
    Assert-Contains "init 输出 DVM initialized" $r.Out "DVM initialized:"
    Assert-Exists "init 创建 runtimes 目录" $Runtimes
    Assert-Exists "init 创建 shims 目录" $Shims
    Assert-Exists "init 创建 cache 目录" (Join-Path $DvmRoot "cache")
    Assert-Exists "init 创建 config.toml" (Join-Path $DvmRoot "config.toml")

    $r = Invoke-Dvm @("doctor")
    Assert-True "doctor 退出码 0" ($r.Code -eq 0) ("code=" + $r.Code)
    Assert-Contains "doctor 报告 config file OK" $r.Out "[OK] config file"

    $r = Invoke-Dvm @("list")
    Assert-Contains "list 空环境提示" $r.Out "No runtimes installed."

    $r = Invoke-Dvm @("current")
    Assert-Contains "current 空环境提示" $r.Out "No active runtime."

    $r = Invoke-Dvm @("shim", "list")
    Assert-Contains "shim list 空环境提示" $r.Out "No shims."

    $r = Invoke-Dvm @("use", "maven@3")
    Assert-True "use 未安装版本退出码非 0" ($r.Code -ne 0) ("code=" + $r.Code)
    Assert-Contains "use 未安装版本报错文本" $r.Out "运行时未安装"

    # ===== 2. 伪造 maven 3.9.16 / 3.8.9 =====
    $mvnDir = Join-Path $Runtimes "maven"
    $v3916 = Join-Path $mvnDir "3.9.16"
    $v389 = Join-Path $mvnDir "3.8.9"
    New-Item -ItemType Directory -Force -Path (Join-Path $v3916 "bin"), (Join-Path $v389 "bin") | Out-Null
    Set-Content -Path (Join-Path $v3916 "bin\mvn.cmd") -Value "@echo fake mvn 3.9.16 %*" -Encoding Ascii
    Set-Content -Path (Join-Path $v3916 "bin\mvnDebug.cmd") -Value "@echo fake mvndebug 3.9.16 %*" -Encoding Ascii
    Set-Content -Path (Join-Path $v3916 "bin\m2.conf") -Value "conf" -Encoding Ascii
    Set-Content -Path (Join-Path $v389 "bin\mvn.cmd") -Value "@echo fake mvn 3.8.9 %*" -Encoding Ascii

    # 预置一个"旧版本整份复制"的 shim：用于验证 RelinkAll 会把它转成硬链接
    Copy-Item -Force $DvmExe (Join-Path $Shims "legacy.exe")

    $r = Invoke-Dvm @("list")
    Assert-Contains "list 列出 maven" $r.Out "maven"
    Assert-Contains "list 列出 3.9.16" $r.Out "3.9.16"
    Assert-Contains "list 列出 3.8.9" $r.Out "3.8.9"

    $r = Invoke-Dvm @("use", "maven@3")
    Assert-True "use maven@3 退出码 0" ($r.Code -eq 0) ("code=" + $r.Code)
    Assert-Contains "use maven@3 前缀解析到最高 3.9.16" $r.Out "Now using: maven 3.9.16"

    $stateRaw = Get-Content (Join-Path $DvmRoot "state.json") -Raw
    Assert-Contains "state.json 写入 maven" $stateRaw '"maven"'
    Assert-Contains "state.json 写入 3.9.16" $stateRaw "3.9.16"

    $binmapRaw = Get-Content (Join-Path $DvmRoot "binmap.json") -Raw
    Assert-Contains "binmap 登记 mvn" $binmapRaw '"mvn": "maven"'
    Assert-Contains "binmap 登记 mvnDebug" $binmapRaw '"mvnDebug": "maven"'
    Assert-NotContains "binmap 不含非可执行 m2.conf" $binmapRaw "m2.conf"

    Assert-Exists "生成 shim mvn.exe" (Join-Path $Shims "mvn.exe")
    Assert-Exists "生成 shim mvnDebug.exe" (Join-Path $Shims "mvnDebug.exe")
    Assert-NotExists "不生成 m2.conf 的 shim" (Join-Path $Shims "m2.conf.exe")

    # 硬链接（同卷时才可能成立）
    if ($SameVolume) {
        $hl = Get-Hardlinks (Join-Path $Shims "mvn.exe")
        Assert-Contains "mvn.exe 是 dvm.exe 的硬链接" $hl "dvm.exe"
        $hlLegacy = Get-Hardlinks (Join-Path $Shims "legacy.exe")
        Assert-Contains "RelinkAll 把旧副本 legacy.exe 转成硬链接" $hlLegacy "dvm.exe"
    } else {
        Write-Host "[SKIP] 沙箱与 dvm.exe 不同卷，跳过硬链接断言" -ForegroundColor DarkGray
    }

    $r = Invoke-Dvm @("current")
    Assert-Contains "current 显示 maven 3.9.16" $r.Out "maven 3.9.16"

    # shim 路由（.cmd 经 cmd.exe /c 执行，参数透传）
    $r = Invoke-Exe (Join-Path $Shims "mvn.exe") @("-v")
    Assert-Contains "shim mvn -v 路由到 bin\mvn.cmd 且透传参数" $r.Out "fake mvn 3.9.16 -v"

    $r = Invoke-Exe (Join-Path $Shims "mvnDebug.exe") @("-X")
    Assert-Contains "shim mvnDebug -X 路由到 bin\mvnDebug.cmd" $r.Out "fake mvndebug 3.9.16 -X"

    # 切换版本：前缀 3.8.9 精确，shim 输出随之变化
    $r = Invoke-Dvm @("use", "maven@3.8.9")
    Assert-Contains "use maven@3.8.9 切换成功" $r.Out "Now using: maven 3.8.9"
    $r = Invoke-Exe (Join-Path $Shims "mvn.exe") @("-v")
    Assert-Contains "切换后 shim 路由到 3.8.9" $r.Out "fake mvn 3.8.9 -v"

    $r = Invoke-Dvm @("use", "maven@3")
    Assert-Contains "use maven@3 再次解析最高 3.9.16" $r.Out "Now using: maven 3.9.16"

    # ===== 3. 幽灵激活自愈 + dvm ui 端点 =====
    $ghostState = '{"active":{"maven":"9.9.9"}}'
    Set-Content -Path (Join-Path $DvmRoot "state.json") -Value $ghostState -Encoding Ascii

    $port = Get-Random -Minimum 20000 -Maximum 40000
    $uiOut = Join-Path $Sandbox "ui.out"
    $uiErr = Join-Path $Sandbox "ui.err"
    $UiProc = Start-Process -FilePath $DvmExe -ArgumentList @("ui", "--no-open", "--addr", ("127.0.0.1:" + $port)) `
        -PassThru -WindowStyle Hidden -RedirectStandardOutput $uiOut -RedirectStandardError $uiErr

    $token = $null
    for ($i = 0; $i -lt 60; $i++) {
        Start-Sleep -Milliseconds 250
        # dvm 输出为 UTF-8（无 BOM），PS5 默认按 ANSI 解码会乱码，需显式 -Encoding UTF8
        $t = Get-Content $uiOut -Raw -Encoding UTF8 -ErrorAction SilentlyContinue
        if ($t -and $t -match 'token=([0-9a-f]{16,})') { $token = $Matches[1]; break }
        if ($UiProc.HasExited) { break }
    }
    Assert-True "dvm ui 启动并输出 token 链接" ([bool]$token)

    $uiText = Get-Content $uiOut -Raw -Encoding UTF8 -ErrorAction SilentlyContinue
    Assert-Contains "ui 启动时打印已自愈提示" $uiText "已自愈:"
    $stateAfter = Get-Content (Join-Path $DvmRoot "state.json") -Raw
    Assert-NotContains "自愈后 state.json 不再含幽灵版本 9.9.9" $stateAfter "9.9.9"
    Assert-Contains "自愈后 state.json 保留合法 JSON 结构" $stateAfter '"active"'

    if ($token) {
        $base = "http://127.0.0.1:$port"
        $hdr = @{ "X-DVM-Token" = $token }

        $resp = Http-Get ($base + "/")
        Assert-True "首页无 token 被拒 (403)" ($resp.Status -eq 403) ("status=" + $resp.Status)

        $resp = Http-Get ($base + "/?token=" + $token)
        Assert-True "首页带 token 返回 200" ($resp.Status -eq 200) ("status=" + $resp.Status)
        Assert-Contains "首页 HTML 含 DVM 页面" $resp.Body "DVM"

        $resp = Http-Get ($base + "/api/overview")
        Assert-True "overview 无 token 返回 401" ($resp.Status -eq 401) ("status=" + $resp.Status)

        $resp = Http-Get ($base + "/api/overview") $hdr
        Assert-True "overview 带 token 返回 200" ($resp.Status -eq 200) ("status=" + $resp.Status)
        Assert-Contains "overview 列出 maven" $resp.Body '"maven"'
        Assert-Contains "overview 列出 3.9.16" $resp.Body "3.9.16"

        $resp = Http-Get ($base + "/api/mirror?tool=jdk") $hdr
        Assert-True "mirror jdk 返回 200" ($resp.Status -eq 200) ("status=" + $resp.Status)
        Assert-Contains "jdk 下载源含 oracle" $resp.Body '"oracle"'
        Assert-Contains "jdk 下载源含 tuna" $resp.Body '"tuna"'

        $resp = Http-Get ($base + "/api/mirror?tool=maven") $hdr
        Assert-Contains "maven 下载源仅 official" $resp.Body '"official"'
        Assert-NotContains "maven 无 tuna 选项" $resp.Body "tuna"

        # 真实版本核对：直接执行已安装 maven 的 fake mvn.cmd（输出 fake mvn 3.9.16 -v）
        $resp = Http-Get ($base + "/api/realversions") $hdr
        Assert-True "真实版本核对返回 200" ($resp.Status -eq 200) ("status=" + $resp.Status)
        Assert-Contains "真实版本含 mvn -v 命令" $resp.Body '"command":"mvn -v"'
        Assert-Contains "真实版本输出 fake mvn" $resp.Body "fake mvn"

        $resp = Http-Get ($base + "/api/nosuch") $hdr
        Assert-True "未知路径返回 404" ($resp.Status -eq 404) ("status=" + $resp.Status)

        # ---- 维护中心端点：doctor / clean / prune / update check ----
        $resp = Http-Get ($base + "/api/doctor") $hdr
        Assert-True "ui doctor 返回 200" ($resp.Status -eq 200) ("status=" + $resp.Status)
        Assert-Contains "ui doctor 报告环境 OK" $resp.Body '"ok":true'
        Assert-Contains "ui doctor 包含 config file 检查项" $resp.Body '"name":"config file"'

        $resp = Http-Get ($base + "/api/doctor")
        Assert-True "ui doctor 无 token 返回 401" ($resp.Status -eq 401) ("status=" + $resp.Status)

        $resp = Http-Post ($base + "/api/clean") '{"target":"cache","apply":false}' $hdr
        Assert-True "ui clean 预览返回 200" ($resp.Status -eq 200) ("status=" + $resp.Status)
        Assert-Contains "ui clean 预览未执行" $resp.Body '"applied":false'

        $resp = Http-Post ($base + "/api/clean") '{"target":"cache","apply":true}' $hdr
        Assert-True "ui clean 执行返回 200" ($resp.Status -eq 200) ("status=" + $resp.Status)
        Assert-Contains "ui clean 执行已生效" $resp.Body '"applied":true'

        $resp = Http-Post ($base + "/api/prune") '{"all":true,"keep":2,"apply":false}' $hdr
        Assert-True "ui prune 预览返回 200" ($resp.Status -eq 200) ("status=" + $resp.Status)
        Assert-Contains "ui prune 预览未执行" $resp.Body '"applied":false'
        Assert-Contains "ui prune 预览列出保留项" $resp.Body '"kept":['
        Assert-Contains "ui prune 预览无需清理" $resp.Body '"removed":[]'

        $resp = Http-Post ($base + "/api/prune") '{"tool":"maven","keep":1,"apply":false}' $hdr
        Assert-True "ui prune maven keep=1 返回 200" ($resp.Status -eq 200) ("status=" + $resp.Status)
        Assert-Contains "ui prune maven keep=1 将清理 3.8.9" $resp.Body '"version":"3.8.9"'
        Assert-Exists "ui prune 预览后 3.8.9 目录仍在" $v389

        $resp = Http-Post ($base + "/api/prune") '{"tool":"","all":false,"keep":2,"apply":false}' $hdr
        Assert-True "ui prune 非法参数返回 400" ($resp.Status -eq 400) ("status=" + $resp.Status)

        $resp = Http-Get ($base + "/api/update/check") $hdr
        Assert-True "ui update check 返回 200" ($resp.Status -eq 200) ("status=" + $resp.Status)
        Assert-Contains "ui update check 返回 rows" $resp.Body '"rows"'

        $resp = Http-Post ($base + "/api/update") '{"spec":"","force":false}' $hdr
        Assert-True "ui update 空 spec 返回 400" ($resp.Status -eq 400) ("status=" + $resp.Status)
    }

    if ($UiProc -and -not $UiProc.HasExited) { $UiProc.Kill(); Start-Sleep -Milliseconds 300 }
    $UiProc = $null

    # ===== 4. uninstall 与 clean / env =====
    $r = Invoke-Dvm @("uninstall", "maven@3.8.9")
    Assert-Contains "uninstall 非激活版本输出 Uninstalled" $r.Out "Uninstalled: maven@3.8.9"
    Assert-NotExists "uninstall 删除 3.8.9 目录" $v389
    Assert-Exists "仍有其他版本时 mvn shim 保留" (Join-Path $Shims "mvn.exe")

    $r = Invoke-Dvm @("uninstall", "maven@3.9.16")
    Assert-Contains "uninstall 激活版本输出 Uninstalled" $r.Out "Uninstalled: maven@3.9.16"
    Assert-NotExists "uninstall 删除 3.9.16 目录" $v3916
    Assert-NotExists "删光版本后 mvn shim 被清理" (Join-Path $Shims "mvn.exe")

    $r = Invoke-Dvm @("current")
    Assert-Contains "uninstall 激活版本后 current 为空" $r.Out "No active runtime."

    $r = Invoke-Dvm @("clean", "cache")
    Assert-Contains "clean cache 默认 dry-run" $r.Out "[DRY-RUN"
    $r = Invoke-Dvm @("clean", "cache", "--force")
    Assert-Contains "clean cache --force 执行" $r.Out "[APPLIED"

    $r = Invoke-Dvm @("env", "--shell", "powershell")
    Assert-Contains "env --shell powershell 输出 shims 路径" $r.Out "shims"
    Assert-Contains "env --shell powershell 输出 PATH 设置" $r.Out "PATH"
} finally {
    Remove-Sandbox
    $env:USERPROFILE = $OldUserProfile
    $env:HOME = $OldHome
}

Write-Host ""
Write-Host ("PASSED: " + $script:Passed + " / FAILED: " + $script:Failed)
if ($script:Failed -gt 0) {
    Write-Host "SMOKE TESTS FAILED." -ForegroundColor Red
    exit 1
}
Write-Host "ALL SMOKE TESTS PASSED." -ForegroundColor Green
exit 0
