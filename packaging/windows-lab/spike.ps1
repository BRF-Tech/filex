# The Files On-Demand spike's checks (filex Roadmap #431), run by
# .github/workflows/spike.yml on a GitHub Windows runner. cfspike serves a
# local "server" folder into a sync root; this script plays the user from
# other processes (PowerShell, attrib, Shell.Application, Explorer) and
# records one line per check. Required checks fail the job; "info" checks
# record what the platform did without failing it.
param(
  [Parameter(Mandatory)] [string]$Exe,
  [ValidateSet('one', 'batch', 'create')] [string]$Populate = 'one',
  [ValidateSet('winrt', 'low')] [string]$Register = 'winrt',
  [string]$Base = (Join-Path $env:GITHUB_WORKSPACE 'cfspike'),
  [string]$Out = (Join-Path $env:GITHUB_WORKSPACE 'out')
)
# The batch jobs register the root with auto-dehydration allowed, the
# others without: one run compares the two.
$AutoDehydrate = $Populate -eq 'batch'
$regExtra = @()
if ($AutoDehydrate) { $regExtra = @('-autodehydrate') }
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 3

$root = Join-Path $Base 'root'
$src = Join-Path $Base 'src'
$outside = Join-Path $Base 'outside'
foreach ($d in $root, $src, $outside, $Out) { New-Item -ItemType Directory -Force -Path $d | Out-Null }
$log = Join-Path $Out 'serve.jsonl'
$ready = Join-Path $Out 'serve.ready'
$stop = Join-Path $Out 'serve.stop'
$selfHydrate = Join-Path $Out 'serve.hydrate'
$selfList = Join-Path $Out 'serve.list'
$selfDehydrate = Join-Path $Out 'serve.dehydrate'
$sid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$id = "cfspike!$sid!lab"
$results = [System.Collections.Generic.List[object]]::new()

function Check([string]$Name, [scriptblock]$Body, [switch]$Info) {
  # The name first: a check that hangs until the step's timeout is then the
  # last line of the log.
  Write-Host "....  $Name"
  $t = [System.Diagnostics.Stopwatch]::StartNew()
  try {
    $detail = (& $Body) -join ' '
    $results.Add([pscustomobject]@{ name = $Name; ok = $true; required = -not $Info; ms = $t.ElapsedMilliseconds; detail = "$detail" })
    Write-Host "PASS  $Name  $detail"
  } catch {
    $results.Add([pscustomobject]@{ name = $Name; ok = $false; required = -not $Info; ms = $t.ElapsedMilliseconds; detail = $_.Exception.Message })
    $tag = if ($Info) { 'INFO' } else { 'FAIL' }
    Write-Host "$tag  $Name  $($_.Exception.Message)"
  }
  # Written after every check: a check that hangs until the job's timeout
  # still leaves the ones before it on record.
  $results | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $Out "results-$Populate-$Register.json")
}
function Assert([bool]$Cond, [string]$Msg) { if (-not $Cond) { throw $Msg } }
function WaitUntil([scriptblock]$Cond, [int]$Seconds = 10) {
  $end = (Get-Date).AddSeconds($Seconds)
  while ((Get-Date) -lt $end) { if (& $Cond) { return $true }; Start-Sleep -Milliseconds 200 }
  return [bool](& $Cond)
}
# Each cfspike call has a time limit and its error text in the failure: in
# lab run 2 one `cfspike dehydrate` waited 20 minutes, until serve's own
# limit, and every check after it met a stopped provider.
$CfSeconds = 90
function Cf { Run $Exe $args $CfSeconds }
# Runs File with ArgList, waits at most Seconds; stdout, or a throw with the
# exit code and stderr.
function Run([string]$File, [object[]]$ArgList, [int]$Seconds) {
  $psi = [System.Diagnostics.ProcessStartInfo]::new($File)
  foreach ($a in $ArgList) { $psi.ArgumentList.Add([string]$a) }
  $psi.UseShellExecute = $false
  $psi.RedirectStandardOutput = $true
  $psi.RedirectStandardError = $true
  $psi.StandardOutputEncoding = [System.Text.Encoding]::UTF8
  $psi.StandardErrorEncoding = [System.Text.Encoding]::UTF8
  $p = [System.Diagnostics.Process]::Start($psi)
  $so = $p.StandardOutput.ReadToEndAsync()
  $se = $p.StandardError.ReadToEndAsync()
  $what = "$(Split-Path -Leaf $File) $($ArgList -join ' ')"
  if (-not $p.WaitForExit($Seconds * 1000)) {
    try { $p.Kill($true) } catch { }
    throw "$what did not finish within $Seconds s"
  }
  $p.WaitForExit()
  $err = "$($se.Result)".Trim()
  if ($p.ExitCode -ne 0) { throw "$what exited $($p.ExitCode): $err" }
  $so.Result
}
# Explorer's context menu verb on one file, in its own process (verb.ps1).
function ShellVerb([string]$Path, [string]$Verb, [int]$Seconds = 40) {
  "$(Run 'pwsh' @('-NoProfile', '-STA', '-File', (Join-Path $PSScriptRoot 'verb.ps1'), '-Path', $Path, '-Verb', $Verb) $Seconds)".Trim()
}
# cfspike dehydrate with a wait limit, and the file's state after it.
function WithinDehydrate([string]$Path, [string]$Within) {
  $t = [System.Diagnostics.Stopwatch]::StartNew()
  $r = try { [void](Cf dehydrate -within $Within $Path); 'done' } catch { "$($_.Exception.Message)" }
  $s = State $Path
  "$r after $($t.ElapsedMilliseconds) ms; on_disk=$($s.on_disk) in_sync=$($s.in_sync) unpinned=$($s.unpinned) pinned=$($s.pinned)"
}
function PathEvents([string]$Name, [string]$Leaf) { @(Events $Name | Where-Object { "$($_.path)" -like "*\$Leaf" }) }
function Asker($Events) {
  if (-not $Events.Count) { return 'not asked' }
  $e = $Events[-1]
  "asked by $(Split-Path -Leaf "$($e.image)") reason=$($e.reason) flags=$($e.flags)"
}
function Prop($Obj, [string]$Name) { $q = $Obj.PSObject.Properties[$Name]; if ($q) { $q.Value } }
# CfDehydratePlaceholder from the provider's own process (serve
# -selfdehydrate), the way the engine frees a file.
function SelfDehydrate([string]$Path) {
  $before = @(Events 'self_dehydrate').Count
  Set-Content -LiteralPath $selfDehydrate -Value $Path -NoNewline
  if (-not (WaitUntil { @(Events 'self_dehydrate').Count -gt $before } 60)) { throw "no self_dehydrate result for $Path within 60 s" }
  $e = @(Events 'self_dehydrate')[-1]
  if ($e.err -ne '<nil>') { throw "self dehydrate of $Path failed: $($e.err)" }
  $e
}
function State([string]$Path) { (Cf state $Path | Out-String | ConvertFrom-Json)[0] }
function Hash([string]$Path) { (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash }
function Events([string]$Name) {
  if (-not (Test-Path $log)) { return @() }
  @(Get-Content $log | ForEach-Object { $_ | ConvertFrom-Json } | Where-Object { $_.event -eq $Name })
}
function RandomFile([string]$Path, [long]$Size, [int]$Seed) {
  $rng = [System.Random]::new($Seed)
  $buf = [byte[]]::new($Size)
  $rng.NextBytes($buf)
  [System.IO.File]::WriteAllBytes($Path, $buf)
}
function StartServe([string[]]$Extra = @()) {
  Remove-Item -Force -ErrorAction SilentlyContinue $ready, $stop
  $a = @('serve', '-root', $root, '-src', $src, '-populate', $Populate, '-ready', $ready, '-stop', $stop, '-log', $log, '-selfhydrate', $selfHydrate, '-selfdehydrate', $selfDehydrate, '-selflist', $selfList, '-for', '20m') + $Extra
  $p = Start-Process -FilePath $Exe -ArgumentList $a -PassThru -NoNewWindow -RedirectStandardOutput (Join-Path $Out 'serve.stdout') -RedirectStandardError (Join-Path $Out "serve.$([guid]::NewGuid().ToString('N').Substring(0,6)).stderr")
  if (-not (WaitUntil { Test-Path $ready } 60)) { throw 'cfspike serve did not connect within 60 s' }
  return $p
}
function StopServe($p) {
  New-Item -ItemType File -Force -Path $stop | Out-Null
  if (-not $p.WaitForExit(30000)) { $p.Kill(); throw 'cfspike serve did not stop within 30 s' }
  return $p.ExitCode
}

# ---- the "server" ---------------------------------------------------------
$uni = "`u{00DC}n`u{00EF}c`u{00F6}d`u{00E9} `u{011F}`u{00FC}`u{015F}i`u{00F6}`u{00E7}.txt"
Set-Content -LiteralPath (Join-Path $src 'hello.txt') -Value 'hello from the server' -NoNewline
New-Item -ItemType File -Force -Path (Join-Path $src 'empty.bin') | Out-Null
RandomFile (Join-Path $src 'random-10m.bin') (10MB + 123) 1
RandomFile (Join-Path $src 'big-64m.bin') 64MB 2
RandomFile (Join-Path $src 'cancel-8m.bin') 8MB 3
New-Item -ItemType Directory -Force -Path (Join-Path $src 'docs\nested'), (Join-Path $src 'emptydir'), (Join-Path $src 'many'), (Join-Path $src 'dir-to-delete') | Out-Null
Set-Content -LiteralPath (Join-Path $src 'docs\a.txt') -Value 'a' -NoNewline
Set-Content -LiteralPath (Join-Path $src 'docs\b.txt') -Value 'b' -NoNewline
Set-Content -LiteralPath (Join-Path $src 'docs\nested\deep.txt') -Value 'deep' -NoNewline
Set-Content -LiteralPath (Join-Path $src $uni) -Value 'unicode' -NoNewline
foreach ($n in 'rename-me.txt', 'delete-me.txt', 'move-out.txt', 'move-in.txt', 'edit-me.txt', 'dir-to-delete\inside.txt') {
  Set-Content -LiteralPath (Join-Path $src $n) -Value $n -NoNewline
}
1..200 | ForEach-Object { Set-Content -LiteralPath (Join-Path $src ('many\f{0:D3}.txt' -f $_)) -Value "file $_" -NoNewline }
New-Item -ItemType Directory -Force -Path (Join-Path $src 'selflist') | Out-Null
1..3 | ForEach-Object { Set-Content -LiteralPath (Join-Path $src "selflist\s$_.txt") -Value "s$_" -NoNewline }
$srcHash = @{}
Get-ChildItem -LiteralPath $src -Recurse -File | ForEach-Object { $srcHash[$_.FullName.Substring($src.Length + 1)] = Hash $_.FullName }

# ---- platform ---------------------------------------------------------------
Check 'platform info' { $i = Cf info | Out-String | ConvertFrom-Json; Assert $i.supported "not supported: $(Prop $i 'supported_error')"; "build $($i.platform_build).$($i.platform_revision) supported=$($i.supported) placeholder_mode=$(Prop $i 'placeholder_mode')$(Prop $i 'placeholder_mode_error')" }
Check 'runner' -Info { $os = Get-CimInstance Win32_OperatingSystem; "$($os.Caption) $($os.Version) $env:PROCESSOR_ARCHITECTURE populate=$Populate register=$Register" }
Check 'root volume is NTFS' { $fs = (Get-Volume -FilePath $root).FileSystemType; Assert ($fs -eq 'NTFS') "file system $fs"; "$fs" }

# ---- register ---------------------------------------------------------------
if ($Register -eq 'winrt') {
  Check 'register (WinRT StorageProviderSyncRootManager)' { Cf register -id $id -root $root -name 'cfspike' @regExtra; "ok auto-dehydration=$AutoDehydrate" }
  Check 'registered (GetSyncRootInformationForId)' { $r = Cf registered -id $id | Out-String | ConvertFrom-Json; Assert $r.registered 'not registered'; 'yes' }
  Check 'SyncRootManager registry key' { $k = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\SyncRootManager\$id"; Assert (Test-Path $k) "$k missing"; (Get-ItemProperty $k | Select-Object DisplayNameResource, IconResource, Flags | ConvertTo-Json -Compress) }
  Check 'navigation pane entry (HKCU Desktop\NameSpace)' -Info {
    $hit = Get-ChildItem 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Explorer\Desktop\NameSpace' -ErrorAction SilentlyContinue | Where-Object { $_.GetValue('') -eq 'cfspike' }
    Assert ($null -ne $hit) 'no NameSpace entry named cfspike'
    ($hit | ForEach-Object { $_.PSChildName }) -join ','
  }
} else {
  Check 'register (CfRegisterSyncRoot)' { Cf register -low -id $id -root $root -name 'cfspike' @regExtra; "ok auto-dehydration=$AutoDehydrate" }
}
Check 'root is a sync root' { $s = State $root; Assert $s.sync_root "state $($s | ConvertTo-Json -Compress)"; 'yes' }

$serve = $null
Check 'connect (cfspike serve)' { $script:serve = StartServe; "pid $($script:serve.Id)" }

# ---- reading ---------------------------------------------------------------
Check 'root listing matches the server' {
  $want = (Get-ChildItem -LiteralPath $src | Sort-Object Name | ForEach-Object Name) -join '|'
  $got = (Get-ChildItem -LiteralPath $root | Sort-Object Name | ForEach-Object Name) -join '|'
  Assert ($want -eq $got) "listing differs: got [$got] want [$want]"
  "$(@(Get-ChildItem -LiteralPath $root).Count) entries"
}
Check 'a listing from the provider''s own process: does Windows ask the provider for it?' -Info {
  # The engine must never read a folder Windows has not listed: if this says
  # "asked", a walk from the provider's process lists the server folder.
  $dir = Join-Path $root 'selflist'
  $before = @(Events 'fetch_placeholders' | Where-Object { $_.path -like '*selflist' }).Count
  Set-Content -LiteralPath $selfList -Value $dir -NoNewline
  Assert (WaitUntil { @(Events 'self_list').Count -gt 0 } 90) 'no self_list result within 90 s'
  $e = @(Events 'self_list')[-1]
  $asked = @(Events 'fetch_placeholders' | Where-Object { $_.path -like '*selflist' }).Count - $before
  $s = State $dir
  "entries=$($e.entries) err=$($e.err) ms=$($e.ms) fetch_placeholders_for_it=$asked partial_after=$($s.partial)"
}
Check 'a listed file is a placeholder without its bytes' {
  $s = State (Join-Path $root 'hello.txt')
  Assert $s.placeholder 'not a placeholder'
  Assert ($s.on_disk -eq 0) "on_disk $($s.on_disk)"
  $attr = [int](Get-Item -LiteralPath (Join-Path $root 'hello.txt') -Force).Attributes
  "partial=$($s.partial) in_sync=$($s.in_sync) attributes=0x$('{0:X}' -f $attr) identity=$($s.identity)"
}
Check 'size and date come from the server' {
  $l = Get-Item -LiteralPath (Join-Path $root 'random-10m.bin'); $r = Get-Item -LiteralPath (Join-Path $src 'random-10m.bin')
  Assert ($l.Length -eq $r.Length) "size $($l.Length) vs $($r.Length)"
  Assert ([math]::Abs(($l.LastWriteTimeUtc - $r.LastWriteTimeUtc).TotalSeconds) -lt 2) "mtime $($l.LastWriteTimeUtc) vs $($r.LastWriteTimeUtc)"
  "$($l.Length) bytes"
}
Check 'opening a file downloads it (small)' {
  Assert ((Hash (Join-Path $root 'hello.txt')) -eq $srcHash['hello.txt']) 'hash differs'
  $s = State (Join-Path $root 'hello.txt'); Assert ($s.on_disk -gt 0 -and -not $s.partial) "after read: $($s | ConvertTo-Json -Compress)"
  "in_sync=$($s.in_sync)"
}
Check 'empty file' { $b = [System.IO.File]::ReadAllBytes((Join-Path $root 'empty.bin')); Assert ($b.Length -eq 0) "length $($b.Length)"; 'ok' }
Check 'opening a file downloads it (10 MiB, several blocks)' {
  Assert ((Hash (Join-Path $root 'random-10m.bin')) -eq $srcHash['random-10m.bin']) 'hash differs'
  $done = @(Events 'fetch_data_done' | Where-Object { $_.path -like '*random-10m.bin' })
  if ($done.Count) { "transfers=$($done[-1].transfers)" } else { 'no fetch_data_done logged' }
}
Check 'reading from the middle of a 64 MiB file' {
  $fs = [System.IO.File]::OpenRead((Join-Path $root 'big-64m.bin'))
  try { [void]$fs.Seek(32MB, 'Begin'); $got = [byte[]]::new(4096); [void]$fs.Read($got, 0, 4096) } finally { $fs.Dispose() }
  $fr = [System.IO.File]::OpenRead((Join-Path $src 'big-64m.bin'))
  try { [void]$fr.Seek(32MB, 'Begin'); $want = [byte[]]::new(4096); [void]$fr.Read($want, 0, 4096) } finally { $fr.Dispose() }
  Assert ([System.Linq.Enumerable]::SequenceEqual($got, $want)) 'bytes differ'
  $req = @(Events 'fetch_data' | Where-Object { $_.path -like '*big-64m.bin' })
  $first = if ($req.Count) { "offset $($req[0].offset) length $($req[0].length)" } else { 'none logged' }
  "requests=$($req.Count) first=$first"
}
Check 'nested folders list and read' {
  $want = (Get-ChildItem -LiteralPath (Join-Path $src 'docs') -Recurse | ForEach-Object { $_.FullName.Substring($src.Length) } | Sort-Object) -join '|'
  $got = (Get-ChildItem -LiteralPath (Join-Path $root 'docs') -Recurse | ForEach-Object { $_.FullName.Substring($root.Length) } | Sort-Object) -join '|'
  Assert ($want -eq $got) "got [$got] want [$want]"
  Assert ((Hash (Join-Path $root 'docs\nested\deep.txt')) -eq $srcHash['docs\nested\deep.txt']) 'deep.txt differs'
  'ok'
}
Check 'empty folder' { $n = @(Get-ChildItem -LiteralPath (Join-Path $root 'emptydir')).Count; Assert ($n -eq 0) "$n entries"; 'ok' }
Check 'non-ASCII name' { $p = Join-Path $root $uni; Assert (Test-Path -LiteralPath $p) 'missing'; Assert ((Hash $p) -eq $srcHash[$uni]) 'hash differs'; 'ok' }
Check '200 entries in one folder, every one readable by state (no error 363)' {
  $files = @(Get-ChildItem -LiteralPath (Join-Path $root 'many'))
  Assert ($files.Count -eq 200) "$($files.Count) entries"
  $bad = @($files | Where-Object { $s = State $_.FullName; -not $s.placeholder -or ($s.PSObject.Properties.Name -contains 'error') })
  if ($bad.Count) { throw "$($bad.Count) bad: $($bad[0].Name)" }
  foreach ($n in 'f001.txt', 'f100.txt', 'f200.txt') { Assert ((Hash (Join-Path $root "many\$n")) -eq $srcHash["many\$n"]) "$n differs" }
  'ok'
}

# ---- free up space / keep ----------------------------------------------------
# "Free up space" in Explorer marks the file unpinned and the provider frees
# it (CfDehydratePlaceholder from its own process): runs 3 and 4 showed that
# call from another process waiting for ever unless the root allows
# auto-dehydration, measured below (the batch jobs register with it).
Check 'free up space from the provider''s own process, then read again' {
  $p = Join-Path $root 'hello.txt'
  $e = SelfDehydrate $p
  $s = State $p; Assert ($s.on_disk -eq 0) "on_disk $($s.on_disk) after"
  Assert ((Hash $p) -eq $srcHash['hello.txt']) 'hash differs after re-read'
  "$($e.ms) ms"
}
Check 'CfHydratePlaceholder from another process' {
  $p = Join-Path $root 'random-10m.bin'
  [void](SelfDehydrate $p)
  Cf hydrate $p
  $s = State $p; Assert ($s.on_disk -eq (Get-Item -LiteralPath $p).Length) "on_disk $($s.on_disk)"
  'ok'
}
Check 'hydrate from the provider''s own process (what "Always keep" will do)' {
  $p = Join-Path $root 'docs\nested\deep.txt'
  [void](SelfDehydrate $p)
  Set-Content -LiteralPath $selfHydrate -Value $p -NoNewline
  Assert (WaitUntil { @(Events 'self_hydrate').Count -gt 0 } 90) 'no self_hydrate result within 90 s'
  $e = @(Events 'self_hydrate')[-1]
  Assert ($e.err -eq '<nil>') "self hydrate failed: $($e.err)"
  $s = State $p; Assert ($s.on_disk -gt 0) "on_disk $($s.on_disk)"
  "$($e.ms) ms"
}
# Runs 2-5: on a root registered without auto-dehydration (one, create) a
# CfDehydratePlaceholder from another process never finished, with or without
# NOTIFY_DEHYDRATE; with it (batch) 15-31 ms. Every call from here on has a
# limit (cfspike -within: overlapped call, then CancelIoEx).
Check "another process frees up space, limited to 10 s (auto-dehydration: $AutoDehydrate)" -Info {
  $p = Join-Path $root 'many\f001.txt'
  [void](Hash $p)
  $r = WithinDehydrate $p '10s'
  $after = try { $e = SelfDehydrate $p; "then the provider frees it in $($e.ms) ms, re-read ok=$((Hash $p) -eq $srcHash['many\f001.txt'])" } catch { "then the provider: $($_.Exception.Message)" }
  "$r; $after"
}
# Run 6: Explorer's "Free up space" only marks the file unpinned, in both
# modes, and the provider (watching) freed it. Does Windows free it with
# nobody watching? (This session's provider does not watch.)
Check "Explorer's `"Free up space`" with no provider watching (auto-dehydration: $AutoDehydrate)" -Info {
  $p = Join-Path $root 'many\f005.txt'
  [void](Hash $p)
  $v = try { ShellVerb $p 'Free up space' } catch { "verb: $($_.Exception.Message)" }
  $i = $v.IndexOf('"invoked"'); if ($i -ge 0) { $v = $v.Substring($i) }
  $freed = WaitUntil { (State $p).on_disk -eq 0 } 20
  $s = State $p
  $after = try { $e = SelfDehydrate $p; "the provider then frees it in $($e.ms) ms" } catch { "the provider then: $($_.Exception.Message)" }
  "$v; freed by Windows within 20 s=$freed; on_disk=$($s.on_disk) unpinned=$($s.unpinned); $after"
}
Check "another process frees up space on a file changed here (auto-dehydration: $AutoDehydrate)" -Info {
  $p = Join-Path $root 'many\f006.txt'
  Set-Content -LiteralPath $p -Value 'changed here' -NoNewline
  $s0 = State $p
  "in_sync before=$($s0.in_sync); $(WithinDehydrate $p '15s')"
}
Check 'attrib +P / +U set the pin attributes Explorer uses' -Info {
  $p = Join-Path $root 'docs\a.txt'
  attrib +P $p; $a = State $p
  attrib -P +U $p; $b = State $p
  attrib -U $p
  "after +P pinned=$($a.pinned); after +U unpinned=$($b.unpinned)"
}
Check 'pin state through the API' {
  $p = Join-Path $root 'docs\b.txt'
  Cf pin $p; $s = State $p; Assert $s.pinned 'not pinned'
  Cf unpin $p; $s = State $p; Assert $s.unpinned 'not unpinned'
  'ok'
}

# ---- changes made here --------------------------------------------------------
Check 'a local edit marks the file not in sync' {
  $p = Join-Path $root 'edit-me.txt'
  [void](Hash $p)
  Add-Content -LiteralPath $p -Value ' edited' -NoNewline
  $s = State $p; Assert (-not $s.in_sync) "still in sync: $($s | ConvertTo-Json -Compress)"
  'ok'
}
Check 'a new local file is not a placeholder' -Info {
  $p = Join-Path $root 'new-here.txt'; Set-Content -LiteralPath $p -Value 'new' -NoNewline
  $s = State $p; "placeholder=$($s.placeholder) in_sync=$($s.in_sync)"
}
Check 'rename reaches the server' {
  Rename-Item -LiteralPath (Join-Path $root 'rename-me.txt') -NewName 'renamed.txt'
  Assert (WaitUntil { (Test-Path (Join-Path $src 'renamed.txt')) -and -not (Test-Path (Join-Path $src 'rename-me.txt')) }) "server: $(Get-ChildItem $src -Name)"
  'ok'
}
Check 'move into a subfolder reaches the server' {
  Move-Item -LiteralPath (Join-Path $root 'move-in.txt') -Destination (Join-Path $root 'docs\move-in.txt')
  Assert (WaitUntil { Test-Path (Join-Path $src 'docs\move-in.txt') }) 'not moved on the server'
  'ok'
}
Check 'delete reaches the server' {
  Remove-Item -LiteralPath (Join-Path $root 'delete-me.txt')
  Assert (WaitUntil { -not (Test-Path (Join-Path $src 'delete-me.txt')) }) 'still on the server'
  $d = @(Events 'delete' | Where-Object { $_.path -like '*delete-me.txt' })
  if ($d.Count) { "by $($d[-1].image)" } else { 'no delete callback logged' }
}
Check 'delete a folder reaches the server' {
  Remove-Item -LiteralPath (Join-Path $root 'dir-to-delete') -Recurse
  Assert (WaitUntil { -not (Test-Path (Join-Path $src 'dir-to-delete')) }) 'still on the server'
  'ok'
}
Check 'move out of the root = delete on the server' -Info {
  Move-Item -LiteralPath (Join-Path $root 'move-out.txt') -Destination (Join-Path $outside 'move-out.txt')
  $gone = WaitUntil { -not (Test-Path (Join-Path $src 'move-out.txt')) }
  $content = Get-Content -LiteralPath (Join-Path $outside 'move-out.txt') -Raw
  "server gone=$gone; moved copy='$content'"
}

# ---- Explorer, as far as a runner shows it ----------------------------------------
Check 'Shell.Application sees the placeholder state' -Info {
  $shell = New-Object -ComObject Shell.Application
  $item = $shell.NameSpace($root).ParseName('big-64m.bin')
  $props = 'System.FilePlaceholderStatus', 'System.StorageProviderState', 'System.StorageProviderUIStatus', 'System.ItemType'
  ($props | ForEach-Object { "$_=$($item.ExtendedProperty($_))" }) -join '; '
}
Check 'Explorer window on the root (screenshot)' -Info {
  Start-Process explorer.exe -ArgumentList $root
  Start-Sleep -Seconds 6
  Add-Type -AssemblyName System.Windows.Forms, System.Drawing
  $b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
  $bmp = [System.Drawing.Bitmap]::new($b.Width, $b.Height)
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size)
  $bmp.Save((Join-Path $Out "explorer-$Populate-$Register.png"), [System.Drawing.Imaging.ImageFormat]::Png)
  $g.Dispose(); $bmp.Dispose()
  $w = Get-Process explorer -ErrorAction SilentlyContinue | Where-Object MainWindowTitle | ForEach-Object MainWindowTitle
  "screen $($b.Width)x$($b.Height); windows: $($w -join ', ')"
}
Check 'who else opened files (antivirus, indexer)' -Info {
  $imgs = Events 'fetch_data' | ForEach-Object { if ($_.image) { Split-Path -Leaf $_.image } else { '?' } } | Group-Object | ForEach-Object { "$($_.Name)x$($_.Count)" }
  $imgs -join ', '
}

# ---- cancellation -------------------------------------------------------------
Check 'serve stops cleanly' { $code = StopServe $script:serve; Assert ($code -eq 0) "exit code $code"; 'ok' }
Check 'a cancelled read reaches the provider (CANCEL_FETCH_DATA)' -Info {
  $s2 = StartServe @('-delay', '2s')
  try {
    $reader = Start-Process pwsh -ArgumentList '-NoProfile', '-Command', "[System.IO.File]::ReadAllBytes('$(Join-Path $root 'cancel-8m.bin')').Length" -PassThru -WindowStyle Hidden
    Start-Sleep -Seconds 3
    Stop-Process -Id $reader.Id -Force
    $seen = WaitUntil { @(Events 'cancel_fetch_data').Count -gt 0 } 90
    "cancel seen=$seen; failed fetches=$(@(Events 'fetch_data_failed').Count)"
  } finally { [void](StopServe $s2) }
}
# ---- freeing space: who may, and what waits (#432, the "Free up space" hang) --
# Session A: the provider frees files marked unpinned, as the engine does.
$sA = StartServe @('-unpinwatch')
try {
  Check 'another process frees up space while the provider frees the same file' -Info {
    $p = Join-Path $root 'many\f002.txt'
    [void](Hash $p)
    $err = Join-Path $Out 'f002.stderr'
    $t = [System.Diagnostics.Stopwatch]::StartNew()
    $ext = Start-Process -FilePath $Exe -ArgumentList 'dehydrate', '-within', '40s', $p -PassThru -NoNewWindow -RedirectStandardError $err
    Start-Sleep -Seconds 3
    $pending = -not $ext.HasExited
    $s = State $p
    $mid = "after 3 s pending=$pending on_disk=$($s.on_disk) unpinned=$($s.unpinned) pinned=$($s.pinned) in_sync=$($s.in_sync)"
    $self = try { $e = SelfDehydrate $p; "provider freed it in $($e.ms) ms" } catch { "provider: $($_.Exception.Message)" }
    $end = if ($ext.WaitForExit(15000)) {
      "external exited $($ext.ExitCode) at $($t.ElapsedMilliseconds) ms $((Get-Content -Raw -LiteralPath $err -ErrorAction SilentlyContinue) -replace '\s+', ' ')"
    } else { try { $ext.Kill() } catch { }; 'external still waiting 15 s later (killed)' }
    "$mid; $self; $end"
  }
  Check 'attrib -P +U: the provider frees the file (the engine''s way)' -Info {
    $p = Join-Path $root 'many\f003.txt'
    [void](Hash $p)
    $t = [System.Diagnostics.Stopwatch]::StartNew()
    attrib -P +U $p
    $freed = WaitUntil { (State $p).on_disk -eq 0 } 20
    $e = @(PathEvents 'unpin_dehydrate' 'f003.txt')
    "freed=$freed after $($t.ElapsedMilliseconds) ms; provider frees=$($e.Count) $(if ($e.Count) { "($($e[-1].ms) ms, err $($e[-1].err))" })"
  }
  Check 'Explorer''s "Free up space" (shell verb, its own process)' -Info {
    $p = Join-Path $root 'many\f004.txt'
    [void](Hash $p)
    $t = [System.Diagnostics.Stopwatch]::StartNew()
    $v = try { ShellVerb $p 'Free up space' } catch { "verb: $($_.Exception.Message)" }
    $freed = WaitUntil { (State $p).on_disk -eq 0 } 20
    $s = State $p
    $e = @(PathEvents 'unpin_dehydrate' 'f004.txt')
    "$v; freed=$freed after $($t.ElapsedMilliseconds) ms; unpinned=$($s.unpinned); provider frees on +U=$($e.Count)"
  }
} finally { [void](StopServe $sA) }
# Session B: the provider is asked (NOTIFY_DEHYDRATE), says yes, then frees
# the file itself; it also frees files marked unpinned.
$sB = StartServe @('-dehydrate-notify', '-dehydrate-self', '-unpinwatch')
try {
  Check 'another process frees up space; the provider is asked, says yes, then frees it itself' -Info {
    $p = Join-Path $root 'many\f100.txt'
    [void](Hash $p)
    $r = WithinDehydrate $p '30s'
    $sd = @(PathEvents 'notify_self_dehydrate' 'f100.txt' | ForEach-Object { "$($_.ms) ms err $($_.err)" })
    "$r; $(Asker @(PathEvents 'dehydrate' 'f100.txt')); answers=$(@(PathEvents 'ack_dehydrate' 'f100.txt').Count); provider frees: $($sd -join ', ')"
  }
  Check 'Explorer''s "Free up space" with the provider asked (NOTIFY_DEHYDRATE)' -Info {
    $p = Join-Path $root 'many\f101.txt'
    [void](Hash $p)
    $v = try { ShellVerb $p 'Free up space' } catch { "verb: $($_.Exception.Message)" }
    $freed = WaitUntil { (State $p).on_disk -eq 0 } 20
    "$v; freed=$freed; $(Asker @(PathEvents 'dehydrate' 'f101.txt')); provider frees on +U=$(@(PathEvents 'unpin_dehydrate' 'f101.txt').Count)"
  }
  [void](Hash (Join-Path $root 'many\f103.txt'))
} finally { [void](StopServe $sB) }
# Session C: the provider is asked and refuses.
$sC = StartServe @('-dehydrate-notify', '-dehydrate-veto')
try {
  Check 'another process frees up space; the provider refuses' -Info {
    $p = Join-Path $root 'many\f102.txt'
    [void](Hash $p)
    "$(WithinDehydrate $p '30s'); $(Asker @(PathEvents 'dehydrate' 'f102.txt'))"
  }
} finally { [void](StopServe $sC) }
Check 'another process frees up space with the provider stopped, limited to 10 s' -Info {
  WithinDehydrate (Join-Path $root 'many\f103.txt') '10s'
}
Check 'reading with the provider stopped fails, not hangs' -Info {
  $t = [System.Diagnostics.Stopwatch]::StartNew()
  try { [void][System.IO.File]::ReadAllBytes((Join-Path $root 'many\f150.txt')); "read succeeded after $($t.ElapsedMilliseconds) ms" }
  catch { "failed after $($t.ElapsedMilliseconds) ms: $($_.Exception.InnerException.Message)$($_.Exception.Message)" }
}

# A root an older filex registered without auto-dehydration is registered
# again with it (Registration reads the policy back); what is on the disk
# must survive the update.
# Run 6: registering again marks the root never listed, and the release
# below then left every placeholder; Release reads such a root since run 7.
if ($Register -eq 'winrt' -and -not $AutoDehydrate) {
  Check 'registering again with auto-dehydration updates the root and keeps its files' {
    $p = Join-Path $root 'random-10m.bin'
    $before = State $p
    $r0 = State $root
    Cf register -id $id -root $root -autodehydrate
    $r = Cf registered -id $id | Out-String | ConvertFrom-Json
    $after = State $p
    $rs = State $root
    $d = "auto_dehydrate=$($r.auto_dehydrate); random-10m.bin on_disk $($before.on_disk) -> $($after.on_disk), placeholder=$($after.placeholder); root partial $($r0.partial) -> $($rs.partial)"
    Assert $r.auto_dehydrate "policy not changed: $d"
    Assert ($after.placeholder -and $after.on_disk -eq $before.on_disk) "file changed: $d"
    $d
  }
}

# ---- unregister -----------------------------------------------------------------
# What `filex sync on-demand unregister` and the uninstaller do before the
# registration goes (cloudfiles.Release), with no provider connected.
Check 'release: what was downloaded stays as ordinary files, the rest goes' {
  $rootState = State $root
  $dry = Cf release -root $root -n | Out-String | ConvertFrom-Json
  $r = Cf release -root $root | Out-String | ConvertFrom-Json
  $c = ($r.counts.PSObject.Properties | ForEach-Object { "$($_.Name)=$($_.Value)" }) -join ' '
  $d = ($dry.counts.PSObject.Properties | ForEach-Object { "$($_.Name)=$($_.Value)" }) -join ' '
  $script:releaseSaid = "root partial=$($rootState.partial); dry run: $d; done: $c"
  foreach ($n in 'hello.txt', 'random-10m.bin', 'docs\nested\deep.txt') {
    $p = Join-Path $root $n
    Assert (Test-Path -LiteralPath $p) "$n (downloaded) is gone"
    Assert (-not (State $p).placeholder) "$n is still a placeholder ($script:releaseSaid)"
    Assert ((Hash $p) -eq $srcHash[$n]) "$n bytes differ"
  }
  Assert (Test-Path -LiteralPath (Join-Path $root 'edit-me.txt')) 'edit-me.txt (changed here) is gone'
  Assert (Test-Path -LiteralPath (Join-Path $root 'new-here.txt')) 'new-here.txt (made here) is gone'
  Assert (-not (Test-Path -LiteralPath (Join-Path $root 'many\f150.txt'))) 'many\f150.txt (only on the server) is still here'
  $left = @(Get-ChildItem -LiteralPath $root -Recurse -Force | ForEach-Object FullName)
  $ph = @()
  if ($left.Count) { $ph = @((Cf state @left | Out-String | ConvertFrom-Json) | Where-Object { $_.placeholder }) }
  Assert ($ph.Count -eq 0) "still placeholders: $(($ph | ForEach-Object path) -join ', ') ($script:releaseSaid)"
  "$script:releaseSaid; $($left.Count) items left"
}
if ($Register -eq 'winrt') {
  # -lookup-first is what filex's cloudfiles.Unregister does: the bare call
  # sometimes ends the process on arm64 with 0xC0000409 once the
  # registration is gone (#432; the e2e measures both).
  Check 'unregister' {
    $said = try { [void](Cf unregister -lookup-first -id $id); 'exit 0' } catch { "$($_.Exception.Message)".Trim() }
    $r = Cf registered -id $id | Out-String | ConvertFrom-Json
    Assert (-not $r.registered) "still registered ($said)"
    Assert ($said -eq 'exit 0') $said
    $said
  }
  Check 'registry key removed' { Assert (-not (Test-Path "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\SyncRootManager\$id")) 'still there'; 'ok' }
} else {
  Check 'unregister (CfUnregisterSyncRoot)' { Cf unregister -low -id $id -root $root; 'ok' }
}
Check 'what is left in the folder after unregistering' -Info {
  $all = @(Get-ChildItem -LiteralPath $root -Recurse -Force -ErrorAction SilentlyContinue)
  $s = State (Join-Path $root 'hello.txt')
  "$($all.Count) items; hello.txt placeholder=$($s.placeholder) on_disk=$($s.on_disk)"
}

# ---- report ----------------------------------------------------------------------
$results | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $Out "results-$Populate-$Register.json")
$failed = @($results | Where-Object { $_.required -and -not $_.ok })
if ($env:GITHUB_STEP_SUMMARY) {
  $md = @("### cfspike populate=$Populate register=$Register on $env:PROCESSOR_ARCHITECTURE", '', '| check | result | detail |', '|---|---|---|')
  foreach ($r in $results) {
    $res = if ($r.ok) { 'pass' } elseif ($r.required) { '**FAIL**' } else { 'info' }
    $md += "| $($r.name) | $res | $(($r.detail -replace '\|', '/') -replace '\r?\n', ' ') |"
  }
  $md -join "`n" | Add-Content -LiteralPath $env:GITHUB_STEP_SUMMARY
}
Write-Host "$($results.Count) checks, $($failed.Count) required failed"
if ($failed.Count -gt 0) { exit 1 }
