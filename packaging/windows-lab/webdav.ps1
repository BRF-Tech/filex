# Windows' own WebDAV client against a real `filex serve` on this computer.
#
#   ./webdav.ps1 -Bin <dir with filex.exe and davlog.exe> -Out <dir> [-Server <its name in the summary>]
#
# It maps a drive with `net use` (the WebClient service), does to it what
# programs do - with the same Win32 calls - and prints, for each step, the
# WebDAV requests Windows made (davlog: method, answer, If, Lock-Token) and
# the locks the server still holds afterwards (GET /api/files/locks; releases up
# to 0.74.3 have no such address and kept them in dav-locks.json).
#
# Every account and password is made up here and ends with the runner.
param(
  [Parameter(Mandatory)][string]$Bin,
  [Parameter(Mandatory)][string]$Out,
  [string]$Server = '',
  [string]$Drive = 'Z:'
)
$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force $Out | Out-Null
$base = Join-Path ([IO.Path]::GetTempPath()) ('webdav-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$data = Join-Path $base 'data'
$store = Join-Path $base 'store'
New-Item -ItemType Directory -Force $data, $store | Out-Null
$email = 'admin@example.com'
$pw = 'Wd' + [guid]::NewGuid().ToString('N') + '9z'
$log = Join-Path $Out 'requests.jsonl'
$results = [System.Collections.Generic.List[object]]::new()

# ---- Windows' WebDAV client ------------------------------------------------
"$([Runtime.InteropServices.RuntimeInformation]::OSDescription) $([Runtime.InteropServices.RuntimeInformation]::OSArchitecture), PowerShell $($PSVersionTable.PSVersion), filex $Server"
if (-not (Get-Service WebClient -ErrorAction SilentlyContinue)) {
  'no WebClient service here: installing the WebDAV Redirector feature'
  Install-WindowsFeature WebDAV-Redirector | Format-List | Out-String
}
$params = 'HKLM:\SYSTEM\CurrentControlSet\Services\WebClient\Parameters'
if (Test-Path $params) {
  # Basic sign-in over plain http to this same computer.
  Set-ItemProperty $params BasicAuthLevel 2 -Type DWord
}
try {
  Set-Service WebClient -StartupType Manual
  Restart-Service WebClient -Force
} catch {
  "::error::the WebClient service does not start on this runner, so nothing was measured: $($_.Exception.Message)"
  exit 1
}
Get-Service WebClient | Format-Table Name, Status, StartType | Out-String

# ---- the server and the logging proxy --------------------------------------
$srvEnv = @{
  FILEX_DATA_DIR = $data; FILEX_LISTEN = '127.0.0.1:18080'; FILEX_PUBLIC_URL = 'http://127.0.0.1:18081'
  FILEX_ADMIN_EMAIL = $email; FILEX_ADMIN_PASSWORD = $pw; FILEX_SECRET_KEY = [guid]::NewGuid().ToString('N') + [guid]::NewGuid().ToString('N')
}
foreach ($k in $srvEnv.Keys) { [Environment]::SetEnvironmentVariable($k, $srvEnv[$k]) }
$serve = Start-Process (Join-Path $Bin 'filex.exe') 'serve' -PassThru -NoNewWindow -RedirectStandardOutput "$Out\server.stdout" -RedirectStandardError "$Out\server.stderr"
foreach ($k in $srvEnv.Keys) { [Environment]::SetEnvironmentVariable($k, $null) }
$davlog = Start-Process (Join-Path $Bin 'davlog.exe') "-out `"$log`"" -PassThru -NoNewWindow -RedirectStandardOutput "$Out\davlog.stdout" -RedirectStandardError "$Out\davlog.stderr"

Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
// PowerShell does not tell names apart by case: a method must not be called what
// a constant is (WRITE, DELETE).
public static class W32 {
  public const uint READ = 0x80000000, WRITE = 0x40000000, DELETE = 0x00010000;
  public const uint CREATE_NEW = 1, CREATE_ALWAYS = 2, OPEN_EXISTING = 3, OPEN_ALWAYS = 4;
  public const uint DELETE_ON_CLOSE = 0x04000000, NORMAL = 0x80;
  [DllImport("kernel32", SetLastError = true, CharSet = CharSet.Unicode)]
  static extern IntPtr CreateFileW(string n, uint a, uint s, IntPtr sa, uint d, uint f, IntPtr t);
  [DllImport("kernel32", SetLastError = true)] static extern bool CloseHandle(IntPtr h);
  [DllImport("kernel32", SetLastError = true)] static extern bool FlushFileBuffers(IntPtr h);
  [DllImport("kernel32", SetLastError = true)] static extern bool WriteFile(IntPtr h, byte[] b, int n, out int w, IntPtr o);
  [DllImport("kernel32", SetLastError = true, CharSet = CharSet.Unicode)] static extern bool DeleteFileW(string n);
  [DllImport("kernel32", SetLastError = true, CharSet = CharSet.Unicode)] static extern bool MoveFileExW(string a, string b, uint f);
  [DllImport("kernel32", SetLastError = true, CharSet = CharSet.Unicode)]
  static extern bool ReplaceFileW(string a, string b, string c, uint f, IntPtr x, IntPtr y);
  [DllImport("user32", SetLastError = true, CharSet = CharSet.Unicode)] static extern IntPtr FindWindowW(string c, string t);
  [DllImport("user32", SetLastError = true)] static extern bool PostMessageW(IntPtr h, uint m, IntPtr w, IntPtr l);
  static void Check(bool ok, string what) {
    int e = Marshal.GetLastWin32Error();
    if (!ok) throw new Win32Exception(e, what + ": error " + e + ": " + new Win32Exception(e).Message);
  }
  public static IntPtr Open(string n, uint access, uint share, uint disp, uint flags) {
    IntPtr h = CreateFileW(n, access, share, IntPtr.Zero, disp, flags, IntPtr.Zero);
    Check(h != new IntPtr(-1), "CreateFile " + n);
    return h;
  }
  public static void Put(IntPtr h, string s) {
    byte[] b = Encoding.UTF8.GetBytes(s); int w;
    Check(WriteFile(h, b, b.Length, out w, IntPtr.Zero), "WriteFile");
  }
  public static void Flush(IntPtr h) { Check(FlushFileBuffers(h), "FlushFileBuffers"); }
  public static void Close(IntPtr h) { Check(CloseHandle(h), "CloseHandle"); }
  public static void Remove(string n) { Check(DeleteFileW(n), "DeleteFile " + n); }
  public static void Move(string a, string b, uint f) { Check(MoveFileExW(a, b, f), "MoveFileEx " + a + " -> " + b); }
  public static void Replace(string a, string b, string c) { Check(ReplaceFileW(a, b, c, 0, IntPtr.Zero, IntPtr.Zero), "ReplaceFile " + a); }
  // Presses a common dialog's default button (Save) once it is up.
  public static Thread PressSave(string title, int seconds) {
    var t = new Thread(() => {
      var end = DateTime.UtcNow.AddSeconds(seconds);
      while (DateTime.UtcNow < end) {
        IntPtr h = FindWindowW("#32770", title);
        if (h != IntPtr.Zero) { Thread.Sleep(1500); PostMessageW(h, 0x0111, new IntPtr(1), IntPtr.Zero); return; }
        Thread.Sleep(200);
      }
    });
    t.IsBackground = true; t.Start(); return t;
  }
}
'@

function Requests([int]$From) {
  if (-not (Test-Path $log)) { return @() }
  $fs = [IO.File]::Open($log, 'Open', 'Read', 'ReadWrite')
  try { $text = [IO.StreamReader]::new($fs).ReadToEnd() } finally { $fs.Dispose() }
  @($text -split "`n" | Where-Object { $_.StartsWith('{') } | Select-Object -Skip $From | ForEach-Object { $_ | ConvertFrom-Json })
}
# The locks the server holds in the drive, asked past the logging proxy. A
# question that fails is said in the answer: it must not end the run.
function Locks {
  try {
    $a = Invoke-RestMethod "http://127.0.0.1:18080/api/files/locks?path=$([uri]::EscapeDataString('docs://'))" -WebSession $s -TimeoutSec 30 -SkipHttpErrorCheck -StatusCodeVariable code
  } catch { return "(not known: $($_.Exception.GetBaseException().Message))" }
  if ($code -eq 404) { return LocksInFile }
  if ($code -ne 200) { return "(not known: $code $($a.error))" }
  $l = @(@($a.lock) + @($a.inside) | Where-Object { $_ })
  if (-not $l.Count) { return '(none)' }
  ($l | ForEach-Object { "$(if ($_.path) { $_.path } else { 'docs://' }) [$($_.client), since $(([datetime]$_.since).ToUniversalTime().ToString('HH:mm:ss')) UTC]" }) -join '; '
}
# The same from a release up to 0.74.3, whose locks are in a file.
function LocksInFile {
  $f = Join-Path $data 'dav\dav-locks.json'
  if (-not (Test-Path $f)) { return '(no lock file)' }
  $l = @(Get-Content -Raw $f | ConvertFrom-Json)
  if (-not $l.Count) { return '(none)' }
  ($l | ForEach-Object { "$($_.root) [$([math]::Round($_.duration_ns / 1e9)) s$(if ($_.zero_depth) { ', depth 0' } else { ', infinity' })]" }) -join '; '
}
# One thing a program does. Windows sends some requests after the call has
# returned (it closes a file lazily), so the requests are read 4 s later.
function Step([string]$Name, [scriptblock]$Body, [switch]$Info) {
  $from = @(Requests 0).Count
  $err = ''
  try { $detail = (& $Body | Out-String).Trim() } catch { $detail = ''; $err = $_.Exception.GetBaseException().Message }
  Start-Sleep -Seconds 4
  $rq = @(Requests $from)
  $ok = -not $err
  $word = if ($ok) { 'PASS' } elseif ($Info) { 'INFO' } else { 'FAIL' }
  "`n$word  $Name  $detail$err"
  $rq | Where-Object { $_.method -notin 'OPTIONS' } | ForEach-Object {
    $x = @("len=$($_.length)")
    if ($_.depth) { $x += "Depth=$($_.depth)" }
    if ($_.overwrite) { $x += "Overwrite=$($_.overwrite)" }
    if ($_.destination) { $x += "Destination=$($_.destination)" }
    if ($_.timeout) { $x += "Timeout=$($_.timeout)" }
    if ($_.if) { $x += "If=$($_.if)" }
    if ($_.lock_token) { $x += "Lock-Token=$($_.lock_token)" }
    if ($_.granted) { $x += "granted=$($_.granted)" }
    "    {0} {1,-9} {2} {3}  {4}" -f $_.at, $_.method, $_.status, $_.path, ($x -join ' ')
  }
  $left = Locks
  "    locks left: $left"
  $results.Add([pscustomobject]@{ name = $Name; result = $word; error = $err; requests = @($rq | ForEach-Object { "$($_.method) $($_.status)$(if ($_.if) { ' If' })" }); locks = $left })
}
function Reads([string]$Path, [string]$Want) {
  $got = [IO.File]::ReadAllText((Join-Path $store $Path))
  if ($got -ne $Want) { throw "on the server $Path holds '$got', want '$Want'" }
  "on the server: '$got'"
}
# The history filex keeps of a file in the drive's root: its versions, oldest
# first, with what each holds (the server's storage is a folder here).
function Versions([string]$Name) {
  $list = Invoke-RestMethod "http://127.0.0.1:18080/api/files/manager?action=index&path=$([uri]::EscapeDataString('docs://'))" -WebSession $s
  $node = $list.files | Where-Object { $_.basename -eq $Name }
  if (-not $node) { throw "$Name is not in the listing" }
  $h = Invoke-RestMethod "http://127.0.0.1:18080/api/files/versions?node_id=$($node.id)" -WebSession $s
  @($h.versions | Sort-Object version_n | ForEach-Object {
      # `<n>-<random>`, and `<n>` alone in releases up to 0.74.0.
      $n = $_.version_n
      $file = @(Get-ChildItem (Join-Path $store ".versions/$($node.id)") -File | Where-Object { $_.Name -eq "$n" -or $_.Name -like "$n-*" })
      if ($file.Count -ne 1) { throw "version $n of $Name has $($file.Count) contents on the server" }
      [pscustomobject]@{ n = $n; body = [IO.File]::ReadAllText($file[0].FullName) }
    })
}
function HistoryIs([string]$Name, [string[]]$Want) {
  $got = @(Versions $Name | ForEach-Object { $_.body })
  if (($got -join '|') -cne ($Want -join '|')) { throw "the history of $Name is '$($got -join '|')', want '$($Want -join '|')'" }
  "history: $($got.Count) version(s), $(@($got | Where-Object { $_ -eq '' }).Count) of them empty"
}
# Lists a folder over WebDAV again and again, as an open Explorer window or a
# sync client does, until the file $Stop exists. It answers how often it listed
# and what was wrong with an answer: not a 207, not whole XML, or one of the
# names that never went away missing from it.
$lister = {
  param($Url, $Auth, $Stop, $Names)
  $bad = [System.Collections.Generic.List[string]]::new(); $n = 0
  $http = [Net.Http.HttpClient]::new()
  $end = [DateTime]::UtcNow.AddMinutes(4)
  while (-not (Test-Path $Stop) -and [DateTime]::UtcNow -lt $end) {
    $rq = [Net.Http.HttpRequestMessage]::new([Net.Http.HttpMethod]::new('PROPFIND'), $Url)
    $rq.Headers.TryAddWithoutValidation('Authorization', $Auth) | Out-Null
    $rq.Headers.TryAddWithoutValidation('Depth', '1') | Out-Null
    $n++
    try {
      $a = $http.SendAsync($rq).GetAwaiter().GetResult()
      $text = $a.Content.ReadAsStringAsync().GetAwaiter().GetResult()
      if ([int]$a.StatusCode -ne 207) { $bad.Add("listing ${n}: $([int]$a.StatusCode) $($text.Substring(0, [math]::Min(80, $text.Length)))"); continue }
      $x = [xml]$text
      $have = [System.Collections.Generic.HashSet[string]]::new([string[]]@($x.GetElementsByTagName('href', 'DAV:') | ForEach-Object { [uri]::UnescapeDataString($_.InnerText).TrimEnd('/').Split('/')[-1] }))
      $gone = @($Names | Where-Object { -not $have.Contains($_) })
      if ($gone.Count) { $bad.Add("listing ${n}: $($gone.Count) file(s) missing, $($gone[0]) first") }
    } catch { $bad.Add("listing ${n}: $($_.Exception.GetBaseException().Message)") }
  }
  [pscustomobject]@{ listings = $n; bad = $bad.ToArray() }
}

$rw = [W32]::READ -bor [W32]::WRITE
$failed = 0
try {
  $up = $false
  foreach ($i in 1..60) {
    if ($serve.HasExited) { throw 'filex serve ended; see server.stderr' }
    try { $up = (Invoke-WebRequest 'http://127.0.0.1:18081/healthz' -TimeoutSec 5 -SkipHttpErrorCheck).StatusCode -eq 200 } catch { $up = $false }
    if ($up) { break }
    Start-Sleep 1
  }
  if (-not $up) { throw 'no /healthz 200 within 60 s' }
  $s = $null
  [void](Invoke-RestMethod 'http://127.0.0.1:18081/api/auth/login' -Method Post -ContentType 'application/json' -SessionVariable s -Body (@{ email = $email; password = $pw } | ConvertTo-Json))
  $st = Invoke-RestMethod 'http://127.0.0.1:18081/api/admin/storages' -Method Post -ContentType 'application/json' -WebSession $s -Body (@{
      name = 'docs'; driver = 'local'; mount_path = $store; enabled = $true; sync_mode = 'poll'; config = @{ path = $store } } | ConvertTo-Json)
  "storage: $(($st | ConvertTo-Json -Compress -Depth 3).Substring(0, 80))..."

  net use $Drive 'http://127.0.0.1:18081/dav/docs' $pw "/user:$email" /persistent:no
  if ($LASTEXITCODE) { throw "net use exited $LASTEXITCODE" }

  Step 'control: a local file copied onto the drive' {
    $src = Join-Path $base 'copied.txt'
    [IO.File]::WriteAllText($src, 'copied')
    Copy-Item $src "$Drive\copied.txt"
    Reads 'copied.txt' 'copied'
  }
  Step 'create, close, delete, create again, write (a save window that tries the name)' {
    $f = "$Drive\try-delete.txt"
    [W32]::Close([W32]::Open($f, $rw, 0, [W32]::CREATE_NEW, [W32]::NORMAL))
    [W32]::Remove($f)
    $h = [W32]::Open($f, $rw, 1, [W32]::CREATE_ALWAYS, [W32]::NORMAL)
    [W32]::Put($h, 'saved after the try')
    [W32]::Close($h)
    Reads 'try-delete.txt' 'saved after the try'
  }
  Step 'create delete-on-close, close, create again, write' {
    $f = "$Drive\try-doc.txt"
    [W32]::Close([W32]::Open($f, $rw -bor [W32]::DELETE, 0, [W32]::CREATE_NEW, [W32]::NORMAL -bor [W32]::DELETE_ON_CLOSE))
    $h = [W32]::Open($f, $rw, 1, [W32]::CREATE_ALWAYS, [W32]::NORMAL)
    [W32]::Put($h, 'saved after delete-on-close')
    [W32]::Close($h)
    Reads 'try-doc.txt' 'saved after delete-on-close'
  }
  Step 'the real save window (SaveFileDialog, Save pressed), then the file is written' {
    $f = "$Drive\from the window ğüş.txt"
    $r = pwsh -NoProfile -STA -File (Join-Path $PSScriptRoot 'savedialog.ps1') -Path $f
    $r
    if ("$r" -notmatch 'chosen') { throw "the save window did not answer: $r" }
    Reads 'from the window ğüş.txt' 'written by the program'
  }
  Step 'an existing file changed in place (Notepad, Ctrl+S)' {
    $h = [W32]::Open("$Drive\copied.txt", $rw, 1, [W32]::CREATE_ALWAYS, [W32]::NORMAL)
    [W32]::Put($h, 'changed')
    [W32]::Close($h)
    Reads 'copied.txt' 'changed'
  }
  Step "Office's save: new file, original renamed away, new one renamed to its name, the old one deleted" {
    $d = "$Drive\report.docx"; $n = "$Drive\~WRD0001.tmp"; $o = "$Drive\~WRL0002.tmp"
    [IO.File]::WriteAllText($d, 'version 1')
    foreach ($v in 2, 3) {
      $h = [W32]::Open($n, $rw, 0, [W32]::CREATE_NEW, [W32]::NORMAL)
      [W32]::Put($h, "version $v"); [W32]::Close($h)
      [W32]::Move($d, $o, 0)
      [W32]::Move($n, $d, 0)
      [W32]::Remove($o)
    }
    Reads 'report.docx' 'version 3'
  }
  Step 'a file renamed onto another one (MOVE, Overwrite), twice, then changed in place' {
    $d = "$Drive\over.txt"; $n = "$Drive\over.new"
    [IO.File]::WriteAllText($d, 'one')
    foreach ($v in 'two', 'three') { [IO.File]::WriteAllText($n, $v); [W32]::Move($n, $d, 1) }
    [IO.File]::WriteAllText($d, 'four')
    Reads 'over.txt' 'four'
  }
  # GitHub #201: the WebClient service empties a file and then writes it, and
  # each save left an empty version beside the real one.
  Step 'a new file saved 20 times: a version of every content, none of the empty state in between' {
    $f = "$Drive\saved.txt"
    foreach ($v in 1..20) { [IO.File]::WriteAllText($f, "save $v"); Start-Sleep -Milliseconds 500 }
    Start-Sleep 4
    "$(Reads 'saved.txt' 'save 20'); $(HistoryIs 'saved.txt' (1..19 | ForEach-Object { "save $_" }))"
  }
  Step 'a file emptied on purpose and written again later: the empty state is a version' {
    $f = "$Drive\emptied.txt"
    [IO.File]::WriteAllText($f, 'before'); Start-Sleep 2
    [IO.File]::WriteAllText($f, ''); Start-Sleep 14
    [IO.File]::WriteAllText($f, 'after'); Start-Sleep 4
    "$(Reads 'emptied.txt' 'after'); $(HistoryIs 'emptied.txt' 'before', '')"
  }
  Step 'Explorer copies a file onto the drive, over the one there, three times' {
    $dir = Join-Path $base 'explorer'; [void](New-Item -ItemType Directory $dir)
    $shell = New-Object -ComObject Shell.Application
    foreach ($v in 1..4) {
      [IO.File]::WriteAllText("$dir\copy.txt", "copy $v")
      # 0x614: no progress window, yes to all, no questions, no error window.
      $shell.NameSpace("$Drive\").CopyHere("$dir\copy.txt", 0x614)
      $on = Join-Path $store 'copy.txt'
      foreach ($i in 1..60) { if ((Test-Path $on) -and [IO.File]::ReadAllText($on) -eq "copy $v") { break }; Start-Sleep -Milliseconds 500 }
      Start-Sleep 2
    }
    "$(Reads 'copy.txt' 'copy 4'); $(HistoryIs 'copy.txt' 'copy 1', 'copy 2', 'copy 3')"
  }
  Step "Office's save, three times, with its lock file beside it: the document's history is whole" {
    $d = "$Drive\letter.docx"; $lk = "$Drive\~`$letter.docx"; $n = "$Drive\~WRD0003.tmp"; $o = "$Drive\~WRL0004.tmp"
    [IO.File]::WriteAllText($d, 'letter 1')
    $h = [W32]::Open($lk, $rw, 1, [W32]::CREATE_NEW, [W32]::NORMAL -bor 0x2)
    [W32]::Put($h, 'someone'); [W32]::Flush($h)
    foreach ($v in 2, 3, 4) {
      $w = [W32]::Open($n, $rw, 0, [W32]::CREATE_NEW, [W32]::NORMAL)
      [W32]::Put($w, "letter $v"); [W32]::Close($w)
      [W32]::Move($d, $o, 0); [W32]::Move($n, $d, 0); [W32]::Remove($o)
      Start-Sleep 1
    }
    [W32]::Close($h); [W32]::Remove($lk)
    Start-Sleep 4
    if (Test-Path -LiteralPath (Join-Path $store '~$letter.docx')) { throw 'the lock file is still on the server' }
    "$(Reads 'letter.docx' 'letter 4'); $(HistoryIs 'letter.docx' 'letter 1', 'letter 2', 'letter 3')"
  }
  # GitHub #201's side finding: a listing that met a file being deleted
  # answered 500 in the middle of a 207.
  Step 'Office lock files made and deleted while the folder is listed: every listing whole' {
    [void](New-Item -ItemType Directory "$Drive\busy")
    $names = 1..150 | ForEach-Object { 'paper {0:d3}.docx' -f $_ }
    foreach ($x in $names) { [IO.File]::WriteAllText((Join-Path $store "busy/$x"), 'x') }
    $stop = Join-Path $base 'stop'
    $auth = 'Basic ' + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes("${email}:$pw"))
    $jobs = 1..3 | ForEach-Object { Start-ThreadJob $lister -ArgumentList 'http://127.0.0.1:18080/dav/docs/busy/', $auth, $stop, $names }
    try {
      foreach ($i in 1..60) {
        $lk = "$Drive\busy\~`$paper {0:d3}.docx" -f $i
        $h = [W32]::Open($lk, $rw, 1, [W32]::CREATE_NEW, [W32]::NORMAL -bor 0x2)
        [W32]::Put($h, 'someone'); [W32]::Close($h); [W32]::Remove($lk)
      }
    } finally { [IO.File]::WriteAllText($stop, '') }
    $r = @($jobs | Wait-Job -Timeout 60 | Receive-Job)
    if ($r.Count -ne 3) { throw 'a lister did not end' }
    $all = ($r | Measure-Object listings -Sum).Sum
    $bad = @($r | ForEach-Object { $_.bad })
    if ($all -lt 30) { throw "only $all listings in all" }
    if ($bad.Count) { throw "$($bad.Count) of $all listings wrong: $(($bad | Select-Object -First 3) -join '; ')" }
    "$all listings, each a whole 207 with all $($names.Count) documents"
  }
  Step 'ReplaceFile with a backup name, twice' -Info {
    $d = "$Drive\rep.txt"; $n = "$Drive\rep.new"; $b = "$Drive\rep.bak"
    [IO.File]::WriteAllText($d, 'one')
    foreach ($v in 'two', 'three') {
      [IO.File]::WriteAllText($n, $v); [W32]::Replace($d, $n, $b); [W32]::Remove($b)
    }
    Reads 'rep.txt' 'three'
  }
  Step 'a file renamed while a program still has it open, written again, closed, a new file at the old name' -Info {
    $a = "$Drive\open-a.txt"; $b = "$Drive\open-b.txt"
    $h = [W32]::Open($a, $rw, 7, [W32]::CREATE_NEW, [W32]::NORMAL)
    [W32]::Put($h, 'first '); [W32]::Flush($h)
    [W32]::Move($a, $b, 0)
    [W32]::Put($h, 'second'); [W32]::Close($h)
    [IO.File]::WriteAllText($a, 'new at the old name')
    "$(Reads 'open-b.txt' 'first second'); $(Reads 'open-a.txt' 'new at the old name')"
  }
  Step 'a folder with a file made, removed, made again' {
    $d = "$Drive\folder ığ"
    foreach ($v in 'one', 'two') {
      [void](New-Item -ItemType Directory $d)
      [IO.File]::WriteAllText("$d\in it.txt", $v)
      if ($v -eq 'one') { [IO.Directory]::Delete($d, $true) }
    }
    Reads 'folder ığ/in it.txt' 'two'
  }
  Step 'Notepad itself: typed, Ctrl+S, a new name, Enter' -Info {
    $f = "$Drive\notepad.txt"
    $sh = New-Object -ComObject WScript.Shell
    $np = Start-Process notepad -PassThru
    Start-Sleep 6
    [void]$sh.AppActivate('Notepad')
    Start-Sleep 1
    $sh.SendKeys('typed in notepad'); Start-Sleep 1
    $sh.SendKeys('^s'); Start-Sleep 4
    $sh.SendKeys($f); Start-Sleep 1
    $sh.SendKeys('{ENTER}'); Start-Sleep 8
    Add-Type -AssemblyName System.Windows.Forms, System.Drawing
    $r = [Windows.Forms.Screen]::PrimaryScreen.Bounds
    $bmp = [Drawing.Bitmap]::new($r.Width, $r.Height)
    $g = [Drawing.Graphics]::FromImage($bmp)
    try { $g.CopyFromScreen(0, 0, 0, 0, $bmp.Size); $bmp.Save("$Out\notepad.png") } catch { "no screen picture: $($_.Exception.Message)" }
    Get-Process notepad -ErrorAction SilentlyContinue | Stop-Process -Force
    Reads 'notepad.txt' 'typed in notepad'
  }
} catch {
  "FAIL  $($_.Exception.Message)"
  $results.Add([pscustomobject]@{ name = 'the run'; result = 'FAIL'; error = $_.Exception.Message; requests = @(); locks = '' })
} finally {
  net use $Drive /delete /y 2>&1 | Out-Null
  foreach ($p in $davlog, $serve) { if ($p -and -not $p.HasExited) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue } }
}
$results | ConvertTo-Json -Depth 5 | Set-Content "$Out\results.json"
$sum = @("### $([Runtime.InteropServices.RuntimeInformation]::OSDescription) $([Runtime.InteropServices.RuntimeInformation]::OSArchitecture), filex $Server", '', '| | step | requests | locks left |', '|---|---|---|---|')
foreach ($r in $results) { $sum += "| $($r.result) | $($r.name)$(if ($r.error) { "<br>$($r.error)" }) | $(($r.requests | Where-Object { $_ -notmatch '^(OPTIONS|PROPFIND)' }) -join ', ') | $($r.locks) |" }
if ($env:GITHUB_STEP_SUMMARY) { $sum | Out-File $env:GITHUB_STEP_SUMMARY -Append -Encoding utf8 }
$failed = @($results | Where-Object { $_.result -eq 'FAIL' }).Count
"`n$(@($results | Where-Object { $_.result -eq 'PASS' }).Count) PASS, $failed FAIL"
if ($failed) { exit 1 }
exit 0
