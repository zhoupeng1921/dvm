# DVM install: add install dir and shims dir to user PATH
$ErrorActionPreference = 'Stop'
$log = Join-Path $PSScriptRoot 'install.log'

try {
    $installDir = (Get-Item $PSScriptRoot).FullName.TrimEnd('\')
    $shims = Join-Path $env:USERPROFILE '.dvm\shims'

    $userPath = [Environment]::GetEnvironmentVariable('PATH', 'User')
    $parts = @($userPath -split ';' | Where-Object { $_ -and $_.Trim() -ne '' })

    $changed = $false
    if ($parts -notcontains $installDir) {
        $parts += $installDir
        $changed = $true
    }
    if ($parts -notcontains $shims) {
        $parts += $shims
        $changed = $true
    }

    if ($changed) {
        [Environment]::SetEnvironmentVariable('PATH', ($parts -join ';'), 'User')
        Add-Content $log "PATH updated: added $installDir and $shims"
    } else {
        Write-Output 'PATH already contains entries'
        Add-Content $log 'PATH already contains entries'
    }

    Add-Content $log "Current user PATH: $([Environment]::GetEnvironmentVariable('PATH','User'))"
    exit 0
} catch {
    Add-Content $log "PATH update failed: $($_.Exception.Message)"
    Write-Error $_.Exception.Message
    exit 1
}
