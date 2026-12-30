# Files On-Demand end to end on a GitHub Windows runner, with the whole filex
# backend (filex Roadmap #432): a real `filex serve` (SQLite, a local
# storage), the real CLI (`client login`, `sync add --on-demand`,
# `sync run --watch --json`), and the user played from other processes:
# PowerShell, attrib, Explorer's context menu verbs (verb.ps1) and cfspike
# (state, registration, a CfDehydratePlaceholder from another program).
#
# -Auto 1 registers the folder the way filex does by default (Windows may
# free in-sync files itself); -Auto 0 without it (FILEX_ONDEMAND_AUTODEHYDRATE
# =0), then lets the next run register it again the default way, as a newer
# filex does over an older one's folder.
#
# Every account and password here is made up for this job and dies with the
# runner. Required checks fail the job; "info" checks only record.
param(
  [Parameter(Mandatory)] [string]$Filex,
  [Parameter(Mandatory)] [string]$Cfspike,
  [ValidateSet('1', '0')] [string]$Auto = '1',
  # 'edit': stop once an edited file has been looked at.
  [string]$Until = '',
  [string]$Base = (Join-Path $env:GITHUB_WORKSPACE 'e2e'),
  [string]$Out = (Join-Path $env:GITHUB_WORKSPACE 'out')
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 3

$port = 18080
$url = "http://127.0.0.1:$port"
$storeDir = Join-Path $Base 'store'
$od = Join-Path $Base 'od'
$odB = Join-Path $Base 'od-bob'
$seed = Join-Path $Base 'seed'
foreach ($d in $Base, $storeDir, $seed, $Out) { New-Item -ItemType Directory -Force -Path $d | Out-Null }
$sid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$results = [System.Collections.Generic.List[object]]::new()
$resultsFile = Join-Path $Out "e2e-auto$Auto.json"
$procs = [System.Collections.Generic.List[object]]::new()

function Check([string]$Name, [scriptblock]$Body, [switch]$Info) {
  Write-Host "....  $Name"
  $t = [System.Diagnostics.Stopwatch]::StartNew()
  try {
    $detail = (& $Body) -join ' '
    $results.Add([pscustomobject]@{ name = $Name; ok = $true; required = -not $Info; ms = $t.ElapsedMilliseconds; detail = "$detail" })
    Write-Host "PASS  $Name  $detail"
  } catch {
    $results.Add([pscustomobject]@{ name = $Name; ok = $false; required = -not $Info; ms = $t.ElapsedMilliseconds; detail = $_.Exception.Message })
    Write-Host "$(if ($Info) { 'INFO' } else { 'FAIL' })  $Name  $($_.Exception.Message)"
  }
  $results | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath $resultsFile
}
function Assert([bool]$Cond, [string]$Msg) { if (-not $Cond) { throw $Msg } }
function WaitUntil([scriptblock]$Cond, [int]$Seconds = 10) {
  $end = (Get-Date).AddSeconds($Seconds)
  while ((Get-Date) -lt $end) { if (& $Cond) { return $true }; Start-Sleep -Milliseconds 250 }
  return [bool](& $Cond)
}
# Runs File with ArgList (and Stdin), waits at most Seconds; stdout, or a
# throw with the exit code and stderr.
function Run([string]$File, [object[]]$ArgList, [int]$Seconds = 120, [string]$Stdin = $null) {
  $psi = [System.Diagnostics.ProcessStartInfo]::new($File)
  foreach ($a in $ArgList) { $psi.ArgumentList.Add([string]$a) }
  $psi.UseShellExecute = $false
  $psi.RedirectStandardOutput = $true
  $psi.RedirectStandardError = $true
  $psi.RedirectStandardInput = $true
  $psi.StandardOutputEncoding = [System.Text.Encoding]::UTF8
  $psi.StandardErrorEncoding = [System.Text.Encoding]::UTF8
  $psi.StandardInputEncoding = [System.Text.UTF8Encoding]::new($false)
  $p = [System.Diagnostics.Process]::Start($psi)
  if ($Stdin) { $p.StandardInput.WriteLine($Stdin) }
  $p.StandardInput.Close()
  $so = $p.StandardOutput.ReadToEndAsync()
  $se = $p.StandardError.ReadToEndAsync()
  $what = "$(Split-Path -Leaf $File) $(($ArgList | Select-Object -First 4) -join ' ')"
  if (-not $p.WaitForExit($Seconds * 1000)) {
    try { $p.Kill($true) } catch { }
    throw "$what did not finish within $Seconds s"
  }
  $p.WaitForExit()
  if ($p.ExitCode -ne 0) { throw "$what exited $($p.ExitCode): $("$($se.Result)".Trim())" }
  $so.Result
}
function Fx { Run $Filex $args 120 }
function Cf { Run $Cfspike $args 120 }
function State([string]$Path) { (Cf state $Path | Out-String | ConvertFrom-Json)[0] }
function Hash([string]$Path) { (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash }
function ShellVerb([string]$Path, [string]$Verb) {
  "$(Run 'pwsh' @('-NoProfile', '-STA', '-File', (Join-Path $PSScriptRoot 'verb.ps1'), '-Path', $Path, '-Verb', $Verb) 40)".Trim()
}
# The registration id of a pair, as filex names it (sync on-demand status).
function RootId([string]$Pair) {
  $st = @(Fx sync on-demand status --json | Out-String | ConvertFrom-Json)
  $id = @($st | Where-Object { $_.pair -eq $Pair } | ForEach-Object { $_.root_id })[0]
  if (-not $id) { throw "no root id for $Pair in: $($st | ConvertTo-Json -Compress)" }
  $id
}
function RootReg([string]$Id) { Cf registered -id $Id | Out-String | ConvertFrom-Json }
function Api([string]$Method, [string]$Path, $Body = $null, [string]$Token = $script:adminToken) {
  $h = @{ Authorization = "Bearer $Token" }
  if ($null -eq $Body) { return Invoke-RestMethod -Method $Method -Uri "$url$Path" -Headers $h -TimeoutSec 30 }
  Invoke-RestMethod -Method $Method -Uri "$url$Path" -Headers $h -ContentType 'application/json' -Body ($Body | ConvertTo-Json -Compress) -TimeoutSec 30
}
function ServerHas([string]$Remote) {
  $dir = $Remote.Substring(0, $Remote.LastIndexOf('/') + 1)
  $name = $Remote.Substring($Remote.LastIndexOf('/') + 1)
  $l = Fx client ls --json $dir | Out-String | ConvertFrom-Json
  $items = if ($l.PSObject.Properties['files']) { @($l.files) } elseif ($l -is [array]) { @($l) } else { @() }
  @($items | Where-Object { $_.basename -eq $name }).Count -gt 0
}

# ---- sync run: started, its events, stopped --------------------------------
$script:runN = 0
$script:events = $null
function StartRun([string[]]$Extra = @(), [hashtable]$Env = @{}) {
  $script:runN++
  $script:events = Join-Path $Out "run$($script:runN).jsonl"
  $saved = @{}
  foreach ($k in $Env.Keys) { $saved[$k] = [Environment]::GetEnvironmentVariable($k); [Environment]::SetEnvironmentVariable($k, $Env[$k]) }
  try {
    $p = Start-Process -FilePath $Filex -ArgumentList (@('sync', 'run', '--watch', '30s', '--json') + $Extra) -PassThru -NoNewWindow `
      -RedirectStandardOutput $script:events -RedirectStandardError (Join-Path $Out "run$($script:runN).stderr")
  } finally {
    foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }
  }
  $procs.Add($p)
  $p
}
# ⚠ Stopped by ending the process: what the desktop app's quit and a crash
# both look like to Windows (the folder's connection goes with it).
function StopRun($p) {
  if (-not $p.HasExited) { Stop-Process -Id $p.Id -Force; [void]$p.WaitForExit(30000) }
  Start-Sleep -Seconds 1
}
# The run's stdout, read while it is still being written (a line may be
# half there).
function Events([string]$Code, [string]$Like = '*') {
  if (-not $script:events -or -not (Test-Path $script:events)) { return @() }
  $fs = [System.IO.File]::Open($script:events, 'Open', 'Read', 'ReadWrite')
  try { $text = [System.IO.StreamReader]::new($fs).ReadToEnd() } finally { $fs.Dispose() }
  @($text -split "`r?`n" | Where-Object { $_.StartsWith('{') } | ForEach-Object { try { $_ | ConvertFrom-Json } catch { } } |
      Where-Object { $_.code -eq $Code -and "$(if ($_.PSObject.Properties['params'] -and $_.params.PSObject.Properties['path']) { $_.params.path })" -like $Like })
}
function WaitEvent([string]$Code, [string]$Like = '*', [int]$Seconds = 60) {
  if (-not (WaitUntil { @(Events $Code $Like).Count -gt 0 } $Seconds)) { throw "no $Code ($Like) within $Seconds s" }
  @(Events $Code $Like)[-1]
}
function Freed([string]$Path, [int]$Seconds = 20) { WaitUntil { (State $Path).on_disk -eq 0 } $Seconds }

# ---- the server -------------------------------------------------------------------
$adminEmail = 'admin@example.com'
$adminPw = "Lab-$([guid]::NewGuid().ToString('N'))-1a"
$serverEnv = @{
  FILEX_LISTEN = "127.0.0.1:$port"; FILEX_DATA_DIR = (Join-Path $Base 'server')
  FILEX_ADMIN_EMAIL = $adminEmail; FILEX_ADMIN_PASSWORD = $adminPw
  FILEX_DEFAULT_STORAGE_DRIVER = 'local'; FILEX_DEFAULT_STORAGE_NAME = 'files'; FILEX_DEFAULT_STORAGE_PATH = $storeDir
}
Check 'runner' -Info { $os = Get-CimInstance Win32_OperatingSystem; $v = try { "$(Fx --version)".Trim() } catch { '?' }; "$($os.Caption) $($os.Version) $env:PROCESSOR_ARCHITECTURE auto-dehydration=$Auto; $v" }

# WinRT calls one after another, each on a thread of its own, as `sync add`
# makes them (look the root up, register it): without holding the process's
# MTA, COM tears the apartment down between them and the next call can be
# refused with CO_E_SERVER_STOPPING (#432). Red first (the old way), then
# what filex does.
$stressRoot = Join-Path $Base 'stress'
New-Item -ItemType Directory -Force -Path $stressRoot | Out-Null
function CfExit([object[]]$ArgList) {
  $script:cfLastErr = ''
  try { [void](Run $Cfspike $ArgList 60); return 0 } catch {
    $script:cfLastErr = "$($_.Exception.Message)"
    if ($script:cfLastErr -match ' exited (-?\d+)') { return [int64]$Matches[1] }
    throw
  }
}
foreach ($keep in 'false', 'true') {
  $label = if ($keep -eq 'true') { 'the MTA held (filex)' } else { 'the MTA not held (before the fix)' }
  Check "WinRT look-up + register, 40 rounds in one process, $label" -Info:($keep -eq 'false') {
    $r = Cf winrt-stress -id "cfspike!$sid!stress" -root $stressRoot -n 40 "-keep-mta=$keep" | Out-String | ConvertFrom-Json
    if ($keep -eq 'true') { Assert ($r.failed -eq 0) "$($r.failed) of $($r.rounds) failed; $($r.first_error)" }
    "$($r.failed) of $($r.rounds) failed in $($r.ms) ms$(if ($r.first_error) { "; $($r.first_error)" })"
  }
}
# Unregister in a process of its own, as `filex sync remove` and the NSIS
# uninstaller do. On arm64 the process sometimes ends with 0xC0000409 after
# the registration is gone (#432): the exit codes are recorded, the
# registration being gone is required, and Windows' crash reports say where.
# The dumps stay on the runner (they hold process memory); only what cdb
# and the Application log say goes into the artifact.
$dumps = Join-Path $Base 'dumps'
New-Item -ItemType Directory -Force -Path $dumps | Out-Null
$wer = 'HKLM:\SOFTWARE\Microsoft\Windows\Windows Error Reporting\LocalDumps\cfspike.exe'
New-Item -Force -Path $wer | Out-Null
Set-ItemProperty -Path $wer -Name DumpFolder -Value $dumps -Type ExpandString
Set-ItemProperty -Path $wer -Name DumpType -Value 1 -Type DWord
Set-ItemProperty -Path $wer -Name DumpCount -Value 5 -Type DWord
$stressStart = Get-Date
# Where it stops (lab run 48277340032, cdb): windows.storage's
# CSyncRootManagerStatics::Unregister -> Windows_FileExplorer_Common
# CSyncRootManagerCache::RemoveStorageProviderInfo ->
# SetSyncRootManagerRegistryUpdateEvent -> SetEvent fails with
# ERROR_INVALID_HANDLE -> WIL fail-fast (FAST_FAIL_FATAL_APP_EXIT). The
# bare call (before the fix) and cloudfiles.Unregister as filex makes it,
# which looks the root up first, 60 fresh processes each (#432).
$variants = [ordered]@{
  'the bare call, before the fix' = @()
  'looked up first (filex)' = @('-lookup-first')
}
foreach ($v in $variants.Keys) {
  $bare = $v -like 'the bare call*'
  Check "register + unregister ($v), 60 times, each in a process of its own" -Info:$bare {
    $codes = @{}
    $left = 0
    for ($i = 0; $i -lt 60; $i++) {
      [void](CfExit @('register', '-id', "cfspike!$sid!stress", '-root', $stressRoot, '-name', 'cfspike stress'))
      $c = CfExit (@('unregister', '-id', "cfspike!$sid!stress", '-linger', '500ms') + $variants[$v])
      if ($c -ne 0) {
        $where = if ($script:cfLastErr -match 'unregister: lingered') { 'at exit, 500 ms after the call' } elseif ($script:cfLastErr -match 'unregister: returned') { 'within 500 ms after the call returned' } elseif ($script:cfLastErr -match 'unregister: calling') { 'inside the call' } else { 'before the call' }
        $codes["0x$('{0:X8}' -f ([int64]$c -band 0xFFFFFFFF)) $where"] += 1
      }
      if (Test-Path "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\SyncRootManager\cfspike!$sid!stress") { $left++ }
    }
    $said = ($codes.GetEnumerator() | Sort-Object Name | ForEach-Object { "$($_.Name) x$($_.Value)" }) -join ', '
    Assert ($left -eq 0) "still registered after $left of 60 unregisters; exits: $said"
    if (-not $bare) { Assert ($codes.Count -eq 0) "non-zero exits: $said" }
    "$(if ($said) { "non-zero exits: $said" } else { 'every exit 0' }); registration gone after all 60"
  }
}
# The same unregister under cdb, until one crashes: the debugger stops at
# the fail-fast and prints every thread's stack (symbols from Microsoft's
# symbol server, cached for the job).
Check 'an unregister that crashes, under cdb: every thread''s stack' -Info {
  $cdb = @("C:\Program Files (x86)\Windows Kits\10\Debuggers\$(if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'x64' })\cdb.exe") |
    Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
  if (-not $cdb) { return 'no cdb on this runner' }
  $sym = "srv*$(Join-Path $Base 'symcache')*https://msdl.microsoft.com/download/symbols"
  $txt = Join-Path $Out 'crash-unregister-cdb.txt'
  for ($i = 1; $i -le 30; $i++) {
    [void](CfExit @('register', '-id', "cfspike!$sid!stress", '-root', $stressRoot, '-name', 'cfspike stress'))
    $log = & $cdb -g -G -y $sym -c '.lastevent; .exr -1; ~*k 60; lm; q' $Cfspike unregister -id "cfspike!$sid!stress" 2>&1 | Out-String
    if ($log -match 'c0000409|Security check failure|stack buffer overrun|Unknown exception') {
      $log | Set-Content -LiteralPath $txt
      $top = @($log -split "`r?`n" | Where-Object { $_ -match '^\s*[0-9a-f]{2} [0-9a-f`]+ [0-9a-f`]+ ' } | Select-Object -First 12 | ForEach-Object { ($_ -split '\s+', 4)[3] })
      $ev = @($log -split "`r?`n" | Where-Object { $_ -match 'Last event|ExceptionCode|Subcode|FAST_FAIL' } | Select-Object -First 4)
      return "crashed on try $i; $($ev -join ' / '); top frames: $($top -join ' <- ')"
    }
    if (Test-Path "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\SyncRootManager\cfspike!$sid!stress") { [void](CfExit @('unregister', '-id', "cfspike!$sid!stress")) }
  }
  'no crash in 30 tries under cdb'
}
Check 'where a crashed cfspike stopped (Application log, minidumps)' -Info {
  $ev = @(Get-WinEvent -FilterHashtable @{ LogName = 'Application'; Id = 1000; StartTime = $stressStart } -ErrorAction SilentlyContinue |
    Where-Object { $_.Message -like '*cfspike.exe*' })
  $lines = @($ev | Select-Object -First 3 | ForEach-Object {
    $m = $_.Message
    $mod = if ($m -match 'Faulting module name: ([^,\r\n]+)') { $Matches[1] } else { '?' }
    $off = if ($m -match 'Fault offset: (0x[0-9a-fA-F]+)') { $Matches[1] } else { '?' }
    $code = if ($m -match 'Exception code: (0x[0-9a-fA-F]+)') { $Matches[1] } else { '?' }
    "$code in $mod+$off"
  })
  $ev | ForEach-Object { $_.Message } | Set-Content -LiteralPath (Join-Path $Out 'crash-application-log.txt')
  $dmp = @(Get-ChildItem -LiteralPath $dumps -Filter '*.dmp' -ErrorAction SilentlyContinue)
  $cdb = @("C:\Program Files (x86)\Windows Kits\10\Debuggers\$(if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'x64' })\cdb.exe") |
    Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
  $stack = ''
  if ($dmp.Count -and $cdb) {
    $txt = Join-Path $Out 'crash-analyze.txt'
    & $cdb -z $dmp[0].FullName -c '.symfix; .reload; !analyze -v; ~*k 30; q' *> $txt
    $stack = (Select-String -LiteralPath $txt -Pattern '^(FAULTING_MODULE|MODULE_NAME|SYMBOL_NAME|FAILURE_BUCKET_ID|EXCEPTION_CODE_STR|FAST_FAIL_CODE)' | ForEach-Object { $_.Line.Trim() }) -join '; '
  }
  "$($ev.Count) crash report(s): $($lines -join ' | '); $($dmp.Count) dump(s); cdb=$([bool]$cdb); $stack"
}
Remove-Item -Force -Path $wer -ErrorAction SilentlyContinue
function StartServer {
  foreach ($k in $serverEnv.Keys) { [Environment]::SetEnvironmentVariable($k, $serverEnv[$k]) }
  try {
    $script:server = Start-Process -FilePath $Filex -ArgumentList 'serve' -PassThru -NoNewWindow `
      -RedirectStandardOutput (Join-Path $Out 'serve$($procs.Count).stdout') -RedirectStandardError (Join-Path $Out 'serve$($procs.Count).stderr')
  } finally {
    foreach ($k in $serverEnv.Keys) { [Environment]::SetEnvironmentVariable($k, $null) }
  }
  $procs.Add($script:server)
  $up = WaitUntil { try { (Invoke-WebRequest -Uri "$url/healthz" -TimeoutSec 5 -SkipHttpErrorCheck).StatusCode -eq 200 } catch { $false } } 90
  Assert $up 'no /healthz 200 within 90 s'
  'up'
}
Check 'filex serve starts (SQLite, a local storage)' { StartServer }
$env:FILEX_URL = $url
$env:FILEX_SYNC_DIR = Join-Path $Base 'sync-admin'
$env:FILEX_ONDEMAND = '1'
if ($Auto -eq '0') { $env:FILEX_ONDEMAND_AUTODEHYDRATE = '0' }
Check 'filex client login' {
  [void](Run $Filex @('client', 'login', '--url', $url, '--email', $adminEmail) 60 $adminPw)
  $script:adminToken = (Invoke-RestMethod -Method Post -Uri "$url/api/auth/login" -ContentType 'application/json' -Body (@{ email = $adminEmail; password = $adminPw } | ConvertTo-Json -Compress)).token
  Assert ([bool]$script:adminToken) 'no token from /api/auth/login'
  'ok'
}

# ---- what the server holds ----------------------------------------------------------
$seedHash = @{}
Check 'the server gets its files' {
  $files = [ordered]@{
    'hello.txt' = 'hello from the server'; 'docs/a.txt' = 'a'; 'team/t.txt' = 'team'; 'other/o.txt' = 'other'
    'free1.txt' = 'one'; 'free2.txt' = 'two'; 'free3.txt' = 'three'; 'free4.txt' = 'four'; 'free5.txt' = 'five'; 'never.txt' = 'never opened'
    'edit.txt' = 'to be changed'
  }
  foreach ($d in 'docs', 'team', 'other') { [void](Fx client mkdir "files://$d") }
  foreach ($rel in $files.Keys) {
    $local = Join-Path $seed ($rel -replace '/', '\')
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $local) | Out-Null
    Set-Content -LiteralPath $local -Value $files[$rel] -NoNewline
    $dir = if ($rel.Contains('/')) { 'files://' + $rel.Substring(0, $rel.LastIndexOf('/')) } else { 'files://' }
    [void](Fx client upload $local $dir)
    $seedHash[$rel] = Hash $local
  }
  $big = Join-Path $seed 'big.bin'
  $buf = [byte[]]::new(8MB); [System.Random]::new(7).NextBytes($buf); [System.IO.File]::WriteAllBytes($big, $buf)
  [void](Fx client upload $big 'files://')
  $seedHash['big.bin'] = Hash $big
  Assert (ServerHas 'files://hello.txt') 'hello.txt is not on the server'
  "$($seedHash.Count) files"
}

# ---- the folder in Explorer ---------------------------------------------------------------
$f = Join-Path $od 'files'
Check 'sync add --on-demand registers the folder' {
  [void](Fx sync add --on-demand $od 'files://')
  $pairs = Fx sync list --json | Out-String | ConvertFrom-Json
  $script:pair = @($pairs | Where-Object { $_.on_demand -or $_.OnDemand })[0]
  Assert ([bool]$script:pair) "no on-demand pair in: $(($pairs | ConvertTo-Json -Compress -Depth 3))"
  $script:pairId = if ($script:pair.PSObject.Properties['id']) { $script:pair.id } else { $script:pair.ID }
  $script:rootId = RootId $script:pairId
  $r = RootReg $script:rootId
  Assert $r.registered 'not registered'
  Assert ($r.auto_dehydrate -eq ($Auto -eq '1')) "auto_dehydrate=$($r.auto_dehydrate), wanted $Auto"
  "pair $($script:pairId), root $($script:rootId); auto_dehydrate=$($r.auto_dehydrate)"
}
$run = StartRun
Check 'sync run --watch --json connects the folder' { $e = WaitEvent 'ondemand.connected'; "connected: $($e.message)" }
Check 'the server''s files are placeholders, nothing downloaded' {
  Assert (WaitUntil { Test-Path -LiteralPath (Join-Path $f 'hello.txt') } 30) 'no files\hello.txt'
  $s = State (Join-Path $f 'hello.txt')
  Assert ($s.placeholder -and $s.on_disk -eq 0) "hello.txt: $($s | ConvertTo-Json -Compress)"
  $names = @(Get-ChildItem -LiteralPath $f -Force | ForEach-Object Name) -join ', '
  $names
}
Check 'opening a file downloads it, and the run says so' {
  Assert ((Hash (Join-Path $f 'hello.txt')) -eq $seedHash['hello.txt']) 'hello.txt differs'
  Assert ((Hash (Join-Path $f 'big.bin')) -eq $seedHash['big.bin']) 'big.bin differs'
  [void](WaitEvent 'ondemand.fetching' '*' 30)
  $e = WaitEvent 'ondemand.fetched' '*' 30
  "fetching/fetched: $($e.message)"
}
Check 'a file made here reaches the server' {
  Set-Content -LiteralPath (Join-Path $f 'new-here.txt') -Value 'made on the runner' -NoNewline
  [void](WaitEvent 'ondemand.uploaded' '*new-here.txt' 90)
  Assert (ServerHas 'files://new-here.txt') 'not on the server'
  $s = State (Join-Path $f 'new-here.txt')
  "placeholder=$($s.placeholder) in_sync=$($s.in_sync)"
}
Check 'and what is changed in it and in a file of the server reaches the server too' {
  foreach ($n in 'new-here.txt', 'edit.txt') {
    [void](Hash (Join-Path $f $n))
    Start-Sleep -Seconds 4
    Set-Content -LiteralPath (Join-Path $f $n) -Value "edited $n" -NoNewline
    $back = Join-Path $Base "back-$n"
    Assert (WaitUntil { [void](Fx client download "files://$n" $back); (Get-Content -LiteralPath $back -Raw) -eq "edited $n" } 60) "$n on the server: $(Get-Content -LiteralPath $back -Raw)"
  }
  'both'
}
if ($Until -eq 'edit') { StopRun $run; if (@($results | Where-Object { $_.required -and -not $_.ok }).Count) { exit 1 }; exit 0 }

# ---- free up space: Explorer, attrib, another program (#432) --------------------
foreach ($n in 'free1.txt', 'free2.txt', 'free3.txt', 'free4.txt', 'free5.txt') { [void](Hash (Join-Path $f $n)) }
Check 'Explorer''s "Free up space"' {
  $p = Join-Path $f 'free1.txt'
  $t = [System.Diagnostics.Stopwatch]::StartNew()
  $v = ShellVerb $p 'Free up space'
  Assert ($v -match '"invoked":true') "verb not there: $v"
  Assert (Freed $p) "still on disk: $((State $p) | ConvertTo-Json -Compress)"
  [void](WaitEvent 'ondemand.freed' '*free1.txt' 20)
  $s = State $p
  "freed in $($t.ElapsedMilliseconds) ms (verb.ps1 waits 5 s); unpinned=$($s.unpinned); re-read ok=$((Hash $p) -eq $seedHash['free1.txt'])"
}
Check 'attrib -P +U frees the file' {
  $p = Join-Path $f 'free2.txt'
  $t = [System.Diagnostics.Stopwatch]::StartNew()
  attrib -P +U $p
  Assert (Freed $p) 'still on disk after 20 s'
  "freed in $($t.ElapsedMilliseconds) ms"
}
Check 'another program''s CfDehydratePlaceholder finishes' {
  $p = Join-Path $f 'free3.txt'
  $t = [System.Diagnostics.Stopwatch]::StartNew()
  [void](Cf dehydrate -within 30s $p)
  $ms = $t.ElapsedMilliseconds
  $s = State $p
  Assert ($s.on_disk -eq 0) "on_disk=$($s.on_disk)"
  "done in $ms ms (cfspike start included); unpinned after=$($s.unpinned)"
}
Check 'Explorer''s "Always keep on this device" downloads the file and keeps it' {
  $p = Join-Path $f 'docs\a.txt'
  Assert ((State $p).on_disk -eq 0) 'already on disk'
  $t = [System.Diagnostics.Stopwatch]::StartNew()
  $v = ShellVerb $p 'Always keep on this device'
  Assert ($v -match '"invoked":true') "verb not there: $v"
  Assert (WaitUntil { (State $p).on_disk -gt 0 } 60) "not downloaded: $((State $p) | ConvertTo-Json -Compress)"
  $s = State $p
  Assert $s.pinned "not pinned: $($s | ConvertTo-Json -Compress)"
  "downloaded and pinned in $($t.ElapsedMilliseconds) ms (verb.ps1 waits 5 s)"
}
StopRun $run

# ---- paused: opening and freeing still work, nothing is uploaded ----------------------
$run = StartRun @('--paused')
Check 'paused: the folder stays connected' { [void](WaitEvent 'ondemand.connected'); 'ok' }
Check 'paused: opening a file still downloads it' {
  Assert ((Hash (Join-Path $f 'team\t.txt')) -eq $seedHash['team/t.txt']) 'team\t.txt differs'
  'ok'
}
Check 'paused: Explorer''s "Free up space" still frees the file' {
  $p = Join-Path $f 'free4.txt'
  $v = ShellVerb $p 'Free up space'
  Assert ($v -match '"invoked":true') "verb not there: $v"
  Assert (Freed $p) "still on disk: $((State $p) | ConvertTo-Json -Compress)"
  'freed'
}
Check 'paused: another program''s CfDehydratePlaceholder finishes' {
  $p = Join-Path $f 'free5.txt'
  $t = [System.Diagnostics.Stopwatch]::StartNew()
  [void](Cf dehydrate -within 30s $p)
  "done in $($t.ElapsedMilliseconds) ms; on_disk=$((State $p).on_disk)"
}
Check 'paused: a file made here waits' {
  Set-Content -LiteralPath (Join-Path $f 'while-paused.txt') -Value 'paused' -NoNewline
  Start-Sleep -Seconds 15
  Assert (-not (ServerHas 'files://while-paused.txt')) 'uploaded while paused'
  'not uploaded after 15 s'
}
Check 'paused: the list of what waits has the new and the changed file' {
  [void](Hash (Join-Path $f 'docs\a.txt'))
  Add-Content -LiteralPath (Join-Path $f 'docs\a.txt') -Value 'changed' -NoNewline
  $t = [System.Diagnostics.Stopwatch]::StartNew()
  $l = Fx sync pending --json | Out-String | ConvertFrom-Json
  $ms = $t.ElapsedMilliseconds
  $said = @($l.items | ForEach-Object { "$($_.kind) $($_.path)" })
  Assert ($said -contains 'new while-paused.txt') "not listed: $($said -join ', ')"
  Assert ($said -contains 'changed docs/a.txt') "not listed: $($said -join ', ')"
  "$($said.Count) listed in $ms ms"
}
StopRun $run
$run = StartRun
Check 'resumed: what was made while paused goes up' {
  [void](WaitEvent 'ondemand.connected')
  Assert (WaitUntil { ServerHas 'files://while-paused.txt' } 90) 'not on the server 90 s after resuming'
  'uploaded'
}

# ---- the server is away: what the desktop app's window does (filex sync do) ----------------
# A new folder, a file added, a rename, a move and a deletion, in names Windows
# and the server have to keep; the run is killed before the server is back.
function RemoteId([string]$Dir, [string]$Name) {
  # A folder that is not there yet has nothing in it.
  $l = try { Fx client ls --json $Dir | Out-String | ConvertFrom-Json } catch { return '' }
  $items = if ($l.PSObject.Properties['files']) { @($l.files) } elseif ($l -is [array]) { @($l) } else { @() }
  "$($items | Where-Object { $_.PSObject.Properties['basename'] -and $_.PSObject.Properties['id'] -and $_.basename -eq $Name } | ForEach-Object { $_.id } | Select-Object -First 1)"
}
function DoOp([hashtable]$Op) {
  $a = Run $Filex @('sync', 'do', $script:pairId, '--json') 60 ($Op | ConvertTo-Json -Compress) | ConvertFrom-Json
  Assert $a.ok "$($Op.op) $($Op.path): $($a | ConvertTo-Json -Compress)"
  $a
}
# As code points: how this file is read depends on the PowerShell.
$newDir = "Yeni klas$([char]0xF6)r $([char]0x11F)$([char]0x15F)$([char]0x130)"
$added = "Ek $([char]0x15F)a$([char]0x11F) $([char]0x130)$([char]0x131).txt"
$renamed = "$([char]0x130)lk $([char]0x15F)ey.txt"
$ids = @{ hello = (RemoteId 'files://' 'hello.txt'); team = (RemoteId 'files://team' 't.txt') }
# A file that is here in name only stays where it is while the server is away.
Check 'what is to be moved without the server is on this computer' {
  foreach ($p in 'hello.txt', 'team\t.txt', 'free1.txt') { [void](Hash (Join-Path $f $p)) }
  Assert ($ids.hello -and $ids.team) "no ids: $($ids | ConvertTo-Json -Compress)"
  "ids $($ids.hello), $($ids.team)"
}
Stop-Process -Id $script:server.Id -Force; [void]$script:server.WaitForExit(30000)
Check 'the server is away: a folder, a file, a rename, a move and a deletion' {
  $extra = Join-Path $seed 'extra.txt'
  Set-Content -LiteralPath $extra -Value 'added without the server' -NoNewline
  [void](DoOp @{ op = 'mkdir'; path = $newDir })
  [void](DoOp @{ op = 'add'; path = $added; local = $extra })
  [void](DoOp @{ op = 'move'; path = 'hello.txt'; to = $renamed })
  [void](DoOp @{ op = 'move'; path = 'team/t.txt'; to = "$newDir/t.txt" })
  $gone = DoOp @{ op = 'remove'; path = 'free1.txt' }
  $bin = (New-Object -ComObject Shell.Application).Namespace(10)
  $n = $bin.Items().Count
  Add-Type -AssemblyName Microsoft.VisualBasic
  [Microsoft.VisualBasic.FileIO.FileSystem]::DeleteFile($gone.local, 'OnlyErrorDialogs', 'SendToRecycleBin')
  foreach ($p in $newDir, $added, $renamed, "$newDir\t.txt") { Assert (Test-Path -LiteralPath (Join-Path $f $p)) "$p is not here" }
  foreach ($p in 'hello.txt', 'team\t.txt', 'free1.txt') { Assert (-not (Test-Path -LiteralPath (Join-Path $f $p))) "$p is still here" }
  "recycle bin: $n, then $($bin.Items().Count)"
}
Check 'and the list of what waits has all of it, each once' {
  $l = Fx sync pending --json | Out-String | ConvertFrom-Json
  $said = @($l.items | ForEach-Object { "$($_.kind) $(if ($_.PSObject.Properties['from']) { "$($_.from) > " })$($_.path)" })
  # A new folder is said by what is in it.
  foreach ($want in "new $added", "move hello.txt > $renamed", "move team/t.txt > $newDir/t.txt") { Assert ($said -contains $want) "no '$want' in: $($said -join ', ')" }
  Assert (@($said | Where-Object { $_ -match 'free1\.txt$' }).Count -eq 1) "free1.txt is not in: $($said -join ', ')"
  $said -join ', '
}
StopRun $run
$run = StartRun
Start-Sleep -Seconds 5
[void](StartServer)
Check 'killed, started again and the server back: all of it is there' {
  Assert (WaitUntil { (RemoteId 'files://' $renamed) -eq $ids.hello } 120) "the renamed file is not the same file there: $(RemoteId 'files://' $renamed), was $($ids.hello)"
  Assert (WaitUntil { (RemoteId "files://$newDir" 't.txt') -eq $ids.team } 60) 'the moved file is not the same file there'
  Assert (WaitUntil { ServerHas "files://$added" } 60) 'the added file is not there'
  Assert (WaitUntil { -not (ServerHas 'files://free1.txt') } 60) 'the deleted file is still there'
  Assert (-not (ServerHas 'files://hello.txt')) 'the old name is still there'
  Assert (WaitUntil { @((Fx sync pending --json | Out-String | ConvertFrom-Json).items).Count -eq 0 } 60) "still waiting: $(Fx sync pending --json)"
  Assert ((Hash (Join-Path $f $renamed)) -eq $seedHash['hello.txt']) 'the renamed file differs'
  'all five'
}
# Back to the names the checks below look for.
Check 'and back, with the server there' {
  [void](DoOp @{ op = 'move'; path = $renamed; to = 'hello.txt' })
  [void](DoOp @{ op = 'move'; path = "$newDir/t.txt"; to = 'team/t.txt' })
  Assert (WaitUntil { (RemoteId 'files://' 'hello.txt') -eq $ids.hello -and (RemoteId 'files://team' 't.txt') -eq $ids.team } 90) 'not moved back'
  'ok'
}
StopRun $run

# ---- another copy of filex on this computer (FILEX_COPY) ---------------------------------
Check 'another copy leaves the folder alone' {
  $p = StartRun @() @{ FILEX_COPY = 'nsis' }
  try { $e = WaitEvent 'ondemand.other_copy' '*' 60; "said: $($e.message)" } finally { StopRun $p }
}
Check 'its uninstaller would not touch this copy''s folder' {
  $o = Fx sync on-demand unregister --all --by nsis --dry-run
  Assert ([string]::IsNullOrWhiteSpace("$o")) "the nsis uninstaller would act: $o"
  'nothing'
}

# ---- access.changed: a grant taken back makes its folder go ---------------------------
Check 'access.changed: a folder whose grant is taken back goes from the other account''s Explorer' {
  $bobPw = "Lab-$([guid]::NewGuid().ToString('N'))-1b"
  $u = Api Post '/api/admin/users' @{ email = 'bob@example.com'; password = $bobPw; role = 'user' }
  $bobId = if ($u.PSObject.Properties['id']) { $u.id } else { $u.user.id }
  $g1 = Api Post '/api/files/permissions' @{ path = 'files://team'; user_id = $bobId; level = 'viewer' }
  $g2 = Api Post '/api/files/permissions' @{ path = 'files://other'; user_id = $bobId; level = 'viewer' }
  $bobToken = (Invoke-RestMethod -Method Post -Uri "$url/api/auth/login" -ContentType 'application/json' -Body (@{ email = 'bob@example.com'; password = $bobPw } | ConvertTo-Json -Compress)).token
  $env:FILEX_SYNC_DIR = Join-Path $Base 'sync-bob'
  $env:FILEX_TOKEN = $bobToken
  try {
    [void](Fx sync add --on-demand $odB 'files://')
    $p = StartRun
    try {
      [void](WaitEvent 'ondemand.connected')
      $fb = Join-Path $odB 'files'
      Assert (WaitUntil { (Test-Path -LiteralPath (Join-Path $fb 'team')) -and (Test-Path -LiteralPath (Join-Path $fb 'other')) } 30) "bob sees: $(@(Get-ChildItem -LiteralPath $fb -Force -ErrorAction SilentlyContinue | ForEach-Object Name) -join ', ')"
      $seen = @(Get-ChildItem -LiteralPath $fb -Force | ForEach-Object Name) -join ', '
      [void](Api Delete "/api/files/permissions/$($g2.id)")
      $gone = WaitUntil { -not (Test-Path -LiteralPath (Join-Path $fb 'other')) } 60
      Assert $gone 'other is still there 60 s after its grant went'
      Assert (Test-Path -LiteralPath (Join-Path $fb 'team')) 'team went too'
      "bob saw: $seen; other went, team stays"
    } finally { StopRun $p }
    $bp = @(Fx sync list --json | Out-String | ConvertFrom-Json)[0]
    [void](Fx sync remove $(if ($bp.PSObject.Properties['id']) { $bp.id } else { $bp.ID }))
  } finally {
    $env:FILEX_SYNC_DIR = Join-Path $Base 'sync-admin'
    Remove-Item Env:FILEX_TOKEN -ErrorAction SilentlyContinue
  }
}

# ---- an older filex's folder, registered again ---------------------------------------
if ($Auto -eq '0') {
  Check 'a newer filex registers the folder again with auto-dehydration, files kept' {
    $before = State (Join-Path $f 'hello.txt')
    Remove-Item Env:FILEX_ONDEMAND_AUTODEHYDRATE
    $p = StartRun
    try {
      [void](WaitEvent 'ondemand.connected')
      $r = RootReg $script:rootId
      $s = State (Join-Path $f 'hello.txt')
      $rs = State $od
      Assert $r.auto_dehydrate 'still registered without auto-dehydration'
      Assert ($s.placeholder -and $s.on_disk -eq $before.on_disk) "hello.txt: $($s | ConvertTo-Json -Compress)"
      Assert ((Hash (Join-Path $f 'hello.txt')) -eq $seedHash['hello.txt']) 'hello.txt differs'
      "auto_dehydrate=$($r.auto_dehydrate); root partial=$($rs.partial)"
    } finally { StopRun $p }
  }
}

# ---- removal: Release, then unregister -----------------------------------------------
# With auto-dehydration off the removal is first taken as far as an arm64
# crash inside Unregister leaves it (#432): released and unregistered, the
# pair still in the store. sync remove must then finish it.
$removeName = if ($Auto -eq '0') { 'sync remove finishes a removal that stopped after the registration went' } else { 'sync remove: downloaded files stay as ordinary files, the rest goes, the registration goes' }
Check $removeName {
  $dry = Fx sync on-demand unregister --all --by cli --dry-run | Out-String
  if ($Auto -eq '0') {
    [void](Cf release -root $od)
    [void](Cf unregister -id $script:rootId)
    Assert (-not (RootReg $script:rootId).registered) 'the interrupted removal did not unregister'
  }
  $o = Fx sync remove $script:pairId | Out-String
  $left = @(Fx sync list --json | Out-String | ConvertFrom-Json | Where-Object { $_.id -eq $script:pairId })
  Assert ($left.Count -eq 0) "$($script:pairId) is still a pair"
  foreach ($n in 'hello.txt', 'big.bin', 'team\t.txt', 'new-here.txt') {
    $p = Join-Path $f $n
    Assert (Test-Path -LiteralPath $p) "$n is gone"
    Assert (-not (State $p).placeholder) "$n is still a placeholder"
  }
  Assert ((Hash (Join-Path $f 'hello.txt')) -eq $seedHash['hello.txt']) 'hello.txt differs'
  Assert (-not (Test-Path -LiteralPath (Join-Path $f 'never.txt'))) 'never.txt (never opened) is still here'
  $r = RootReg $script:rootId
  Assert (-not $r.registered) 'still registered'
  Assert (-not (Test-Path "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\SyncRootManager\$($script:rootId)")) 'registry key still there'
  "$(($dry -split "`n").Count) dry-run lines; $($o.Trim() -replace '\s+', ' ')"
}

# ---- report -------------------------------------------------------------------------------
foreach ($p in $procs) { if (-not $p.HasExited) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue } }
$failed = @($results | Where-Object { $_.required -and -not $_.ok })
if ($env:GITHUB_STEP_SUMMARY) {
  $md = @("### filex Files On-Demand e2e, auto-dehydration=$Auto, $env:PROCESSOR_ARCHITECTURE", '', '| check | result | detail |', '|---|---|---|')
  foreach ($r in $results) {
    $res = if ($r.ok) { 'pass' } elseif ($r.required) { '**FAIL**' } else { 'info' }
    $md += "| $($r.name) | $res | $(($r.detail -replace '\|', '/') -replace '\r?\n', ' ') |"
  }
  $md -join "`n" | Add-Content -LiteralPath $env:GITHUB_STEP_SUMMARY
}
Write-Host "$($results.Count) checks, $($failed.Count) required failed"
if ($failed.Count -gt 0) { exit 1 }
