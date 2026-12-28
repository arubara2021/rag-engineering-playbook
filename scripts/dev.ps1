#requires -Version 5.1
<#
.SYNOPSIS
    Runs the local walking skeleton: ml-api, ingestion-api, retrieval, orchestrator,
    gateway, and control-api. All state lives under data/ and logs under logs/.
.PARAMETER Action
    start (default), stop, restart, or status.
.PARAMETER Fresh
    With start/restart: stop services and delete data/ first.
.PARAMETER HealthTimeoutSeconds
    How long to wait for every /healthz to respond before giving up.
.EXAMPLE
    .\scripts\dev.ps1
    .\scripts\dev.ps1 -Action status
    .\scripts\dev.ps1 -Action restart -Fresh
#>
[CmdletBinding()]
param(
    [ValidateSet('start', 'stop', 'restart', 'status')]
    [string]$Action = 'start',
    [switch]$Fresh,
    [int]$HealthTimeoutSeconds = 40
)

$ErrorActionPreference = 'Stop'
$Root = Split-Path -Parent $PSScriptRoot
Set-Location $Root

$BinDir = Join-Path $Root 'bin'
$LogDir = Join-Path $Root 'logs'
$DataDir = Join-Path $Root 'data'
$PythonPath = @(
    (Join-Path $Root 'contracts\python'),
    (Join-Path $Root 'ingestion\src'),
    (Join-Path $Root 'ml\src'),
    (Join-Path $Root 'eval\src')
) -join ';'

$Services = @(
    @{
        Name    = 'ml-api'
        Kind    = 'python'
        Module  = 'rag_ml.api:app'
        AppDir  = 'ml/src'
        Port    = 8085
        Env     = @{}
    },
    @{
        Name    = 'ingestion-api'
        Kind    = 'python'
        Module  = 'rag_ingest.api:app'
        AppDir  = 'ingestion/src'
        Port    = 8084
        Env     = @{
            ML_API_URL               = 'http://127.0.0.1:8085'
            INDEX_BACKEND            = 'file'
            INDEX_FILE               = 'data/index.json'
            DOCUMENT_REGISTRY_FILE   = 'data/documents.json'
            INDEX_GEN                = '1'
        }
    },
    @{
        Name    = 'retrieval'
        Kind    = 'go'
        Binary  = 'retrieval.exe'
        Port    = 8081
        Env     = @{
            RETRIEVAL_ADDR  = '127.0.0.1:8081'
            INDEX_BACKEND   = 'file'
            INDEX_FILE      = 'data/index.json'
            INDEX_GEN       = '1'
            ML_API_URL      = 'http://127.0.0.1:8085'
        }
    },
    @{
        Name    = 'orchestrator'
        Kind    = 'go'
        Binary  = 'orchestrator.exe'
        Port    = 8082
        Env     = @{
            ORCHESTRATOR_ADDR = '127.0.0.1:8082'
            ML_API_URL        = 'http://127.0.0.1:8085'
            MIN_EVIDENCE_SCORE = '0.05'
        }
    },
    @{
        Name    = 'gateway'
        Kind    = 'go'
        Binary  = 'gateway.exe'
        Port    = 8080
        Env     = @{
            GATEWAY_ADDR       = '127.0.0.1:8080'
            RETRIEVAL_URL      = 'http://127.0.0.1:8081'
            ORCHESTRATOR_URL   = 'http://127.0.0.1:8082'
            CONTROL_URL        = 'http://127.0.0.1:8083'
            INDEX_GEN          = '1'
            CACHE_TTL_SECONDS  = '300'
            CACHE_MAX_ENTRIES  = '2048'
        }
    },
    @{
        Name    = 'control-api'
        Kind    = 'go'
        Binary  = 'control-api.exe'
        Port    = 8083
        Env     = @{
            CONTROL_ADDR         = '127.0.0.1:8083'
            CONTROL_STATE_FILE   = 'data/control/state.json'
            GATEWAY_URL          = 'http://127.0.0.1:8080'
            INGESTION_URL        = 'http://127.0.0.1:8084'
            EVAL_GOLDEN_DIR      = 'eval/golden'
            INDEX_VERSION        = '1'
        }
    }
)

function Get-PidFile([string]$Name) { return (Join-Path $LogDir "$Name.pid") }

function Test-Health([string]$Name, [int]$Port) {
    try {
        $response = Invoke-WebRequest -Uri "http://127.0.0.1:$Port/healthz" -UseBasicParsing -TimeoutSec 2
        return ($response.StatusCode -eq 200)
    }
    catch {
        return $false
    }
}

function Get-ProcessState([hashtable]$Service) {
    $pidFile = Get-PidFile $Service.Name
    $processId = $null
    if (Test-Path $pidFile) {
        $raw = (Get-Content $pidFile -ErrorAction SilentlyContinue | Select-Object -First 1)
        if ($raw -and [int]::TryParse($raw.Trim(), [ref]$processId)) {
            $process = Get-Process -Id $processId -ErrorAction SilentlyContinue
            if ($process) { return 'running' }
        }
    }
    if (Test-Health $Service.Name $Service.Port) { return 'unmanaged' }
    return 'stopped'
}

function Stop-Service([hashtable]$Service) {
    $pidFile = Get-PidFile $Service.Name
    if (Test-Path $pidFile) {
        $raw = (Get-Content $pidFile -ErrorAction SilentlyContinue | Select-Object -First 1)
        $processId = 0
        if ($raw -and [int]::TryParse($raw.Trim(), [ref]$processId)) {
            $process = Get-Process -Id $processId -ErrorAction SilentlyContinue
            if ($process) {
                & taskkill.exe /PID $processId /T /F *> $null
                Write-Host "[stop] $($Service.Name) (pid $processId)"
            }
        }
        Remove-Item -Force $pidFile -ErrorAction SilentlyContinue
    }
}

function Start-Service([hashtable]$Service) {
    $state = Get-ProcessState $Service
    if ($state -eq 'running') {
        Write-Host "[skip] $($Service.Name) already running on port $($Service.Port)"
        return
    }
    if ($state -eq 'unmanaged') {
        throw "Port $($Service.Port) is answering /healthz but no pid file exists for $($Service.Name). Stop the existing process first."
    }

    New-Item -ItemType Directory -Force -Path $LogDir | Out-Null
    New-Item -ItemType Directory -Force -Path $DataDir | Out-Null

    $env:PYTHONPATH = $PythonPath
    $env:PYTHONUNBUFFERED = '1'
    foreach ($key in $Service.Env.Keys) {
        Set-Item -Path "Env:$key" -Value $Service.Env[$key]
    }

    $stdout = Join-Path $LogDir "$($Service.Name).out.log"
    $stderr = Join-Path $LogDir "$($Service.Name).err.log"

    if ($Service.Kind -eq 'python') {
        $arguments = @(
            'run', 'uvicorn', $Service.Module,
            '--app-dir', $Service.AppDir,
            '--host', '127.0.0.1',
            '--port', [string]$Service.Port
        )
        $process = Start-Process -FilePath 'uv' -ArgumentList $arguments -WorkingDirectory $Root `
            -WindowStyle Hidden -PassThru -RedirectStandardOutput $stdout -RedirectStandardError $stderr
    }
    else {
        $binaryPath = Join-Path $BinDir $Service.Binary
        if (-not (Test-Path $binaryPath)) {
            throw "Missing $binaryPath. Run .\scripts\build.ps1 first."
        }
        $process = Start-Process -FilePath $binaryPath -WorkingDirectory $Root `
            -WindowStyle Hidden -PassThru -RedirectStandardOutput $stdout -RedirectStandardError $stderr
    }
    Set-Content -Path (Get-PidFile $Service.Name) -Value $process.Id -Encoding ASCII
    Write-Host "[start] $($Service.Name) pid=$($process.Id) port=$($Service.Port)"
}

switch ($Action) {
    'stop' {
        foreach ($service in @($Services[($Services.Count - 1)..0])) {
            Stop-Service $service
        }
        Write-Host '[stop] done'
    }
    'status' {
        foreach ($service in $Services) {
            $state = Get-ProcessState $service
            $health = if (Test-Health $service.Name $service.Port) { 'ok' } else { 'down' }
            Write-Host ("{0,-16} {1,-9} port {2,-5} health={3}" -f $service.Name, $state, $service.Port, $health)
        }
    }
    default {
        if ($Action -eq 'restart') {
            foreach ($service in @($Services[($Services.Count - 1)..0])) { Stop-Service $service }
        }
        if ($Fresh) {
            if (Test-Path $DataDir) {
                Remove-Item -Recurse -Force $DataDir
                Write-Host "[reset] removed data/"
            }
        }
        foreach ($service in $Services) { Start-Service $service }

        $deadline = (Get-Date).AddSeconds($HealthTimeoutSeconds)
        $pending = @($Services)
        while ($pending.Count -gt 0 -and (Get-Date) -lt $deadline) {
            $stillPending = @()
            foreach ($service in $pending) {
                if (-not (Test-Health $service.Name $service.Port)) { $stillPending += $service }
            }
            $pending = $stillPending
            if ($pending.Count -gt 0) { Start-Sleep -Milliseconds 300 }
        }
        if ($pending.Count -gt 0) {
            $names = ($pending | ForEach-Object { $_.Name }) -join ', '
            Write-Host "[error] services not healthy after $HealthTimeoutSeconds s: $names"
            Write-Host '[hint] check logs/*.err.log for details'
            exit 1
        }
        Write-Host '[ready] gateway http://127.0.0.1:8080  control http://127.0.0.1:8083  ingestion http://127.0.0.1:8084'
    }
}

