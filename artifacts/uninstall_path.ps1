# DVM uninstall: remove install dir and shims dir from user PATH
$ErrorActionPreference = 'Stop'
$log = Join-Path $PSScriptRoot 'uninstall.log'

try {
    $installDir = (Get-Item $PSScriptRoot).FullName.TrimEnd('\')
    $shims = Join-Path $env:USERPROFILE '.dvm\shims'

    $userPath = [Environment]::GetEnvironmentVariable('PATH', 'User')
    $parts = @($userPath -split ';' | Where-Object { $_ -and $_.Trim() -ne '' }) | Where-Object {
        $t = $_.TrimEnd('\')
        ($t -ne $installDir) -and ($t -ne $shims)
    }

    [Environment]::SetEnvironmentVariable('PATH', ($parts -join ';'), 'User')
    Add-Content $log "Removed $installDir and $shims from user PATH"
    Add-Content $log "Current user PATH: $([Environment]::GetEnvironmentVariable('PATH','User'))"
    exit 0
} catch {
    Add-Content $log "PATH cleanup failed: $($_.Exception.Message)"
    Write-Error $_.Exception.Message
    exit 1
}
