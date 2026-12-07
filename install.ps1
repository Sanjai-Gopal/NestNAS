# NestNAS installer for Windows (PowerShell):
#   irm https://raw.githubusercontent.com/Saransh-Jainbu/nestnas/main/install.ps1 | iex
$ErrorActionPreference = "Stop"
$repo = if ($env:NESTNAS_REPO) { $env:NESTNAS_REPO } else { "Saransh-Jainbu/nestnas" }
$dir  = Join-Path $env:LOCALAPPDATA "NestNAS"
New-Item -ItemType Directory -Force $dir | Out-Null
$exe  = Join-Path $dir "nestnas.exe"
$base = "https://github.com/$repo/releases/latest/download"
$tmp  = Join-Path $env:TEMP "nestnas-install"
New-Item -ItemType Directory -Force $tmp | Out-Null
# ARM64 Windows (e.g. Snapdragon laptops) gets the native ARM build; PowerShell running under
# x64 emulation reports the real CPU in PROCESSOR_ARCHITEW6432.
$arch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
$asset = if ($arch -eq "ARM64") { "nestnas-windows-arm64.exe" } else { "nestnas-windows-amd64.exe" }
Write-Host "Downloading NestNAS ($asset)..."
Invoke-WebRequest "$base/$asset" -OutFile "$tmp\nestnas.exe"
Invoke-WebRequest "$base/SHA256SUMS" -OutFile "$tmp\SHA256SUMS"
$want = ((Get-Content "$tmp\SHA256SUMS" | Where-Object { $_ -match "  $([regex]::Escape($asset))$" }) -split "\s+")[0]
$got  = (Get-FileHash "$tmp\nestnas.exe" -Algorithm SHA256).Hash.ToLower()
if (-not $want -or $got -ne $want.ToLower()) { throw "Checksum mismatch. Nothing was installed." }
Copy-Item "$tmp\nestnas.exe" $exe -Force
Write-Host "Installed to $exe"
& $exe service install
