#Requires -Version 7.2
# CI entry point. No signing credentials or publication side effects.
[CmdletBinding()]
param([Parameter(Mandatory=$true)][string]$OutputDirectory)
Set-StrictMode -Version Latest
$ErrorActionPreference='Stop'
$repo=(Resolve-Path (Join-Path $PSScriptRoot '../../..')).Path
$source=(& git -C $repo rev-parse HEAD).Trim()
if($LASTEXITCODE -ne 0){throw 'Could not resolve source revision.'}
$count=(& git -C $repo rev-list --count HEAD).Trim()
if($LASTEXITCODE -ne 0){throw 'Could not calculate commit count.'}
& (Join-Path $PSScriptRoot 'build-windows-installer.ps1') -Version "0.1.$count" -SourceCommit $source -OutputDirectory $OutputDirectory -AllowUnsigned
