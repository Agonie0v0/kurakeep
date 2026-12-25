<#
.SYNOPSIS
    根据两个版本标签之间的提交记录生成简体中文 GitHub Release 更新日志。
.PARAMETER Tag
    目标发布标签（例如 v2.5.3）。
.PARAMETER PrevTag
    上一版本标签；省略时自动查找早于 Tag 的最近一个 vX.Y.Z 标签。
.PARAMETER Repo
    GitHub 仓库标识（owner/name），默认 Agonie0v0/kurakeep。
.PARAMETER RepoPath
    Git 仓库路径，默认当前脚本所在仓库根目录。
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [string]$Tag,
    [string]$PrevTag = '',
    [string]$Repo = 'Agonie0v0/kurakeep',
    [string]$RepoPath = ''
)

#requires -Version 7.0
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

if ([string]::IsNullOrWhiteSpace($RepoPath)) {
    $RepoPath = Split-Path -Parent $PSScriptRoot
}

function Invoke-Git([string[]]$GitArgs) {
    $out = & git -C $RepoPath @GitArgs
    if ($LASTEXITCODE -ne 0) {
        throw "git $($GitArgs -join ' ') 执行失败（exit=$LASTEXITCODE）"
    }
    return $out
}

function Strip-ConventionalPrefix([string]$line) {
    $trimmed = $line.Trim()
    if ($trimmed -match '^(?i)(?:feat|fix|perf|refactor|style|docs|chore|test|build|ci)(?:\([^)]+\))?!?:\s*(.+)$') {
        return $Matches[1].Trim()
    }
    return $trimmed
}

function Classify-Item([string]$text, [string]$defaultBucket) {
    $t = $text.Trim()
    if ($t -match '^(?i)(?:fix(?:\([^)]+\))?!?:|修复|解决|修正)') {
        return 'fixes'
    }
    if ($t -match '^(?i)(?:(?:feat|perf|style)(?:\([^)]+\))?!?:|新增|支持|优化|扩展|增强|改进|提升|完善|升级|调整)') {
        return 'features'
    }
    return $defaultBucket
}

function Classify-CommitSubject([string]$subject) {
    $s = $subject.Trim()
    if ($s -match '^(?i)fix(?:\([^)]+\))?!?:') {
        return 'fixes'
    }
    if ($s -match '^(?i)(?:feat|perf|style)(?:\([^)]+\))?!?:') {
        return 'features'
    }
    if ($s -match '^(?:修复|解决|修正)') {
        return 'fixes'
    }
    if ($s -match '^(?:新增|支持|优化|扩展|增强|改进|提升|完善)') {
        return 'features'
    }
    return 'others'
}

$targetTag = $Tag.Trim()
if ([string]::IsNullOrWhiteSpace($targetTag)) {
    throw 'Tag 不能为空'
}

$prev = $PrevTag.Trim()
if ([string]::IsNullOrWhiteSpace($prev)) {
    $allTags = @(Invoke-Git @('tag', '--list', 'v[0-9]*', '--sort=-version:refname') | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    $foundTarget = $false
    foreach ($t in $allTags) {
        $cand = $t.Trim()
        if ($cand -ceq $targetTag) {
            $foundTarget = $true
            continue
        }
        if ($foundTarget) {
            $prev = $cand
            break
        }
    }
    if (-not $foundTarget -and $allTags.Count -gt 0) {
        $prev = $allTags[0].Trim()
    }
}

$range = if ([string]::IsNullOrWhiteSpace($prev)) { $targetTag } else { "$prev..$targetTag" }
$rawLogLines = @(Invoke-Git @('log', '--no-merges', '--format=%H%x1f%s%x1f%b%x1e', $range))
$rawLog = $rawLogLines -join "`n"

$buckets = [ordered]@{
    features = [System.Collections.Generic.List[string]]::new()
    fixes    = [System.Collections.Generic.List[string]]::new()
    others   = [System.Collections.Generic.List[string]]::new()
}
$seen = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::OrdinalIgnoreCase)

function Add-NoteItem([string]$bucket, [string]$text) {
    $clean = Strip-ConventionalPrefix $text
    if ([string]::IsNullOrWhiteSpace($clean)) { return }
    if ($seen.Add($clean)) {
        $buckets[$bucket].Add($clean)
    }
}

$records = $rawLog -split "`u{001e}"
foreach ($rec in $records) {
    if ([string]::IsNullOrWhiteSpace($rec)) { continue }
    $parts = $rec -split "`u{001f}", 3
    if ($parts.Count -lt 2) { continue }
    $subject = $parts[1].Trim()
    $body = if ($parts.Count -ge 3) { $parts[2] } else { '' }

    if ([string]::IsNullOrWhiteSpace($subject)) { continue }
    if ($subject -match '^chore\(release\):' -or $subject -match '\[skip ci\]') { continue }

    $defaultBucket = Classify-CommitSubject $subject
    $bullets = [System.Collections.Generic.List[string]]::new()
    foreach ($line in ($body -replace "`r`n", "`n") -split "`n") {
        if ($line -match '^\s*[-*•]\s+(.+)$') {
            $item = $Matches[1].Trim()
            if (-not [string]::IsNullOrWhiteSpace($item)) {
                $bullets.Add($item)
            }
        }
    }

    if ($bullets.Count -gt 0) {
        foreach ($b in $bullets) {
            $targetBucket = Classify-Item $b $defaultBucket
            Add-NoteItem $targetBucket $b
        }
    } else {
        Add-NoteItem $defaultBucket $subject
    }
}

$outLines = [System.Collections.Generic.List[string]]::new()
$outLines.Add('## 本次更新内容')
$outLines.Add('')

$hasAny = ($buckets['features'].Count + $buckets['fixes'].Count + $buckets['others'].Count) -gt 0
if (-not $hasAny) {
    $outLines.Add('- 常规维护与构建更新。')
    $outLines.Add('')
} else {
    $sections = @(
        @{ Key = 'features'; Title = '### ✨ 新增与优化' },
        @{ Key = 'fixes';    Title = '### 🐛 问题修复' },
        @{ Key = 'others';   Title = '### 🔧 其他变更' }
    )
    foreach ($sec in $sections) {
        $items = $buckets[$sec.Key]
        if ($items.Count -eq 0) { continue }
        $outLines.Add($sec.Title)
        foreach ($item in $items) {
            $outLines.Add("- $item")
        }
        $outLines.Add('')
    }
}

if (-not [string]::IsNullOrWhiteSpace($prev)) {
    $outLines.Add('---')
    $outLines.Add("**完整变更记录**：[``$prev...$targetTag``](https://github.com/$Repo/compare/$prev...$targetTag)")
}

$utf8NoBom = [System.Text.UTF8Encoding]::new($false)
[Console]::OutputEncoding = $utf8NoBom
Write-Output ($outLines -join "`n")
