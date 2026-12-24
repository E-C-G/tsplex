<#
.SYNOPSIS
Builds the double-click installer from a release zip.

.DESCRIPTION
Runs on Windows. Downloads a pinned NSIS and checks it: older versions have a
flaw that lets another user of the computer tamper with a running installer
(CVE-2025-43715).

.PARAMETER Zip
A tsplex-windows-<arch>.zip built by dist.sh. The installer is written next to
it, as tsplex-setup-<arch>.exe.
#>
[CmdletBinding()]
param([Parameter(Mandatory)][string]$Zip)

$ErrorActionPreference = 'Stop'
$nsisVersion = '3.13'
$nsisHash = 'BA63DFFC4410EE89193E1CB5A41989991BD77C61068DA17E3156D136B7B0B3D8'

$Zip = (Resolve-Path $Zip).Path
if ((Split-Path -Leaf $Zip) -notmatch '^tsplex-windows-(amd64|arm64)\.zip$') { throw "unexpected file name $Zip" }
$arch = $Matches[1]
$work = Join-Path ([IO.Path]::GetTempPath()) ('tsplex-setup-' + [guid]::NewGuid())
New-Item -ItemType Directory $work | Out-Null
try {
    $nsisZip = Join-Path $work 'nsis.zip'
    & curl.exe -fsSL --retry 3 -o $nsisZip "https://downloads.sourceforge.net/project/nsis/NSIS%203/$nsisVersion/nsis-$nsisVersion.zip"
    if ($LASTEXITCODE -ne 0) { throw 'NSIS could not be downloaded' }
    if ((Get-FileHash $nsisZip -Algorithm SHA256).Hash -ne $nsisHash) { throw "nsis-$nsisVersion.zip has another checksum than expected" }
    Expand-Archive $nsisZip $work
    Expand-Archive $Zip $work
    $stage = Join-Path $work "tsplex-windows-$arch"
    $version = (Get-Content (Join-Path $stage 'VERSION.txt') -Raw).Trim()
    if ($version -notmatch '^v(\d+)\.(\d+)\.(\d+)') { throw "unexpected version $version" }
    $version4 = "$($Matches[1]).$($Matches[2]).$($Matches[3]).0"
    $output = Join-Path (Split-Path $Zip) "tsplex-setup-$arch.exe"
    & "$work\nsis-$nsisVersion\makensis.exe" /V2 /WX /INPUTCHARSET UTF8 "/DVERSION=$version" "/DVERSION4=$version4" `
        "/DARCH=$arch" "/DSTAGE=$stage" "/DOUTPUT=$output" (Join-Path $PSScriptRoot 'setup.nsi')
    if ($LASTEXITCODE -ne 0) { throw "makensis returned $LASTEXITCODE" }
    Write-Host "built $output ($version)"
}
finally {
    Remove-Item -Recurse -Force $work
}
