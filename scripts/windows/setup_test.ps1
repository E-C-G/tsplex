<#
.SYNOPSIS
Installs tsplex with its installer, upgrades it, and removes it.

.DESCRIPTION
For CI: it needs an elevated session on a computer without tsplex.

.PARAMETER Setup
The installer to test.
#>
[CmdletBinding()]
param([Parameter(Mandatory)][string]$Setup)

$ErrorActionPreference = 'Stop'
$Setup = (Resolve-Path $Setup).Path
if (Get-Service tsplexd -ErrorAction SilentlyContinue) { throw 'tsplex is installed on this computer' }
$installDir = "$env:ProgramFiles\tsplex"
$cli = "$installDir\tsplex.exe"
$app = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\tsplex'

function Assert([string]$What, [bool]$Condition) {
    if (-not $Condition) { throw "failed: $What" }
    Write-Host "ok: $What"
}

function Invoke-Setup {
    $time = Measure-Command { $script:process = Start-Process $Setup -ArgumentList '/S' -Wait -PassThru }
    if ($script:process.ExitCode -ne 0) { Get-Content "$installDir\install.log" -ErrorAction Continue }
    Assert "the installer succeeds, in $([int]$time.TotalSeconds) seconds" ($script:process.ExitCode -eq 0)
}

Invoke-Setup
Assert 'the service runs' ((Get-Service tsplexd).Status -eq 'Running')
Assert 'the service starts with Windows' ((Get-Service tsplexd).StartType -eq 'Automatic')
$status = & $cli status --json | ConvertFrom-Json
Assert 'the service answers' ($status.state -eq 'up')
Assert 'the CLI is in the PATH' (([Environment]::GetEnvironmentVariable('Path', 'Machine') -split ';') -contains $installDir)
$entry = Get-ItemProperty $app
$expected = (Get-Item $Setup).VersionInfo.ProductVersion.Trim().TrimStart('v')
Assert "Windows lists tsplex $($entry.DisplayVersion)" ($entry.DisplayName -eq 'tsplex' -and $entry.DisplayVersion -eq $expected)

# Keep a network across an upgrade. It is disabled, so it contacts nobody.
& $cli profiles add kept --disabled
Invoke-Setup
$names = @((& $cli profiles list --json | ConvertFrom-Json).profiles | ForEach-Object { $_.name })
Assert 'the network is kept by an upgrade' ($names -contains 'kept')

# As from Windows Settings, without PowerShell 7's own module path.
$modulePath = $env:PSModulePath
$env:PSModulePath = $null
& cmd.exe /c $entry.QuietUninstallString
$env:PSModulePath = $modulePath
Assert 'the uninstaller succeeds' ($LASTEXITCODE -eq 0)
Assert 'the service is gone' (-not (Get-Service tsplexd -ErrorAction SilentlyContinue))
Assert 'the files are gone' (-not (Test-Path $installDir))
Assert 'Windows no longer lists tsplex' (-not (Test-Path $app))
Assert 'no firewall rule is left' (-not (Get-NetFirewallRule -DisplayName 'tsplex*' -ErrorAction SilentlyContinue))
Assert 'the networks are kept' (Test-Path "$env:ProgramData\tsplex\state.json")
Write-Host 'PASS'
