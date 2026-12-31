# Independent Windows user-level uninstaller (no administrator / UAC required).
param(
    [switch]$Purge,
    [switch]$Quiet,
    [int]$WaitPid = 0,
    [switch]$SelfDelete
)

$ErrorActionPreference = "Stop"

if ($WaitPid -gt 0) {
    $deadline = (Get-Date).AddSeconds(5)
    while ((Get-Date) -lt $deadline) {
        if (-not (Get-Process -Id $WaitPid -ErrorAction SilentlyContinue)) {
            break
        }
        Start-Sleep -Milliseconds 100
    }
}

$Base = if ($env:PROXYCTL_HOME) { $env:PROXYCTL_HOME } else { Join-Path $env:LOCALAPPDATA "proxyctl" }
$CurrentLink = Join-Path $Base "current"
$PreviousLink = Join-Path $Base "previous"
$VersionsDir = Join-Path $Base "versions"

$Step = 0
function Note([string]$Msg) {
    if (-not $Quiet) {
        [Console]::Error.WriteLine($Msg)
    }
}
function Stage([string]$Name) {
    $script:Step++
    Note "[$script:Step/4] $Name"
}

function Remove-DirLink([string]$Path) {
    if (-not (Test-Path $Path)) { return }
    $item = Get-Item $Path -Force
    if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) {
        [IO.Directory]::Delete($Path, $false)
    } else {
        Remove-Item -LiteralPath $Path -Recurse -Force
    }
}

function Remove-UserPath([string]$Dir) {
    $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
    if (-not $userPath) { return }
    $norm = $Dir.TrimEnd('\').ToLowerInvariant()
    $kept = @($userPath -split ';' | Where-Object { $_ -and $_.Trim() -ne "" -and $_.TrimEnd('\').ToLowerInvariant() -ne $norm })
    [Environment]::SetEnvironmentVariable("Path", ($kept -join ';'), "User")
}

try {
    Stage "Checking Windows user installation"
    if (-not (Test-Path $Base)) {
        Note "  Nothing installed at $Base"
        return
    }

    Stage "Stopping service and disabling login autostart"
    $Exe = Join-Path $CurrentLink "proxyctl.exe"
    if (Test-Path $Exe) {
        try { & $Exe stop *> $null } catch {}
        try { & $Exe disable *> $null } catch {}
        Start-Sleep -Milliseconds 300
    }
    try {
        & reg.exe delete "HKCU\Software\Microsoft\Windows\CurrentVersion\Run" /v proxyctl /f *> $null
    } catch {}
    Note "  Service stopped and autostart removed"

    Stage "Removing proxyctl executables and user PATH entry"
    Remove-UserPath $CurrentLink
    Remove-DirLink $CurrentLink
    Remove-DirLink $PreviousLink
    if (Test-Path $VersionsDir) {
        Remove-Item -LiteralPath $VersionsDir -Recurse -Force
    }
    foreach ($f in @(".managed", ".control.json", ".serve.pid", ".operation.lock")) {
        $p = Join-Path $Base $f
        if (Test-Path $p) { Remove-Item -LiteralPath $p -Force -ErrorAction SilentlyContinue }
    }
    Note "  Program files removed or already absent"

    Stage "Handling saved configuration"
    if ($Purge) {
        if (Test-Path $Base) {
            Remove-Item -LiteralPath $Base -Recurse -Force
        }
        Note "  Managed configuration removed or already absent"
    } else {
        Note "  Managed configuration retained, if present: $Base"
    }
    Note "Uninstall complete."
} finally {
    if ($SelfDelete -and $PSCommandPath -and (Test-Path -LiteralPath $PSCommandPath)) {
        Remove-Item -LiteralPath $PSCommandPath -Force -ErrorAction SilentlyContinue
    }
}
