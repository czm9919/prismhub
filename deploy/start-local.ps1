#requires -Version 5.1
<#
.SYNOPSIS
    PrismHub 本地一键启动（Windows / PS 5.1 兼容）。

.DESCRIPTION
    1) 编译并后台启动授权中心 authcenter（默认 127.0.0.1:8080），
       运行数据（authcenter.json、priv.key）放在 deploy/.runtime/；
    2) 用 Python 3 自带的 http.server 在 127.0.0.1:8898 托管静态站点，
       根目录为 prismhub 根，因此 /website/index.html、/console/index.html、/admin/index.html 都可访问；
    3) 把子进程 PID 写入 deploy/.runtime/pids.txt，供 stop-local.ps1 停止使用。

.PARAMETER NoWeb
    只启动授权中心，不启动静态站点服务（官网/控制台/运营后台改由 nginx 或 Docker 提供）。

.PARAMETER ApiPort
    授权中心监听端口，默认 8080。

.PARAMETER WebPort
    静态站点监听端口，默认 8898。

.PARAMETER Restart
    先调用 stop-local.ps1 停止已有实例，再重新启动。

.EXAMPLE
    .\start-local.ps1            # 默认启动授权中心 + 静态站点
    .\start-local.ps1 -Restart   # 先停止已有实例再启动
    .\start-local.ps1 -NoWeb     # 只启动授权中心
    若被执行策略拦截，请在命令行加 -ExecutionPolicy Bypass 参数运行本脚本。
#>
[CmdletBinding()]
param(
    [switch]$NoWeb,
    [int]$ApiPort = 8080,
    [int]$WebPort = 8898,
    [switch]$Restart
)

$ErrorActionPreference = 'Stop'
# 关闭 Invoke-WebRequest 的进度条，避免刷屏并提升轮询速度
$ProgressPreference = 'SilentlyContinue'

# ============================== 路径常量 ==============================
$DeployDir  = $PSScriptRoot
$RootDir    = Split-Path -Parent $DeployDir
$AuthDir    = Join-Path $RootDir 'authorization-center'
$LicenseDir = Join-Path (Join-Path $RootDir 'license') 'go'
$RuntimeDir = Join-Path $DeployDir '.runtime'
$ExePath    = Join-Path $RuntimeDir 'authcenter.exe'
$PidFile    = Join-Path $RuntimeDir 'pids.txt'
$StopScript = Join-Path $DeployDir 'stop-local.ps1'

# ============================== 工具函数 ==============================

# 判断本机 TCP 端口是否已有进程在监听（300ms 超时）
function Test-PortOpen {
    param(
        [int]$Port,
        [string]$TargetHost = '127.0.0.1'
    )
    $client = New-Object System.Net.Sockets.TcpClient
    try {
        $iar = $client.BeginConnect($TargetHost, $Port, $null, $null)
        if (-not $iar.AsyncWaitHandle.WaitOne(300, $false)) {
            return $false
        }
        $client.EndConnect($iar)
        return $true
    } catch {
        return $false
    } finally {
        $client.Close()
    }
}

# 用 HTTP GET 探测地址是否返回 2xx/3xx（PS 5.1 需 -UseBasicParsing，避免依赖 IE 引擎）
function Test-HttpOk {
    param(
        [string]$Url,
        [int]$TimeoutSec = 2
    )
    try {
        $resp = Invoke-WebRequest -Uri $Url -UseBasicParsing -TimeoutSec $TimeoutSec -ErrorAction Stop
        if ($resp.StatusCode -ge 200 -and $resp.StatusCode -lt 400) {
            return $true
        }
        return $false
    } catch {
        return $false
    }
}

# 读取 pids.txt：返回仍存活的记录（哈希表 name -> pid）
function Get-LivePidTable {
    $alive = @{}
    if (Test-Path -LiteralPath $PidFile) {
        $lines = Get-Content -LiteralPath $PidFile -ErrorAction SilentlyContinue
        foreach ($line in $lines) {
            if ($line -match '^\s*([A-Za-z0-9_-]+)\s*=\s*(\d+)\s*$') {
                $name = $Matches[1]
                $procId = [int]$Matches[2]
                $p = Get-Process -Id $procId -ErrorAction SilentlyContinue
                if ($null -ne $p) {
                    $alive[$name] = $procId
                }
            }
        }
    }
    return $alive
}

# 查找可用的 Python 3：返回 @{ Exe = 可执行文件; Args = 前缀参数 } 或 $null
function Find-Python {
    $oldEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        foreach ($cand in @('python', 'py', 'python3')) {
            $cmd = Get-Command $cand -ErrorAction SilentlyContinue
            if ($null -eq $cmd) {
                continue
            }
            if ($cand -eq 'py') {
                # Windows 的 py 启动器：用 -3 明确选择 Python 3
                & $cmd.Source -3 --version *> $null
                if ($LASTEXITCODE -eq 0) {
                    return @{ Exe = $cmd.Source; Args = @('-3') }
                }
            } else {
                & $cmd.Source --version *> $null
                if ($LASTEXITCODE -eq 0) {
                    return @{ Exe = $cmd.Source; Args = @() }
                }
            }
        }
    } finally {
        $ErrorActionPreference = $oldEap
    }
    return $null
}

# 打印中文访问地址与提示
function Show-Addresses {
    param(
        [int]$PortApi,
        [int]$PortWeb,
        [bool]$WebRunning
    )
    Write-Host ''
    Write-Host '==================== PrismHub 本地访问地址 ====================' -ForegroundColor Cyan
    if ($WebRunning) {
        Write-Host ("  官网        http://127.0.0.1:{0}/website/index.html" -f $PortWeb)
        Write-Host ("  用户控制台  http://127.0.0.1:{0}/console/index.html" -f $PortWeb)
        Write-Host ("  运营后台    http://127.0.0.1:{0}/admin/index.html" -f $PortWeb)
    } else {
        Write-Host '  （静态站点服务未运行：官网 / 控制台 / 运营后台暂不可访问）' -ForegroundColor DarkYellow
    }
    Write-Host ("  授权中心    http://127.0.0.1:{0}/api/health" -f $PortApi)
    Write-Host ("  网关公钥    http://127.0.0.1:{0}/public-key" -f $PortApi)
    Write-Host '----------------------------------------------------------------'
    Write-Host '  默认管理员  admin / admin123（仅本地演示用，生产环境务必修改！）' -ForegroundColor Yellow
    Write-Host ("  PID 记录    {0}" -f $PidFile)
    Write-Host ("  运行数据    {0}" -f $RuntimeDir)
    Write-Host '  停止服务    .\stop-local.ps1'
    Write-Host '================================================================' -ForegroundColor Cyan
}

# ============================== 主流程 ==============================

# 确保运行目录存在（放 authcenter.json、priv.key、日志与 pids.txt）
if (-not (Test-Path -LiteralPath $RuntimeDir)) {
    New-Item -ItemType Directory -Path $RuntimeDir -Force | Out-Null
}

# -Restart：先调用停止脚本（若存在），再重新启动
if ($Restart -and (Test-Path -LiteralPath $StopScript)) {
    Write-Host '[0/2] -Restart：先停止已有实例...' -ForegroundColor DarkCyan
    & $StopScript
}

# 读取已记录且仍存活的进程，避免重复启动（例如上次加 -NoWeb，这次想补起静态站点）
$alive = Get-LivePidTable
$authPid = 0
$webPid = 0
if ($alive.ContainsKey('authcenter')) { $authPid = [int]$alive['authcenter'] }
if ($alive.ContainsKey('web'))        { $webPid  = [int]$alive['web'] }

$authOut = Join-Path $RuntimeDir 'authcenter.out.log'
$authErr = Join-Path $RuntimeDir 'authcenter.err.log'
$webOut  = Join-Path $RuntimeDir 'web.out.log'
$webErr  = Join-Path $RuntimeDir 'web.err.log'

# ------------------------------ [1/2] 授权中心 ------------------------------
if ($authPid -gt 0) {
    Write-Host ("[1/2] 授权中心已在运行（PID {0}），跳过编译与启动。" -f $authPid) -ForegroundColor DarkCyan
} else {
    # 端口检查：若 8080 已被其他进程占用（比如手工启动过 authcenter.exe），明确报错而不是静默失败
    if (Test-PortOpen -Port $ApiPort) {
        Write-Host ("[错误] 端口 {0} 已被其他进程占用。请先结束占用该端口的进程（可能是手动启动的 authcenter.exe），或用 -ApiPort 指定其他端口。" -f $ApiPort) -ForegroundColor Red
        exit 1
    }

    # 检查 go 命令
    $goCmd = Get-Command go -ErrorAction SilentlyContinue
    if ($null -eq $goCmd) {
        Write-Host '[错误] 未找到 go 命令。请安装 Go 1.22+ 并加入 PATH 后重试（或改用 Docker：docker compose up --build -d）。' -ForegroundColor Red
        exit 1
    }

    # 判断是否需要重新编译：可执行文件不存在，或 authorization-center / license/go 下 .go、go.mod 有更新
    $needBuild = $true
    if (Test-Path -LiteralPath $ExePath) {
        $exeTime = (Get-Item -LiteralPath $ExePath).LastWriteTimeUtc
        $newerFiles = @()
        foreach ($srcDir in @($AuthDir, $LicenseDir)) {
            if (Test-Path -LiteralPath $srcDir) {
                $found = Get-ChildItem -LiteralPath $srcDir -Recurse -File -ErrorAction SilentlyContinue | Where-Object {
                    ($_.Extension -eq '.go' -or $_.Name -eq 'go.mod') -and ($_.LastWriteTimeUtc -gt $exeTime)
                }
                if ($null -ne $found) {
                    $newerFiles += @($found)
                }
            }
        }
        if ($newerFiles.Count -eq 0) {
            $needBuild = $false
        }
    }

    if ($needBuild) {
        Write-Host ("[1/2] 编译授权中心：go build -o {0} ." -f $ExePath)
        $buildExit = 0
        Push-Location -LiteralPath $AuthDir
        try {
            # PS 5.1 给原生程序传含空格参数时不会自动加引号，这里显式给输出路径加引号
            $quotedExe = '"' + $ExePath + '"'
            & go build -o $quotedExe .
            $buildExit = $LASTEXITCODE
        } finally {
            Pop-Location
        }
        if ($buildExit -ne 0) {
            Write-Host ("[错误] 授权中心编译失败（退出码 {0}），请检查 Go 环境与源码。" -f $buildExit) -ForegroundColor Red
            exit 1
        }
        Write-Host '[1/2] 编译完成。' -ForegroundColor Green
    } else {
        Write-Host '[1/2] 授权中心可执行文件已是最新，跳过编译。' -ForegroundColor DarkCyan
    }

    # 启动授权中心：工作目录设为 .runtime，参数用相对文件名，避免路径含空格时的参数拆分问题
    Write-Host ("[1/2] 启动授权中心：http://127.0.0.1:{0} ..." -f $ApiPort)
    $authArgs = @('-addr', "127.0.0.1:$ApiPort", '-store', 'authcenter.json', '-key', 'priv.key')
    $authProc = Start-Process -FilePath $ExePath -ArgumentList $authArgs -WorkingDirectory $RuntimeDir -WindowStyle Hidden -PassThru -RedirectStandardOutput $authOut -RedirectStandardError $authErr

    # 等待 /api/health 就绪（最多约 12 秒）
    $authOk = $false
    for ($i = 0; $i -lt 40; $i++) {
        Start-Sleep -Milliseconds 300
        if ($authProc.HasExited) {
            break
        }
        if (Test-HttpOk -Url ("http://127.0.0.1:{0}/api/health" -f $ApiPort)) {
            $authOk = $true
            break
        }
    }

    if (-not $authOk) {
        Write-Host '[错误] 授权中心未能就绪（进程提前退出或健康检查超时）。错误日志末尾：' -ForegroundColor Red
        if (Test-Path -LiteralPath $authErr) {
            $tail = Get-Content -LiteralPath $authErr -Tail 20 -ErrorAction SilentlyContinue
            foreach ($t in $tail) {
                Write-Host ('    ' + $t) -ForegroundColor DarkGray
            }
        }
        if (-not $authProc.HasExited) {
            Stop-Process -Id $authProc.Id -Force -ErrorAction SilentlyContinue
        }
        exit 1
    }

    $authPid = $authProc.Id
    Write-Host ("[1/2] 授权中心已就绪（PID {0}）。" -f $authPid) -ForegroundColor Green
}

# ------------------------------ [2/2] 静态站点 ------------------------------
if ($NoWeb) {
    Write-Host '[2/2] 已指定 -NoWeb，跳过静态站点服务（官网/控制台/运营后台请改用 nginx 或 Docker 提供）。' -ForegroundColor DarkYellow
} elseif ($webPid -gt 0) {
    Write-Host ("[2/2] 静态站点服务已在运行（PID {0}），跳过启动。" -f $webPid) -ForegroundColor DarkCyan
} elseif (Test-PortOpen -Port $WebPort) {
    Write-Host ("[警告] 端口 {0} 已被占用，跳过静态站点服务。可结束占用进程后加 -Restart 重试，或用 -WebPort 指定其他端口。" -f $WebPort) -ForegroundColor DarkYellow
    $webPid = 0
} else {
    $py = Find-Python
    if ($null -eq $py) {
        Write-Host '[警告] 未找到可用的 Python 3，跳过静态站点服务。' -ForegroundColor DarkYellow
        Write-Host ("        替代方案一：用 nginx 托管 prismhub 根目录 {0}（/website/index.html、/console/index.html、/admin/index.html）。" -f $RootDir) -ForegroundColor DarkGray
        Write-Host ("        替代方案二：安装 Docker Desktop 后执行  cd `"{0}`"; docker compose up --build -d" -f $DeployDir) -ForegroundColor DarkGray
        $webPid = 0
    } else {
        # 组装参数：py 启动器需要先加 -3；--directory 指向 prismhub 根，这样三个站点都能按子路径访问
        $webArgs = @()
        foreach ($a in $py.Args) {
            $webArgs += $a
        }
        # 组装参数串：--directory 指向 prismhub 根，这样 /website、/console、/admin 都能按子路径访问；
        # 路径显式加双引号，兼容项目放在含空格目录下的情况
        $webArgLine = '-m http.server ' + $WebPort + ' --bind 127.0.0.1 --directory "' + $RootDir + '"'
        if ($py.Args.Count -gt 0) {
            $webArgLine = ($py.Args -join ' ') + ' ' + $webArgLine
        }

        Write-Host ("[2/2] 启动静态站点服务：http://127.0.0.1:{0} ..." -f $WebPort)
        $webProc = Start-Process -FilePath $py.Exe -ArgumentList $webArgLine -WorkingDirectory $RootDir -WindowStyle Hidden -PassThru -RedirectStandardOutput $webOut -RedirectStandardError $webErr

        # 等待官网首页可访问（最多约 9 秒）
        $webOk = $false
        for ($i = 0; $i -lt 30; $i++) {
            Start-Sleep -Milliseconds 300
            if ($webProc.HasExited) {
                break
            }
            if (Test-HttpOk -Url ("http://127.0.0.1:{0}/website/index.html" -f $WebPort)) {
                $webOk = $true
                break
            }
        }

        if ($webOk) {
            $webPid = $webProc.Id
            Write-Host ("[2/2] 静态站点服务已就绪（PID {0}）。" -f $webPid) -ForegroundColor Green
        } else {
            Write-Host '[警告] 静态站点服务未能就绪，错误日志末尾如下：' -ForegroundColor DarkYellow
            if (Test-Path -LiteralPath $webErr) {
                $webTail = Get-Content -LiteralPath $webErr -Tail 10 -ErrorAction SilentlyContinue
                foreach ($t in $webTail) {
                    Write-Host ('    ' + $t) -ForegroundColor DarkGray
                }
            }
            if (-not $webProc.HasExited) {
                Stop-Process -Id $webProc.Id -Force -ErrorAction SilentlyContinue
            }
            $webPid = 0
        }
    }
}

# ------------------------------ 写入 PID 记录 ------------------------------
# 格式：每行 name=pid，stop-local.ps1 按此文件停止进程
$pidLines = @()
if ($authPid -gt 0) { $pidLines += ("authcenter={0}" -f $authPid) }
if ($webPid -gt 0)  { $pidLines += ("web={0}" -f $webPid) }
if ($pidLines.Count -gt 0) {
    Set-Content -LiteralPath $PidFile -Value $pidLines -Encoding Ascii
} else {
    Write-Host '[错误] 没有成功启动任何服务。' -ForegroundColor Red
    exit 1
}

# 打印中文访问地址、默认管理员与停止方式
Show-Addresses -PortApi $ApiPort -PortWeb $WebPort -WebRunning ($webPid -gt 0)
