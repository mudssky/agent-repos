# Synced from modules/modules/release-scripts/installers; edit upstream and re-sync.
#Requires -Version 5.1
<#
.SYNOPSIS
参数化 Windows 幂等一键安装脚本（Spec v1），强制 SHA-256 校验与原子替换。
#>
param(
    [Parameter(Mandatory = $true)][string]$AppName,
    [Parameter(Mandatory = $true)][string]$Repo,
    [string]$Version = "",
    [string]$Mirror = "",
    [string]$InstallDir = "",
    [string]$AssetTemplate = "{APP}-{TAG}-windows-{ARCH}.zip",
    [string]$ArchiveMode = "zip",
    [string]$SumsFile = "SHA256SUMS.txt"
)

$ErrorActionPreference = "Stop"

if ([string]::IsNullOrWhiteSpace($InstallDir)) {
    $InstallDir = Join-Path $env:LOCALAPPDATA "Programs\$AppName"
}

function Resolve-WithMirror([string]$Url) {
    if ([string]::IsNullOrWhiteSpace($Mirror)) {
        return $Url
    }
    return "$($Mirror.TrimEnd('/'))/$Url"
}

$Arch = if ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture -eq [System.Runtime.InteropServices.Architecture]::Arm64) { "arm64" } else { "amd64" }

if ([string]::IsNullOrWhiteSpace($Version) -or $Version -eq "latest") {
    $release = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repo/releases/latest" -Headers @{ "User-Agent" = "$AppName-installer" }
    $Tag = $release.tag_name
} else {
    $Tag = if ($Version.StartsWith("v")) { $Version } else { "v$Version" }
}
$CleanVer = $Tag.TrimStart("v")

$ExeName = "$AppName.exe"
$TargetExe = Join-Path $InstallDir $ExeName
if (Test-Path $TargetExe) {
    $currentOut = & $TargetExe --version 2>$null
    if ($currentOut -match "\b$([regex]::Escape($CleanVer))\b") {
        Write-Host "[$AppName-install] $AppName $CleanVer is already installed at $TargetExe (skipped)."
        exit 0
    }
}

$Asset = $AssetTemplate.Replace("{APP}", $AppName).Replace("{TAG}", $Tag).Replace("{VER}", $CleanVer).Replace("{ARCH}", $Arch)
$BaseUrl = "https://github.com/$Repo/releases/download/$Tag"
$AssetUrl = Resolve-WithMirror "$BaseUrl/$Asset"
$SumsUrl = Resolve-WithMirror "$BaseUrl/$SumsFile"

$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("$AppName-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $TmpDir -Force | Out-Null

try {
    $AssetPath = Join-Path $TmpDir $Asset
    $SumsPath = Join-Path $TmpDir $SumsFile

    Write-Host "[$AppName-install] Downloading $Asset ($Tag)..."
    Invoke-WebRequest -Uri $AssetUrl -OutFile $AssetPath -UseBasicParsing
    Invoke-WebRequest -Uri $SumsUrl -OutFile $SumsPath -UseBasicParsing

    $ExpectedHash = $null
    foreach ($line in Get-Content $SumsPath) {
        if ($line -match "^([a-fA-F0-9]{64})\s+\*?$([regex]::Escape($Asset))$") {
            $ExpectedHash = $Matches[1].ToLowerInvariant()
            break
        }
    }
    if (-not $ExpectedHash) {
        throw "Missing checksum for $Asset in $SumsFile"
    }

    $ActualHash = (Get-FileHash -Path $AssetPath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($ActualHash -ne $ExpectedHash) {
        throw "SHA-256 mismatch! expected=$ExpectedHash actual=$ActualHash"
    }

    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    if ($ArchiveMode -eq "zip") {
        $ExtractDir = Join-Path $TmpDir "extract"
        Expand-Archive -Path $AssetPath -DestinationPath $ExtractDir -Force
        $SrcExe = Join-Path $ExtractDir $ExeName
    } elseif ($ArchiveMode -eq "raw") {
        $SrcExe = $AssetPath
    } else {
        throw "Unsupported ArchiveMode: $ArchiveMode"
    }

    if (-not (Test-Path $SrcExe)) {
        throw "Expected binary not found: $SrcExe"
    }

    $Backup = "$TargetExe.old"
    if (Test-Path $Backup) { Remove-Item $Backup -Force -ErrorAction SilentlyContinue }
    if (Test-Path $TargetExe) { Move-Item $TargetExe $Backup -Force }
    Move-Item $SrcExe $TargetExe -Force
    if (Test-Path $Backup) { Remove-Item $Backup -Force -ErrorAction SilentlyContinue }

    Write-Host "[$AppName-install] Installed $AppName $CleanVer to $TargetExe"
} finally {
    Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
}
