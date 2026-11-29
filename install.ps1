$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
try { [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12 } catch {}

function Invoke-DownloadWithRetry {
  param(
    [Parameter(Mandatory = $true)][string]$Uri,
    [Parameter(Mandatory = $true)][string]$OutFile,
    [int]$Attempts = 3
  )
  for ($i = 1; $i -le $Attempts; $i++) {
    try {
      if ($PSVersionTable.PSEdition -eq "Desktop") {
        Invoke-WebRequest -UseBasicParsing -Uri $Uri -OutFile $OutFile
      } else {
        Invoke-WebRequest -Uri $Uri -OutFile $OutFile
      }
      return
    } catch {
      if ($i -eq $Attempts) { throw }
      Start-Sleep -Seconds $i
    }
  }
}

$Repo = if ($env:DIDA_REPO) { $env:DIDA_REPO } else { "DeliciousBuding/dida-cli" }
$Version = $env:DIDA_VERSION
if ($Version -and -not $Version.StartsWith("v")) { $Version = "v$Version" }
$DownloadBase = if ($env:DIDA_DOWNLOAD_BASE) { $env:DIDA_DOWNLOAD_BASE.TrimEnd("/") } else { "" }
$InstallDir = if ($env:DIDA_INSTALL_DIR) { $env:DIDA_INSTALL_DIR } else { Join-Path $HOME ".local\bin" }

function Get-Platform {
  if (-not $IsWindows -and $PSVersionTable.PSEdition -eq "Core") {
    if ($IsLinux) { return "linux" }
    if ($IsMacOS) { return "darwin" }
  }
  return "windows"
}

function Get-Arch {
  switch ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()) {
    "x64" { return "amd64" }
    "arm64" { return "arm64" }
    default { throw "unsupported architecture: $([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture)" }
  }
}

$OS = Get-Platform
$Arch = Get-Arch
$Ext = if ($OS -eq "windows") { "zip" } else { "tar.gz" }
$Binary = if ($OS -eq "windows") { "dida.exe" } else { "dida" }
$TempDir = Join-Path ([System.IO.Path]::GetTempPath()) ("dida-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $TempDir | Out-Null

try {
  $ChecksumsPath = Join-Path $TempDir "checksums.txt"
  if ($DownloadBase) {
    $BaseUrl = $DownloadBase
    Invoke-DownloadWithRetry -Uri "$BaseUrl/checksums.txt" -OutFile $ChecksumsPath
    if ($Version) {
      $Asset = "dida_${Version}_${OS}_${Arch}.${Ext}"
    } else {
      $Pattern = "dida_v.*_${OS}_${Arch}\.$([regex]::Escape($Ext))$"
      $Asset = (Get-Content $ChecksumsPath | ForEach-Object { ($_ -split "\s+")[1] } | Where-Object { $_ -match $Pattern } | Select-Object -First 1)
      if ($Asset -match "^dida_(v[^_]+)_${OS}_${Arch}\.$([regex]::Escape($Ext))$") {
        $Version = $Matches[1]
      }
    }
  } elseif ($Version) {
    $BaseUrl = "https://github.com/$Repo/releases/download/$Version"
    $Asset = "dida_${Version}_${OS}_${Arch}.${Ext}"
    Invoke-DownloadWithRetry -Uri "$BaseUrl/checksums.txt" -OutFile $ChecksumsPath
  } else {
    $BaseUrl = "https://github.com/$Repo/releases/latest/download"
    Invoke-DownloadWithRetry -Uri "$BaseUrl/checksums.txt" -OutFile $ChecksumsPath
    $Pattern = "dida_v.*_${OS}_${Arch}\.$([regex]::Escape($Ext))$"
    $Asset = (Get-Content $ChecksumsPath | ForEach-Object { ($_ -split "\s+")[1] } | Where-Object { $_ -match $Pattern } | Select-Object -First 1)
    if ($Asset -match "^dida_(v[^_]+)_${OS}_${Arch}\.$([regex]::Escape($Ext))$") {
      $Version = $Matches[1]
    }
  }
  if (-not $Version -or -not $Asset) {
    throw "could not resolve latest release asset for $OS/$Arch"
  }

  Write-Host "Installing DidaCLI $Version for $OS/$Arch"
  $ArchivePath = Join-Path $TempDir $Asset
  Invoke-DownloadWithRetry -Uri "$BaseUrl/$Asset" -OutFile $ArchivePath

  $Line = Get-Content $ChecksumsPath | Where-Object { $_ -match "\s$([regex]::Escape($Asset))$" } | Select-Object -First 1
  if (-not $Line) { throw "checksum not found for $Asset" }
  $Expected = ($Line -split "\s+")[0].ToLowerInvariant()
  $Actual = (Get-FileHash -Algorithm SHA256 $ArchivePath).Hash.ToLowerInvariant()
  if ($Actual -ne $Expected) { throw "checksum mismatch for $Asset" }

  $OutDir = Join-Path $TempDir "out"
  New-Item -ItemType Directory -Path $OutDir | Out-Null
  if ($Ext -eq "zip") {
    Expand-Archive -Path $ArchivePath -DestinationPath $OutDir -Force
  } else {
    tar -xzf $ArchivePath -C $OutDir
  }

  New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
  $Source = Get-ChildItem -Path $OutDir -Recurse -Filter $Binary | Select-Object -First 1
  if (-not $Source) { throw "binary not found in archive" }
  $Target = Join-Path $InstallDir $Binary
  try {
    Copy-Item $Source.FullName $Target -Force
  } catch {
    # On Windows, a running dida.exe cannot be overwritten in place, but can be renamed aside.
    $OldTarget = "$Target.old"
    if (Test-Path $OldTarget) { Remove-Item $OldTarget -Force -ErrorAction SilentlyContinue }
    if (Test-Path $Target) { Move-Item $Target $OldTarget -Force }
    Copy-Item $Source.FullName $Target -Force
    Remove-Item $OldTarget -Force -ErrorAction SilentlyContinue
  }

  $NormalizedInstallDir = $InstallDir.TrimEnd('\', '/')
  $PathParts = ($env:PATH -split [System.IO.Path]::PathSeparator) | ForEach-Object { $_.TrimEnd('\', '/') }
  if ($PathParts -notcontains $NormalizedInstallDir) {
    Write-Host "PATH note: add $InstallDir to PATH to run dida from any shell."
  }

  & $Target version
  & $Target doctor --json
}
finally {
  Remove-Item -Recurse -Force $TempDir -ErrorAction SilentlyContinue
}
