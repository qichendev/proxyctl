# Self-contained Windows user-level installer (no administrator / UAC required).
param(
    [string]$Version = "",
    [switch]$Update,
    [switch]$Rollback,
    [switch]$Quiet
)

$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$Repo = "qichendev/proxyctl"
$Base = if ($env:PROXYCTL_HOME) { $env:PROXYCTL_HOME } else { Join-Path $env:LOCALAPPDATA "proxyctl" }
$VersionsDir = Join-Path $Base "versions"
$CurrentLink = Join-Path $Base "current"
$PreviousLink = Join-Path $Base "previous"
$ConfigPath = Join-Path $Base "config.json"

$Step = 0
$Total = if ($Rollback) { 3 } else { 8 }
$Phase = "argument parsing"

function Note([string]$Msg) {
    if (-not $Quiet) {
        [Console]::Error.WriteLine($Msg)
    }
}

function Stage([string]$Name) {
    $script:Phase = $Name
    $script:Step++
    Note "[$script:Step/$script:Total] $Name"
}

$IsFileScript = [bool]$PSCommandPath

function Finish([int]$Code) {
    if ($IsFileScript) { exit $Code }
    if ($Code -ne 0) { throw "proxyctl installer exited with code $Code" }
    return
}

function Die([string]$Msg) {
    [Console]::Error.WriteLine("proxyctl: $($script:Phase): $Msg")
    if ($IsFileScript) { exit 1 }
    throw "proxyctl: $($script:Phase): $Msg"
}

if ($Update -and $Rollback) { Die "conflicting actions: -Update and -Rollback" }
if ($Version -and ($Version -notmatch '^v\d+\.\d+\.\d+$')) { Die "expected stable version vX.Y.Z" }
if ($Rollback -and $Version) { Die "-Rollback does not accept -Version" }

function Get-Arch {
    try {
        $a = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
        if ($a -eq "x64") { return "amd64" }
        if ($a -eq "arm64") { return "arm64" }
    } catch {}
    switch ($env:PROCESSOR_ARCHITECTURE.ToUpperInvariant()) {
        "AMD64" { return "amd64" }
        "ARM64" { return "arm64" }
        default { Die "unsupported CPU architecture: $($env:PROCESSOR_ARCHITECTURE)" }
    }
}

function Get-LinkTarget([string]$Path) {
    if (-not (Test-Path $Path)) { return "" }
    $item = Get-Item $Path -Force
    if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) {
        $t = $item.Target
        if ($t -is [array]) { $t = $t[0] }
        return [string]$t
    }
    return ""
}

function Set-DirJunction([string]$LinkPath, [string]$TargetPath) {
    if (Test-Path $LinkPath) {
        $item = Get-Item $LinkPath -Force
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) {
            [IO.Directory]::Delete($LinkPath, $false)
        } else {
            Remove-Item -LiteralPath $LinkPath -Recurse -Force
        }
    }
    try {
        New-Item -ItemType Junction -Path $LinkPath -Target $TargetPath | Out-Null
    } catch {
        Copy-Item -LiteralPath $TargetPath -Destination $LinkPath -Recurse -Force
    }
}

function Add-UserPath([string]$Dir) {
    $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $parts = @()
    if ($userPath) {
        $parts = $userPath -split ';' | Where-Object { $_ -and $_.Trim() -ne "" }
    }
    $norm = $Dir.TrimEnd('\').ToLowerInvariant()
    foreach ($p in $parts) {
        if ($p.TrimEnd('\').ToLowerInvariant() -eq $norm) {
            return $false
        }
    }
    $newPath = ($parts + $Dir) -join ';'
    [Environment]::SetEnvironmentVariable("Path", $newPath, "User")
    if (($env:Path -split ';' | ForEach-Object { $_.TrimEnd('\').ToLowerInvariant() }) -notcontains $norm) {
        $env:Path = "$Dir;$env:Path"
    }
    return $true
}

function Test-ServiceActive([string]$Exe) {
    if (-not (Test-Path $Exe)) { return $false }
    try {
        $out = & $Exe status --json 2>$null
        return ($out -match '"service"\s*:\s*"active"')
    } catch {
        return $false
    }
}

function Get-Checksum([string]$File, [string]$ExpectedFileName) {
    foreach ($line in (Get-Content -LiteralPath $File)) {
        if ($line -match '^\s*([0-9a-fA-F]{64})\s+\*?(.+?)\s*$') {
            if ($Matches[2].Trim() -eq $ExpectedFileName) {
                return $Matches[1].ToLowerInvariant()
            }
        }
    }
    return ""
}

function Verify-Sha256([string]$FilePath, [string]$ExpectedHash, [string]$Label) {
    if ($ExpectedHash -notmatch '^[0-9a-fA-F]{64}$') {
        Die "missing or malformed checksum for $Label"
    }
    $actual = (Get-FileHash -LiteralPath $FilePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actual -ne $ExpectedHash.ToLowerInvariant()) {
        Die "$Label SHA-256 mismatch"
    }
}

function Activate-Version([string]$TargetVersionDir, [string]$OldVersionDir, [bool]$WasActive) {
    $candBox = Join-Path $TargetVersionDir "sing-box.exe"
    $candCtl = Join-Path $TargetVersionDir "proxyctl.exe"
    Note "  Validating candidate $(Split-Path -Leaf $TargetVersionDir)"
    & $candBox check -c $ConfigPath *> $null
    if ($LASTEXITCODE -ne 0) { Die "candidate core rejected configuration" }

    if ($WasActive -and (Test-Path (Join-Path $CurrentLink "proxyctl.exe"))) {
        & (Join-Path $CurrentLink "proxyctl.exe") stop *> $null
        Start-Sleep -Milliseconds 300
    }

    Note "  Switching active version"
    Set-DirJunction $CurrentLink $TargetVersionDir

    if ($WasActive) {
        Note "  Restarting proxyctl service"
        & (Join-Path $CurrentLink "proxyctl.exe") start *> $null
        if ($LASTEXITCODE -ne 0) {
            Note "Candidate failed, restoring previous version..."
            if ($OldVersionDir) {
                Set-DirJunction $CurrentLink $OldVersionDir
                & (Join-Path $CurrentLink "proxyctl.exe") start *> $null
            }
            Die "update failed; previous version restored"
        }
        Note "  Health check passed"
    } else {
        Note "  Service was stopped; leaving it stopped"
    }

    if ($OldVersionDir -and ($OldVersionDir -ne $TargetVersionDir)) {
        Set-DirJunction $PreviousLink $OldVersionDir
    }
}

Stage "Checking Windows environment and existing installation"
$Arch = Get-Arch
Note "  OS: Windows · Architecture: $Arch · User mode (no UAC required)"

New-Item -ItemType Directory -Path $Base -Force | Out-Null

$OldTarget = Get-LinkTarget $CurrentLink
$OldVersion = if ($OldTarget) { Split-Path -Leaf $OldTarget } else { "" }
if (($Update -or $Rollback) -and -not $OldTarget) {
    Die "proxyctl is not installed"
}
$WasActive = $false
if ($OldTarget) {
    $WasActive = Test-ServiceActive (Join-Path $CurrentLink "proxyctl.exe")
    Note "  Current version: $OldVersion; service active: $WasActive"
} else {
    Note "  No existing installation found"
}

if ($Rollback) {
    Stage "Locating previous installed version"
    $PrevTarget = Get-LinkTarget $PreviousLink
    if (-not $PrevTarget -or -not (Test-Path (Join-Path $PrevTarget "proxyctl.exe")) -or -not (Test-Path (Join-Path $PrevTarget "sing-box.exe"))) {
        Die "no previous version"
    }
    Stage "Activating previous version"
    Activate-Version $PrevTarget $OldTarget $WasActive
    Note "Rollback complete: $(Split-Path -Leaf $PrevTarget)"
    Finish 0; return
}

$Tmp = Join-Path ([IO.Path]::GetTempPath()) ("proxyctl-install-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $Tmp -Force | Out-Null

try {
    Stage "Resolving target version"
    if (-not $Version) {
        Note "  Checking the latest stable GitHub release"
        $req = [Net.HttpWebRequest]::Create("https://github.com/$Repo/releases/latest")
        $req.AllowAutoRedirect = $true
        $req.UserAgent = "proxyctl-installer"
        $resp = $req.GetResponse()
        $finalUrl = $resp.ResponseUri.AbsoluteUri
        $resp.Close()
        if ($finalUrl -match '/releases/tag/(v\d+\.\d+\.\d+)$') {
            $Version = $Matches[1]
        } else {
            Die "no stable release found"
        }
    }
    Note "  Target version: $Version"
    if ($OldVersion -eq $Version) {
        Note "Already installed: $Version (nothing to do)"
        Finish 0; return
    }

    Stage "Downloading proxyctl package and checksums"
    $Package = "proxyctl_windows_${Arch}.zip"
    $ReleaseUrl = "https://github.com/$Repo/releases/download/$Version"
    $PkgPath = Join-Path $Tmp $Package
    $ChecksumsPath = Join-Path $Tmp "checksums.txt"
    Note "  Downloading $Package"
    Invoke-WebRequest -Uri "$ReleaseUrl/$Package" -OutFile $PkgPath -UseBasicParsing
    Invoke-WebRequest -Uri "$ReleaseUrl/checksums.txt" -OutFile $ChecksumsPath -UseBasicParsing

    Stage "Verifying SHA-256 and extracting proxyctl package"
    $ExpectedPkgHash = Get-Checksum $ChecksumsPath $Package
    Verify-Sha256 $PkgPath $ExpectedPkgHash "proxyctl package"
    Note "  Package SHA-256 verified"

    $StageDir = Join-Path $Tmp "stage"
    Expand-Archive -LiteralPath $PkgPath -DestinationPath $StageDir -Force
    foreach ($reqFile in @("proxyctl.exe", "install.ps1", "uninstall.ps1", "core-version", "core-checksums.txt", "config.json")) {
        if (-not (Test-Path (Join-Path $StageDir $reqFile))) {
            Die "missing package member: $reqFile"
        }
    }

    $Core = (Get-Content -LiteralPath (Join-Path $StageDir "core-version") -Raw).Trim()
    if ($Core -notmatch '^\d+\.\d+\.\d+$') { Die "invalid pinned core version" }
    $CoreFile = "sing-box-$Core-windows-$Arch.zip"

    Stage "Downloading and verifying sing-box $Core"
    Note "  Downloading $CoreFile"
    $CoreDigest = Get-Checksum (Join-Path $StageDir "core-checksums.txt") $CoreFile
    $CoreZipPath = Join-Path $Tmp $CoreFile
    Invoke-WebRequest -Uri "https://github.com/SagerNet/sing-box/releases/download/v$Core/$CoreFile" -OutFile $CoreZipPath -UseBasicParsing
    Verify-Sha256 $CoreZipPath $CoreDigest "sing-box"
    Note "  sing-box SHA-256 verified"

    $CoreExtractDir = Join-Path $Tmp "core"
    Expand-Archive -LiteralPath $CoreZipPath -DestinationPath $CoreExtractDir -Force
    $SingBoxSrc = Join-Path $CoreExtractDir "sing-box-$Core-windows-$Arch\sing-box.exe"
    if (-not (Test-Path $SingBoxSrc)) { Die "sing-box.exe missing in upstream archive" }
    Copy-Item -LiteralPath $SingBoxSrc -Destination (Join-Path $StageDir "sing-box.exe") -Force

    Stage "Validating sing-box configuration and compatibility"
    $ValidateCfg = if (Test-Path $ConfigPath) {
        Note "  Existing configuration detected; preserving it"
        $ConfigPath
    } else {
        Note "  Validating default configuration"
        Join-Path $StageDir "config.json"
    }
    & (Join-Path $StageDir "sing-box.exe") check -c $ValidateCfg *> $null
    if ($LASTEXITCODE -ne 0) { Die "candidate core rejected configuration" }
    Note "  Configuration checks passed"

    Stage "Installing versioned program files"
    New-Item -ItemType Directory -Path $VersionsDir -Force | Out-Null
    Set-Content -LiteralPath (Join-Path $Base ".managed") -Value "" -NoNewline
    $TargetDir = Join-Path $VersionsDir $Version
    if (Test-Path $TargetDir) {
        Remove-Item -LiteralPath $TargetDir -Recurse -Force
    }
    New-Item -ItemType Directory -Path $TargetDir -Force | Out-Null
    foreach ($f in @("proxyctl.exe", "sing-box.exe", "install.ps1", "uninstall.ps1", "core-version", "core-checksums.txt")) {
        Copy-Item -LiteralPath (Join-Path $StageDir $f) -Destination (Join-Path $TargetDir $f) -Force
    }
    if (Test-Path (Join-Path $StageDir "LICENSE")) {
        Copy-Item -LiteralPath (Join-Path $StageDir "LICENSE") -Destination (Join-Path $TargetDir "LICENSE") -Force
    }

    if (-not $OldTarget) {
        Stage "Initializing user configuration and updating user PATH"
        if (-not (Test-Path $ConfigPath)) {
            Copy-Item -LiteralPath (Join-Path $StageDir "config.json") -Destination $ConfigPath -Force
        }
        Set-DirJunction $CurrentLink $TargetDir
        $addedPath = Add-UserPath $CurrentLink
        if ($addedPath) {
            Note "  Added $CurrentLink to user PATH (open a new terminal to use 'proxyctl')"
        } else {
            Note "  User PATH already contains $CurrentLink"
        }
    } else {
        Stage "Activating version and checking service"
        Activate-Version $TargetDir $OldTarget $WasActive
        $null = Add-UserPath $CurrentLink
    }

    Note ""
    if ($OldTarget) {
        Note "Update complete: proxyctl $Version (sing-box $Core)"
    } else {
        Note "Installation complete: proxyctl $Version (sing-box $Core)"
    }
    Note "  Executable: $(Join-Path $CurrentLink 'proxyctl.exe')"
    Note "  Config:     $ConfigPath"
    Note "  Listener:   127.0.0.1:7890 (HTTP/SOCKS5)"
    Note "  Privileges: user mode by default (UAC requested only for TUN)"
    if ($WasActive) {
        Note "  Service:    running"
    } else {
        Note "  Service:    stopped"
        Note "  Next: proxyctl sub add <url>; proxyctl start"
    }
    Note "  Help:       proxyctl --help"
} finally {
    if (Test-Path $Tmp) {
        Remove-Item -LiteralPath $Tmp -Recurse -Force -ErrorAction SilentlyContinue
    }
}
