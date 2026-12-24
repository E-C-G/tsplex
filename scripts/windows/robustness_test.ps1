<#
.SYNOPSIS
Checks a real tsplexd on Windows: a network's process is replaced alone, and
the adapter's settings come back after a network change.

.DESCRIPTION
For CI: it needs an elevated session on a computer without tsplex, and changes
the loopback adapter and the hosts file. It never contacts Tailscale.

.PARAMETER Dir
Folder with tsplexd.exe, tsplex.exe and wintun.dll.
#>
[CmdletBinding()]
param([Parameter(Mandatory)][string]$Dir)

$ErrorActionPreference = 'Stop'
$Dir = (Resolve-Path $Dir).Path
if (Get-Service tsplexd -ErrorAction SilentlyContinue) { throw 'tsplex is installed on this computer' }

$work = Join-Path ([IO.Path]::GetTempPath()) ('tsplex-test-' + [guid]::NewGuid())
New-Item -ItemType Directory $work | Out-Null
$log = Join-Path $work 'tsplexd.log'
$loopback = (Get-NetIPInterface -AddressFamily IPv4 | Where-Object { $_.InterfaceAlias -like 'Loopback*' } | Select-Object -First 1).ifIndex

function Wait-For([string]$What, [scriptblock]$Condition, [int]$Seconds = 30) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    while ((Get-Date) -lt $deadline) {
        $value = & $Condition
        if ($value) { Write-Host "ok: $What"; return $value }
        Start-Sleep -Milliseconds 300
    }
    throw "timed out: $What"
}

function Get-Engines {
    @(Get-CimInstance Win32_Process -Filter "Name = 'tsplexd.exe'" |
        Where-Object { $_.CommandLine -like '*be-engine*' } | ForEach-Object { [int]$_.ProcessId })
}

function Get-AdapterSettings {
    $addresses = Get-NetIPAddress -InterfaceAlias tsplex -AddressFamily IPv4 -ErrorAction SilentlyContinue |
        Where-Object { $_.IPAddress -like '100.126.*' } | ForEach-Object { "address $($_.IPAddress)/$($_.PrefixLength)" }
    $routes = Get-NetRoute -InterfaceAlias tsplex -AddressFamily IPv4 -PolicyStore ActiveStore -ErrorAction SilentlyContinue |
        Where-Object { $_.DestinationPrefix -like '100.*' } | ForEach-Object { "route $($_.DestinationPrefix)" }
    (@($addresses) + @($routes) | Sort-Object) -join "`n"
}

function Invoke-Tsplex { & "$Dir\tsplex.exe" @args; if ($LASTEXITCODE -ne 0) { throw "tsplex $args failed" } }

$hosts = "$env:SystemRoot\System32\drivers\etc\hosts"
$hostsBefore = [IO.File]::ReadAllText($hosts)
$daemon = $null
try {
    [IO.File]::AppendAllText($hosts, "`r`n127.0.0.1 controlplane.tailscale.com`r`n127.0.0.1 log.tailscale.com`r`n")
    $daemon = Start-Process "$Dir\tsplexd.exe" -PassThru -NoNewWindow -RedirectStandardError $log `
        -RedirectStandardOutput "$log.out" -ArgumentList '-state', "`"$work\state\state.json`""
    $null = $daemon.Handle
    Wait-For 'the service answers' { & "$Dir\tsplex.exe" status *> $null; $LASTEXITCODE -eq 0 }
    Invoke-Tsplex profiles add work
    Invoke-Tsplex profiles add home
    Wait-For 'each network has its process' { (Get-Engines).Count -eq 2 }
    Wait-For 'the adapter has its address and routes' {
        $settings = Get-AdapterSettings; $settings -match 'address' -and $settings -match 'route'
    }
    Start-Sleep -Seconds 5
    $settings = Get-AdapterSettings
    Write-Host $settings

    $before = Get-Engines
    Stop-Process -Id $before[0] -Force
    Wait-For 'the stopped network has a new process' {
        $now = Get-Engines
        $now.Count -eq 2 -and $now -notcontains $before[0]
    }
    if ((Get-Engines) -notcontains $before[1]) { throw 'the other network was restarted too' }
    if ($daemon.HasExited) { throw 'the service stopped' }

    # Remove a route, which nothing announces, then change another adapter.
    $route = Get-NetRoute -InterfaceAlias tsplex -AddressFamily IPv4 -PolicyStore ActiveStore |
        Where-Object { $_.DestinationPrefix -like '100.*' -and $settings -match [regex]::Escape("route $($_.DestinationPrefix)") } |
        Where-Object { $_.Protocol -ne 'Local' } | Select-Object -First 1
    if (-not $route) { throw 'no route to remove' }
    $route | Remove-NetRoute -Confirm:$false
    if ((Get-AdapterSettings) -eq $settings) { throw 'the route was not removed' }
    New-NetIPAddress -InterfaceIndex $loopback -IPAddress 192.0.2.5 -PrefixLength 32 | Out-Null
    Wait-For 'the route is back after a network change' { (Get-AdapterSettings) -eq $settings }

    # Losing the adapter's address is a network change by itself.
    Get-NetIPAddress -InterfaceAlias tsplex -AddressFamily IPv4 | Where-Object { $_.IPAddress -like '100.126.*' } |
        Remove-NetIPAddress -Confirm:$false
    Wait-For 'the address is back' { (Get-AdapterSettings) -eq $settings }

    Stop-Process -Id $daemon.Id -Force
    Wait-For 'no process survives the service' { (Get-Engines).Count -eq 0 }
}
catch {
    Write-Host '--- tsplexd log'
    Get-Content $log -ErrorAction SilentlyContinue | Write-Host
    throw
}
finally {
    [IO.File]::WriteAllText($hosts, $hostsBefore)
    Remove-NetIPAddress -InterfaceIndex $loopback -IPAddress 192.0.2.5 -Confirm:$false -ErrorAction SilentlyContinue
    if ($daemon -and -not $daemon.HasExited) { Stop-Process -Id $daemon.Id -Force }
}
Write-Host 'PASS'
