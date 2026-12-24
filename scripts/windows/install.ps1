<#
.SYNOPSIS
Installs or upgrades tsplex on Windows.

.DESCRIPTION
Copies tsplexd, the tsplex CLI, the tray app and wintun.dll to
"Program Files\tsplex", registers the tsplexd Windows service, adds the CLI
to the system PATH, allows tsplexd through Windows Defender Firewall, and
starts the tray app for the current user.

Run it from the extracted release folder. It asks for elevation if needed.
Rerunning it upgrades an existing installation in place; state in
%ProgramData%\tsplex is kept.

tsplex can be installed next to tailmix, the project it starts from; without
-ImportTailmix the installer leaves tailmix alone.

.PARAMETER NoTray
Do not start the tray app or register it to run at login.

.PARAMETER ImportTailmix
Take over the networks of an installed tailmix, so they stay logged in. Both
programs would then hold the same node keys and must never run together, so
this stops tailmix and disables its service. tailmix's files are kept.
#>
[CmdletBinding()]
param(
    [switch]$NoTray,
    [switch]$ImportTailmix
)

$ErrorActionPreference = 'Stop'

$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    $arguments = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', "`"$PSCommandPath`"")
    if ($NoTray) { $arguments += '-NoTray' }
    if ($ImportTailmix) { $arguments += '-ImportTailmix' }
    $process = Start-Process -FilePath 'powershell.exe' -Verb RunAs -ArgumentList $arguments -Wait -PassThru
    exit $process.ExitCode
}

$source = $PSScriptRoot
$installDir = Join-Path $env:ProgramFiles 'tsplex'
$serviceName = 'tsplexd'
$files = @('tsplexd.exe', 'tsplex.exe', 'tsplex-tray.exe', 'wintun.dll')

foreach ($file in $files) {
    if (-not (Test-Path (Join-Path $source $file))) {
        throw "Missing $file next to install.ps1; run the script from the extracted release folder."
    }
}

$dataDir = Join-Path $env:ProgramData 'tsplex'
$tailmixDir = Join-Path $env:ProgramData 'tailmix'
$tailmixService = 'tailmixd'
if ($ImportTailmix -and -not (Test-Path (Join-Path $tailmixDir 'state.json'))) {
    throw "No tailmix networks found in $tailmixDir; run install.ps1 without -ImportTailmix."
}

# If anything fails after the service was stopped, start it again so a failed
# upgrade does not leave the tailnets disconnected. After a failed import,
# hand the networks back to tailmix instead: set tsplex's copy aside first, so
# the two never run with the same node keys.
$script:restartServiceOnFailure = $false
$script:restoreTailmixOnFailure = $false
$script:imported = $false
trap {
    Write-Host "Error: $_"
    if ($script:restoreTailmixOnFailure) {
        Write-Host 'Import failed; giving the networks back to tailmix.'
        Stop-Service -Name $serviceName -Force -ErrorAction SilentlyContinue
        Get-Process -Name 'tsplexd' -ErrorAction SilentlyContinue | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue
        if ($script:imported) {
            Move-Item -Force -Path (Join-Path $dataDir 'state.json') -Destination (Join-Path $dataDir 'state.json.failed-import')
        }
        Set-Service -Name $tailmixService -StartupType $script:tailmixStartType
        if ($script:tailmixWasRunning) { Start-Service -Name $tailmixService }
    }
    if ($script:restartServiceOnFailure) {
        Write-Host 'Install failed; starting the previous tsplexd again.'
        Start-Service -Name $serviceName -ErrorAction SilentlyContinue
    }
    try { Stop-Transcript | Out-Null } catch { }
    break
}

# A silent installation shows nothing, so keep a log.
New-Item -ItemType Directory -Force -Path $installDir | Out-Null
Start-Transcript -Path (Join-Path $installDir 'install.log') | Out-Null

Write-Host 'Stopping running tsplex components...'
$service = Get-Service -Name $serviceName -ErrorAction SilentlyContinue
if ($service -and $service.Status -ne 'Stopped') {
    Stop-Service -Name $serviceName -Force
    $service.WaitForStatus('Stopped', [TimeSpan]::FromSeconds(30))
    $script:restartServiceOnFailure = $true
}
Get-Process -Name 'tsplex-tray' -ErrorAction SilentlyContinue | Stop-Process -Force
# A stopped service or killed process can hold its executable open for a
# moment after it reports exit; wait so the copy below can replace it.
Get-Process -Name 'tsplex-tray', 'tsplexd' -ErrorAction SilentlyContinue | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue

Write-Host "Installing to $installDir..."
foreach ($file in $files + @('install.ps1', 'uninstall.ps1', 'README.md', 'LICENSE.txt', 'wintun-LICENSE.txt', 'THIRD-PARTY-LICENSES.md')) {
    $path = Join-Path $source $file
    if (-not (Test-Path $path)) { continue }
    for ($attempt = 1; ; $attempt++) {
        try {
            Copy-Item -Force -Path $path -Destination $installDir
            break
        } catch [System.IO.IOException] {
            if ($attempt -ge 10) { throw }
            Start-Sleep -Milliseconds 500
        }
    }
}

$daemon = Join-Path $installDir 'tsplexd.exe'
$binPath = "`"$daemon`""
if (Get-Service -Name $serviceName -ErrorAction SilentlyContinue) {
    & sc.exe config $serviceName binPath= $binPath start= auto | Out-Null
} else {
    New-Service -Name $serviceName -BinaryPathName $binPath -DisplayName 'tsplex' -StartupType Automatic | Out-Null
}
& sc.exe description $serviceName 'Connects this computer to multiple Tailscale tailnets at the same time.' | Out-Null
# Restart after crashes: 5s, 10s, then every 30s; reset the count after a day.
& sc.exe failure $serviceName reset= 86400 actions= restart/5000/restart/10000/restart/30000 | Out-Null
if ($LASTEXITCODE -ne 0) { throw "sc.exe failure returned $LASTEXITCODE" }

# Direct (peer-to-peer) WireGuard connections need inbound UDP to tsplexd.
# Without the rule tsplex still works, relayed through DERP.
$ruleName = 'tsplex (tsplexd)'
Get-NetFirewallRule -DisplayName $ruleName -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName $ruleName -Direction Inbound -Action Allow -Protocol UDP `
    -Program $daemon -Profile Any -Description 'Allows direct WireGuard connections to tsplex.' | Out-Null

$machinePath = [Environment]::GetEnvironmentVariable('Path', 'Machine')
if (-not (($machinePath -split ';') -contains $installDir)) {
    [Environment]::SetEnvironmentVariable('Path', ($machinePath.TrimEnd(';') + ';' + $installDir), 'Machine')
    Write-Host "Added $installDir to the system PATH (open a new terminal to use 'tsplex')."
}

# List tsplex in Windows' installed apps, which can then remove it.
$version = ((& (Join-Path $installDir 'tsplex.exe') version | Select-Object -First 1) -split ' ')[-1]
$powershell = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$uninstall = "`"$powershell`" -NoProfile -ExecutionPolicy Bypass -File `"$(Join-Path $installDir 'uninstall.ps1')`""
$app = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\tsplex'
New-Item -Force -Path $app | Out-Null
$size = (Get-ChildItem $installDir -File | Measure-Object -Property Length -Sum).Sum / 1KB
foreach ($property in @{
        DisplayName          = 'tsplex'
        DisplayVersion       = $version.TrimStart('v')
        Publisher            = 'tsplex contributors'
        URLInfoAbout         = 'https://github.com/E-C-G/tsplex'
        InstallLocation      = $installDir
        UninstallString      = "$uninstall -Ask"
        QuietUninstallString = $uninstall
    }.GetEnumerator()) {
    Set-ItemProperty -Path $app -Name $property.Key -Value $property.Value
}
foreach ($property in @{ NoModify = 1; NoRepair = 1; EstimatedSize = [int]$size }.GetEnumerator()) {
    Set-ItemProperty -Path $app -Name $property.Key -Value $property.Value -Type DWord
}

if ($ImportTailmix) {
    Write-Host 'Stopping tailmix and importing its networks...'
    $tailmix = Get-Service -Name $tailmixService -ErrorAction SilentlyContinue
    if ($tailmix) {
        $script:tailmixStartType = $tailmix.StartType
        $script:tailmixWasRunning = $tailmix.Status -eq 'Running'
        $script:restoreTailmixOnFailure = $true
        Set-Service -Name $tailmixService -StartupType Disabled
        Stop-Service -Name $tailmixService -Force
        (Get-Service -Name $tailmixService).WaitForStatus('Stopped', [TimeSpan]::FromSeconds(30))
        Get-Process -Name 'tailmixd' -ErrorAction SilentlyContinue | Wait-Process -Timeout 30
    }
    & $daemon -import-state $tailmixDir
    if ($LASTEXITCODE -ne 0) { throw "tsplexd could not import tailmix's networks (exit code $LASTEXITCODE)" }
    $script:imported = $true
    Get-Process -Name 'tailmix-tray' -ErrorAction SilentlyContinue | Stop-Process -Force
    Remove-ItemProperty -Path 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run' -Name 'tailmix-tray' -ErrorAction SilentlyContinue
}

Write-Host 'Starting the tsplexd service...'
Start-Service -Name $serviceName
(Get-Service -Name $serviceName).WaitForStatus('Running', [TimeSpan]::FromSeconds(30))
$script:restartServiceOnFailure = $false
$deadline = (Get-Date).AddSeconds(30)
while (-not ([IO.Directory]::GetFiles('\\.\pipe\') -contains '\\.\pipe\tsplex\tsplexd.sock')) {
    if ((Get-Date) -gt $deadline) {
        throw "tsplexd did not open its control pipe; see $env:ProgramData\tsplex\tsplexd.log"
    }
    Start-Sleep -Milliseconds 500
}
$script:restoreTailmixOnFailure = $false

if (-not $NoTray) {
    $tray = Join-Path $installDir 'tsplex-tray.exe'
    # A new Windows account may not have this key yet.
    $run = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
    if (-not (Test-Path $run)) { New-Item -Path $run | Out-Null }
    Set-ItemProperty -Path $run -Name 'tsplex-tray' -Value "`"$tray`""
    # Launch through Explorer so the tray runs unelevated, as the signed-in user.
    Start-Process -FilePath 'explorer.exe' -ArgumentList "`"$tray`""
}

Write-Host ''
Write-Host 'tsplex is installed and running.'
if ($ImportTailmix) {
    Write-Host 'The networks of tailmix are now in tsplex. tailmix is stopped and disabled, not removed.'
}
Write-Host 'Add a tailnet from the tray icon (Add tailnet...), or from a new terminal:'
Write-Host '    tsplex ts login'
Stop-Transcript | Out-Null
