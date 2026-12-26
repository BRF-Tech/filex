# "Send to filex" on a real Windows: a filex desktop installer is installed
# for this user, the entry and "Send to" are looked at and used the way Explorer
# does it, the same installer runs over it and as the app's own silent update,
# and the uninstaller has to leave nothing of it behind.
#
#   ./sendto.ps1 -Installer <filex-desktop-x64.exe> -Out <folder>
#
# No server and no account: the app has to say it was handed the files (its
# log), once for the whole selection, and to ask for an account. The upload
# after that is the same code everywhere: desktop/scripts/send-e2e.mjs.
#
# Only for a throwaway machine (a GitHub runner): it installs and uninstalls
# filex for the signed-in user, and stops the filex.exe it installed.
param(
  [Parameter(Mandatory)] [string]$Installer,
  [Parameter(Mandatory)] [string]$Out
)
$ErrorActionPreference = 'Stop'
if (-not $env:GITHUB_ACTIONS) { throw 'this installs and uninstalls filex: only on a throwaway runner' }
New-Item -ItemType Directory -Force $Out | Out-Null
$failed = 0
function Check([string]$Name, [bool]$Ok, [string]$Detail = '') {
  if (-not $Ok) { $script:failed++ }
  $line = "$(if ($Ok) { 'PASS' } else { 'FAIL' })  $Name$(if ($Detail) { "  - $Detail" })"
  $line | Tee-Object -FilePath (Join-Path $Out 'sendto.txt') -Append | Write-Host
}
function Wait-For([scriptblock]$Test, [int]$Seconds = 60) {
  $until = (Get-Date).AddSeconds($Seconds)
  while ((Get-Date) -lt $until) { if (& $Test) { return $true }; Start-Sleep -Milliseconds 500 }
  return $false
}

$key = 'HKCU:\Software\Classes\AllFilesystemObjects\shell\filex.send'
$link = Join-Path ([Environment]::GetFolderPath('SendTo')) 'filex.lnk'
$log = Join-Path $env:APPDATA '@brftech\filex-desktop\logs\filex-desktop.log'
$env:FILEX_NO_UPDATE = '1'

Start-Process -FilePath $Installer -ArgumentList '/S', '/currentuser' -Wait
Check 'the installer writes the right-click entry' (Test-Path -LiteralPath $key)
$command = (Get-Item -LiteralPath "$key\command").GetValue('')
$exe = [regex]::Match($command, '^"([^"]+)"').Groups[1].Value
Check 'its command names the installed app' ((Test-Path -LiteralPath $exe) -and $command.EndsWith('--send "%1"')) $command
$label = (Get-Item -LiteralPath $key).GetValue('MUIVerb')
Check 'it has its words' ($label -eq 'Send to filex') $label
Check 'and "Send to" has filex' (Test-Path -LiteralPath $link)
$shortcutOf = { (New-Object -ComObject WScript.Shell).CreateShortcut($link) }
$shortcut = (New-Object -ComObject WScript.Shell).CreateShortcut($link)
Check 'which starts the same app with the switch' ($shortcut.TargetPath -eq $exe -and $shortcut.Arguments -eq '--send') "$($shortcut.TargetPath) $($shortcut.Arguments)"

$dir = Join-Path $env:RUNNER_TEMP 'send şğ'
New-Item -ItemType Directory -Force (Join-Path $dir 'folder\in') | Out-Null
1..12 | ForEach-Object { Set-Content -LiteralPath (Join-Path $dir "file $_.txt") -Value $_ }

function Handed { @(Select-String -LiteralPath $log -Pattern 'files handed over by the system' -ErrorAction SilentlyContinue).Count }
# How many files the app said it was handed, the last time it said so.
function Last-Items {
  $line = Select-String -LiteralPath $log -Pattern 'files handed over by the system' -ErrorAction SilentlyContinue | Select-Object -Last 1
  if ($line -and $line.Line -match '"items":\s*(\d+)') { [int]$Matches[1] } else { 0 }
}
function Stop-App {
  Get-Process | Where-Object { $_.Path -eq $exe } | Stop-Process -Force -ErrorAction SilentlyContinue
  Start-Sleep -Seconds 3
}

# The menu itself, on a file and on a folder: another process, with a limit.
foreach ($name in 'file 1.txt', 'folder') {
  $was = Handed
  $answer = & pwsh -NoProfile -File (Join-Path $PSScriptRoot 'verb.ps1') -Path (Join-Path $dir $name) -Verb 'Send to filex' | ConvertFrom-Json
  Check "Explorer shows the entry on '$name'" $answer.invoked ($answer.verbs -join ' | ')
  Check "and filex is handed '$name'" (Wait-For { (Handed) -gt $was })
}

# Several selected files: Explorer starts the command once for each, at once.
Stop-App
$was = Handed
2..12 | ForEach-Object { Start-Process -FilePath $exe -ArgumentList '--send', "`"$(Join-Path $dir "file $_.txt")`"" }
Check 'eleven files at once are handed over' (Wait-For { (Handed) -gt $was })
Check 'all of them, in one batch' (Wait-For { (Last-Items) -eq 11 } 30) "$(Last-Items) of 11"
$main = @(Get-CimInstance Win32_Process -Filter "Name='filex.exe'" | Where-Object { $_.ExecutablePath -eq $exe -and $_.CommandLine -notmatch '--type=' })
Check 'to one running app' ($main.Count -eq 1) "$($main.Count) running"

# "Send to" with several files: the selection dropped on the shortcut, as
# Explorer does it. Then more than its command line can hold.
$many = Join-Path $dir 'many'
New-Item -ItemType Directory -Force $many | Out-Null
$long = 'n' * 60
1..600 | ForEach-Object { Set-Content -LiteralPath (Join-Path $many "$long $_.txt") -Value $_ }
function Send-To([int]$Count) {
  $list = Join-Path $env:RUNNER_TEMP "send-$Count.txt"
  1..$Count | ForEach-Object { Join-Path $many "$long $_.txt" } | Set-Content -LiteralPath $list -Encoding utf8
  $p = Start-Process pwsh -PassThru -NoNewWindow -RedirectStandardOutput "$list.out" -RedirectStandardError "$list.err" -ArgumentList '-NoProfile', '-STA', '-File', "`"$(Join-Path $PSScriptRoot 'senddrop.ps1')`"", '-Link', "`"$link`"", '-List', "`"$list`""
  if (-not $p.WaitForExit(90000)) { $p.Kill(); return 'did not end in 90 s' }
  ((Get-Content -Raw "$list.out"), (Get-Content -Raw "$list.err") -join ' ').Trim()
}
foreach ($n in 40, 200) {
  Stop-App
  $was = Handed
  $said = Send-To $n
  Check "'Send to' hands over $n files" ((Wait-For { (Handed) -gt $was }) -and (Wait-For { (Last-Items) -eq $n } 20)) "$(Last-Items) of $n; $said"
}
# Not a check: what Windows does above the limit of a command line is its own,
# and is written down for DESKTOP.md.
Stop-App
$was = Handed
$said = Send-To 600
$came = Wait-For { (Handed) -gt $was } 30
"INFO  600 files over 'Send to': $(if ($came) { "$(Last-Items) handed over" } else { 'the app was not started' }); $said" | Tee-Object -FilePath (Join-Path $Out 'sendto.txt') -Append | Write-Host

# The same installer again, by hand and as the app's own silent update
# (electron-updater's arguments): both entries are still there, once.
foreach ($how in @(, @('/S', '/currentuser')) + @(, @('--updated', '/S', '/currentuser'))) {
  Stop-App
  Start-Process -FilePath $Installer -ArgumentList $how -Wait
  $again = Wait-For { (Test-Path -LiteralPath "$key\command") -and (Test-Path -LiteralPath $link) }
  Check "both are there after '$($how -join ' ')'" ($again -and (Get-Item -LiteralPath "$key\command").GetValue('') -eq $command -and (& $shortcutOf).Arguments -eq '--send')
}
if (Test-Path -LiteralPath $log) {
  Select-String -LiteralPath $log -Pattern '\[send\]' | ForEach-Object Line | Set-Content (Join-Path $Out 'log.txt')
}

Stop-App
$uninstaller = Get-ChildItem -LiteralPath (Split-Path -Parent $exe) -Filter 'Uninstall*.exe' | Select-Object -First 1
Start-Process -FilePath $uninstaller.FullName -ArgumentList '/S', '/currentuser' -Wait
Check 'the uninstaller takes the entry back' (Wait-For { -not (Test-Path -LiteralPath $key) })
Check 'and the one in "Send to"' (Wait-For { -not (Test-Path -LiteralPath $link) })
if ($failed) { throw "$failed checks failed" }
