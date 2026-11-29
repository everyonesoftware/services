#Requires -Version 7.2
[CmdletBinding()]
param(
 [Parameter(Mandatory=$true)][string]$Version,
 [Parameter(Mandatory=$true)][string]$SourceCommit,
 [Parameter(Mandatory=$true)][string]$OutputDirectory,
 [switch]$AllowUnsigned
)
Set-StrictMode -Version Latest
$ErrorActionPreference='Stop'
if (-not $IsWindows) { throw 'Real native packaging requires Windows; Linux compile output is not distributable.' }
if (-not $AllowUnsigned) { throw 'Services currently ships unsigned. Explicit -AllowUnsigned is required.' }
if ($Version -notmatch '^0\.1\.([1-9][0-9]*)$' -or [int]$Matches[1] -gt 65534) { throw 'Version must be canonical 0.1.N with N 1..65534.' }
if ($SourceCommit -cnotmatch '^[a-f0-9]{40}$') { throw 'SourceCommit must be exact lowercase 40-hex SHA.' }
$root=Split-Path $PSScriptRoot -Parent
$repo=(Resolve-Path (Join-Path $root '../..')).Path
$actual=(& git -C $repo rev-parse HEAD).Trim(); if($LASTEXITCODE -ne 0 -or $actual -cne $SourceCommit){throw 'Source does not match HEAD.'}
$count=(& git -C $repo rev-list --count HEAD).Trim(); if($LASTEXITCODE -ne 0 -or "0.1.$count" -cne $Version){throw 'Version does not match source commit count.'}
$output=[IO.Path]::GetFullPath($OutputDirectory)
if((Test-Path -LiteralPath $output) -and @(Get-ChildItem -LiteralPath $output -Force).Count){throw 'Output directory must be empty/new.'}
$null=New-Item -ItemType Directory -Path $output -Force
$payload=Join-Path $output 'payload'; $releases=Join-Path $output 'releases'
Push-Location $root
try {
 dotnet test Services.Core.Tests/Services.Core.Tests.csproj -c Release --logger 'trx;LogFileName=windows-core.trx' --results-directory (Join-Path $output 'test-results')
 if($LASTEXITCODE -ne 0){throw 'Core/protocol/updater tests failed.'}
 node --test validation/*.test.mjs
 if($LASTEXITCODE -ne 0){throw 'Native wiring contracts failed.'}
 dotnet publish Services.App/Services.App.csproj -c Release -r win-x64 --self-contained true "-p:Version=$Version" "-p:InformationalVersion=$Version+$SourceCommit" -p:IncludeSourceRevisionInInformationalVersion=false -o $payload
 if($LASTEXITCODE -ne 0){throw 'Native publish failed.'}
 foreach($file in @('Services.exe','Services.dll','Services.runtimeconfig.json','Microsoft.UI.Xaml.dll','Microsoft.WindowsAppRuntime.dll','coreclr.dll','hostfxr.dll','resources.pri')){if(-not(Test-Path -LiteralPath (Join-Path $payload $file) -PathType Leaf) -or (Get-Item -LiteralPath (Join-Path $payload $file)).Length -le 0){throw "Missing native payload: $file"}}
 $metadata=[Diagnostics.FileVersionInfo]::GetVersionInfo((Join-Path $payload 'Services.dll'))
 if($metadata.ProductVersion -cne "$Version+$SourceCommit"){throw 'Built version/source metadata mismatch.'}
 dotnet tool restore
 if($LASTEXITCODE -ne 0){throw 'Pinned Velopack restore failed.'}
 # Velopack StartMenu uses the author folder; its defaults create generic desktop/root links.
 dotnet tool run vpk -- pack --packId ServicesWindows --packTitle Services --packAuthors EveryoneSoftware --shortcuts StartMenu --packVersion $Version --packDir $payload --mainExe Services.exe --channel win-x64 --icon (Join-Path $payload 'Assets/Services.ico') --outputDir $releases
 if($LASTEXITCODE -ne 0){throw 'Velopack packaging failed.'}
 function Asset([string]$Name){$path=Join-Path $releases $Name;if(-not(Test-Path -LiteralPath $path -PathType Leaf)){throw "Missing asset: $Name"};return @{file=$Name;sha256=(Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()}}
 $installer=Asset 'ServicesWindows-win-x64-Setup.exe'
 $package=Asset "ServicesWindows-$Version-win-x64-full.nupkg"
 $feed=Asset 'releases.win-x64.json'
 $legacy=Asset 'RELEASES-win-x64'
 $manifest=[ordered]@{schemaVersion=1;platform='windows';version=$Version;sourceCommit=$SourceCommit;packageId='ServicesWindows';tag="v$Version";signing='unsigned';installer=$installer;package=$package;feed=$feed}
 $manifest | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath (Join-Path $releases 'services-windows-release.json') -Encoding utf8NoBOM
 "$($installer.sha256)  $($installer.file)" | Set-Content -LiteralPath (Join-Path $releases ($installer.file+'.sha256')) -Encoding utf8NoBOM
 Write-Output "Native unsigned installer and full feed produced in $releases. Run scripts/test-windows-installer.ps1 before publication."
} finally {Pop-Location}
