#requires -Version 7.0
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function Assert-Contains([string]$actual, [string]$needle, [string]$scenario) {
    if (-not $actual.Contains($needle, [System.StringComparison]::Ordinal)) {
        throw "$scenario 期望包含 `"$needle`"，实际输出：`n$actual"
    }
}

function Assert-NotContains([string]$actual, [string]$needle, [string]$scenario) {
    if ($actual.Contains($needle, [System.StringComparison]::Ordinal)) {
        throw "$scenario 不应包含 `"$needle`"，实际输出：`n$actual"
    }
}

$repo = Split-Path -Parent $PSScriptRoot
$script = Join-Path $repo 'scripts/generate-release-notes.ps1'
$temp = (Resolve-Path -LiteralPath ([IO.Path]::GetTempPath())).ProviderPath
$name = 'kurakeep-relnotes-' + [guid]::NewGuid().ToString('N')
$sandbox = (New-Item -ItemType Directory -Path (Join-Path $temp $name)).FullName

try {
    & git -C $sandbox init -q
    & git -C $sandbox config user.name 'Test Bot'
    & git -C $sandbox config user.email 'test@example.com'

    Set-Content -LiteralPath (Join-Path $sandbox 'README.md') -Value 'init'
    & git -C $sandbox add README.md
    & git -C $sandbox commit -q -m 'chore: 初始化仓库'
    & git -C $sandbox tag -a 'v1.0.0' -m 'v1.0.0'

    Set-Content -LiteralPath (Join-Path $sandbox 'a.txt') -Value '1'
    & git -C $sandbox add a.txt
    & git -C $sandbox commit -q -m 'feat: 优化更新页体验' -m "- 更新页面仅展示最近一条更新日志`n- 修复版本详情默认折叠的问题"

    Set-Content -LiteralPath (Join-Path $sandbox 'b.txt') -Value '2'
    & git -C $sandbox add b.txt
    & git -C $sandbox commit -q -m 'fix: 修复离线任务状态不刷新'

    Set-Content -LiteralPath (Join-Path $sandbox 'VERSION') -Value '1.0.1'
    & git -C $sandbox add VERSION
    & git -C $sandbox commit -q -m 'chore(release): v1.0.1 [skip ci]'
    & git -C $sandbox tag -a 'v1.0.1' -m 'v1.0.1'

    $notes = (& $script -Tag 'v1.0.1' -Repo 'Agonie0v0/kurakeep' -RepoPath $sandbox) -join "`n"

    Assert-Contains $notes '## 本次更新内容' '中文标题'
    Assert-Contains $notes '### ✨ 新增与优化' '新增优化分组'
    Assert-Contains $notes '- 更新页面仅展示最近一条更新日志' '提取 body 列表项'
    Assert-Contains $notes '### 🐛 问题修复' '问题修复分组'
    Assert-Contains $notes '- 修复版本详情默认折叠的问题' '自动归类修复项'
    Assert-Contains $notes '- 修复离线任务状态不刷新' '单行 fix 提交'
    Assert-NotContains $notes 'chore(release)' '过滤发布提交'
    Assert-NotContains $notes 'Full Changelog' '不含英文默认文案'
    Assert-NotContains $notes '/compare/' '日志正文不附带纯跳转对比链接'

    $workflowPath = Join-Path $repo '.github/workflows/docker.yml'
    $workflowActiveLines = (Get-Content -LiteralPath $workflowPath | Where-Object { $_ -notmatch '^\s*#' }) -join "`n"
    Assert-Contains $workflowActiveLines './scripts/generate-release-notes.ps1' 'CI 工作流必须使用中文更新日志脚本'
    Assert-NotContains $workflowActiveLines '--generate-notes' 'CI 工作流禁止回退到 GitHub 英文自动日志'

    Write-Output 'Release notes generation tests passed.'
} finally {
    $resolved = (Resolve-Path -LiteralPath $sandbox).ProviderPath
    if ($resolved -ne (Join-Path $temp $name)) { throw "Unexpected temporary path $resolved" }
    Remove-Item -LiteralPath $resolved -Recurse -Force
}
