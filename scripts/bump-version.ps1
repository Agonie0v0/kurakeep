<#
.SYNOPSIS
    递增并同步 KuraKeep 版本号（遵循十进制逢 9 进 1 规则：1.0.9 -> 1.1.0）。
.PARAMETER Set
    手动指定目标版本号，默认按当前 VERSION 自动递增。
.PARAMETER LatestTag
    CI 传入最新稳定标签。若 VERSION 更高则沿用预设版本，否则从标签递增。
.PARAMETER DryRun
    仅预览计算结果，不写入任何文件。
.PARAMETER PassThru
    仅输出 X.Y.Z，便于工作流读取。
#>
[CmdletBinding(DefaultParameterSetName = 'Auto')]
param(
    [Parameter(ParameterSetName = 'Manual', Position = 0)]
    [string]$Set,
    [Parameter(ParameterSetName = 'Auto')]
    [string]$LatestTag,
    [switch]$DryRun,
    [switch]$PassThru
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent $PSScriptRoot

function Read-Version([string]$value, [string]$source) {
    if ($value.Trim() -notmatch '^v?([0-9]+\.[0-9]+\.[0-9]+)$') {
        throw "$source 版本号无效，需要 X.Y.Z"
    }
    return [version]$Matches[1]
}

function Get-NextRolloverVersion([version]$current) {
    $major = $current.Major
    $minor = $current.Minor
    $patch = $current.Build

    if ($patch -lt 9) {
        $patch++
    } elseif ($minor -lt 9) {
        $minor++
        $patch = 0
    } else {
        $major++
        $minor = 0
        $patch = 0
    }
    return "$major.$minor.$patch"
}

$currentVer = Read-Version ([IO.File]::ReadAllText((Join-Path $repoRoot 'VERSION'))) 'VERSION'
if ($PSBoundParameters.ContainsKey('Set')) {
    $nextVer = (Read-Version $Set '-Set').ToString()
} elseif ($PSBoundParameters.ContainsKey('LatestTag')) {
    $latest = Read-Version $LatestTag '-LatestTag'
    $nextVer = if ($currentVer -gt $latest) { $currentVer.ToString() } else { Get-NextRolloverVersion $latest }
} else {
    $nextVer = Get-NextRolloverVersion $currentVer
}

function Replace-VersionLine([string]$text, [regex]$pattern, [string]$field) {
    if ($pattern.Matches($text).Count -ne 1) {
        throw "$field 必须恰好匹配一处版本号"
    }
    return $pattern.Replace($text, '${1}v' + $nextVer)
}

# 先校验所有字段，避免某个文件格式变动后只更新了一部分版本号。
$updates = [ordered]@{ 'VERSION' = "$nextVer`n" }
$goFile = 'internal/version/version.go'
$go = [IO.File]::ReadAllText((Join-Path $repoRoot $goFile))
$go = Replace-VersionLine $go '(?m)^([ \t]*Version\s*=\s*")v?\d+\.\d+\.\d+(?=")' "$goFile Version"
$updates[$goFile] = Replace-VersionLine $go '(?m)^([ \t]*ver\s*=\s*")v?\d+\.\d+\.\d+(?=")' "$goFile ver"
$docker = [IO.File]::ReadAllText((Join-Path $repoRoot 'Dockerfile'))
$updates['Dockerfile'] = Replace-VersionLine $docker '(?m)^(ARG\s+VERSION=)v?\d+\.\d+\.\d+(?=\s*$)' 'Dockerfile ARG VERSION'

foreach ($file in 'frontend/package.json', 'frontend/package-lock.json') {
    $pkg = Get-Content -Raw -LiteralPath (Join-Path $repoRoot $file) | ConvertFrom-Json -AsHashtable
    $null = Read-Version $pkg['version'] $file
    $pkg['version'] = $nextVer
    if ($file -eq 'frontend/package-lock.json') {
        $root = $pkg['packages']['']
        $null = Read-Version $root['version'] "$file packages['']"
        $root['version'] = $nextVer
    }
    $updates[$file] = (ConvertTo-Json -InputObject $pkg -Depth 100) + [Environment]::NewLine
}

if (-not $DryRun) {
    foreach ($file in $updates.Keys) {
        [IO.File]::WriteAllText((Join-Path $repoRoot $file), $updates[$file])
    }
}

if ($PassThru) {
    Write-Output $nextVer
} elseif ($DryRun) {
    Write-Output "[DryRun] $currentVer -> $nextVer (v$nextVer)"
} else {
    Write-Output "已同步版本号：$currentVer -> $nextVer (v$nextVer)"
}
