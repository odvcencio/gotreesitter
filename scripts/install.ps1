# Install prebuilt gotreesitter, grammargen, and tsquery binaries on Windows.
#
# Usage:
#   irm https://raw.githubusercontent.com/odvcencio/gotreesitter/main/scripts/install.ps1 | iex
#   $env:GOTREESITTER_VERSION = "v1.0.0"; irm .../install.ps1 | iex

$ErrorActionPreference = "Stop"

$Repo = "odvcencio/gotreesitter"
$InstallDir = if ($env:GOTREESITTER_INSTALL_DIR) { $env:GOTREESITTER_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "gotreesitter\bin" }
$Version = $env:GOTREESITTER_VERSION

$Arch = switch ($env:PROCESSOR_ARCHITECTURE) {
  "AMD64" { "amd64" }
  "ARM64" { "arm64" }
  default { throw "Unsupported Windows architecture: $env:PROCESSOR_ARCHITECTURE" }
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

  $ExpectedLine = Get-Content $SumsPath | Where-Object { $_ -match "\s+$([regex]::Escape($Archive))$" } | Select-Object -First 1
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
    if (Test-Path $Src) {
      Copy-Item -Path $Src -Destination (Join-Path $InstallDir $Bin) -Force
    }
  }

  Write-Host "Installed gotreesitter ($Tag) to $InstallDir"
  if ($env:PATH -notlike "*$InstallDir*") {
    Write-Host "Add $InstallDir to your PATH:"
    Write-Host "  setx PATH `"$InstallDir;%PATH%`""
  }
} finally {
  Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
}
