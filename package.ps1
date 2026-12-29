# DVM package script (Windows / PowerShell)
# Builds dvm.exe (reusing build.ps1) and packs a portable zip:
#   dvm.exe, install.bat, uninstall.bat, install_path.ps1, uninstall_path.ps1,
#   README.txt, version.txt, COMMANDS.md, registry/*.yaml
#
# Usage:
#   .\package.ps1                     # build (default) + pack into dist/
#   .\package.ps1 -SkipBuild          # pack only, reuse artifacts\dvm.exe
#   .\package.ps1 -Version v1.0.0     # inject version into ldflags
#   .\package.ps1 -OutDir dist        # output zip directory
#   .\package.ps1 -GoRoot <path>      # pass-through to build.ps1
#
# Result: dist\dvm-<version>-windows-amd64.zip
[CmdletBinding()]
param(
    [switch]$SkipBuild,
    [string]$Version = "",
    [string]$OutDir = "dist",
    [string]$GoRoot = ""
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $MyInvocation.MyCommand.Path
Push-Location $RepoRoot

try {
    # ---- 0. build dvm.exe unless skipped ----
    $buildArgs = @()
    if ($Version) { $buildArgs += "-Version", $Version }
    if ($GoRoot)  { $buildArgs += "-GoRoot", $GoRoot }
    if (-not $SkipBuild) {
        Write-Host "==> Building dvm.exe via build.ps1 ..." -ForegroundColor Cyan
        & powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $RepoRoot "build.ps1") @buildArgs
        if ($LASTEXITCODE -ne 0) { throw "build.ps1 failed (exit=$LASTEXITCODE)" }
    }

    # ---- 1. locate dvm.exe ----
    $srcExe = Join-Path $RepoRoot "artifacts\dvm.exe"
    if (-not (Test-Path $srcExe)) { throw "dvm.exe not found at $srcExe" }

    # ---- 2. version string ----
    if (-not $Version) {
        # Try to read from the binary; fallback to timestamp.
        $vLine = ""
        try { $vLine = (& $srcExe version 2>$null | Out-String).Trim() } catch { $vLine = "" }
        # e.g. "DVM v0.2.0 (commit abc1234, built 2026-12-30T08:00:00Z)" -> 只取版本号 v0.2.0
        if ($vLine) {
            $parts = $vLine.Trim() -split '\s+'
            if ($parts.Count -ge 2 -and $parts[0] -eq 'DVM') {
                $Version = $parts[1]
            }
        }
        if (-not $Version) { $Version = "v0.0.0-" + (Get-Date -Format "yyyyMMdd-HHmm") }
    }

    # ---- 3. assemble staging dir ----
    $safeVer = $Version -replace '[^\w.-]', '_'
    $stage = Join-Path $env:TEMP ("_dvm_pkg_" + [guid]::NewGuid().ToString("N").Substring(0, 8))
    New-Item -ItemType Directory -Force $stage | Out-Null
    Copy-Item -Force $srcExe (Join-Path $stage "dvm.exe")

    # Companion scripts (install/uninstall + their PATH helpers)
    $scripts = @("install.bat", "uninstall.bat", "install_path.ps1", "uninstall_path.ps1")
    # 命令参考文档（打包时携带，用户无需源码即可查阅）
    $docSrc = Join-Path $RepoRoot "artifacts\COMMANDS.md"
    if (Test-Path $docSrc) { Copy-Item -Force $docSrc (Join-Path $stage "COMMANDS.md") }
    foreach ($s in $scripts) {
        $src = Join-Path $RepoRoot "artifacts\$s"
        if (-not (Test-Path $src)) { throw "missing $src" }
        Copy-Item -Force $src (Join-Path $stage $s)
    }

    # Built-in YAML providers (????????????????? ~/.dvm/registry)
    $regSrc = Join-Path $RepoRoot "registry"
    if (Test-Path $regSrc) {
        $regDst = Join-Path $stage "registry"
        New-Item -ItemType Directory -Force $regDst | Out-Null
        foreach ($y in Get-ChildItem $regSrc -File -Filter *.yaml) {
            Copy-Item -Force $y.FullName (Join-Path $regDst $y.Name)
        }
    }

    # README.txt (portable usage)
    $readme = @"
DVM - Developer Version Manager
================================
Portable version: $Version

QUICK START (Windows):
  1) Unzip this package to any folder (e.g. D:\dvm).
  2) Double-click install.bat  (or run it from a terminal:  .\install.bat)
  3) Open a NEW command prompt / PowerShell window (PATH was just changed).
  4) Start using dvm right away:
       dvm search jdk
       dvm install jdk@21
       dvm use jdk@21
     (java/node/go... versions you switch to become available in new windows)

What install.bat does:
  - Adds this folder to your user PATH (so `dvm` is found anywhere)
  - Adds %USERPROFILE%\.dvm\shims to your user PATH (shims for java/node/go...)
  - Runs `dvm init` to create %USERPROFILE%\.dvm
  - Writes a log next to it: install.log

UNINSTALL:
  Run uninstall.bat in this folder. It removes the PATH entries.
  Your installed runtimes under %USERPROFILE%\.dvm are kept.

NOTES:
  - All runtime tools are stored under %USERPROFILE%\.dvm\runtimes.
  - Switching versions: dvm use <tool>@<version>   e.g. dvm use jdk@21
  - Full help: dvm help
"@
    Set-Content -Path (Join-Path $stage "README.txt") -Value $readme -Encoding ASCII
    Set-Content -Path (Join-Path $stage "version.txt") -Value $Version -Encoding ASCII

    # ---- 4. create zip ----
    if (-not (Test-Path $OutDir)) { New-Item -ItemType Directory -Force $OutDir | Out-Null }
    $outAbs = (Resolve-Path $OutDir).ProviderPath
    $zipName = "dvm-$safeVer-windows-amd64.zip"
    $zipPath = Join-Path $outAbs $zipName
    if (Test-Path $zipPath) { Remove-Item -Force $zipPath }

    # Compress-Archive needs a temp dir whose root is the zip root; simplest:
    # create staging zip via System.IO.Compression.ZipFile so entries sit at root.
    Add-Type -AssemblyName System.IO.Compression.FileSystem | Out-Null
    Add-Type -AssemblyName System.IO.Compression | Out-Null
    $zip = [System.IO.Compression.ZipFile]::Open($zipPath, [System.IO.Compression.ZipArchiveMode]::Create)
    try {
        $stageRoot = (Resolve-Path $stage).ProviderPath
        foreach ($f in Get-ChildItem $stage -Recurse -File) {
            $rel = $f.FullName.Substring($stageRoot.Length).TrimStart('\','/')
            [System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip, $f.FullName, $rel, [System.IO.Compression.CompressionLevel]::Optimal) | Out-Null
        }
    } finally {
        $zip.Dispose()
    }

    $sizeMB = [math]::Round((Get-Item $zipPath).Length / 1MB, 1)
    Write-Host ""
    Write-Host "====== PACKAGE SUCCESS ======" -ForegroundColor Green
    Write-Host ("  zip     : " + $zipPath)
    Write-Host ("  version : " + $Version)
    Write-Host ("  size    : " + $sizeMB + " MB")
    Write-Host "  contents: dvm.exe, install.bat, uninstall.bat, install_path.ps1, uninstall_path.ps1, README.txt, version.txt, COMMANDS.md, registry/*.yaml"
    exit 0
} catch {
    Write-Host ("PACKAGE FAILED: " + $_.Exception.Message) -ForegroundColor Red
    Write-Host $_.ScriptStackTrace -ForegroundColor DarkGray
    exit 1
} finally {
    Pop-Location
}




