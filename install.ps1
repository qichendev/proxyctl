# Self-contained Windows user-level installer (no administrator / UAC required).
# Supports automatic multi-mirror fallback for GitHub downloads with strict SHA-256 verification.
param(
    [string]$Version = "",
    [string]$Mirror = "",
    [switch]$Update,
    [switch]$Rollback,
    [switch]$Quiet
)

$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$Repo = "qichendev/proxyctl"
$DefaultMirrors = @("https://gh-proxy.com", "https://ghfast.top", "https://ghproxy.net")
$Base = if ($env:PROXYCTL_HOME) { $env:PROXYCTL_HOME } else { Join-Path $env:LOCALAPPDATA "proxyctl" }
$VersionsDir = Join-Path $Base "versions"
$CurrentLink = Join-Path $Base "current"
$PreviousLink = Join-Path $Base "previous"
$ConfigPath = Join-Path $Base "config.json"

$Step = 0
$Total = if ($Rollback) { 3 } else { 8 }
$Phase = "argument parsing"
$IsFileScript = [bool]$PSCommandPath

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

$MirrorMode = if ($Mirror) { $Mirror } elseif ($env:PROXYCTL_GH_MIRROR) { $env:PROXYCTL_GH_MIRROR } else { "auto" }
$MirrorCandidates = @()
switch -Regex ($MirrorMode) {
    '^auto$' { $MirrorCandidates = @("DIRECT") + $DefaultMirrors }
    '^(direct|none|off)$' { $MirrorCandidates = @("DIRECT") }
    '^https://.+' { $MirrorCandidates = @($MirrorMode.TrimEnd('/')) }
    default { Die "invalid -Mirror value (expected auto, direct, or https://...)" }
}
$PreferredSource = ""

function Get-SourceLabel([string]$Src) {
    if ($Src -eq "DIRECT") { return "GitHub" }
    return $Src
}

function Apply-Source([string]$Src, [string]$Url) {
    if ($Src -eq "DIRECT") { return $Url }
    return "$($Src.TrimEnd('/'))/$Url"
}

function Get-OrderedSources {
    $list = @()
    if ($script:PreferredSource) { $list += $script:PreferredSource }
    foreach ($s in $script:MirrorCandidates) {
        if ($s -ne $script:PreferredSource) { $list += $s }
    }
    return $list
}

function Invoke-HttpDownload([string]$Url, [string]$OutFile, [int]$TimeoutSec) {
    Invoke-WebRequest -Uri $Url -OutFile $OutFile -TimeoutSec $TimeoutSec -UseBasicParsing
}

function Resolve-LatestVersion {
    foreach ($src in (Get-OrderedSources)) {
        $timeout = if ($src -eq "DIRECT" -and $MirrorMode -eq "auto") { 8 } else { 15 }
        $full = Apply-Source $src "https://github.com/$Repo/releases/latest"
        try {
            $req = [Net.HttpWebRequest]::Create($full)
            $req.AllowAutoRedirect = $true
            $req.Timeout = $timeout * 1000
            $req.ReadWriteTimeout = $timeout * 1000
            $req.UserAgent = "proxyctl-installer"
            $resp = $req.GetResponse()
            $finalUrl = $resp.ResponseUri.AbsoluteUri
            $resp.Close()
            if ($finalUrl -match '/releases/tag/(v\d+\.\d+\.\d+)$') {
                $script:PreferredSource = $src
                if ($src -ne "DIRECT") { Note "  Resolved via mirror: $(Get-SourceLabel $src)" }
                return $Matches[1]
            }
        } catch {}

        if ($src -ne "DIRECT") {
            $rawUrl = Apply-Source $src "https://raw.githubusercontent.com/$Repo/main/VERSION"
            try {
                $resp = Invoke-WebRequest -Uri $rawUrl -TimeoutSec $timeout -UseBasicParsing
                $cand = ([string]$resp.Content).Trim()
                if ($cand -match '^v\d+\.\d+\.\d+$') {
                    $script:PreferredSource = $src
                    Note "  Resolved via mirror: $(Get-SourceLabel $src)"
                    return $cand
                }
            } catch {}
        }
        Note "  Could not resolve latest release via $(Get-SourceLabel $src), trying next source..."
    }
    Die "no stable release found (all download sources failed)"
}

function Download-Checksums([string]$Url, [string]$DestPath) {
    $tryList = @()
    if ($MirrorCandidates -contains "DIRECT") {
        $tryList += "DIRECT"
        foreach ($s in (Get-OrderedSources)) {
            if ($s -ne "DIRECT") { $tryList += $s }
        }
    } else {
        $tryList = Get-OrderedSources
    }

    $firstContent = $null
    $firstSrc = ""

    foreach ($src in $tryList) {
        $timeout = if ($src -eq "DIRECT" -and $MirrorMode -eq "auto") { 8 } else { 20 }
        $full = Apply-Source $src $Url
        $part = "$DestPath.part"
        if (Test-Path $part) { Remove-Item -LiteralPath $part -Force -ErrorAction SilentlyContinue }
        try {
            Invoke-HttpDownload $full $part $timeout
            $text = (Get-Content -LiteralPath $part -Raw).Trim()
            Remove-Item -LiteralPath $part -Force -ErrorAction SilentlyContinue
            if (-not $text) { continue }
            if ($src -eq "DIRECT") {
                Set-Content -LiteralPath $DestPath -Value $text -NoNewline
                return
            }
            if ($null -eq $firstContent) {
                $firstContent = $text
                $firstSrc = $src
                if ($MirrorMode -ne "auto") {
                    Set-Content -LiteralPath $DestPath -Value $firstContent -NoNewline
                    $script:PreferredSource = $src
                    return
                }
            } else {
                if ($text -eq $firstContent) {
                    Set-Content -LiteralPath $DestPath -Value $firstContent -NoNewline
                    Note "  Checksums cross-verified across $firstSrc and $src"
                    if (-not $script:PreferredSource -or $script:PreferredSource -eq "DIRECT") {
                        $script:PreferredSource = $firstSrc
                    }
                    return
                } else {
                    Note "  Warning: checksum mismatch between $firstSrc and $src; skipping"
                }
            }
        } catch {
            if (Test-Path $part) { Remove-Item -LiteralPath $part -Force -ErrorAction SilentlyContinue }
            if ($src -eq "DIRECT") {
                Note "  Direct GitHub checksum fetch timed out; falling back to mirrors with cross-check"
            }
        }
    }

    if ($null -ne $firstContent) {
        Set-Content -LiteralPath $DestPath -Value $firstContent -NoNewline
        Note "  Checksums fetched via $firstSrc"
        if (-not $script:PreferredSource -or $script:PreferredSource -eq "DIRECT") {
            $script:PreferredSource = $firstSrc
        }
        return
    }
    Die "failed to download checksums.txt from all sources"
}

function Download-Verified([string]$Url, [string]$DestPath, [string]$ExpectedHash, [string]$Label) {
    if ($ExpectedHash -notmatch '^[0-9a-fA-F]{64}$') {
        Die "missing or malformed SHA-256 checksum for $Label"
    }
    $expectedLower = $ExpectedHash.ToLowerInvariant()
    $part = "$DestPath.part"

    foreach ($src in (Get-OrderedSources)) {
        $timeout = if ($src -eq "DIRECT" -and $MirrorMode -eq "auto") { 120 } else { 300 }
        $full = Apply-Source $src $Url
        Note "  Downloading $Label via $(Get-SourceLabel $src)"
        if (Test-Path $part) { Remove-Item -LiteralPath $part -Force -ErrorAction SilentlyContinue }
        try {
            Invoke-HttpDownload $full $part $timeout
            $actual = (Get-FileHash -LiteralPath $part -Algorithm SHA256).Hash.ToLowerInvariant()
            if ($actual -eq $expectedLower) {
                Move-Item -LiteralPath $part -Destination $DestPath -Force
                $script:PreferredSource = $src
                $size = (Get-Item -LiteralPath $DestPath).Length
                Note "  Download complete: $size bytes"
                Note "  $Label SHA-256 verified"
                return
            }
            Note "  $Label SHA-256 mismatch from $(Get-SourceLabel $src), discarding and trying next source..."
        } catch {
            Note "  Download failed via $(Get-SourceLabel $src), trying next source..."
        }
        if (Test-Path $part) { Remove-Item -LiteralPath $part -Force -ErrorAction SilentlyContinue }
    }
    Die "failed to download verified $Label from all sources"
}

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

function Activate-Version([string]$TargetVersionDir, [string]$OldVersionDir, [bool]$WasActive) {
    $candBox = Join-Path $TargetVersionDir "sing-box.exe"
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
        $Version = Resolve-LatestVersion
    }
    Note "  Target version: $Version"
    if ($OldVersion -eq $Version) {
        Note "Already installed: $Version (nothing to do)"
        Finish 0; return
    }

    Stage "Downloading checksums and proxyctl package"
    $Package = "proxyctl_windows_${Arch}.zip"
    $ReleaseUrl = "https://github.com/$Repo/releases/download/$Version"
    $PkgPath = Join-Path $Tmp $Package
    $ChecksumsPath = Join-Path $Tmp "checksums.txt"
    Download-Checksums "$ReleaseUrl/checksums.txt" $ChecksumsPath
    $ExpectedPkgHash = Get-Checksum $ChecksumsPath $Package
    Download-Verified "$ReleaseUrl/$Package" $PkgPath $ExpectedPkgHash $Package

    Stage "Extracting proxyctl package"
    $StageDir = Join-Path $Tmp "stage"
    Expand-Archive -LiteralPath $PkgPath -DestinationPath $StageDir -Force
    foreach ($reqFile in @("proxyctl.exe", "install.ps1", "uninstall.ps1", "core-version", "core-checksums.txt", "config.json")) {
        if (-not (Test-Path (Join-Path $StageDir $reqFile))) {
            Die "missing package member: $reqFile"
        }
    }

    $Core = (Get-Content -LiteralPath (Join-Path $StageDir "core-version") -Raw).Trim()
    if ($Core -notmatch '^\d+\.\d+\.\d+$') { Die "invalid pinned core version" }

    Stage "Preparing sing-box $Core"
    if (Test-Path (Join-Path $StageDir "sing-box.exe")) {
        Note "  Extracted bundled sing-box $Core (verified with package SHA-256)"
    } else {
        $CoreFile = "sing-box-$Core-windows-$Arch.zip"
        $CoreDigest = Get-Checksum (Join-Path $StageDir "core-checksums.txt") $CoreFile
        $CoreZipPath = Join-Path $Tmp $CoreFile
        Download-Verified "https://github.com/SagerNet/sing-box/releases/download/v$Core/$CoreFile" $CoreZipPath $CoreDigest $CoreFile

        $CoreExtractDir = Join-Path $Tmp "core"
        Expand-Archive -LiteralPath $CoreZipPath -DestinationPath $CoreExtractDir -Force
        $SingBoxSrc = Join-Path $CoreExtractDir "sing-box-$Core-windows-$Arch\sing-box.exe"
        if (-not (Test-Path $SingBoxSrc)) { Die "sing-box.exe missing in upstream archive" }
        Copy-Item -LiteralPath $SingBoxSrc -Destination (Join-Path $StageDir "sing-box.exe") -Force
    }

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
    foreach ($opt in @("LICENSE", "SING-BOX-LICENSE", "THIRD_PARTY_NOTICES.txt")) {
        if (Test-Path (Join-Path $StageDir $opt)) {
            Copy-Item -LiteralPath (Join-Path $StageDir $opt) -Destination (Join-Path $TargetDir $opt) -Force
        }
    }
    if ((Test-Path (Join-Path $StageDir "geosite-cn.srs")) -and (Test-Path (Join-Path $StageDir "geoip-cn.srs"))) {
        $RulesDir = Join-Path $Base "rules"
        New-Item -ItemType Directory -Path $RulesDir -Force | Out-Null
        Copy-Item -LiteralPath (Join-Path $StageDir "geosite-cn.srs") -Destination (Join-Path $RulesDir "geosite-cn.srs") -Force
        Copy-Item -LiteralPath (Join-Path $StageDir "geoip-cn.srs") -Destination (Join-Path $RulesDir "geoip-cn.srs") -Force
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
