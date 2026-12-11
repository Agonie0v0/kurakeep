<#
.SYNOPSIS
    递增并同步 KuraKeep 版本号（遵循十进制逢 9 进 1 规则：1.0.1 -> 1.0.9 -> 1.1.0）。
.PARAMETER Set
    手动指定目标版本号（例如 1.0.2 或 1.1.0），不传则按当前 VERSION 自动递增。
.PARAMETER DryRun
    仅预览计算结果，不写入任何文件。
#>
[CmdletBinding()]
param(
    [string]$Set,
    [switch]$DryRun
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$repoRoot = Split-Path -Parent $PSScriptRoot
$versionFile = Join-Path $repoRoot 'VERSION'
$goVersionFile = Join-Path $repoRoot 'internal\version\version.go'
$dockerfile = Join-Path $repoRoot 'Dockerfile'
$pkgJsonFile = Join-Path $repoRoot 'frontend\package.json'

function Read-CurrentVersion {
    if (Test-Path $versionFile) {
        $raw = (Get-Content -Raw -Path $versionFile).Trim().TrimStart('v', 'V')
        if ($raw -match '^\d+\.\d+\.\d+$') {
            return $raw
        }
    }
    if (Test-Path $pkgJsonFile) {
        $pkg = Get-Content -Raw -Path $pkgJsonFile | ConvertFrom-Json
        $raw = ([string]$pkg.version).Trim().TrimStart('v', 'V')
        if ($raw -match '^\d+\.\d+\.\d+$') {
            return $raw
        }
    }
    throw '无法解析当前版本号，请检查根目录 VERSION 或 frontend/package.json。'
}

function Get-NextRolloverVersion([string]$current) {
    if ($current -notmatch '^(\d+)\.(\d+)\.(\d+)$') {
        throw "非法版本号格式: $current（需要 X.Y.Z）"
    }
    $major = [int]$Matches[1]
    $minor = [int]$Matches[2]
    $patch = [int]$Matches[3]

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

$currentVer = Read-CurrentVersion
if (-not [string]::IsNullOrWhiteSpace($Set)) {
    $cleanSet = $Set.Trim().TrimStart('v', 'V')
    if ($cleanSet -notmatch '^\d+\.\d+\.\d+$') {
        throw "参数 -Set 格式无效: $Set（需要 X.Y.Z）"
    }
    $nextVer = $cleanSet
} else {
    $nextVer = Get-NextRolloverVersion $currentVer
}

if ($DryRun) {
    Write-Output "[DryRun] $currentVer -> $nextVer (v$nextVer)"
    exit 0
}

$utf8NoBom = [System.Text.UTF8Encoding]::new($false)

[System.IO.File]::WriteAllText($versionFile, "$nextVer`n", $utf8NoBom)

$goContent = [System.IO.File]::ReadAllText($goVersionFile, $utf8NoBom)
$goUpdated = [regex]::Replace($goContent, '(Version\s*=\s*")v?\d+\.\d+\.\d+(")', "`${1}v$nextVer`$2")
$goUpdated = [regex]::Replace($goUpdated, '(ver\s*=\s*")v?\d+\.\d+\.\d+(")', "`${1}v$nextVer`$2")
[System.IO.File]::WriteAllText($goVersionFile, $goUpdated, $utf8NoBom)

$dockerContent = [System.IO.File]::ReadAllText($dockerfile, $utf8NoBom)
$dockerUpdated = [regex]::Replace($dockerContent, '(ARG\s+VERSION=)v?\d+\.\d+\.\d+', "`${1}v$nextVer")
[System.IO.File]::WriteAllText($dockerfile, $dockerUpdated, $utf8NoBom)

$pkgContent = [System.IO.File]::ReadAllText($pkgJsonFile, $utf8NoBom)
$pkgUpdated = [regex]::Replace($pkgContent, '("version"\s*:\s*")v?\d+\.\d+\.\d+(")', "`${1}$nextVer`$2", [System.Text.RegularExpressions.RegexOptions]::None)
[System.IO.File]::WriteAllText($pkgJsonFile, $pkgUpdated, $utf8NoBom)

Write-Output "已同步版本号：$currentVer -> $nextVer (v$nextVer)"
