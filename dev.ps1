#Requires -Version 7.0
<#
.SYNOPSIS
    KuraKeep（蔵库）本地开发环境一键热重载启动脚本（Go 后端自动编译重启 + Vite 前端 HMR）。
.DESCRIPTION
    - 若 go 不在 PATH 中，自动临时注入 C:\Go\bin 并设置 GOTOOLCHAIN=local
    - 自动校验 frontend/node_modules，缺失时自动执行 npm install
    - 监听 cmd/ 与 internal/ 下 .go 文件变更（500ms 防抖）并重建重启 bin/kurakeep-dev.exe
    - 启动 Vite 开发服务器（端口 5173，将 /api 代理至后端 8080）
    - 按 Ctrl+C 优雅停止前后端所有子进程
#>

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$RootDir = $PSScriptRoot
$FrontendDir = Join-Path $RootDir "frontend"
$BinDir = Join-Path $RootDir "bin"
$BackendExe = Join-Path $BinDir "kurakeep-dev.exe"

# 1. 工具链自检与注入
$env:GOTOOLCHAIN = "local"
if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    if (Test-Path "C:\Go\bin\go.exe") {
        $env:PATH = "C:\Go\bin;$env:PATH"
        Write-Host "[dev] 已临时将 C:\Go\bin 注入 PATH (GOTOOLCHAIN=local)" -ForegroundColor DarkCyan
    }
}

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Write-Error "未检测到 go 命令，请安装 Go 1.24+ 或确认 C:\Go\bin\go.exe 存在。"
    exit 1
}

if (-not (Get-Command npm -ErrorAction SilentlyContinue)) {
    Write-Error "未检测到 npm 命令，请安装 Node.js 22+。"
    exit 1
}

if (-not (Test-Path (Join-Path $FrontendDir "package.json"))) {
    Write-Error "未找到 frontend/package.json，请在 KuraKeep 仓库根目录运行本脚本。"
    exit 1
}

# 2. 前置校验 frontend/node_modules
if (-not (Test-Path (Join-Path $FrontendDir "node_modules"))) {
    Write-Host "[dev] 缺少 frontend/node_modules，正在自动执行 npm install..." -ForegroundColor Yellow
    Push-Location $FrontendDir
    try {
        & npm install
        if ($LASTEXITCODE -ne 0) {
            throw "npm install 执行失败，退出码: $LASTEXITCODE"
        }
    } finally {
        Pop-Location
    }
}

# 3. 准备开发环境环境变量与目录
$DataDir = if (-not [string]::IsNullOrWhiteSpace($env:KURAKEEP_DATA_DIR)) {
    $env:KURAKEEP_DATA_DIR
} elseif (-not [string]::IsNullOrWhiteSpace($env:RINSE_DATA_DIR)) {
    $env:RINSE_DATA_DIR
} else {
    Join-Path $RootDir "data"
}
$Port = if (-not [string]::IsNullOrWhiteSpace($env:KURAKEEP_PORT)) {
    $env:KURAKEEP_PORT
} elseif (-not [string]::IsNullOrWhiteSpace($env:RINSE_PORT)) {
    $env:RINSE_PORT
} else {
    "8080"
}
$UsingDefaultPassword = [string]::IsNullOrWhiteSpace($env:KURAKEEP_PASSWORD) -and [string]::IsNullOrWhiteSpace($env:RINSE_PASSWORD) -and [string]::IsNullOrWhiteSpace($env:WEB_PASSWORD)
if ($UsingDefaultPassword) {
    $env:KURAKEEP_PASSWORD = "kurakeep"
}

$env:KURAKEEP_DATA_DIR = $DataDir
$env:KURAKEEP_PORT = $Port

New-Item -ItemType Directory -Force -Path $BinDir, $DataDir | Out-Null

function Resolve-MainPackage {
    $mainCmd = Join-Path $RootDir "cmd\kurakeep"
    if (Test-Path $mainCmd) {
        return "./cmd/kurakeep"
    }
    $cmdRoot = Join-Path $RootDir "cmd"
    if (-not (Test-Path $cmdRoot)) {
        return $null
    }
    $mainFile = Get-ChildItem -Path $cmdRoot -Filter "main.go" -Recurse -File -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($null -eq $mainFile) {
        return $null
    }
    $relDir = [System.IO.Path]::GetRelativePath($RootDir, $mainFile.DirectoryName).Replace("\", "/")
    if ($relDir -eq ".") {
        return "."
    }
    return "./$relDir"
}

function Get-GoWatchState {
    $state = @{}
    foreach ($sub in @("cmd", "internal")) {
        $dir = Join-Path $RootDir $sub
        if (-not (Test-Path $dir)) {
            continue
        }
        foreach ($file in [System.IO.Directory]::EnumerateFiles($dir, "*.go", [System.IO.SearchOption]::AllDirectories)) {
            $state[$file] = [System.IO.File]::GetLastWriteTimeUtc($file).Ticks
        }
    }
    $goMod = Join-Path $RootDir "go.mod"
    if (Test-Path $goMod) {
        $state[$goMod] = [System.IO.File]::GetLastWriteTimeUtc($goMod).Ticks
    }
    return $state
}

function Test-WatchStateChanged {
    param(
        [hashtable]$Previous,
        [hashtable]$Current
    )
    if ($Previous.Count -ne $Current.Count) {
        return $true
    }
    foreach ($key in $Current.Keys) {
        if (-not $Previous.ContainsKey($key) -or $Previous[$key] -ne $Current[$key]) {
            return $true
        }
    }
    return $false
}

function Stop-ProcessTree {
    param(
        [System.Diagnostics.Process]$Process
    )
    if ($null -eq $Process) {
        return
    }
    try {
        if (-not $Process.HasExited) {
            $Process.Kill($true)
            $null = $Process.WaitForExit(3000)
        }
    } catch {
        # 忽略进程已提前退出的异常
    } finally {
        $Process.Dispose()
    }
}

function Build-Backend {
    param(
        [string]$MainPkg,
        [string]$OutputExe
    )
    if ([string]::IsNullOrWhiteSpace($MainPkg)) {
        return $false
    }
    $tempExe = "$OutputExe.tmp.exe"
    if (Test-Path $tempExe) {
        Remove-Item -Force $tempExe -ErrorAction SilentlyContinue
    }

    Write-Host "[backend] 正在编译 $MainPkg -> bin/kurakeep-dev.exe ..." -ForegroundColor Cyan
    Push-Location $RootDir
    try {
        & go build -o $tempExe $MainPkg
        if ($LASTEXITCODE -ne 0) {
            Write-Host "[backend] 编译失败（退出码 $LASTEXITCODE），保留当前状态并等待下次文件保存..." -ForegroundColor Red
            if (Test-Path $tempExe) {
                Remove-Item -Force $tempExe -ErrorAction SilentlyContinue
            }
            return $false
        }
    } finally {
        Pop-Location
    }

    return $true
}

function Swap-AndStartBackend {
    param(
        [ref]$BackendProcRef,
        [string]$OutputExe
    )
    $tempExe = "$OutputExe.tmp.exe"
    Stop-ProcessTree -Process $BackendProcRef.Value
    $BackendProcRef.Value = $null

    Move-Item -Force -Path $tempExe -Destination $OutputExe
    $proc = Start-Process -FilePath $OutputExe -WorkingDirectory $RootDir -NoNewWindow -PassThru
    $BackendProcRef.Value = $proc
    Write-Host "[backend] 服务已启动 (PID $($proc.Id)) -> http://127.0.0.1:$Port" -ForegroundColor Green
}

Write-Host "==================================================" -ForegroundColor DarkGray
Write-Host " KuraKeep（蔵库）本地开发模式（Go + Vite 热重载）" -ForegroundColor White
Write-Host " 前端开发地址 : http://127.0.0.1:5173 (HMR, /api -> :$Port)" -ForegroundColor Cyan
Write-Host " 后端 API 地址: http://127.0.0.1:$Port" -ForegroundColor Cyan
Write-Host " 数据目录     : $DataDir" -ForegroundColor DarkCyan
if ($UsingDefaultPassword) {
    Write-Host " 登录密码     : kurakeep (默认)" -ForegroundColor DarkCyan
} else {
    Write-Host " 登录密码     : 已读取环境变量" -ForegroundColor DarkCyan
}
Write-Host " 退出方式     : 按 Ctrl+C 停止所有服务" -ForegroundColor DarkGray
Write-Host "==================================================" -ForegroundColor DarkGray

$viteProc = $null
$backendProc = $null

try {
    # 4. 启动 Vite 前端热更新进程
    $viteProc = Start-Process -FilePath "cmd.exe" `
        -ArgumentList @("/c", "npm", "run", "dev", "--", "--port", "5173") `
        -WorkingDirectory $FrontendDir `
        -NoNewWindow `
        -PassThru
    Write-Host "[frontend] Vite 已启动 (PID $($viteProc.Id)) -> http://127.0.0.1:5173" -ForegroundColor Green

    # 5. 初次编译并启动 Go 后端
    $lastSeenState = Get-GoWatchState
    $mainPkg = Resolve-MainPackage
    if ($null -eq $mainPkg) {
        Write-Host "[backend] 尚未检测到 cmd/ 入口文件，将在 cmd/ 或 internal/ 出现后自动编译启动..." -ForegroundColor Yellow
    } else {
        if (Build-Backend -MainPkg $mainPkg -OutputExe $BackendExe) {
            Swap-AndStartBackend -BackendProcRef ([ref]$backendProc) -OutputExe $BackendExe
        }
    }

    $pendingChangeAt = $null
    $backendExitReported = $false
    $viteExitReported = $false

    # 6. 轮询监听 cmd/ 与 internal/ 下 .go 文件变更（200ms 轮询 + 500ms 防抖）
    while ($true) {
        Start-Sleep -Milliseconds 200

        if ($null -ne $viteProc -and $viteProc.HasExited -and -not $viteExitReported) {
            Write-Host "[frontend] Vite 进程已退出 (exit code $($viteProc.ExitCode))。" -ForegroundColor Yellow
            $viteExitReported = $true
        }

        if ($null -ne $backendProc -and $backendProc.HasExited -and -not $backendExitReported) {
            Write-Host "[backend] 后端进程已退出 (exit code $($backendProc.ExitCode))，等待代码变更后自动重启..." -ForegroundColor Yellow
            $backendExitReported = $true
        }

        $currentState = Get-GoWatchState
        if (Test-WatchStateChanged -Previous $lastSeenState -Current $currentState) {
            $lastSeenState = $currentState
            $pendingChangeAt = [DateTime]::UtcNow
        }

        if ($null -ne $pendingChangeAt) {
            $elapsedMs = ([DateTime]::UtcNow - $pendingChangeAt).TotalMilliseconds
            if ($elapsedMs -ge 500) {
                $pendingChangeAt = $null
                $mainPkg = Resolve-MainPackage
                if ($null -eq $mainPkg) {
                    Write-Host "[backend] 检测到代码变更，但仍未找到 cmd/ 入口文件。" -ForegroundColor Yellow
                    continue
                }
                Write-Host "[backend] 检测到 Go 源码变更，开始重新编译..." -ForegroundColor Yellow
                if (Build-Backend -MainPkg $mainPkg -OutputExe $BackendExe) {
                    Swap-AndStartBackend -BackendProcRef ([ref]$backendProc) -OutputExe $BackendExe
                    $backendExitReported = $false
                }
            }
        }
    }
} finally {
    # 7. Ctrl+C 或异常退出时使用纯 .NET 调用确保清理整个前后端进程树
    [Console]::WriteLine("`n[dev] 正在停止前端 Vite 与 Go 后端进程...")
    Stop-ProcessTree -Process $backendProc
    Stop-ProcessTree -Process $viteProc
    $tmpExe = "$BackendExe.tmp.exe"
    if (Test-Path $tmpExe) {
        [System.IO.File]::Delete($tmpExe)
    }
    [Console]::WriteLine("[dev] 清理完成。")
}
