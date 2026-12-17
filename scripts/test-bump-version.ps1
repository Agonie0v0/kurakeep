#requires -Version 7.0
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function Assert-Version([string]$actual, [string]$expected, [string]$scenario) {
    if ($actual -cne $expected) {
        throw "$scenario expected $expected, got $actual"
    }
}

$repo = Split-Path -Parent $PSScriptRoot
$temp = (Resolve-Path -LiteralPath ([IO.Path]::GetTempPath())).ProviderPath
$name = 'kurakeep-version-' + [guid]::NewGuid().ToString('N')
$sandbox = (New-Item -ItemType Directory -Path (Join-Path $temp $name)).FullName
try {
    $files = 'VERSION', 'Dockerfile', 'internal/version/version.go', 'frontend/package.json', 'frontend/package-lock.json'
    $paths = foreach ($file in $files + 'scripts/bump-version.ps1') {
        $target = Join-Path $sandbox $file
        [void][IO.Directory]::CreateDirectory((Split-Path -Parent $target))
        Copy-Item -LiteralPath (Join-Path $repo $file) -Destination $target
        $target
    }

    $bump = Join-Path $sandbox 'scripts/bump-version.ps1'
    Assert-Version (& $bump -Set v2.0.6 -PassThru) '2.0.6' 'Manual version'
    Assert-Version (& $bump -LatestTag v2.0.3 -PassThru) '2.0.6' 'Preset ahead of tags'
    Assert-Version (& $bump -LatestTag v2.0.6 -PassThru) '2.0.7' 'Already published'
    Assert-Version (& $bump -LatestTag v2.0.9 -PassThru) '2.1.0' 'Stale checkout and patch rollover'
    Assert-Version (& $bump -LatestTag v2.9.9 -PassThru) '3.0.0' 'Minor rollover'

    $before = (Get-FileHash -LiteralPath $paths).Hash
    Assert-Version (& $bump -DryRun -PassThru) '3.0.1' 'Local preview'
    if (Compare-Object $before (Get-FileHash -LiteralPath $paths).Hash) {
        throw 'Dry run modified files'
    }

    Assert-Version (Get-Content -LiteralPath (Join-Path $sandbox 'VERSION')) '3.0.0' 'VERSION'
    $docker = Get-Content -Raw -LiteralPath (Join-Path $sandbox 'Dockerfile')
    $go = Get-Content -Raw -LiteralPath (Join-Path $sandbox 'internal/version/version.go')
    if ($docker -cnotmatch '(?m)^ARG VERSION=v3\.0\.0\s*$' -or
        $go -cnotmatch '(?m)^\s*Version\s*=\s*"v3\.0\.0"' -or
        $go -cnotmatch '(?m)^\s*ver\s*=\s*"v3\.0\.0"') {
        throw 'Go or Docker version out of sync'
    }

    foreach ($file in 'frontend/package.json', 'frontend/package-lock.json') {
        $expected = Get-Content -Raw -LiteralPath (Join-Path $repo $file) | ConvertFrom-Json -AsHashtable
        $actual = Get-Content -Raw -LiteralPath (Join-Path $sandbox $file) | ConvertFrom-Json -AsHashtable
        $expected['version'] = '3.0.0'
        if ($file -eq 'frontend/package-lock.json') {
            $expected['packages']['']['version'] = '3.0.0'
        }
        if ((ConvertTo-Json $actual -Depth 100) -cne (ConvertTo-Json $expected -Depth 100)) {
            throw "$file version out of sync or dependencies changed"
        }
    }
    Write-Output 'Version selection and metadata tests passed.'
} finally {
    $resolved = (Resolve-Path -LiteralPath $sandbox).ProviderPath
    if ($resolved -ne (Join-Path $temp $name)) { throw "Unexpected temporary path $resolved" }
    Remove-Item -LiteralPath $resolved -Recurse -Force
}
