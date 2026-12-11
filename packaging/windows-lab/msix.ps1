# Files On-Demand and the MSIX package (filex Roadmap #433, layer 4): does
# uninstalling the package take its folders out of File Explorer?
#
# The Store build declares the cloud files extension (desktop/build/
# appx-extensions.xml, windows.cloudFiles) so that Windows removes the sync
# roots the package registered when it is uninstalled; the NSIS build does it
# from its uninstaller instead. This builds two small packages around the
# same filex.exe, one with the extension (A) and one without (B), signs them
# with a certificate made for this job, sideloads them (Add-AppxPackage),
# registers a folder through each package's alias (so the registration is
# made with the package's identity), uninstalls them and looks at what is
# left. Nothing here is the Store package itself: that one is built by the
# release and flighted in Partner Center.
param(
  [Parameter(Mandatory)] [string]$Filex,
  [string]$Base = (Join-Path $env:GITHUB_WORKSPACE 'msix'),
  [string]$Out = (Join-Path $env:GITHUB_WORKSPACE 'out')
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 3
foreach ($d in $Base, $Out) { New-Item -ItemType Directory -Force -Path $d | Out-Null }
$results = [System.Collections.Generic.List[object]]::new()
$resultsFile = Join-Path $Out 'msix.json'
$sid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'x64' }

function Check([string]$Name, [scriptblock]$Body, [switch]$Info) {
  Write-Host "....  $Name"
  try {
    $detail = (& $Body) -join ' '
    $results.Add([pscustomobject]@{ name = $Name; ok = $true; required = -not $Info; detail = "$detail" })
    Write-Host "PASS  $Name  $detail"
  } catch {
    $results.Add([pscustomobject]@{ name = $Name; ok = $false; required = -not $Info; detail = $_.Exception.Message })
    Write-Host "$(if ($Info) { 'INFO' } else { 'FAIL' })  $Name  $($_.Exception.Message)"
  }
  $results | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath $resultsFile
}
function Assert([bool]$Cond, [string]$Msg) { if (-not $Cond) { throw $Msg } }
function WaitUntil([scriptblock]$Cond, [int]$Seconds = 10) {
  $end = (Get-Date).AddSeconds($Seconds)
  while ((Get-Date) -lt $end) { if (& $Cond) { return $true }; Start-Sleep -Milliseconds 500 }
  return [bool](& $Cond)
}
function Run([string]$File, [object[]]$ArgList, [int]$Seconds = 120) {
  $psi = [System.Diagnostics.ProcessStartInfo]::new($File)
  foreach ($a in $ArgList) { $psi.ArgumentList.Add([string]$a) }
  $psi.UseShellExecute = $false
  $psi.RedirectStandardOutput = $true
  $psi.RedirectStandardError = $true
  $p = [System.Diagnostics.Process]::Start($psi)
  $so = $p.StandardOutput.ReadToEndAsync()
  $se = $p.StandardError.ReadToEndAsync()
  if (-not $p.WaitForExit($Seconds * 1000)) { try { $p.Kill($true) } catch { }; throw "$(Split-Path -Leaf $File) did not finish within $Seconds s" }
  $p.WaitForExit()
  if ($p.ExitCode -ne 0) { throw "$(Split-Path -Leaf $File) $($ArgList -join ' ') exited $($p.ExitCode): $("$($se.Result)".Trim())" }
  $so.Result
}
function SdkTool([string]$Name) {
  $kits = 'C:\Program Files (x86)\Windows Kits\10\bin'
  $found = Get-ChildItem -LiteralPath $kits -Directory -ErrorAction SilentlyContinue | Where-Object Name -like '10.*' | Sort-Object { [version]$_.Name } -Descending |
    ForEach-Object { foreach ($a in $arch, 'x64', 'x86') { Join-Path $_.FullName "$a\$Name" } } | Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
  if (-not $found) { throw "$Name not found under $kits" }
  $found
}
function Png([string]$Path, [int]$Size) {
  Add-Type -AssemblyName System.Drawing
  $bmp = [System.Drawing.Bitmap]::new($Size, $Size)
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.Clear([System.Drawing.Color]::FromArgb(255, 40, 90, 160))
  $g.Dispose()
  $bmp.Save($Path, [System.Drawing.Imaging.ImageFormat]::Png)
  $bmp.Dispose()
}
function Manifest([string]$Name, [string]$Alias, [bool]$CloudFiles) {
  $cf = if ($CloudFiles) {
    '<desktop3:Extension Category="windows.cloudFiles"><desktop3:CloudFiles IconResource="Assets\Square44x44Logo.png" /></desktop3:Extension>'
  } else { '' }
  @"
<?xml version="1.0" encoding="utf-8"?>
<Package xmlns="http://schemas.microsoft.com/appx/manifest/foundation/windows10"
  xmlns:uap="http://schemas.microsoft.com/appx/manifest/uap/windows10"
  xmlns:uap3="http://schemas.microsoft.com/appx/manifest/uap/windows10/3"
  xmlns:desktop="http://schemas.microsoft.com/appx/manifest/desktop/windows10"
  xmlns:desktop3="http://schemas.microsoft.com/appx/manifest/desktop/windows10/3"
  xmlns:rescap="http://schemas.microsoft.com/appx/manifest/foundation/windows10/restrictedcapabilities"
  IgnorableNamespaces="uap uap3 desktop desktop3 rescap">
  <Identity Name="$Name" Publisher="CN=filex-lab-test" Version="1.0.0.0" ProcessorArchitecture="$arch" />
  <Properties>
    <DisplayName>$Name</DisplayName>
    <PublisherDisplayName>filex lab</PublisherDisplayName>
    <Logo>Assets\StoreLogo.png</Logo>
  </Properties>
  <Dependencies>
    <TargetDeviceFamily Name="Windows.Desktop" MinVersion="10.0.19041.0" MaxVersionTested="10.0.26100.0" />
  </Dependencies>
  <Resources><Resource Language="en-us" /></Resources>
  <Capabilities><rescap:Capability Name="runFullTrust" /></Capabilities>
  <Applications>
    <Application Id="filex" Executable="filex.exe" EntryPoint="Windows.FullTrustApplication">
      <uap:VisualElements DisplayName="$Name" Description="filex lab" BackgroundColor="transparent"
        Square150x150Logo="Assets\Square150x150Logo.png" Square44x44Logo="Assets\Square44x44Logo.png" AppListEntry="none" />
      <Extensions>
        <uap3:Extension Category="windows.appExecutionAlias" Executable="filex.exe" EntryPoint="Windows.FullTrustApplication">
          <uap3:AppExecutionAlias><desktop:ExecutionAlias Alias="$Alias" /></uap3:AppExecutionAlias>
        </uap3:Extension>
        $cf
      </Extensions>
    </Application>
  </Applications>
</Package>
"@
}

# ---- tools and a signing certificate made for this job --------------------------
$pfxPw = [guid]::NewGuid().ToString('N')
Check 'SDK tools and a test signing certificate' {
  $script:makeappx = SdkTool 'makeappx.exe'
  $script:signtool = SdkTool 'signtool.exe'
  $cert = New-SelfSignedCertificate -Type Custom -Subject 'CN=filex-lab-test' -KeyUsage DigitalSignature -FriendlyName 'filex lab test' `
    -CertStoreLocation 'Cert:\CurrentUser\My' -TextExtension @('2.5.29.37={text}1.3.6.1.5.5.7.3.3', '2.5.29.19={text}')
  $script:pfx = Join-Path $Base 'lab.pfx'
  $cer = Join-Path $Base 'lab.cer'
  [void](Export-PfxCertificate -Cert $cert -FilePath $script:pfx -Password (ConvertTo-SecureString $pfxPw -AsPlainText -Force))
  [void](Export-Certificate -Cert $cert -FilePath $cer)
  [void](Import-Certificate -FilePath $cer -CertStoreLocation 'Cert:\LocalMachine\TrustedPeople')
  "$script:makeappx; $script:signtool"
}

$pkgs = @(
  @{ key = 'A'; name = 'FilexLab.OnDemandWithExtension'; alias = 'filexlaba.exe'; cf = $true },
  @{ key = 'B'; name = 'FilexLab.OnDemandWithout'; alias = 'filexlabb.exe'; cf = $false }
)
foreach ($k in $pkgs) {
  $key = $k.key
  Check "package $key ($(if ($k.cf) { 'with' } else { 'without' }) windows.cloudFiles) builds, signs and installs" {
    $layout = Join-Path $Base "layout-$key"
    New-Item -ItemType Directory -Force -Path (Join-Path $layout 'Assets') | Out-Null
    Copy-Item -LiteralPath $Filex -Destination (Join-Path $layout 'filex.exe')
    Png (Join-Path $layout 'Assets\StoreLogo.png') 50
    Png (Join-Path $layout 'Assets\Square44x44Logo.png') 44
    Png (Join-Path $layout 'Assets\Square150x150Logo.png') 150
    Manifest $k.name $k.alias $k.cf | Set-Content -LiteralPath (Join-Path $layout 'AppxManifest.xml') -Encoding utf8
    $msix = Join-Path $Base "$key.msix"
    [void](Run $script:makeappx @('pack', '/d', $layout, '/p', $msix, '/o'))
    [void](Run $script:signtool @('sign', '/fd', 'SHA256', '/f', $script:pfx, '/p', $pfxPw, $msix))
    Add-AppxPackage -Path $msix
    $p = Get-AppxPackage -Name $k.name
    Assert ([bool]$p) 'not installed'
    $k.family = $p.PackageFamilyName
    $k.full = $p.PackageFullName
    $p.PackageFullName
  }
  # B is the control: without the extension, Windows may refuse the
  # registration ("Element not found", arm64, lab run 48270171961).
  Check "package $key registers a folder from inside the package" -Info:(-not $k.cf) {
    $alias = Join-Path $env:LOCALAPPDATA "Microsoft\WindowsApps\$($k.alias)"
    Assert (WaitUntil { Test-Path -LiteralPath $alias } 30) "no alias $alias"
    $local = Join-Path $Base "od-$key"
    $env:FILEX_ONDEMAND = '1'
    $env:FILEX_SYNC_DIR = Join-Path $Base "sync-$key"
    $env:FILEX_URL = 'http://127.0.0.1:9'
    [void](Run $alias @('sync', 'add', '--on-demand', $local, 'files://'))
    $k.id = @(Run $alias @('sync', 'on-demand', 'status', '--json') | Out-String | ConvertFrom-Json)[0].root_id
    Assert ([bool]$k.id) 'no root id in sync on-demand status' 
    $reg = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\SyncRootManager\$($k.id)"
    Assert (Test-Path $reg) "no $reg"
    $v = Get-ItemProperty $reg
    $names = ($v.PSObject.Properties | Where-Object { $_.Name -notlike 'PS*' } | ForEach-Object { "$($_.Name)=$($_.Value)" }) -join '; '
    "registered: $names"
  }
}
foreach ($k in $pkgs) {
  $key = $k.key
  Check "uninstalling package $key ($(if ($k.cf) { 'with' } else { 'without' }) windows.cloudFiles): what is left" -Info:(-not $k.cf) {
    Remove-AppxPackage -Package $k.full
    if (-not $k.ContainsKey('id') -or -not $k['id']) { return 'removed; it had registered nothing' }
    $reg = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\SyncRootManager\$($k.id)"
    $gone = WaitUntil { -not (Test-Path $reg) } 30
    $folder = Join-Path $Base "od-$key"
    $left = if (Test-Path -LiteralPath $folder) { @(Get-ChildItem -LiteralPath $folder -Force).Count } else { 'no folder' }
    if ($k.cf) { Assert $gone 'the registration is still there 30 s after the uninstall' }
    "registration gone=$gone; folder entries=$left"
  }
}
Check 'clean up: the test certificate' -Info {
  Get-ChildItem 'Cert:\LocalMachine\TrustedPeople', 'Cert:\CurrentUser\My' | Where-Object Subject -eq 'CN=filex-lab-test' | Remove-Item
  'removed'
}

$failed = @($results | Where-Object { $_.required -and -not $_.ok })
if ($env:GITHUB_STEP_SUMMARY) {
  $md = @("### MSIX sideload and uninstall, $env:PROCESSOR_ARCHITECTURE", '', '| check | result | detail |', '|---|---|---|')
  foreach ($r in $results) {
    $res = if ($r.ok) { 'pass' } elseif ($r.required) { '**FAIL**' } else { 'info' }
    $md += "| $($r.name) | $res | $(($r.detail -replace '\|', '/') -replace '\r?\n', ' ') |"
  }
  $md -join "`n" | Add-Content -LiteralPath $env:GITHUB_STEP_SUMMARY
}
Write-Host "$($results.Count) checks, $($failed.Count) required failed"
if ($failed.Count -gt 0) { exit 1 }
