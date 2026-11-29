#Requires -Version 7.2
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

# Run production policy without executing the installer or mutating actual Windows links.
$tokens = $errors = $null
$tree = [Management.Automation.Language.Parser]::ParseFile(
    (Join-Path $PSScriptRoot '../scripts/test-windows-installer.ps1'), [ref]$tokens, [ref]$errors)
if ($errors.Count) { throw ($errors | Out-String) }
foreach ($name in @('Test-WindowsServicesConsoleLink', 'Assert-SystemConsoleLinksUnchanged',
    'Assert-ShortcutPreflight', 'Assert-InstalledStartMenuLink')) {
    $definition = $tree.FindAll({ param($node)
        $node -is [Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq $name
    }, $false)
    if ($definition.Count -ne 1) { throw "Missing production policy: $name" }
    . ([scriptblock]::Create($definition[0].Extent.Text))
}
function Assert-Refusal([scriptblock]$Action, [string]$Message) {
    try { & $Action } catch {
        if ($_.ToString() -notlike "*$Message*") { throw }
        return
    }
    throw "Expected refusal: $Message"
}

$root = Join-Path ([IO.Path]::GetTempPath()) ('services-shortcut-policy-' + [Guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $root
try {
    $windows = Join-Path $root 'Windows'
    $admin = Join-Path $root 'Administrative Tools'
    $programs = Join-Path $root 'Programs'
    $null = New-Item -ItemType Directory -Path $programs
    $vendor = Join-Path $programs 'EveryoneSoftware'
    $slot = Join-Path $vendor 'Services.lnk'
    $exe = [IO.Path]::Combine($root, 'isolated', 'current', 'Services.exe')
    $console = [IO.Path]::Combine($windows, 'System32', 'services.msc')
    $mmc = [IO.Path]::Combine($windows, 'System32', 'mmc.exe')
    $system = @{ path = (Join-Path $admin 'Services.lnk'); target = $console; arguments = '/s'; reparsePoint = $false;
        systemConsole = $true; sha256 = 'base-bytes' }
    $app = @{ path = $slot; target = $exe; arguments = ''; reparsePoint = $false; systemConsole = $false }
    if (-not (Test-WindowsServicesConsoleLink $system @($admin) $windows)) { throw 'Stock snap-in was not recognized' }
    $wrapped = $system.Clone(); $wrapped.target = $mmc; $wrapped.arguments = '"' + $console + '" /s'
    if (-not (Test-WindowsServicesConsoleLink $wrapped @($admin) $windows)) { throw 'MMC snap-in was not recognized' }
    foreach ($change in @(@{ path = $slot }, @{ target = $exe }, @{ reparsePoint = $true }, @{ arguments = '/arbitrary' })) {
        $untrusted = $system.Clone()
        foreach ($key in $change.Keys) { $untrusted[$key] = $change[$key] }
        if (Test-WindowsServicesConsoleLink $untrusted @($admin) $windows) { throw "Exempted a lookalike: $($change.Keys)" }
    }
    $wrapped.arguments += ' unexpected'
    if (Test-WindowsServicesConsoleLink $wrapped @($admin) $windows) { throw 'Exempted MMC with extra arguments' }

    $systemConsoleLinks = @([pscustomobject]$system)
    Assert-ShortcutPreflight $systemConsoleLinks $slot
    foreach ($name in @('Services.lnk', 'ServicesWindows.lnk')) {
        $legacy = [pscustomobject]@{ path = (Join-Path $programs $name); target = $exe; systemConsole = $false }
        Assert-Refusal { Assert-ShortcutPreflight ($systemConsoleLinks + $legacy) $slot } 'Existing Services shortcut'
    }
    $null = New-Item -ItemType Directory -Path $slot -Force
    Assert-Refusal { Assert-ShortcutPreflight $systemConsoleLinks $slot } 'occupied launcher path'
    Remove-Item -LiteralPath $vendor -Recurse

    $null = New-Item -ItemType Directory -Path $vendor
    Assert-Refusal { Assert-ShortcutPreflight $systemConsoleLinks $slot } 'Existing Services shortcut folder'
    Remove-Item -LiteralPath $vendor

    $redirected = Join-Path $root 'RedirectedPrograms'
    $linkKind = if ($IsWindows) { 'Junction' } else { 'SymbolicLink' }
    $null = New-Item -ItemType $linkKind -Path $redirected -Target $programs
    $redirectedSlot = Join-Path $redirected 'EveryoneSoftware/Services.lnk'
    Assert-Refusal { Assert-ShortcutPreflight $systemConsoleLinks $redirectedSlot } 'Unsafe Services shortcut ancestor'

    $null = New-Item -ItemType File -Path $vendor
    Assert-Refusal { Assert-ShortcutPreflight $systemConsoleLinks $slot } 'Existing Services shortcut folder'

    Assert-InstalledStartMenuLink ($systemConsoleLinks + [pscustomobject]$app) $slot $exe
    Assert-Refusal { Assert-InstalledStartMenuLink $systemConsoleLinks $slot $exe } 'Expected exactly the vendor-scoped'
    $wrong = [pscustomobject]$app.Clone(); $wrong.target = $exe + '.other'
    Assert-Refusal { Assert-InstalledStartMenuLink ($systemConsoleLinks + $wrong) $slot $exe } 'Expected exactly the vendor-scoped'
    $changed = [pscustomobject]$system.Clone(); $changed.sha256 = 'different-bytes'
    Assert-Refusal { Assert-InstalledStartMenuLink @($changed, [pscustomobject]$app) $slot $exe } 'console shortcut changed'
    Assert-Refusal { Assert-SystemConsoleLinksUnchanged @() } 'console shortcut inventory changed'
} finally {
    Remove-Item -LiteralPath $root -Recurse -Force
}
Write-Output 'Services shortcut policy passed'
