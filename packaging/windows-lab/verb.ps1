# Invokes one shell verb on one file the way Explorer's context menu does
# (Shell.Application, the verbs Explorer shows) and prints what it saw as one
# JSON line. spike.ps1 runs it in its own process with a time limit: a verb
# that hangs does not hang the checks.
param(
  [Parameter(Mandatory)] [string]$Path,
  [Parameter(Mandatory)] [string]$Verb,
  # The verb's handler may finish its work after DoIt returns, in this
  # process: it is given this long before the process ends.
  [int]$SettleSeconds = 5
)
$ErrorActionPreference = 'Stop'
$shell = New-Object -ComObject Shell.Application
$item = $shell.NameSpace((Split-Path -Parent $Path)).ParseName((Split-Path -Leaf $Path))
if (-not $item) { throw "the shell does not see $Path" }
$verbs = @($item.Verbs())
$names = @($verbs | ForEach-Object { $_.Name -replace '&', '' } | Where-Object { $_ })
$match = @($verbs | Where-Object { ($_.Name -replace '&', '') -eq $Verb })
$t = [System.Diagnostics.Stopwatch]::StartNew()
$invoked = $false
if ($match.Count) { $match[0].DoIt(); $invoked = $true }
$ms = $t.ElapsedMilliseconds
Start-Sleep -Seconds $SettleSeconds
[pscustomobject]@{ verbs = $names; invoked = $invoked; doit_ms = $ms } | ConvertTo-Json -Compress
