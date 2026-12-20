# keep-e2e on Windows: filex's desktop app, the real Electron driven by
# Playwright, keeps folders and files of a real `filex serve` on this
# computer. It runs desktop/scripts/keep-e2e.mjs of the filex checkout it is
# given, every phase of it: Keep on this computer, a kept parent taking in a
# kept child, the root moved (to another drive when -Root2Base is on one),
# "Sync this folder..." and "Sync this file...", unkeeping, and an account's
# own folder kept by itself (named after its owner, taken over again after
# "Keep online only", nothing downloaded twice).
#
#   ./keep.ps1 -Filex <built filex checkout> -Choice 1|0 -Out <dir> [-Root2Base <dir>] [-Server <filex.exe>]
#
# The checkout is built first (keep.yml): the UI, bin\filex.exe (or the
# -Server given, relative to the checkout), the desktop app and its CLI.
# The server, its administrator and every password are made up here for the
# run and end with it; nothing is read from a secret.
# -Choice answers the unkeep question: 1 leaves the local copy, 0 moves it to
# the Recycle Bin.
param(
  [Parameter(Mandatory)][string]$Filex,
  [ValidateSet('0', '1')][string]$Choice = '1',
  [Parameter(Mandatory)][string]$Out,
  [string]$Root2Base = '',
  [string]$Server = 'bin\filex.exe',
  [int]$Port = 5299
)
$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force $Out | Out-Null
$exe = if ([IO.Path]::IsPathRooted($Server)) { $Server } else { Join-Path $Filex $Server }
if (-not (Test-Path $exe)) { throw "no $exe - build the checkout first" }
$desktop = Join-Path $Filex 'desktop'
$cli = Join-Path $desktop 'build\bin\filex.exe'
if (-not (Test-Path $cli)) { throw "no $cli - run the desktop app's fetch-cli first" }

$base = Join-Path ([IO.Path]::GetTempPath()) ('filex-keep-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$data = Join-Path $base 'data'
$store = Join-Path $base 'storage-docs'
New-Item -ItemType Directory -Force $data, $store | Out-Null
$url = "http://127.0.0.1:$Port"
$adminEmail = 'admin@example.com'
$adminPw = 'Kp-' + [guid]::NewGuid().ToString('N') + '-9z'
$secretKey = [guid]::NewGuid().ToString('N') + [guid]::NewGuid().ToString('N')

$electron = Get-Content -Raw (Join-Path $desktop 'node_modules\electron\package.json') | ConvertFrom-Json
$distVersion = Join-Path $desktop 'node_modules\electron\dist\version'
$electronDist = if (Test-Path $distVersion) { (Get-Content -Raw $distVersion).Trim() } else { 'not installed' }
"node $(node --version), electron $($electron.version) (dist $electronDist), $([Runtime.InteropServices.RuntimeInformation]::OSDescription) $([Runtime.InteropServices.RuntimeInformation]::OSArchitecture)" |
  Tee-Object -FilePath (Join-Path $Out 'versions.txt')

# The server's settings reach it alone: the desktop app and the CLI it starts
# never see the administrator's password.
$serverEnv = @{
  FILEX_DATA_DIR = $data; FILEX_LISTEN = "127.0.0.1:$Port"; FILEX_PUBLIC_URL = $url
  FILEX_ADMIN_EMAIL = $adminEmail; FILEX_ADMIN_PASSWORD = $adminPw; FILEX_SECRET_KEY = $secretKey
}
foreach ($k in $serverEnv.Keys) { [Environment]::SetEnvironmentVariable($k, $serverEnv[$k]) }
try {
  # Not $server: PowerShell names are case-blind, and -Server is a [string].
  $serve = Start-Process -FilePath $exe -ArgumentList 'serve' -PassThru -NoNewWindow `
    -RedirectStandardOutput (Join-Path $Out 'server.stdout') -RedirectStandardError (Join-Path $Out 'server.stderr')
} finally {
  foreach ($k in $serverEnv.Keys) { [Environment]::SetEnvironmentVariable($k, $null) }
}

$rc = 1
try {
  $deadline = (Get-Date).AddSeconds(90)
  $up = $false
  while (-not $up -and (Get-Date) -lt $deadline) {
    if ($serve.HasExited) { throw "filex serve exited ($($serve.ExitCode)); see server.stderr" }
    try { $up = (Invoke-WebRequest -Uri "$url/healthz" -TimeoutSec 5 -SkipHttpErrorCheck).StatusCode -eq 200 } catch { $up = $false }
    if (-not $up) { Start-Sleep -Seconds 1 }
  }
  if (-not $up) { throw 'no /healthz 200 within 90 s' }
  'filex serve is up'

  $env:SERVER = $url; $env:EMAIL = $adminEmail; $env:PASSWORD = $adminPw; $env:STORE = $store
  try {
    # The lab's copy beside this script, else the checkout's own.
    $storage = Join-Path $PSScriptRoot 'keep-storage.mjs'
    if (-not (Test-Path $storage)) { $storage = Join-Path $desktop 'scripts\lib\keep-storage.mjs' }
    node $storage
    if ($LASTEXITCODE) { throw "keep-storage.mjs exited $LASTEXITCODE" }
  } finally {
    Remove-Item Env:SERVER, Env:EMAIL, Env:PASSWORD, Env:STORE -ErrorAction SilentlyContinue
  }

  $env:FILEX_SERVER = $url
  $env:FILEX_EMAIL = $adminEmail
  $env:FILEX_PASSWORD = $adminPw
  $env:FILEX_STORAGE = 'docs'
  $env:FILEX_TEST_DIALOG_CHOICE = $Choice
  $sameDrive = $true
  if ($Root2Base) {
    New-Item -ItemType Directory -Force $Root2Base | Out-Null
    $env:FILEX_TEST_ROOT2_BASE = $Root2Base
    $sameDrive = ([IO.Path]::GetPathRoot($Root2Base)) -eq ([IO.Path]::GetPathRoot([IO.Path]::GetTempPath()))
  }
  "unkeep answer $Choice; the moved root on $(if ($Root2Base) { $Root2Base } else { 'the temp drive' }) ($(if ($sameDrive) { 'same drive' } else { 'another drive' }))"

  Push-Location $desktop
  $ErrorActionPreference = 'Continue'
  try {
    node scripts/keep-e2e.mjs 2>&1 | ForEach-Object { "$_" } | Tee-Object -FilePath (Join-Path $Out 'keep-e2e.out')
    $rc = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = 'Stop'
    Pop-Location
  }
} finally {
  if ($serve -and -not $serve.HasExited) { Stop-Process -Id $serve.Id -Force -ErrorAction SilentlyContinue }
  foreach ($k in 'FILEX_SERVER', 'FILEX_EMAIL', 'FILEX_PASSWORD', 'FILEX_STORAGE', 'FILEX_TEST_DIALOG_CHOICE', 'FILEX_TEST_ROOT2_BASE') {
    Remove-Item "Env:$k" -ErrorAction SilentlyContinue
  }
}

$lines = if (Test-Path (Join-Path $Out 'keep-e2e.out')) { Get-Content (Join-Path $Out 'keep-e2e.out') } else { @() }
$pass = @($lines | Where-Object { $_ -match '^PASS  ' }).Count
$fail = @($lines | Where-Object { $_ -match '^FAIL  ' }).Count
# The own-folder phase's checks, by their words in keep-e2e.mjs (keepOwnFolder).
$ownWords = "own folder|nothing is made under its uid|its files land in the folder of that name|keeping it again while kept|leaving the local copy ends the pair|kept again, it takes over|the new pair syncs into that folder|what the first Keep brought"
$own = @($lines | Where-Object { $_ -match "^(PASS|FAIL)  .*($ownWords)" })
$summary = @(
  "### keep-e2e: $pass PASS, $fail FAIL (exit $rc)",
  '',
  "Electron $($electron.version), unkeep answer $Choice, moved root on $(if ($sameDrive) { 'the same drive' } else { 'another drive' }).",
  '',
  "The account's own folder: $(@($own | Where-Object { $_ -match '^PASS' }).Count) PASS, $(@($own | Where-Object { $_ -match '^FAIL' }).Count) FAIL."
)
$summary | Tee-Object -FilePath (Join-Path $Out 'summary.md')
if ($env:GITHUB_STEP_SUMMARY) { $summary | Out-File -FilePath $env:GITHUB_STEP_SUMMARY -Append -Encoding utf8 }
if ($rc -eq 0 -and $fail -eq 0 -and $pass -gt 0) { exit 0 }
exit 1
