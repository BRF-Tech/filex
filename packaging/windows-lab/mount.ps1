# Two computers with one filex server mounted, played by two `filex mount`
# processes on this one: what one drive saves is what the other one opens, and
# nobody's save is written over (GitHub #195). The programs are the ones people
# use - PowerShell's own Get-Content and Set-Content, cmd's type, robocopy and a
# .NET FileStream - and not filex's tests. A document saved the way Office saves
# keeps its history (GitHub #197).
#
#   ./mount.ps1 -Filex <filex.exe> -Out <dir>
#
# WinFsp has to be installed. The server, its administrator and the password are
# made up here for the run and end with it.
param(
  [Parameter(Mandatory)][string]$Filex,
  [Parameter(Mandatory)][string]$Out,
  [int]$Port = 5298
)
$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force $Out | Out-Null
$base = Join-Path ([IO.Path]::GetTempPath()) ('filex-mount-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$store = Join-Path $base 'storage'
New-Item -ItemType Directory -Force $store | Out-Null
$url = "http://127.0.0.1:$Port"
$email = 'admin@example.com'
$password = 'Mt-' + [guid]::NewGuid().ToString('N') + '-9z'
$script:failed = 0
$script:lines = [Collections.Generic.List[string]]::new()
$procs = [Collections.Generic.List[object]]::new()

function Check([string]$what, [scriptblock]$do) {
  try { & $do; $line = "PASS  $what" } catch { $script:failed++; $line = "FAIL  $what - $($_.Exception.Message)" }
  $script:lines.Add($line); Write-Host $line
}
function Same([string]$what, $got, $want) {
  if ($got -cne $want) {
    $clip = { param($s) if ("$s".Length -gt 60) { "$s".Substring(0, 60) + "... ($("$s".Length))" } else { "$s" } }
    throw "$what is '$(& $clip $got)', want '$(& $clip $want)'"
  }
}
function WaitUntil([string]$what, [scriptblock]$ok, [int]$seconds = 20) {
  $end = (Get-Date).AddSeconds($seconds)
  while ((Get-Date) -lt $end) { if (& $ok) { return }; Start-Sleep -Milliseconds 100 }
  throw "timed out: $what"
}
function OnServer([string]$name) { [IO.File]::ReadAllText((Join-Path $store $name)) }
function Mounted([string]$drive, [string]$log) {
  $p = Start-Process -FilePath $Filex -ArgumentList 'mount', '--remote', 'files://', $drive -PassThru -NoNewWindow `
    -RedirectStandardOutput (Join-Path $Out "$log.stdout") -RedirectStandardError (Join-Path $Out "$log.stderr")
  $procs.Add($p)
  WaitUntil "$drive is there" { $p.HasExited -or (Test-Path "$drive\") } 60
  if ($p.HasExited) { throw "filex mount $drive exited ($($p.ExitCode)); see $log.stderr" }
}

$settings = @{
  FILEX_LISTEN = "127.0.0.1:$Port"; FILEX_DATA_DIR = (Join-Path $base 'server')
  FILEX_ADMIN_EMAIL = $email; FILEX_ADMIN_PASSWORD = $password
  FILEX_SECRET_KEY = [guid]::NewGuid().ToString('N') + [guid]::NewGuid().ToString('N')
  FILEX_DEFAULT_STORAGE_DRIVER = 'local'; FILEX_DEFAULT_STORAGE_NAME = 'files'; FILEX_DEFAULT_STORAGE_PATH = $store
}
try {
  foreach ($k in $settings.Keys) { [Environment]::SetEnvironmentVariable($k, $settings[$k]) }
  try {
    $serve = Start-Process -FilePath $Filex -ArgumentList 'serve' -PassThru -NoNewWindow `
      -RedirectStandardOutput (Join-Path $Out 'serve.stdout') -RedirectStandardError (Join-Path $Out 'serve.stderr')
  } finally {
    foreach ($k in $settings.Keys) { [Environment]::SetEnvironmentVariable($k, $null) }
  }
  $procs.Add($serve)
  WaitUntil 'filex serve answers' {
    if ($serve.HasExited) { throw "filex serve exited ($($serve.ExitCode)); see serve.stderr" }
    try { (Invoke-WebRequest -Uri "$url/healthz" -TimeoutSec 5 -SkipHttpErrorCheck).StatusCode -eq 200 } catch { $false }
  } 90
  $env:FILEX_URL = $url
  $env:FILEX_TOKEN = (Invoke-RestMethod -Method Post -Uri "$url/api/auth/login" -ContentType 'application/json' -Body (@{ email = $email; password = $password } | ConvertTo-Json -Compress)).token
  Mounted 'R:' 'first'
  Mounted 'S:' 'second'

  # -NoNewline and -Raw come after the path: they are the file system's own, and
  # PowerShell knows them only once it has seen which drive it is asked about.
  $old = 'old line ' * 1000
  $new = 'new line ' * 1005
  Check 'the steps of the report: read on S:, change on R:, read again on S:' {
    Set-Content -LiteralPath 'R:\plan.txt' -Value $old -NoNewline
    WaitUntil 'the first version on the server' { (Test-Path (Join-Path $store 'plan.txt')) -and (OnServer 'plan.txt') -ceq $old }
    Same 'S: at first' (Get-Content -LiteralPath 'S:\plan.txt' -Raw) $old
    Set-Content -LiteralPath 'R:\plan.txt' -Value $new -NoNewline
    WaitUntil 'the change on the server' { (OnServer 'plan.txt') -ceq $new }
    Same 'S: after the change' (Get-Content -LiteralPath 'S:\plan.txt' -Raw) $new
  }
  Check 'the same, with a change of the same length' {
    $other = 'NEW line ' * 1005
    Set-Content -LiteralPath 'R:\plan.txt' -Value $other -NoNewline
    WaitUntil 'the change on the server' { (OnServer 'plan.txt') -ceq $other }
    Same 'cmd type' ((cmd /c type S:\plan.txt) -join "`n") $other
    robocopy S:\ (Join-Path $base 'copied') plan.txt /NJH /NJS /NP | Out-Null
    Same 'robocopy' ([IO.File]::ReadAllText((Join-Path $base 'copied\plan.txt'))) $other
  }
  Check 'an edit on S: goes on from the change made on R:' {
    Set-Content -LiteralPath 'R:\plan.txt' -Value "theirs`n" -NoNewline
    WaitUntil 'the change on the server' { (OnServer 'plan.txt') -ceq "theirs`n" }
    [IO.File]::AppendAllText('S:\plan.txt', "mine`n")
    WaitUntil 'the edit on the server' { (OnServer 'plan.txt') -ceq "theirs`nmine`n" }
  }
  Check 'two edits at once keep both' {
    $f = [IO.File]::Open('S:\plan.txt', 'Open', 'ReadWrite', 'ReadWrite')
    try {
      $b = [Text.Encoding]::UTF8.GetBytes('MINE++')
      $f.Write($b, 0, $b.Length); $f.Flush()
      Set-Content -LiteralPath 'R:\plan.txt' -Value 'somebody else' -NoNewline
      WaitUntil 'the other save' { (OnServer 'plan.txt') -ceq 'somebody else' }
    } finally { $f.Dispose() }
    WaitUntil 'the second copy' { @(Get-ChildItem $store -Filter 'plan (conflict *.txt').Count -eq 1 }
    $copy = (Get-ChildItem $store -Filter 'plan (conflict *.txt').Name
    Same 'the second copy' (OnServer $copy) "MINE++`nmine`n"
    Same 'the file' (OnServer 'plan.txt') 'somebody else'
    # Until the close is done - Windows does it after Dispose - S: has its own bytes.
    WaitUntil 'S: says so in its window' { "$(Get-Content -Raw (Join-Path $Out 'second.stderr'))".Contains($copy) }
    Same 'S:, opened again' (Get-Content -LiteralPath 'S:\plan.txt' -Raw) 'somebody else'
  }
  # Excel, Word and PowerPoint save this way, with these names (GitHub #197):
  # the new copy under a temporary name, the document renamed aside, the copy
  # renamed onto its name, the old copy deleted. The document keeps its
  # history: one node, a version per save, nothing in the trash.
  Check 'a document Office saves by replacement keeps its history' {
    $versions = Join-Path $store '.versions'
    $trash = Join-Path $store '.filex-trash'
    $before = @(if (Test-Path $versions) { Get-ChildItem $versions -Directory | ForEach-Object Name })
    $drafts = @(('first draft ' * 500), ('second draft ' * 500), ('third draft ' * 500))
    [IO.File]::WriteAllText('R:\report.xlsx', $drafts[0])
    WaitUntil 'the document on the server' { (Test-Path (Join-Path $store 'report.xlsx')) -and (OnServer 'report.xlsx') -ceq $drafts[0] }
    foreach ($text in $drafts[1..2]) {
      [IO.File]::WriteAllText('R:\FB12D600', $text)
      Move-Item -LiteralPath 'R:\report.xlsx' -Destination 'R:\70A59A43.tmp'
      Move-Item -LiteralPath 'R:\FB12D600' -Destination 'R:\report.xlsx'
      Remove-Item -LiteralPath 'R:\70A59A43.tmp'
      WaitUntil 'the save on the server' { (Test-Path (Join-Path $store 'report.xlsx')) -and (OnServer 'report.xlsx') -ceq $text }
    }
    $histories = @(if (Test-Path $versions) { Get-ChildItem $versions -Directory | Where-Object { $before -notcontains $_.Name } })
    Same 'documents with a new history' $histories.Count 1
    $kept = @(Get-ChildItem $histories[0].FullName -File | Sort-Object { [int]$_.Name } | ForEach-Object { [IO.File]::ReadAllText($_.FullName) })
    Same 'versions kept' $kept.Count 2
    Same 'the first version' $kept[0] $drafts[0]
    Same 'the second version' $kept[1] $drafts[1]
    $binned = @(if (Test-Path $trash) { Get-ChildItem $trash -Recurse -File | Where-Object Name -like '*70A59A43.tmp' })
    Same 'old copies in the trash' $binned.Count 0
    $left = @(Get-ChildItem $store -File | Where-Object { $_.Name -in 'FB12D600', '70A59A43.tmp' })
    Same 'temporary names left' $left.Count 0
    Same 'R: after the saves' (Get-Content -LiteralPath 'R:\report.xlsx' -Raw) $drafts[2]
  }
  Check 'a file of 150 MB reads whole, and again from the cache' {
    $big = Join-Path $base 'big.bin'
    $bytes = [byte[]]::new(150MB); [Random]::new(7).NextBytes($bytes); [IO.File]::WriteAllBytes($big, $bytes)
    Copy-Item $big 'R:\big.bin'
    $want = (Get-FileHash $big).Hash
    WaitUntil 'the file on the server' { Test-Path (Join-Path $store 'big.bin') } 60
    WaitUntil 'all of it' { (Get-Item (Join-Path $store 'big.bin')).Length -ge 150MB }
    Same 'its size there' (Get-Item (Join-Path $store 'big.bin')).Length 150MB
    foreach ($n in 'cold', 'warm') {
      $t = Measure-Command { $got = (Get-FileHash 'S:\big.bin').Hash }
      Same "the hash, $n" $got $want
      $script:lines.Add("      150 MB, ${n}: $([int](150 / $t.TotalSeconds)) MB/s"); Write-Host $script:lines[-1]
    }
  }
} catch {
  $script:failed++; $script:lines.Add("FAIL  $($_.Exception.Message)"); Write-Host $script:lines[-1]
} finally {
  Remove-Item Env:FILEX_TOKEN, Env:FILEX_URL -ErrorAction SilentlyContinue
  foreach ($p in @($procs)[($procs.Count - 1)..0]) { if ($p -and -not $p.HasExited) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue } }
}
$passed = @($script:lines | Where-Object { $_ -match '^PASS' }).Count
$summary = @("### filex mount, $([Runtime.InteropServices.RuntimeInformation]::OSArchitecture): $passed PASS, $script:failed FAIL", '', '```') + $script:lines + '```'
$summary | Out-File (Join-Path $Out 'summary.md') -Encoding utf8
if ($env:GITHUB_STEP_SUMMARY) { $summary | Out-File -FilePath $env:GITHUB_STEP_SUMMARY -Append -Encoding utf8 }
if ($script:failed -or -not $passed) { exit 1 }
exit 0
