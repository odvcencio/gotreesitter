# Install prebuilt gotreesitter, grammargen, and tsquery binaries on Windows.
#
# Usage:
#   irm https://raw.githubusercontent.com/odvcencio/gotreesitter/main/scripts/install.ps1 | iex
#   $env:GOTREESITTER_VERSION = "v1.0.0"; irm .../install.ps1 | iex

$ErrorActionPreference = "Stop"

$Repo = "odvcencio/gotreesitter"
$InstallDir = if ($env:GOTREESITTER_INSTALL_DIR) { $env:GOTREESITTER_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "gotreesitter\bin" }
$Version = $env:GOTREESITTER_VERSION

$RawArch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
$Arch = switch ($RawArch) {
  "AMD64" { "amd64" }
  "ARM64" { "arm64" }
  default { throw "Unsupported Windows architecture: $RawArch" }
}

if (-not $Version) {
  $Release = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repo/releases/latest"
  $Version = $Release.tag_name
  if (-not $Version) {
    throw "Could not determine latest release tag; set GOTREESITTER_VERSION=vX.Y.Z"
  }
}

$Tag = if ($Version.StartsWith("v")) { $Version } else { "v$Version" }
$Ver = $Tag.TrimStart("v")
$Archive = "gotreesitter_${Ver}_windows_${Arch}.zip"
$BaseUrl = "https://github.com/$Repo/releases/download/$Tag"

$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("gotreesitter-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $TmpDir | Out-Null

try {
  $ZipPath = Join-Path $TmpDir $Archive
  $SumsPath = Join-Path $TmpDir "SHA256SUMS"

  Write-Host "Downloading $Archive ($Tag)..."
  Invoke-WebRequest -Uri "$BaseUrl/$Archive" -OutFile $ZipPath
  Invoke-WebRequest -Uri "$BaseUrl/SHA256SUMS" -OutFile $SumsPath

  $ExpectedLine = Get-Content $SumsPath | Where-Object { $_ -match "^[0-9a-fA-F]{64}\s+\*?$([regex]::Escape($Archive))$" } | Select-Object -First 1
  if (-not $ExpectedLine) {
    throw "$Archive not found in SHA256SUMS"
  }
  $ExpectedHash = ($ExpectedLine -split "\s+")[0].ToLowerInvariant()
  $ActualHash = (Get-FileHash -Path $ZipPath -Algorithm SHA256).Hash.ToLowerInvariant()
  if ($ActualHash -ne $ExpectedHash) {
    throw "Checksum mismatch for $Archive (expected $ExpectedHash, got $ActualHash)"
  }

  $ExtractDir = Join-Path $TmpDir "extracted"
  Expand-Archive -Path $ZipPath -DestinationPath $ExtractDir -Force

  New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
  foreach ($Bin in @("gotreesitter.exe", "grammargen.exe", "tsquery.exe")) {
    $Src = Join-Path $ExtractDir $Bin
    if (-not (Test-Path $Src)) {
      throw "Expected binary $Bin missing from $Archive"
    }
    Copy-Item -Path $Src -Destination (Join-Path $InstallDir $Bin) -Force
  }

  Write-Host "Installed gotreesitter ($Tag) to $InstallDir"
  if ($env:PATH -notlike "*$InstallDir*") {
    Write-Host "Add $InstallDir to your user PATH in PowerShell:"
    Write-Host "  `$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')"
    Write-Host "  [Environment]::SetEnvironmentVariable('Path', `"`$userPath;$InstallDir`", 'User')"
  }
} finally {
  Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
}
