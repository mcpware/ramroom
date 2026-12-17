# ramroom launcher for Windows PowerShell: same steps as bin/ramroom.
$ErrorActionPreference = 'Stop'
$here = Split-Path -Parent $MyInvocation.MyCommand.Path
$version = (Get-Content "$here\VERSION" -Raw).Trim()
if ($env:RAMROOM_DEV_BIN) { & $env:RAMROOM_DEV_BIN @args; exit $LASTEXITCODE }
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$asset = "ramroom-windows-$arch.exe"
# One cache per user, the same folder bin/ramroom uses from Git Bash (not
# $env:CLAUDE_PLUGIN_DATA, which only hooks and monitors get).
$data = Join-Path $env:LOCALAPPDATA 'ramroom'
$bin = Join-Path $data "bin\ramroom-$version-windows-$arch.exe"
if (-not (Test-Path $bin)) {
  $line = Select-String -Path "$here\SHA256SUMS" -Pattern " $([regex]::Escape($asset))$" | Select-Object -First 1
  if (-not $line) { Write-Error "ramroom: no checksum for $asset in SHA256SUMS"; exit 1 }
  $want = ($line.Line -split ' ')[0]
  New-Item -ItemType Directory -Force -Path (Split-Path $bin) | Out-Null
  $tmp = "$bin.download"
  $url = "https://github.com/mcpware/ramroom/releases/download/v$version/$asset"
  try { Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $tmp }
  catch { Write-Error "ramroom: could not download $url ($_)"; exit 1 }
  $got = (Get-FileHash -Algorithm SHA256 $tmp).Hash.ToLower()
  if ($got -ne $want) { Remove-Item $tmp; Write-Error "ramroom: checksum mismatch for $asset; not running it"; exit 1 }
  Move-Item $tmp $bin
}
# A stable path for hooks set up outside the plugin (Codex): a .cmd shim that
# calls the current version and follows plugin updates.
$name = Split-Path -Leaf $bin
$stable = Join-Path $data 'bin\ramroom.cmd'
if (-not ((Test-Path $stable) -and (Select-String -Path $stable -SimpleMatch $name -Quiet))) {
  Set-Content -Path $stable -Value "@`"%~dp0$name`" %*" -Encoding ASCII
}
$env:RAMROOM_STABLE_BIN = $stable
& $bin @args
exit $LASTEXITCODE
