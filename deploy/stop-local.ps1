#requires -Version 5.1
<#
.SYNOPSIS
    停止 start-local.ps1 启动的 PrismHub 本地服务（Windows / PS 5.1 兼容）。

.DESCRIPTION
    读取 deploy/.runtime/pids.txt，逐个结束记录在案的授权中心（authcenter）与静态站点（web）进程，
    完成后删除 pids.txt。
    注意：deploy/.runtime 下的数据（authcenter.json、priv.key、pub.key）与日志会保留，
          不会被本脚本删除；如需彻底重置请手动删除 .runtime 目录（删除后私钥会重新生成）。

.PARAMETER KeepPidFile
    停止进程后保留 pids.txt 不删除（排查问题时使用）。
#>
[CmdletBinding()]
param(
    [switch]$KeepPidFile
)

$ErrorActionPreference = 'Stop'

$DeployDir  = $PSScriptRoot
$RuntimeDir = Join-Path $DeployDir '.runtime'
$PidFile    = Join-Path $RuntimeDir 'pids.txt'

if (-not (Test-Path -LiteralPath $PidFile)) {
    Write-Host ("未找到 {0}，没有需要停止的 PrismHub 本地服务。" -f $PidFile) -ForegroundColor DarkYellow
    return
}

$stopped = 0
$skipped = 0
$lines = Get-Content -LiteralPath $PidFile -ErrorAction SilentlyContinue

foreach ($line in $lines) {
    if ($line -notmatch '^\s*([A-Za-z0-9_-]+)\s*=\s*(\d+)\s*$') {
        continue
    }
    $name = $Matches[1]
    $procId = [int]$Matches[2]
    $proc = Get-Process -Id $procId -ErrorAction SilentlyContinue
    if ($null -eq $proc) {
        Write-Host ("  - {0}（PID {1}）已不在运行，跳过。" -f $name, $procId) -ForegroundColor DarkGray
        continue
    }

    # 安全校验：只结束预期类型的进程，避免 PID 被系统复用后误杀其他程序
    $pname = $proc.ProcessName.ToLowerInvariant()
    $expected = $true
    if ($name -eq 'authcenter') {
        $expected = ($pname -eq 'authcenter')
    } elseif ($name -eq 'web') {
        # python http.server 在 Windows 上的进程名可能是 python / python3 / py 等
        $expected = ($pname -match '^(python|py3?$|pypy)')
    }
    if (-not $expected) {
        Write-Host ("  - {0}（PID {1}）当前进程名为 {2}，与预期不符，已跳过以免误杀。" -f $name, $procId, $proc.ProcessName) -ForegroundColor Yellow
        $skipped = $skipped + 1
        continue
    }

    try {
        # 优先用 taskkill /T 连同子进程一起结束（若用 py -3 启动器，它会再派生真正的 python 进程）；
        # taskkill 失败或不可用时再回退到 Stop-Process 直接结束记录在案的 PID
        $prevEap = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try {
            & taskkill.exe /PID $procId /T /F | Out-Null
        } finally {
            $ErrorActionPreference = $prevEap
        }
        if ($null -ne (Get-Process -Id $procId -ErrorAction SilentlyContinue)) {
            Stop-Process -Id $procId -Force -ErrorAction SilentlyContinue
        }
        # 最多等待约 3 秒确认进程真正退出
        for ($i = 0; $i -lt 15; $i++) {
            if ($null -eq (Get-Process -Id $procId -ErrorAction SilentlyContinue)) {
                break
            }
            Start-Sleep -Milliseconds 200
        }
        if ($null -ne (Get-Process -Id $procId -ErrorAction SilentlyContinue)) {
            throw '进程仍在运行，可能需要管理员权限'
        }
        Write-Host ("  - 已停止 {0}（PID {1}，{2}）。" -f $name, $procId, $proc.ProcessName) -ForegroundColor Green
        $stopped = $stopped + 1
    } catch {
        Write-Host ("  - 停止 {0}（PID {1}）失败：{2}" -f $name, $procId, $_.Exception.Message) -ForegroundColor Red
        $skipped = $skipped + 1
    }
}

# 清理 PID 记录文件（数据与日志仍保留在 .runtime 目录中）
if (-not $KeepPidFile) {
    Remove-Item -LiteralPath $PidFile -Force -ErrorAction SilentlyContinue
}

if ($KeepPidFile) {
    Write-Host ("完成：已停止 {0} 个进程，跳过 {1} 个；按 -KeepPidFile 要求保留了 PID 文件。" -f $stopped, $skipped) -ForegroundColor Cyan
} else {
    Write-Host ("完成：已停止 {0} 个进程，跳过 {1} 个；PID 文件已清理。" -f $stopped, $skipped) -ForegroundColor Cyan
}
if (-not $KeepPidFile) {
    Write-Host ("（数据与密钥保留在 {0}，如需彻底重置请手动删除该目录。）" -f $RuntimeDir) -ForegroundColor DarkGray
}
