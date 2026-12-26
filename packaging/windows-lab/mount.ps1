# Two computers with one filex server mounted, played by two `filex mount`
# processes on this one: what one drive saves is what the other one opens, and
# nobody's save is written over (GitHub #195). The programs are the ones people
# use - PowerShell's own Get-Content and Set-Content, cmd's type, robocopy and a
# .NET FileStream - and not filex's tests. A document saved the way Office saves
# keeps its history (GitHub #197), and two people who save one that way keep both
# saves (GitHub #203).
#
#   ./mount.ps1 -Filex <filex.exe> -Out <dir>
#
# WinFsp has to be installed. The server, its administrator and the password are
# made up here for the run and end with it.
param(
  [Parameter(Mandatory)][string]$Filex,
  [Parameter(Mandatory)][string]$Out,
  [int]$Port = 5298,
  # Where the second drive reaches the server: a link that can be made slow.
  [int]$LinkPort = 5299,
  # Documents two people save at the same time, for each of Word, Excel and PowerPoint.
  [int]$Rounds = 30,
  # Only the checks whose name has this in it; the others are counted as left out.
  [string]$Only = ''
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

# Every check has a folder of its own, so that what one leaves behind does not
# fail the next: $R and $S are that folder on the two drives, $at is it on the
# server.
$script:checks = 0; $script:leftOut = 0
function Check([string]$what, [scriptblock]$do) {
  $script:checks++
  if ($Only -and $what -notlike "*$Only*") { $script:leftOut++; return }
  $name = 'check{0:00}' -f $script:checks
  $script:R = "R:\$name"; $script:S = "S:\$name"; $script:at = Join-Path $store $name
  $t = [Diagnostics.Stopwatch]::StartNew()
  try {
    [IO.Directory]::CreateDirectory($R) | Out-Null
    WaitUntil 'the folder on both drives' { (Test-Path $at) -and (Test-Path $S) }
    & $do; $line = "PASS  $what"
  } catch { $script:failed++; $line = "FAIL  $what - $($_.Exception.Message)" }
  Say "$line ($([int]$t.Elapsed.TotalSeconds) s)"
}
function Say([string]$line) { $script:lines.Add($line); Write-Host $line }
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
# Whoever writes, renames or deletes the file meanwhile is not in the way.
function OnServer([string]$name) {
  $f = [IO.File]::Open((Join-Path $at $name), 'Open', 'Read', 'ReadWrite, Delete')
  try { [IO.StreamReader]::new($f).ReadToEnd() } finally { $f.Dispose() }
}
function Mounted([string]$drive, [string]$log) {
  $p = Start-Process -FilePath $Filex -ArgumentList 'mount', '--remote', 'files://', $drive -PassThru -NoNewWindow `
    -RedirectStandardOutput (Join-Path $Out "$log.stdout") -RedirectStandardError (Join-Path $Out "$log.stderr")
  $procs.Add($p)
  WaitUntil "$drive is there" { $p.HasExited -or (Test-Path "$drive\") } 60
  if ($p.HasExited) { throw "filex mount $drive exited ($($p.ExitCode)); see $log.stderr" }
}

# A save the way Office does it, with names of its own.
function Replace([string]$drive, [string]$doc, [string]$text, [string]$fresh = '~WRD0003.tmp', [string]$aside = '~WRL0004.tmp') {
  [IO.File]::WriteAllText("$drive\$fresh", $text)
  [IO.File]::Move("$drive\$doc", "$drive\$aside")
  [IO.File]::Move("$drive\$fresh", "$drive\$doc")
  [IO.File]::Delete("$drive\$aside")
}
function Holds([string]$name, [string]$text) { try { (OnServer $name) -ceq $text } catch [IO.IOException], [UnauthorizedAccessException] { $false } }
function Copies([string]$doc) {
  @(Get-ChildItem $at -File -Filter ('{0} (conflict *{1}' -f [IO.Path]::GetFileNameWithoutExtension($doc), [IO.Path]::GetExtension($doc)))
}
function Temporaries { @(Get-ChildItem $at -File | Where-Object { $_.Name -match '\.(tmp|new|bak)$' -or $_.Name -like '*~RF*' } | ForEach-Object Name) }
# A document both drives have read; R: has saved it since when $theirs is given.
function Shared([string]$doc, [string]$first, [string]$theirs) {
  [IO.File]::WriteAllText("$R\$doc", $first)
  WaitUntil 'the document on the server' { Holds $doc $first }
  foreach ($d in $R, $S) { Same "$d at first" ([IO.File]::ReadAllText("$d\$doc")) $first }
  if ($theirs) { Replace $R $doc $theirs; WaitUntil 'the save on R:' { Holds $doc $theirs } }
}

Add-Type -TypeDefinition @'
using System;
using System.Net;
using System.Net.Sockets;
using System.Threading.Tasks;
public static class Link {
  public static volatile int BytesPerSecond; // towards the server; 0: as fast as it goes
  public static void Start(int from, int to) {
    var l = new TcpListener(IPAddress.Loopback, from);
    l.Server.ReceiveBufferSize = 65536;
    l.Start();
    Task.Run(async () => { while (true) { var c = await l.AcceptTcpClientAsync(); _ = Task.Run(() => Serve(c, to)); } });
  }
  static async Task Serve(TcpClient c, int to) {
    try {
      using (c) using (var s = new TcpClient()) {
        await s.ConnectAsync(IPAddress.Loopback, to);
        await Task.WhenAny(Pump(c, s, true), Pump(s, c, false));
      }
    } catch (Exception) { }
  }
  static async Task Pump(TcpClient a, TcpClient b, bool up) {
    var buf = new byte[8192];
    int n;
    while ((n = await a.GetStream().ReadAsync(buf, 0, buf.Length)) > 0) {
      await b.GetStream().WriteAsync(buf, 0, n);
      int rate = BytesPerSecond;
      if (up && rate > 0) await Task.Delay(n * 1000 / rate);
    }
  }
}
'@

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
  [Link]::Start($LinkPort, $Port)
  $env:FILEX_URL = "http://127.0.0.1:$LinkPort"
  Mounted 'S:' 'second'

  # -NoNewline and -Raw come after the path: they are the file system's own, and
  # PowerShell knows them only once it has seen which drive it is asked about.
  $old = 'old line ' * 1000
  $new = 'new line ' * 1005
  Check 'the steps of the report: read on S:, change on R:, read again on S:' {
    Set-Content -LiteralPath "$R\plan.txt" -Value $old -NoNewline
    WaitUntil 'the first version on the server' { Holds 'plan.txt' $old }
    Same 'S: at first' (Get-Content -LiteralPath "$S\plan.txt" -Raw) $old
    Set-Content -LiteralPath "$R\plan.txt" -Value $new -NoNewline
    WaitUntil 'the change on the server' { Holds 'plan.txt' ($new) }
    Same 'S: after the change' (Get-Content -LiteralPath "$S\plan.txt" -Raw) $new
  }
  Check 'the same, with a change of the same length' {
    $other = 'NEW line ' * 1005
    Shared 'plan.txt' $new
    Set-Content -LiteralPath "$R\plan.txt" -Value $other -NoNewline
    WaitUntil 'the change on the server' { Holds 'plan.txt' ($other) }
    Same 'cmd type' ((cmd /c type "$S\plan.txt") -join "`n") $other
    robocopy $S (Join-Path $base 'copied') plan.txt /NJH /NJS /NP | Out-Null
    Same 'robocopy' ([IO.File]::ReadAllText((Join-Path $base 'copied\plan.txt'))) $other
  }
  Check 'an edit on S: goes on from the change made on R:' {
    Shared 'plan.txt' 'before both'
    Set-Content -LiteralPath "$R\plan.txt" -Value "theirs`n" -NoNewline
    WaitUntil 'the change on the server' { Holds 'plan.txt' ("theirs`n") }
    [IO.File]::AppendAllText("$S\plan.txt", "mine`n")
    WaitUntil 'the edit on the server' { Holds 'plan.txt' ("theirs`nmine`n") }
  }
  Check 'two edits at once keep both' {
    Shared 'plan.txt' "theirs`nmine`n"
    $f = [IO.File]::Open("$S\plan.txt", 'Open', 'ReadWrite', 'ReadWrite')
    try {
      $b = [Text.Encoding]::UTF8.GetBytes('MINE++')
      $f.Write($b, 0, $b.Length); $f.Flush()
      Set-Content -LiteralPath "$R\plan.txt" -Value 'somebody else' -NoNewline
      WaitUntil 'the other save' { Holds 'plan.txt' 'somebody else' }
    } finally { $f.Dispose() }
    WaitUntil 'the second copy' { (Copies 'plan.txt').Count -eq 1 }
    $copy = (Copies 'plan.txt')[0].Name
    WaitUntil 'all of it' { Holds $copy "MINE++`nmine`n" }
    Same 'the file' (OnServer 'plan.txt') 'somebody else'
    # Until the close is done - Windows does it after Dispose - S: has its own bytes.
    WaitUntil 'S: says so in its window' { "$(Get-Content -Raw (Join-Path $Out 'second.stderr'))".Contains($copy) }
    Same 'S:, opened again' (Get-Content -LiteralPath "$S\plan.txt" -Raw) 'somebody else'
  }
  # Windows closes a file after the program has been told so. An edit that begins
  # in that moment is one with the save before it and may go up with it, before
  # the other drive saves: then there is no second copy, and the document's
  # history has it.
  Check 'an edit begun while the save before it is still going up is in the folder or in the history, 10 times' {
    $beside = 0
    foreach ($n in 1..10) {
      $doc = "late$n.dat"; $head = 'MINE{0:00}' -f $n
      Shared $doc "theirs`n"
      [IO.File]::AppendAllText("$S\$doc", "mine`n")
      WaitUntil 'the bytes of the first edit' { Holds $doc "theirs`nmine`n" }
      $f = [IO.File]::Open("$S\$doc", 'Open', 'ReadWrite', 'ReadWrite')
      try {
        $b = [Text.Encoding]::UTF8.GetBytes($head); $f.Write($b, 0, $b.Length); $f.Flush()
        Set-Content -LiteralPath "$R\$doc" -Value "somebody else $n" -NoNewline
        WaitUntil 'the other save' { Holds $doc "somebody else $n" }
      } finally { $f.Dispose() }
      $want = $head + "`nmine`n"
      $found = { @(@(Copies $doc) + @(Get-ChildItem (Join-Path $store '.versions') -Recurse -File) | Where-Object { $_.Length -eq $want.Length } |
          Where-Object { [IO.File]::ReadAllText($_.FullName) -ceq $want }).Count -gt 0 }
      WaitUntil "round ${n}: what S: wrote" $found
      Same "round ${n}: the file" (OnServer $doc) "somebody else $n"
      $beside += @(Copies $doc).Count
    }
    Say "      $beside of 10 beside the document, the others in its history"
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
    [IO.File]::WriteAllText("$R\report.xlsx", $drafts[0])
    WaitUntil 'the document on the server' { Holds 'report.xlsx' $drafts[0] }
    foreach ($text in $drafts[1..2]) {
      [IO.File]::WriteAllText("$R\FB12D600", $text)
      Move-Item -LiteralPath "$R\report.xlsx" -Destination "$R\70A59A43.tmp"
      Move-Item -LiteralPath "$R\FB12D600" -Destination "$R\report.xlsx"
      Remove-Item -LiteralPath "$R\70A59A43.tmp"
      WaitUntil 'the save on the server' { Holds 'report.xlsx' $text }
    }
    $histories = @(if (Test-Path $versions) { Get-ChildItem $versions -Directory | Where-Object { $before -notcontains $_.Name } })
    Same 'documents with a new history' $histories.Count 1
    $kept = @(Get-ChildItem $histories[0].FullName -File | Sort-Object { [int]($_.Name -split '-')[0] } | ForEach-Object { [IO.File]::ReadAllText($_.FullName) })
    Same 'versions kept' $kept.Count 2
    Same 'the first version' $kept[0] $drafts[0]
    Same 'the second version' $kept[1] $drafts[1]
    $binned = @(if (Test-Path $trash) { Get-ChildItem $trash -Recurse -File | Where-Object Name -like '*70A59A43.tmp' })
    Same 'old copies in the trash' $binned.Count 0
    $left = @(Get-ChildItem $at -File | Where-Object { $_.Name -in 'FB12D600', '70A59A43.tmp' })
    Same 'temporary names left' $left.Count 0
    Same 'R: after the saves' (Get-Content -LiteralPath "$R\report.xlsx" -Raw) $drafts[2]
  }
  # The same document open on both computers, saved on R: and then on S: (GitHub
  # #203). The other save stands beside the document, S: says so in its window,
  # and the saves that follow make no further copy.
  $renames = { param($doc, $fresh, $aside)
    Move-Item -LiteralPath $doc -Destination $aside
    Move-Item -LiteralPath $fresh -Destination $doc
    Remove-Item -LiteralPath $aside }
  $ways = @(
    @{ name = 'Word'; ext = 'docx'; fresh = '~WRD0001.tmp'; aside = '~WRL0002.tmp'; save = $renames }
    @{ name = 'PowerPoint'; ext = 'pptx'; fresh = 'pptA1B2.tmp'; aside = 'pptC3D4.tmp'; save = $renames }
    @{ name = 'Excel'; ext = 'xlsx'; fresh = 'FB12D601'; aside = '70A59A44.tmp'; save = $renames }
    @{ name = 'ReplaceFile with a backup'; ext = 'bin'; fresh = 'both.new'; aside = 'both.bak'; save = { param($doc, $fresh, $aside)
        [IO.File]::Replace($fresh, $doc, $aside); [IO.File]::Delete($aside) } }
  )
  foreach ($way in $ways) {
    $doc = "both.$($way.ext)"
    Check "two saves at once by replacement keep both: $($way.name)" {
      $said = { "$(Get-Content -Raw (Join-Path $Out 'second.stderr'))" }
      $copies = { @(Get-ChildItem $at -File -Filter "both (conflict *.$($way.ext)") }
      $save = { param($drive, $text)
        [IO.File]::WriteAllText("$drive\$($way.fresh)", $text)
        & $way.save "$drive\$doc" "$drive\$($way.fresh)" "$drive\$($way.aside)"
        WaitUntil "the save on $drive" { Holds $doc $text } }
      $texts = @(('as it was ' * 500), ('theirs, saved first ' * 500), ('mine, saved second ' * 500), ('mine, saved again ' * 500))
      [IO.File]::WriteAllText("$R\$doc", $texts[0])
      WaitUntil 'the document on the server' { Holds $doc $texts[0] }
      foreach ($d in $R, $S) { Same "$d at first" ([IO.File]::ReadAllText("$d\$doc")) $texts[0] }
      & $save $R $texts[1]
      Same 'copies after the first save' (& $copies).Count 0
      & $save $S $texts[2]
      WaitUntil 'the other save beside it' { (& $copies).Count -eq 1 }
      $copy = (& $copies)[0].Name
      WaitUntil 'all of it' { Holds $copy ($texts[1]) }
      WaitUntil 'S: says so in its window' { (& $said).Contains($copy) }
      & $save $S $texts[3]
      Start-Sleep -Seconds 1
      Same 'copies after the next save' (& $copies).Count 1
      Same 'S: at last' ([IO.File]::ReadAllText("$S\$doc")) $texts[3]
      Same 'temporary names left' @(Get-ChildItem $at -File | Where-Object { $_.Name -in $way.fresh, $way.aside -or $_.Name -like '*~RF*' }).Count 0
    }
  }
  $first = 'as it was ' * 500; $theirs = 'theirs, saved first ' * 500; $mine = 'mine, saved second ' * 500
  Check 'a document that stays open while it is saved: one copy, and none at the three saves after' {
    Shared 'open.docx' $first
    $h = [IO.File]::Open("$S\open.docx", 'Open', 'Read', 'ReadWrite, Delete')
    try {
      [void]$h.ReadByte()
      Replace $R 'open.docx' $theirs
      WaitUntil 'the save on R:' { Holds 'open.docx' $theirs }
      Replace $S 'open.docx' $mine 'open1.tmp' 'open2.tmp'
      WaitUntil 'the other save beside it' { (Copies 'open.docx').Count -eq 1 }
      foreach ($n in 1..3) { Replace $S 'open.docx' "$mine$n" "open${n}3.tmp" "open${n}4.tmp" }
    } finally { $h.Dispose() }
    WaitUntil 'the last save' { Holds 'open.docx' "${mine}3" }
    Same 'copies' (Copies 'open.docx').Count 1
    Same 'the copy' (OnServer (Copies 'open.docx')[0].Name) $theirs
    WaitUntil 'no temporary names' { -not (Temporaries) }
  }
  # A known limit, an error the program is told: the mount does not rename onto a
  # taken name, which ReplaceFile needs when it is given no backup name (it takes
  # one of its own first) or one that is there already.
  # What has to hold: the save goes through as every other does, or the program
  # hears that it did not, and then the document is there, whole, as the other
  # person saved it, and the new text is in the program's temporary file.
  # A .txt is no limit: its thumbnail is drawn right after a save, and that must
  # not keep a server on Windows from renaming it.
  $limits = @(
    @{ name = 'ReplaceFile without a backup name'; doc = 'limit.docx'; bak = ''; refused = $true }
    @{ name = 'ReplaceFile without a backup name, the temporary name taken'; doc = 'limit.docx'; bak = ''; before = 'limit.new'; refused = $true }
    @{ name = 'ReplaceFile with a backup name that is taken'; doc = 'limit.docx'; bak = 'limit.bak'; before = 'limit.bak'; refused = $true }
    @{ name = 'ReplaceFile on a .txt just saved'; doc = 'limit.txt'; bak = 'limit.bak' }
  )
  foreach ($l in $limits) {
    Check "$(if ($l.refused) { 'known limit, nothing is lost: ' })$($l.name)" {
      Shared $l.doc $first
      if ($l.before) {
        [IO.File]::WriteAllText("$S\$($l.before)", 'was there before')
        WaitUntil 'the taken name' { Holds $l.before 'was there before' }
      }
      Replace $R $l.doc $theirs 'theirs.new' 'theirs.old'
      WaitUntil 'the save on R:' { Holds $l.doc $theirs }
      [IO.File]::WriteAllText("$S\limit.new", $mine)
      $how = 'saved'
      try { [IO.File]::Replace("$S\limit.new", "$S\$($l.doc)", $(if ($l.bak) { "$S\$($l.bak)" } else { [NullString]::Value })) }
      catch { $how = "refused: $($_.Exception.InnerException.Message)" }
      if (-not $l.refused) { Same 'the save' $how 'saved' }
      if ($how -eq 'saved') {
        WaitUntil 'the save on S:' { Holds $l.doc $mine }
        WaitUntil 'the other save beside it' { (Copies $l.doc).Count -eq 1 }
        Same 'the copy' (OnServer (Copies $l.doc)[0].Name) $theirs
      } else {
        WaitUntil 'the new text in the temporary file' { Holds 'limit.new' $mine }
        WaitUntil 'the document as R: saved it' { Holds $l.doc $theirs }
        Same 'the document on S:' ([IO.File]::ReadAllText("$S\$($l.doc)")) $theirs
      }
      if ($l.refused) { Say "      KNOWN LIMIT $($l.name): $how; on the server: $(@(Get-ChildItem $at -File | ForEach-Object Name) -join ', ')" }
      if ($l.refused -and $how -eq 'saved') { Say '      it went through: no limit any more' }
    }
  }
  # Two people, $Rounds documents each way. A program gets no second try here:
  # one refused rename is a failed save.
  foreach ($o in @{ name = 'Word'; ext = 'docx'; fresh = '~WRD{0:0000}.tmp'; aside = '~WRL{0:0000}.tmp' },
    @{ name = 'Excel'; ext = 'xlsx'; fresh = 'FB12{0:0000}'; aside = '70A5{0:0000}.tmp' },
    @{ name = 'PowerPoint'; ext = 'pptx'; fresh = 'ppt{0:0000}.tmp'; aside = 'pptx{0:0000}.tmp' }) {
    Check "two people save the same document, $($o.name), $Rounds times: both saves are there every time" {
      $bad = [Collections.Generic.List[string]]::new(); $refused = 0
      foreach ($n in 1..$Rounds) {
        $doc = "round$n.$($o.ext)"; $theirs = "theirs in round $n " * 500; $mine = "mine in round $n " * 500
        try {
          Shared $doc ("round $n as it was " * 500)
          try {
            Replace $R $doc $theirs ($o.fresh -f $n) ($o.aside -f $n)
            WaitUntil 'the save on R:' { Holds $doc $theirs }
            Replace $S $doc $mine ($o.fresh -f ($n + 5000)) ($o.aside -f ($n + 5000))
          } catch [IO.IOException], [UnauthorizedAccessException] { $refused++; throw }
          WaitUntil 'the save on S:' { Holds $doc $mine }
          WaitUntil 'the other save beside it' { (Copies $doc).Count -eq 1 -and (Holds (Copies $doc)[0].Name $theirs) }
        } catch { $bad.Add("round ${n}: $($_.Exception.Message)") }
      }
      Say "      $($o.name): $Rounds rounds, $refused refused, $($bad.Count) bad"
      if ($bad) { throw ($bad -join '; ') }
      Same 'temporary names left' (@(Get-ChildItem $at -File | Where-Object { $_.Name -notlike 'round*' } | ForEach-Object Name) -join ', ') ''
    }
  }
  Check 'thirty quick saves by one person make no copy' {
    Shared 'quick.docx' $first
    foreach ($n in 1..30) { Replace $S 'quick.docx' ("save $n " * 500) }
    WaitUntil 'the last save' { Holds 'quick.docx' ('save 30 ' * 500) }
    Start-Sleep -Seconds 1
    Same 'copies' (Copies 'quick.docx').Count 0
    Same 'temporary names left' ((Temporaries) -join ', ') ''
  }
  Check 'twenty saves on both drives at the same time: both are there every time' {
    Shared 'same.docx' $first
    $folder = Split-Path $at -Leaf
    foreach ($n in 1..20) {
      $failed = @('R', 'S' | ForEach-Object -ThrottleLimit 2 -Parallel {
        $n = $using:n; $who = $_; $old = @(); $at = "${who}:\$($using:folder)\"; $end = (Get-Date).AddSeconds(30)
        # While the other drive saves, the document has no name for a moment:
        # the program tries again.
        [IO.File]::WriteAllText("${at}same-$who.new", "$who in round $n " * 500)
        while ($true) {
          $aside = "${at}same-$who$($old.Count).tmp"
          try {
            [IO.File]::Move("${at}same.docx", $aside)
            try { [IO.File]::Move("${at}same-$who.new", "${at}same.docx") } catch {
              $why = $_
              try { [IO.File]::Move($aside, "${at}same.docx") } catch { $old += $aside }
              throw $why
            }
            foreach ($name in $old + $aside) { [IO.File]::Delete($name) }
            break
          } catch {
            if ((Get-Date) -gt $end) { "$_"; break }
            Start-Sleep -Milliseconds 20
          }
        }
      })
      if ($failed) { throw "round ${n}: $($failed -join '; ')" }
      $texts = @(Get-ChildItem $at -File -Filter 'same*.docx' | ForEach-Object { [IO.File]::ReadAllText($_.FullName) })
      foreach ($d in 'R', 'S') { if ($texts -cnotcontains ("$d in round $n " * 500)) { throw "round ${n}: what ${d}: saved is gone" } }
    }
    Same 'temporary names left' ((Temporaries) -join ', ') ''
  }
  Check 'a document is remembered after a program has read 4200 other files' {
    # They are put on the server's disk. Copying them through a mount took more
    # than ten minutes for 2600: every new file asks for its folder's listing
    # again, which grows with it, and as .txt each had a thumbnail drawn. How
    # they got there is not what is checked.
    foreach ($d in 1..42) {
      $dir = (New-Item -ItemType Directory -Force (Join-Path $at "many\$d")).FullName
      foreach ($n in 1..100) { [IO.File]::WriteAllText((Join-Path $dir "$n.dat"), "file $d $n") }
    }
    WaitUntil 'all of them on S:' { @(Get-ChildItem "$S\many" -Recurse -File -ErrorAction SilentlyContinue).Count -eq 4200 } 180
    Shared 'long.docx' $first
    $t = [Diagnostics.Stopwatch]::StartNew()
    robocopy "$S\many" (Join-Path $base 'read') /E /MT:16 /NFL /NDL /NJH /NJS /NP | Out-Null
    Same 'files read' @(Get-ChildItem (Join-Path $base 'read') -Recurse -File).Count 4200
    Say "      4200 files read in $([int]$t.Elapsed.TotalSeconds) s"
    Replace $R 'long.docx' $theirs
    WaitUntil 'the save on R:' { Holds 'long.docx' $theirs }
    Replace $S 'long.docx' $mine
    WaitUntil 'the other save beside it' { (Copies 'long.docx').Count -eq 1 }
    Same 'the copy' (OnServer (Copies 'long.docx')[0].Name) $theirs
  }
  # A document of 9 MB over 64 KB a second: more than the two minutes in which
  # the steps of one save have to follow each other.
  foreach ($order in 'closed before the document is renamed', 'closed after it') {
    Check "an upload of more than two minutes, the new file $order" {
      $doc = if ($order -like '*before*') { 'slow1.docx' } else { 'slow2.docx' }
      Shared $doc $first $theirs
      $big = 'a large save ' * 726000
      $t = [Diagnostics.Stopwatch]::StartNew()
      [Link]::BytesPerSecond = 65536
      try {
        $h = [IO.File]::Open("$S\slow.new", 'Create', 'ReadWrite', 'ReadWrite, Delete')
        $b = [Text.Encoding]::ASCII.GetBytes($big); $h.Write($b, 0, $b.Length)
        if ($order -like '*before*') { $h.Dispose() }
        [IO.File]::Move("$S\$doc", "$S\slow.tmp")
        $h.Dispose()
        [IO.File]::Move("$S\slow.new", "$S\$doc")
        [IO.File]::Delete("$S\slow.tmp")
      } finally { [Link]::BytesPerSecond = 0 }
      $script:lines.Add("      $([int]$t.Elapsed.TotalSeconds) s"); Write-Host $script:lines[-1]
      if ($t.Elapsed.TotalSeconds -lt 125) { throw 'the upload was too fast to show anything' }
      WaitUntil 'the save on S:' { Holds $doc $big }
      Same 'copies' (Copies $doc).Count 1
      Same 'the copy' (OnServer (Copies $doc)[0].Name) $theirs
      $binned = @(Get-ChildItem (Join-Path $store '.filex-trash') -Recurse -File -ErrorAction SilentlyContinue | Where-Object Name -like '*slow.tmp')
      # The server leaves the time of the upload out: it is the same document.
      Same 'the document has its history, and nothing is in the trash' $binned.Count 0
      Remove-Item (Join-Path $store '.filex-trash') -Recurse -Force -ErrorAction SilentlyContinue
    }
  }
  Check 'a file of 150 MB reads whole, and again from the cache' {
    $big = Join-Path $base 'big.bin'
    $bytes = [byte[]]::new(150MB); [Random]::new(7).NextBytes($bytes); [IO.File]::WriteAllBytes($big, $bytes)
    Copy-Item $big "$R\big.bin"
    $want = (Get-FileHash $big).Hash
    WaitUntil 'the file on the server' { Test-Path (Join-Path $at 'big.bin') } 60
    WaitUntil 'all of it' { (Get-Item (Join-Path $at 'big.bin')).Length -ge 150MB }
    Same 'its size there' (Get-Item (Join-Path $at 'big.bin')).Length 150MB
    foreach ($n in 'cold', 'warm') {
      $t = Measure-Command { $got = (Get-FileHash "$S\big.bin").Hash }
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
if ($script:leftOut) { Say "      $($script:leftOut) checks left out: only those with '$Only' in the name were asked for" }
$summary = @("### filex mount, $([Runtime.InteropServices.RuntimeInformation]::OSArchitecture): $passed PASS, $script:failed FAIL", '', '```') + $script:lines + '```'
$summary | Out-File (Join-Path $Out 'summary.md') -Encoding utf8
if ($env:GITHUB_STEP_SUMMARY) { $summary | Out-File -FilePath $env:GITHUB_STEP_SUMMARY -Append -Encoding utf8 }
if ($script:failed -or -not $passed) { exit 1 }
exit 0
