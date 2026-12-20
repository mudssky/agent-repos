<#
.SYNOPSIS
  Install agent-repos (and short `repos` shim) on Windows from GitHub Releases with SHA-256 verification.
.EXAMPLE
  irm https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.ps1 | iex
#>
param(
  [string]$Version = "latest",
  [string]$InstallDir = (Join-Path $env:LOCALAPPDATA "Programs\agent-repos")
)

$ErrorActionPreference = "Stop"
$Repo = "mudssky/agent-repos"

$Arch = switch ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture) {
  "X64"   { "amd64" }
  "Arm64" { "arm64" }
  default { throw "Unsupported Windows architecture: $_" }
}

$Asset = "agent-repos_windows_${Arch}.exe"
$BaseUrl = if ($Version -eq "latest") {
  "https://github.com/$Repo/releases/latest/download"
} else {
  "https://github.com/$Repo/releases/download/$Version"
}

$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("agent-repos-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $TmpDir | Out-Null

try {
  $AssetPath = Join-Path $TmpDir $Asset
  $SumsPath = Join-Path $TmpDir "SHA256SUMS"

  Write-Host "Downloading $Asset from $BaseUrl..."
  Invoke-WebRequest -Uri "$BaseUrl/$Asset" -OutFile $AssetPath
  Invoke-WebRequest -Uri "$BaseUrl/SHA256SUMS" -OutFile $SumsPath

  $ExpectedLine = Get-Content $SumsPath | Where-Object { $_ -match "\s+$([regex]::Escape($Asset))$" } | Select-Object -First 1
  if (-not $ExpectedLine) {
    throw "Could not find $Asset in SHA256SUMS"
  }
  $ExpectedHash = ($ExpectedLine -split "\s+")[0].ToLowerInvariant()
  $ActualHash = (Get-FileHash -Path $AssetPath -Algorithm SHA256).Hash.ToLowerInvariant()
  if ($ActualHash -ne $ExpectedHash) {
    throw "SHA-256 checksum mismatch for $Asset (expected $ExpectedHash, got $ActualHash)"
  }

  New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
  $TargetExe = Join-Path $InstallDir "agent-repos.exe"
  Copy-Item -Path $AssetPath -Destination $TargetExe -Force

  # Create lightweight repos.cmd shim so `repos` works without requiring Windows symlink privileges.
  $ShimPath = Join-Path $InstallDir "repos.cmd"
  $Shim = "@echo off`r`n`"%~dp0agent-repos.exe`" %*`r`n"
  try {
    if (Test-Path -LiteralPath $ShimPath) {
      $Item = Get-Item -LiteralPath $ShimPath -Force
      if ($Item.PSIsContainer -or ($Item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
          $Item.Length -gt ($Shim.Length + 2) -or [IO.File]::ReadAllText($ShimPath).Trim() -ne $Shim.Trim()) {
        Write-Warning "Existing $ShimPath left unchanged"
      }
    } else {
      $Stream = [IO.File]::Open($ShimPath, [IO.FileMode]::CreateNew)
      try {
        $Bytes = [Text.Encoding]::ASCII.GetBytes($Shim)
        $Stream.Write($Bytes, 0, $Bytes.Length)
      } finally { $Stream.Dispose() }
    }
  } catch { Write-Warning "Could not install ${ShimPath}: $_" }

  $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
  if ($UserPath -notlike "*$InstallDir*") {
    [Environment]::SetEnvironmentVariable("Path", "$UserPath;$InstallDir", "User")
    Write-Host "Added $InstallDir to user PATH (restart your terminal to pick it up)."
  }

  Write-Host "Installed: $TargetExe"
  & $TargetExe --version
} finally {
  Remove-Item -Recurse -Force $TmpDir -ErrorAction SilentlyContinue
}
