<#
.SYNOPSIS
Removes tsplex from Windows.

.DESCRIPTION
Stops and deletes the tsplexd service, closes the tray app, and removes the
program files, PATH entry, firewall rule and run-at-login entry. Stopping the
service removes tsplex's network adapter, routes and DNS rules.

.PARAMETER Purge
Also delete %ProgramData%\tsplex, which holds every tailnet's node keys and
login state, and tsplex's registry key. Without it a reinstall keeps your
tailnets logged in.

.PARAMETER Ask
Ask in a window whether to purge, and allow canceling. Windows' installed apps
page uses it.
#>
[CmdletBinding()]
param(
    [switch]$Purge,
    [switch]$Ask
)

$ErrorActionPreference = 'Stop'

$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    $arguments = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', "`"$PSCommandPath`"")
    if ($Purge) { $arguments += '-Purge' }
    if ($Ask) { $arguments += '-Ask' }
    $process = Start-Process -FilePath 'powershell.exe' -Verb RunAs -ArgumentList $arguments -Wait -PassThru
    exit $process.ExitCode
}

if ($Ask) {
    Add-Type -AssemblyName System.Windows.Forms
    $answer = [Windows.Forms.MessageBox]::Show(
        "Also delete this computer's networks and keys?`n`nYes: remove everything. You will have to log in to each network again.`nNo: keep them for a later installation.",
        'Uninstall tsplex', 'YesNoCancel', 'Question', 'Button2')
    if ($answer -eq 'Cancel') { exit 0 }
    $Purge = $answer -eq 'Yes'
}

$installDir = Join-Path $env:ProgramFiles 'tsplex'
$serviceName = 'tsplexd'

Get-Process -Name 'tsplex-tray' -ErrorAction SilentlyContinue | Stop-Process -Force
Remove-ItemProperty -Path 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run' -Name 'tsplex-tray' -ErrorAction SilentlyContinue

$service = Get-Service -Name $serviceName -ErrorAction SilentlyContinue
if ($service) {
    if ($service.Status -ne 'Stopped') {
        Write-Host 'Stopping the tsplexd service...'
        Stop-Service -Name $serviceName -Force
        $service.WaitForStatus('Stopped', [TimeSpan]::FromSeconds(30))
    }
    & sc.exe delete $serviceName | Out-Null
}

# tsplexd removes its NRPT (DNS policy) rules when it stops cleanly. Remove
# any that a crash left behind; tsplex lists the rules it owns in its key.
$ownedRules = (Get-ItemProperty -Path 'HKLM:\SOFTWARE\tsplex' -Name 'NRPTRuleIDs' -ErrorAction SilentlyContinue).NRPTRuleIDs
foreach ($rule in @($ownedRules)) {
    if (-not $rule) { continue }
    foreach ($base in @(
            'HKLM:\SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig',
            'HKLM:\SOFTWARE\Policies\Microsoft\Windows NT\DNSClient\DnsPolicyConfig')) {
        Remove-Item -Recurse -Force -Path (Join-Path $base $rule) -ErrorAction SilentlyContinue
    }
}
Remove-ItemProperty -Path 'HKLM:\SOFTWARE\tsplex' -Name 'NRPTRuleIDs' -ErrorAction SilentlyContinue

Get-NetFirewallRule -DisplayName 'tsplex (tsplexd)' -ErrorAction SilentlyContinue | Remove-NetFirewallRule

$machinePath = [Environment]::GetEnvironmentVariable('Path', 'Machine')
$entries = $machinePath -split ';' | Where-Object { $_ -and $_ -ne $installDir }
[Environment]::SetEnvironmentVariable('Path', ($entries -join ';'), 'Machine')

Remove-Item -Recurse -Force -Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\tsplex' -ErrorAction SilentlyContinue

if (Test-Path $installDir) {
    # This script may itself live in the install directory; PowerShell has
    # already read it, so removing the folder is safe.
    Remove-Item -Recurse -Force -Path $installDir
}

if ($Purge) {
    Write-Host 'Removing tsplex state...'
    Remove-Item -Recurse -Force -Path (Join-Path $env:ProgramData 'tsplex') -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force -Path 'HKLM:\SOFTWARE\tsplex' -ErrorAction SilentlyContinue
}

Write-Host 'tsplex has been removed.'
if (-not $Purge) {
    Write-Host "Tailnet state was kept in $env:ProgramData\tsplex; rerun with -Purge to delete it."
}
