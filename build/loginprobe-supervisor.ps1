[CmdletBinding()]
param(
    [ValidateRange(0, 64)]
    [int]$ShardCount = 0,

    [string]$ExecutablePath = '',

    [string]$EnvironmentPath = '',

    [switch]$ValidateOnly
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'
$script:FleetLogPath = ''
$script:Utf8NoBom = New-Object Text.UTF8Encoding($false)
$script:FleetLogMaxFileBytes = 16MB
$script:FleetLogMaxTotalBytes = 64MB

function Write-RotatingLines {
    param(
        [string]$Path,
        [string[]]$Lines,
        [long]$MaxFileBytes,
        [long]$MaxTotalBytes
    )

    if ([string]::IsNullOrWhiteSpace($Path) -or $Lines.Count -eq 0) {
        return
    }
    $directory = [IO.Path]::GetDirectoryName($Path)
    [void][IO.Directory]::CreateDirectory($directory)
    $payload = ($Lines -join [Environment]::NewLine) + [Environment]::NewLine
    $payloadBytes = $script:Utf8NoBom.GetByteCount($payload)
    $currentSize = 0L
    if (Test-Path -LiteralPath $Path -PathType Leaf) {
        $currentSize = (Get-Item -LiteralPath $Path).Length
    }
    if ($currentSize -gt 0 -and ($currentSize + $payloadBytes) -gt $MaxFileBytes) {
        $baseName = [IO.Path]::GetFileNameWithoutExtension($Path)
        $extension = [IO.Path]::GetExtension($Path)
        $stamp = [DateTimeOffset]::Now.ToString('yyyyMMdd-HHmmss.fff')
        for ($sequence = 1; $sequence -le 9999; $sequence++) {
            $archive = Join-Path $directory ('{0}-{1}-{2:D3}{3}' -f $baseName, $stamp, $sequence, $extension)
            if (-not (Test-Path -LiteralPath $archive)) {
                Move-Item -LiteralPath $Path -Destination $archive
                break
            }
        }
    }
    [IO.File]::AppendAllText($Path, $payload, $script:Utf8NoBom)

    $base = [IO.Path]::GetFileNameWithoutExtension($Path)
    $extension = [IO.Path]::GetExtension($Path)
    $files = @(Get-ChildItem -LiteralPath $directory -File | Where-Object {
        $_.Extension -eq $extension -and ($_.BaseName -eq $base -or $_.BaseName.StartsWith($base + '-', [StringComparison]::OrdinalIgnoreCase))
    } | Sort-Object LastWriteTimeUtc, Name)
    $total = [long](($files | Measure-Object Length -Sum).Sum)
    foreach ($file in $files) {
        if ($total -le $MaxTotalBytes) {
            break
        }
        if ([string]::Equals($file.FullName, $Path, [StringComparison]::OrdinalIgnoreCase)) {
            continue
        }
        $length = $file.Length
        Remove-Item -LiteralPath $file.FullName -Force
        $total -= $length
    }
}

function ConvertTo-CsvField {
    param([object]$Value)

    if ($null -eq $Value) {
        return ''
    }
    $text = [string]$Value
    if ($text.IndexOfAny([char[]]",`r`n") -ge 0) {
        return '"' + $text.Replace('"', '""') + '"'
    }
    return $text
}

function Write-RotatingCsvRow {
    param(
        [string]$Path,
        [string[]]$Columns,
        [object[]]$Values,
        [long]$MaxFileBytes,
        [long]$MaxTotalBytes
    )

    $header = ($Columns | ForEach-Object { ConvertTo-CsvField $_ }) -join ','
    $row = ($Values | ForEach-Object { ConvertTo-CsvField $_ }) -join ','
    $currentSize = if (Test-Path -LiteralPath $Path -PathType Leaf) { (Get-Item -LiteralPath $Path).Length } else { 0L }
    $rowBytes = $script:Utf8NoBom.GetByteCount($row + [Environment]::NewLine)
    $lines = if ($currentSize -eq 0 -or ($currentSize + $rowBytes) -gt $MaxFileBytes) {
        @($header, $row)
    } else {
        @($row)
    }
    Write-RotatingLines -Path $Path -Lines $lines -MaxFileBytes $MaxFileBytes -MaxTotalBytes $MaxTotalBytes
}

function Write-FleetLog {
    param(
        [ValidateSet('INFO', 'NOTICE', 'WARN', 'ERROR')]
        [string]$Level,
        [string]$Message
    )

    $timestamp = [DateTimeOffset]::Now.ToString('yyyy-MM-ddTHH:mm:ss.fffzzz')
    $line = "{0} [{1}] {2}" -f $timestamp, $Level, $Message
    Write-Host $line
    if (-not [string]::IsNullOrWhiteSpace($script:FleetLogPath)) {
        try {
            Write-RotatingLines -Path $script:FleetLogPath -Lines @($line) -MaxFileBytes $script:FleetLogMaxFileBytes -MaxTotalBytes $script:FleetLogMaxTotalBytes
        } catch {
            # Console remains authoritative when the optional supervisor log is unavailable.
        }
    }
}

function Read-EnvironmentFile {
    param([string]$Path)

    $values = New-Object 'System.Collections.Generic.Dictionary[string,string]' ([StringComparer]::OrdinalIgnoreCase)
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw "Không tìm thấy file ENV: $Path"
    }
    $lineNumber = 0
    foreach ($raw in Get-Content -LiteralPath $Path -Encoding UTF8) {
        $lineNumber++
        $line = $raw.Trim()
        if (-not $line -or $line.StartsWith('#')) {
            continue
        }
        $separator = $line.IndexOf('=')
        if ($separator -lt 1) {
            throw "Dòng ENV $lineNumber không đúng định dạng KEY=VALUE."
        }
        $key = $line.Substring(0, $separator).Trim()
        if ($key -notmatch '^BOT_[A-Z0-9_]+$') {
            throw "Dòng ENV $lineNumber có khóa không hợp lệ: $key"
        }
        $values[$key] = $line.Substring($separator + 1).Trim()
    }
    return $values
}

function Get-Setting {
    param(
        [Collections.Generic.Dictionary[string,string]]$Values,
        [string]$Name,
        [string]$DefaultValue = ''
    )

    $processValue = [Environment]::GetEnvironmentVariable($Name, [EnvironmentVariableTarget]::Process)
    if (-not [string]::IsNullOrWhiteSpace($processValue)) {
        return $processValue.Trim()
    }
    $fileValue = ''
    if ($Values.TryGetValue($Name, [ref]$fileValue) -and -not [string]::IsNullOrWhiteSpace($fileValue)) {
        return $fileValue.Trim()
    }
    return $DefaultValue
}

function Get-IntegerSetting {
    param(
        [Collections.Generic.Dictionary[string,string]]$Values,
        [string]$Name,
        [int]$DefaultValue,
        [int]$Minimum,
        [int]$Maximum
    )

    $raw = Get-Setting -Values $Values -Name $Name -DefaultValue ([string]$DefaultValue)
    $parsed = 0
    if (-not [int]::TryParse($raw, [ref]$parsed) -or $parsed -lt $Minimum -or $parsed -gt $Maximum) {
        throw "$Name phải nằm trong khoảng $Minimum..$Maximum."
    }
    return $parsed
}

function Get-BooleanSetting {
    param(
        [Collections.Generic.Dictionary[string,string]]$Values,
        [string]$Name,
        [bool]$DefaultValue
    )

    $fallback = if ($DefaultValue) { 'true' } else { 'false' }
    $raw = (Get-Setting -Values $Values -Name $Name -DefaultValue $fallback).ToLowerInvariant()
    switch ($raw) {
        { $_ -in @('1', 'true', 'yes', 'on') } { return $true }
        { $_ -in @('0', 'false', 'no', 'off') } { return $false }
        default { throw "$Name phải là true hoặc false." }
    }
}

function Resolve-ConfiguredDirectory {
    param(
        [string]$Configured,
        [string]$Fallback,
        [string]$Root
    )

    $path = $Configured
    if ([string]::IsNullOrWhiteSpace($path)) {
        $path = $Fallback
    }
    if (-not [IO.Path]::IsPathRooted($path)) {
        $path = Join-Path $Root $path
    }
    return [IO.Path]::GetFullPath($path)
}

function Assert-BoundedFleetBudgets {
    param(
        [Collections.Generic.Dictionary[string,string]]$Values,
        [bool]$AllowUnbounded
    )

    if ($AllowUnbounded) {
        Write-FleetLog -Level WARN -Message 'Cho phép ngân sách packet không giới hạn theo cấu hình quản trị.'
        return
    }
    $pairs = @(
        @('BOT_PACKETS_PER_SECOND', 'BOT_PACKET_BURST', 600, 48),
        @('BOT_GS_PACKETS_PER_SECOND', 'BOT_GS_PACKET_BURST', 180, 16)
    )
    foreach ($pair in $pairs) {
        $rate = Get-IntegerSetting -Values $Values -Name $pair[0] -DefaultValue $pair[2] -Minimum 0 -Maximum 100000
        $burst = Get-IntegerSetting -Values $Values -Name $pair[1] -DefaultValue $pair[3] -Minimum 0 -Maximum 100000
        if ($rate -le 0 -or $burst -le 0) {
            throw ("Fleet nhiều process yêu cầu {0} và {1} đều lớn hơn 0; chỉ bật BOT_FLEET_ALLOW_UNBOUNDED khi đã chấp nhận rủi ro." -f $pair[0], $pair[1])
        }
    }
}

function Get-SystemPressure {
    try {
        $os = Get-CimInstance -ClassName Win32_OperatingSystem -ErrorAction Stop
        $processors = @(Get-CimInstance -ClassName Win32_Processor -ErrorAction Stop)
        $cpuValues = @($processors | ForEach-Object { [double]$_.LoadPercentage })
        $cpu = 0.0
        if ($cpuValues.Count -gt 0) {
            $cpu = ($cpuValues | Measure-Object -Average).Average
        }
        $totalMemoryMB = [math]::Round(([double]$os.TotalVisibleMemorySize / 1024.0), 1)
        $availableMemoryMB = [math]::Round(([double]$os.FreePhysicalMemory / 1024.0), 1)
        return [pscustomobject]@{
            TotalMemoryMB = $totalMemoryMB
            UsedMemoryMB = [math]::Round(($totalMemoryMB - $availableMemoryMB), 1)
            AvailableMemoryMB = $availableMemoryMB
            SystemCpuPercent = [math]::Round($cpu, 1)
            Available = $true
        }
    } catch {
        return [pscustomobject]@{
            TotalMemoryMB = 0.0
            UsedMemoryMB = 0.0
            AvailableMemoryMB = 0.0
            SystemCpuPercent = 0.0
            Available = $false
        }
    }
}

function Get-ObservedProcessNames {
    param([string]$Configured)

    $names = New-Object 'System.Collections.Generic.List[string]'
    $seen = New-Object 'System.Collections.Generic.HashSet[string]' ([StringComparer]::OrdinalIgnoreCase)
    foreach ($raw in $Configured.Split(',')) {
        $name = $raw.Trim()
        if ($name.EndsWith('.exe', [StringComparison]::OrdinalIgnoreCase)) {
            $name = $name.Substring(0, $name.Length - 4)
        }
        if ($name -match '^[A-Za-z0-9_.-]+$' -and $seen.Add($name)) {
            $names.Add($name)
        }
    }
    return $names.ToArray()
}

function Get-ObservedProcessMetrics {
    param(
        [string[]]$Names,
        [hashtable]$CpuState,
        [DateTimeOffset]$Now
    )

    $rows = New-Object 'System.Collections.Generic.List[object]'
    $aliveKeys = New-Object 'System.Collections.Generic.HashSet[string]' ([StringComparer]::OrdinalIgnoreCase)
    foreach ($name in $Names) {
        foreach ($process in @(Get-Process -Name $name -ErrorAction SilentlyContinue)) {
            try {
                $process.Refresh()
                $started = [DateTimeOffset]$process.StartTime
                $key = '{0}:{1}' -f $process.Id, $started.UtcTicks
                [void]$aliveKeys.Add($key)
                $cpuNow = $process.TotalProcessorTime
                $cpuPercent = 0.0
                if ($CpuState.ContainsKey($key)) {
                    $previous = $CpuState[$key]
                    $elapsed = ($Now - $previous.SampledAt).TotalSeconds
                    if ($elapsed -gt 0) {
                        $cpuDelta = ($cpuNow - $previous.CpuTime).TotalSeconds
                        $cpuPercent = [math]::Round(($cpuDelta / $elapsed / [Environment]::ProcessorCount) * 100.0, 1)
                    }
                }
                $CpuState[$key] = [pscustomobject]@{ CpuTime = $cpuNow; SampledAt = $Now }
                $rows.Add([pscustomobject]@{
                    Name = $process.ProcessName
                    Pid = $process.Id
                    CpuPercent = $cpuPercent
                    WorkingSetMB = [math]::Round($process.WorkingSet64 / 1MB, 1)
                    PrivateMemoryMB = [math]::Round($process.PrivateMemorySize64 / 1MB, 1)
                    Handles = $process.HandleCount
                    Threads = $process.Threads.Count
                    UptimeSeconds = [int][math]::Max(0, ($Now - $started).TotalSeconds)
                })
            } catch {
                continue
            }
        }
    }
    foreach ($key in @($CpuState.Keys)) {
        if (-not $aliveKeys.Contains([string]$key)) {
            $CpuState.Remove($key)
        }
    }
    return $rows.ToArray()
}

function Get-SafeManifestSettings {
    param([Collections.Generic.Dictionary[string,string]]$Values)

    $result = [ordered]@{}
    foreach ($key in @($Values.Keys | Sort-Object)) {
        if ($key -match '(?i)(PASSWORD|SECRET|TOKEN|CREDENTIAL|PRIVATE_KEY)') {
            $result[$key] = '<redacted>'
        } else {
            $result[$key] = $Values[$key]
        }
    }
    return $result
}

function Get-EffectiveEnvironmentValues {
    param([Collections.Generic.Dictionary[string,string]]$FileValues)

    $effective = New-Object 'System.Collections.Generic.Dictionary[string,string]' ([StringComparer]::OrdinalIgnoreCase)
    foreach ($entry in $FileValues.GetEnumerator()) {
        $effective[$entry.Key] = $entry.Value
    }
    foreach ($key in [Environment]::GetEnvironmentVariables([EnvironmentVariableTarget]::Process).Keys) {
        $name = [string]$key
        if ($name -match '^BOT_[A-Z0-9_]+$') {
            $effective[$name] = [string][Environment]::GetEnvironmentVariable($name, [EnvironmentVariableTarget]::Process)
        }
    }
    return $effective
}

function Get-FileManifestEntry {
    param([string]$Path)

    $item = Get-Item -LiteralPath $Path -ErrorAction Stop
    return [ordered]@{
        path = $item.FullName
        bytes = $item.Length
        modified_at = ([DateTimeOffset]$item.LastWriteTime).ToString('o')
        sha256 = (Get-FileHash -LiteralPath $item.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    }
}

function Get-TextSha256 {
    param([string]$Text)

    $algorithm = [Security.Cryptography.SHA256]::Create()
    try {
        $bytes = [Text.Encoding]::UTF8.GetBytes($Text)
        return ([BitConverter]::ToString($algorithm.ComputeHash($bytes)).Replace('-', '').ToLowerInvariant())
    } finally {
        $algorithm.Dispose()
    }
}

function Write-RunManifest {
    param(
        [string]$Path,
        [string]$RunId,
        [string]$Executable,
        [string]$EnvironmentFile,
        [Collections.Generic.Dictionary[string,string]]$EnvironmentValues,
        [int]$ShardCount,
        [string]$Affinity,
        [int]$AdminBasePort,
        [string]$LogRoot,
        [string]$CaptureRoot,
        [int]$MonitorSeconds,
        [string[]]$ObservedProcesses,
        [long]$RuntimeLogMaxFileBytes,
        [long]$RuntimeLogMaxTotalBytes,
        [long]$SupervisorLogMaxFileBytes,
        [long]$SupervisorLogMaxTotalBytes,
        [long]$MetricsMaxFileBytes,
        [long]$MetricsMaxTotalBytes,
        [long]$StderrMaxFileBytes,
        [long]$StderrMaxTotalBytes
    )

    $os = Get-CimInstance -ClassName Win32_OperatingSystem -ErrorAction SilentlyContinue
    $processors = @(Get-CimInstance -ClassName Win32_Processor -ErrorAction SilentlyContinue)
    $environmentItem = Get-Item -LiteralPath $EnvironmentFile -ErrorAction Stop
    $safeSettings = Get-SafeManifestSettings -Values $EnvironmentValues
    $settingsJson = $safeSettings | ConvertTo-Json -Depth 4 -Compress
    $shards = @()
    for ($index = 0; $index -lt $ShardCount; $index++) {
        $tag = 'shard-{0:D2}-of-{1:D2}' -f $index, $ShardCount
        $shards += [ordered]@{
            index = $index
            admin_port = $AdminBasePort + $index
            log_directory = Join-Path $LogRoot $tag
            runtime_log = Join-Path (Join-Path $LogRoot $tag) 'bots.log'
            stderr_log = Join-Path (Join-Path $LogRoot $tag) 'worker-stderr.log'
            resource_metrics = Join-Path (Join-Path $LogRoot $tag) 'resource-metrics.csv'
            capture_directory = Join-Path $CaptureRoot $tag
        }
    }
    $manifest = [ordered]@{
        schema_version = 1
        run_id = $RunId
        created_at = [DateTimeOffset]::Now.ToString('o')
        supervisor_pid = $PID
        executable = Get-FileManifestEntry -Path $Executable
        environment = [ordered]@{
            file = [ordered]@{
                path = $environmentItem.FullName
                bytes = $environmentItem.Length
                modified_at = ([DateTimeOffset]$environmentItem.LastWriteTime).ToString('o')
            }
            redacted_settings_sha256 = Get-TextSha256 -Text $settingsJson
            settings = $safeSettings
        }
        host = [ordered]@{
            computer_name = $env:COMPUTERNAME
            os_caption = if ($null -ne $os) { [string]$os.Caption } else { '' }
            os_version = if ($null -ne $os) { [string]$os.Version } else { '' }
            logical_processors = [Environment]::ProcessorCount
            processor_names = @($processors | ForEach-Object { [string]$_.Name })
            total_memory_mb = if ($null -ne $os) { [math]::Round(([double]$os.TotalVisibleMemorySize / 1024.0), 1) } else { 0 }
        }
        fleet = [ordered]@{
            shard_count = $ShardCount
            affinity = $Affinity
            admin_base_port = $AdminBasePort
            monitor_seconds = $MonitorSeconds
            observed_processes = $ObservedProcesses
        }
        paths = [ordered]@{
            root = [IO.Path]::GetDirectoryName($Path)
            fleet_supervisor_log = Join-Path $LogRoot 'fleet-supervisor.log'
            fleet_metrics = Join-Path $LogRoot 'fleet-metrics.csv'
            observed_process_metrics = Join-Path $LogRoot 'observed-process-metrics.csv'
            capture_root = $CaptureRoot
        }
        rotation = [ordered]@{
            runtime_log_max_file_mb = [math]::Round($RuntimeLogMaxFileBytes / 1MB, 1)
            runtime_log_max_total_mb = [math]::Round($RuntimeLogMaxTotalBytes / 1MB, 1)
            supervisor_log_max_file_mb = [math]::Round($SupervisorLogMaxFileBytes / 1MB, 1)
            supervisor_log_max_total_mb = [math]::Round($SupervisorLogMaxTotalBytes / 1MB, 1)
            metrics_max_file_mb = [math]::Round($MetricsMaxFileBytes / 1MB, 1)
            metrics_max_total_mb = [math]::Round($MetricsMaxTotalBytes / 1MB, 1)
            stderr_max_file_mb = [math]::Round($StderrMaxFileBytes / 1MB, 1)
            stderr_max_total_mb = [math]::Round($StderrMaxTotalBytes / 1MB, 1)
        }
        shards = $shards
    }
    [IO.File]::WriteAllText($Path, ($manifest | ConvertTo-Json -Depth 10), $script:Utf8NoBom)
}

function Test-LocalTcpPort {
    param(
        [int]$Port,
        [int]$TimeoutMilliseconds = 750
    )

    $client = New-Object Net.Sockets.TcpClient
    try {
        $pending = $client.BeginConnect('127.0.0.1', $Port, $null, $null)
        if (-not $pending.AsyncWaitHandle.WaitOne($TimeoutMilliseconds, $false)) {
            return $false
        }
        $client.EndConnect($pending)
        return $client.Connected
    } catch {
        return $false
    } finally {
        $client.Dispose()
    }
}

function Get-ShardArgument {
    param(
        [string]$CommandLine,
        [string]$Name,
        [int]$DefaultValue
    )

    $pattern = '(?i)(?:^|\s)--' + [regex]::Escape($Name) + '(?:=|\s+)(\d+)(?=\s|$)'
    $match = [regex]::Match($CommandLine, $pattern)
    if (-not $match.Success) {
        return $DefaultValue
    }
    return [int]$match.Groups[1].Value
}

function Get-StringArgument {
    param(
        [string]$CommandLine,
        [string]$Name,
        [string]$DefaultValue
    )

    $pattern = '(?i)(?:^|\s)--' + [regex]::Escape($Name) + '(?:=|\s+)([^\s"]+)(?=\s|$)'
    $match = [regex]::Match($CommandLine, $pattern)
    if (-not $match.Success) {
        return $DefaultValue
    }
    return $match.Groups[1].Value
}

function Find-ExistingWorkers {
    param(
        [string]$Executable,
        [int]$ExpectedCount,
        [string]$ExpectedAffinity,
        [int]$ExpectedAdminBasePort
    )

    $result = @{}
    $executableFull = [IO.Path]::GetFullPath($Executable)
    $name = [IO.Path]::GetFileName($executableFull).Replace("'", "''")
    $candidates = @(Get-CimInstance -ClassName Win32_Process -Filter "Name='$name'" -ErrorAction Stop)
    foreach ($candidate in $candidates) {
        if ([string]::IsNullOrWhiteSpace([string]$candidate.ExecutablePath)) {
            continue
        }
        if (-not [string]::Equals([IO.Path]::GetFullPath([string]$candidate.ExecutablePath), $executableFull, [StringComparison]::OrdinalIgnoreCase)) {
            continue
        }
        $commandLine = [string]$candidate.CommandLine
        if ($commandLine -match '(?i)--(?:machine-request|activation-request|help)(?:\s|$)') {
            continue
        }
        $count = Get-ShardArgument -CommandLine $commandLine -Name 'shard-count' -DefaultValue 1
        $index = Get-ShardArgument -CommandLine $commandLine -Name 'shard-index' -DefaultValue 0
        $affinity = (Get-StringArgument -CommandLine $commandLine -Name 'shard-affinity' -DefaultValue 'organization').ToLowerInvariant()
        $adminBasePort = Get-ShardArgument -CommandLine $commandLine -Name 'admin-base-port' -DefaultValue 18080
        if ($count -ne $ExpectedCount) {
            throw "Đã có loginprobe.exe cùng đường dẫn chạy shard-count=$count; supervisor từ chối tạo fleet shard-count=$ExpectedCount để tránh chồng ownership."
        }
        if ($affinity -ne $ExpectedAffinity) {
            throw "Process ID $($candidate.ProcessId) dùng shard-affinity=$affinity, khác cấu hình supervisor $ExpectedAffinity; không đổi ownership khi bot đang online."
        }
        if ($adminBasePort -ne $ExpectedAdminBasePort) {
            throw "Process ID $($candidate.ProcessId) dùng admin-base-port=$adminBasePort, khác cấu hình supervisor $ExpectedAdminBasePort; không trộn route giữa worker cũ và mới."
        }
        if ($index -lt 0 -or $index -ge $ExpectedCount) {
            throw "Process ID $($candidate.ProcessId) có shard-index=$index không hợp lệ."
        }
        if ($result.ContainsKey($index)) {
            throw "Có nhiều process cùng shard-index=$index; supervisor không kill tự động. Hãy kiểm tra thủ công trước khi chạy lại."
        }
        try {
            $result[$index] = Get-Process -Id ([int]$candidate.ProcessId) -ErrorAction Stop
        } catch {
            continue
        }
    }
    return $result
}

function New-WorkerProcess {
    param(
        [string]$Executable,
        [string]$WorkingDirectory,
        [int]$Index,
        [int]$Count,
        [string]$Affinity,
        [int]$AdminBasePort,
        [string]$LogRoot,
        [string]$CaptureRoot,
        [string]$RunId,
        [Collections.Generic.Dictionary[string,string]]$EffectiveEnvironment,
        [long]$StderrMaxFileBytes,
        [long]$StderrMaxTotalBytes
    )

    $tag = 'shard-{0:D2}-of-{1:D2}' -f $Index, $Count
    $workerLogDirectory = Join-Path $LogRoot $tag
    [void][IO.Directory]::CreateDirectory($workerLogDirectory)
    $stderrPath = Join-Path $workerLogDirectory 'worker-stderr.log'
    $startInfo = New-Object Diagnostics.ProcessStartInfo
    $startInfo.FileName = $Executable
    $startInfo.Arguments = '--shard-count {0} --shard-index {1} --shard-affinity {2} --admin-base-port {3}' -f $Count, $Index, $Affinity, $AdminBasePort
    $startInfo.WorkingDirectory = $WorkingDirectory
    $startInfo.UseShellExecute = $false
    $startInfo.CreateNoWindow = $true
    $startInfo.RedirectStandardError = $true
    foreach ($entry in $EffectiveEnvironment.GetEnumerator()) {
        $startInfo.EnvironmentVariables[$entry.Key] = $entry.Value
    }
    $startInfo.EnvironmentVariables['BOT_SHARD_COUNT'] = [string]$Count
    $startInfo.EnvironmentVariables['BOT_SHARD_INDEX'] = [string]$Index
    $startInfo.EnvironmentVariables['BOT_SHARD_AFFINITY'] = $Affinity
    $startInfo.EnvironmentVariables['BOT_ADMIN_BASE_PORT'] = [string]$AdminBasePort
    $startInfo.EnvironmentVariables['BOT_LOG_DIR'] = $workerLogDirectory
    $startInfo.EnvironmentVariables['BOT_CAPTURE_DIR'] = (Join-Path $CaptureRoot $tag)
    if (-not [string]::IsNullOrWhiteSpace($RunId)) {
        $startInfo.EnvironmentVariables['BOT_SOAK_RUN_ID'] = $RunId
    }

    $process = New-Object Diagnostics.Process
    $process.StartInfo = $startInfo
    try {
        if (-not $process.Start()) {
            throw "Windows từ chối khởi động $tag."
        }
    } catch {
        $process.Dispose()
        throw
    }
    $stderrQueue = New-Object 'Collections.Concurrent.ConcurrentQueue[string]'
    $sourceIdentifier = 'KiemThe.LoginProbe.Stderr.{0}.{1}' -f $process.Id, ([guid]::NewGuid().ToString('N'))
    $eventJob = $null
    try {
        $eventJob = Register-ObjectEvent -InputObject $process -EventName ErrorDataReceived -SourceIdentifier $sourceIdentifier -MessageData $stderrQueue -Action {
            if ($null -ne $EventArgs.Data) {
                $Event.MessageData.Enqueue([string]$EventArgs.Data)
            }
        }
        $process.BeginErrorReadLine()
    } catch {
        try { Unregister-Event -SourceIdentifier $sourceIdentifier -ErrorAction SilentlyContinue } catch { }
        if ($null -ne $eventJob) {
            try { Remove-Job -Job $eventJob -Force -ErrorAction SilentlyContinue } catch { }
        }
        try { $process.Kill() } catch { }
        try { [void]$process.WaitForExit(5000) } catch { }
        $process.Dispose()
        throw
    }
    $capture = [pscustomobject]@{
        Path = $stderrPath
        Queue = $stderrQueue
        EventJob = $eventJob
        SourceIdentifier = $sourceIdentifier
        MaxFileBytes = $StderrMaxFileBytes
        MaxTotalBytes = $StderrMaxTotalBytes
    }
    $process | Add-Member -MemberType NoteProperty -Name SupervisorErrorCapture -Value $capture
    return $process
}

function Drain-WorkerErrorCapture {
    param([Diagnostics.Process]$Process)

    if ($null -eq $Process) {
        return
    }
    $property = $Process.PSObject.Properties['SupervisorErrorCapture']
    if ($null -eq $property) {
        return
    }
    $capture = $property.Value
    $line = $null
    while ($capture.Queue.TryDequeue([ref]$line)) {
        Write-RotatingLines -Path $capture.Path -Lines @($line) -MaxFileBytes $capture.MaxFileBytes -MaxTotalBytes $capture.MaxTotalBytes
        $line = $null
    }
}

function Close-WorkerErrorCapture {
    param([Diagnostics.Process]$Process)

    if ($null -eq $Process) {
        return
    }
    $property = $Process.PSObject.Properties['SupervisorErrorCapture']
    if ($null -eq $property) {
        return
    }
    $capture = $property.Value
    try { $Process.CancelErrorRead() } catch { }
    try { Drain-WorkerErrorCapture -Process $Process } catch { }
    try { Unregister-Event -SourceIdentifier $capture.SourceIdentifier -ErrorAction SilentlyContinue } catch { }
    try { Remove-Job -Job $capture.EventJob -Force -ErrorAction SilentlyContinue } catch { }
}

function New-ShardState {
    param(
        [int]$Index,
        [Diagnostics.Process]$Process,
        [DateTimeOffset]$NextStartAt
    )

    return [pscustomobject]@{
        Index = $Index
        Process = $Process
        StartedAt = if ($null -ne $Process) { [DateTimeOffset]$Process.StartTime } else { [DateTimeOffset]::MinValue }
        NextStartAt = $NextStartAt
        Failures = 0
        RestartTimes = New-Object 'System.Collections.Generic.List[DateTimeOffset]'
        LastCpuTime = [TimeSpan]::Zero
        LastCpuSampleAt = [DateTimeOffset]::MinValue
        CpuPercent = 0.0
        MemoryMB = 0.0
        PrivateMemoryMB = 0.0
        Handles = 0
        Threads = 0
        StderrWarningSent = $false
    }
}

function Get-RestartDelaySeconds {
    param(
        [int]$Failures,
        [int]$Minimum,
        [int]$Maximum,
        [int]$Index
    )

    $power = [math]::Min([math]::Max($Failures - 1, 0), 20)
    $baseDelay = [math]::Min([double]$Maximum, [double]$Minimum * [math]::Pow(2.0, $power))
    $jitterMaximum = [math]::Max(1, [int][math]::Ceiling($baseDelay * 0.20))
    $jitter = Get-Random -Minimum 0 -Maximum ($jitterMaximum + 1)
    return [int][math]::Min($Maximum, $baseDelay + $jitter + ($Index % 3))
}

if ([string]::IsNullOrWhiteSpace($ExecutablePath)) {
    $ExecutablePath = Join-Path $PSScriptRoot 'loginprobe.exe'
}
$ExecutablePath = [IO.Path]::GetFullPath($ExecutablePath)
if (-not (Test-Path -LiteralPath $ExecutablePath -PathType Leaf)) {
    throw "Không tìm thấy executable: $ExecutablePath"
}
$runtimeRoot = [IO.Path]::GetDirectoryName($ExecutablePath)
if ([string]::IsNullOrWhiteSpace($EnvironmentPath)) {
    $EnvironmentPath = Join-Path $runtimeRoot 'loginprobe.env'
}
$EnvironmentPath = [IO.Path]::GetFullPath($EnvironmentPath)
$environmentValues = Read-EnvironmentFile -Path $EnvironmentPath
$effectiveEnvironment = Get-EffectiveEnvironmentValues -FileValues $environmentValues

if ($ShardCount -eq 0) {
    $ShardCount = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_SHARD_COUNT' -DefaultValue 2 -Minimum 1 -Maximum 64
}
$affinity = (Get-Setting -Values $environmentValues -Name 'BOT_SHARD_AFFINITY' -DefaultValue 'organization').ToLowerInvariant()
if ($affinity -notin @('organization', 'team')) {
    throw 'BOT_SHARD_AFFINITY phải là organization hoặc team.'
}
$adminBasePort = Get-IntegerSetting -Values $environmentValues -Name 'BOT_ADMIN_BASE_PORT' -DefaultValue 18080 -Minimum 1024 -Maximum 65535
if (($adminBasePort + $ShardCount - 1) -gt 65535) {
    throw 'BOT_ADMIN_BASE_PORT cộng số shard vượt quá cổng 65535.'
}

$startIntervalSeconds = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_START_INTERVAL_SECONDS' -DefaultValue 15 -Minimum 1 -Maximum 600
$shard0SettleSeconds = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_SHARD0_SETTLE_SECONDS' -DefaultValue 10 -Minimum 1 -Maximum 600
$monitorSeconds = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_MONITOR_SECONDS' -DefaultValue 10 -Minimum 2 -Maximum 300
$statusSeconds = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_STATUS_SECONDS' -DefaultValue 60 -Minimum 10 -Maximum 3600
$restartMinimumSeconds = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_RESTART_MIN_SECONDS' -DefaultValue 30 -Minimum 5 -Maximum 3600
$restartMaximumSeconds = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_RESTART_MAX_SECONDS' -DefaultValue 600 -Minimum $restartMinimumSeconds -Maximum 86400
$restartStableSeconds = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_RESTART_STABLE_SECONDS' -DefaultValue 600 -Minimum 60 -Maximum 86400
$restartWindowSeconds = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_RESTART_WINDOW_SECONDS' -DefaultValue 1800 -Minimum 60 -Maximum 86400
$restartMaximumPerWindow = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_RESTART_MAX_PER_WINDOW' -DefaultValue 4 -Minimum 1 -Maximum 100
$pressureRetrySeconds = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_PRESSURE_RETRY_SECONDS' -DefaultValue 30 -Minimum 5 -Maximum 3600
$pressureClearSeconds = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_PRESSURE_CLEAR_SECONDS' -DefaultValue 30 -Minimum 0 -Maximum 3600
$memoryReserveMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_MEMORY_RESERVE_MB' -DefaultValue 2048 -Minimum 256 -Maximum 1048576
$systemCpuCeiling = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_START_CPU_MAX_PERCENT' -DefaultValue 80 -Minimum 10 -Maximum 100
$processMemoryWarningMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_PROCESS_MEMORY_WARN_MB' -DefaultValue 1024 -Minimum 64 -Maximum 1048576
$fleetMemoryWarningMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_TOTAL_MEMORY_WARN_MB' -DefaultValue 4096 -Minimum 128 -Maximum 1048576
$allowUnbounded = Get-BooleanSetting -Values $environmentValues -Name 'BOT_FLEET_ALLOW_UNBOUNDED' -DefaultValue $false
$metricsEnabled = Get-BooleanSetting -Values $environmentValues -Name 'BOT_FLEET_METRICS_ENABLED' -DefaultValue $false
$fleetLogMaxFileMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_LOG_MAX_FILE_MB' -DefaultValue 16 -Minimum 1 -Maximum 4096
$fleetLogMaxTotalMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_LOG_MAX_TOTAL_MB' -DefaultValue 64 -Minimum $fleetLogMaxFileMB -Maximum 1048576
$metricsMaxFileMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_METRICS_MAX_FILE_MB' -DefaultValue 16 -Minimum 1 -Maximum 4096
$metricsMaxTotalMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_METRICS_MAX_TOTAL_MB' -DefaultValue 128 -Minimum $metricsMaxFileMB -Maximum 1048576
$stderrFleetMaxFileMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_STDERR_MAX_FILE_MB' -DefaultValue 32 -Minimum 1 -Maximum 4096
$stderrFleetMaxTotalMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_STDERR_MAX_TOTAL_MB' -DefaultValue 256 -Minimum $stderrFleetMaxFileMB -Maximum 1048576
$stderrMaxFileMB = [math]::Max(1, [math]::Floor($stderrFleetMaxFileMB / [double]$ShardCount))
$stderrMaxTotalMB = [math]::Max($stderrMaxFileMB, [math]::Floor($stderrFleetMaxTotalMB / [double]$ShardCount))
$soakEnabled = Get-BooleanSetting -Values $environmentValues -Name 'BOT_SOAK_ENABLED' -DefaultValue $false
$observedProcesses = Get-ObservedProcessNames -Configured (Get-Setting -Values $environmentValues -Name 'BOT_SOAK_OBSERVED_PROCESSES' -DefaultValue 'Gameserver,Gamecenter,Bishop,Goddess,S3Relay')
$runtimeLogMaxFileMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_LOG_MAX_FILE_MB' -DefaultValue 64 -Minimum 1 -Maximum 4096
$runtimeLogMaxTotalMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_LOG_MAX_TOTAL_MB' -DefaultValue 2048 -Minimum $runtimeLogMaxFileMB -Maximum 1048576
Assert-BoundedFleetBudgets -Values $environmentValues -AllowUnbounded $allowUnbounded

$script:FleetLogMaxFileBytes = [long]$fleetLogMaxFileMB * 1MB
$script:FleetLogMaxTotalBytes = [long]$fleetLogMaxTotalMB * 1MB
$metricsMaxFileBytes = [long]$metricsMaxFileMB * 1MB
$metricsMaxTotalBytes = [long]$metricsMaxTotalMB * 1MB
$stderrMaxFileBytes = [long]$stderrMaxFileMB * 1MB
$stderrMaxTotalBytes = [long]$stderrMaxTotalMB * 1MB

$runId = ''
$runManifestPath = ''
if ($soakEnabled) {
    $metricsEnabled = $true
    $runId = Get-Setting -Values $environmentValues -Name 'BOT_SOAK_RUN_ID'
    if ([string]::IsNullOrWhiteSpace($runId)) {
        $runId = [DateTimeOffset]::Now.ToString('yyyyMMdd-HHmmss') + '-' + $env:COMPUTERNAME
    }
    if ($runId.Length -gt 80 -or $runId -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]*$' -or $runId.Contains('..')) {
        throw 'BOT_SOAK_RUN_ID chỉ được dùng chữ, số, dấu chấm, gạch ngang/gạch dưới; tối đa 80 ký tự và không chứa "..".'
    }
    $runRoot = Resolve-ConfiguredDirectory -Configured (Get-Setting -Values $environmentValues -Name 'BOT_SOAK_RUN_ROOT') -Fallback 'soak-runs' -Root $runtimeRoot
    $logRoot = Join-Path $runRoot $runId
    $captureRoot = Join-Path $logRoot 'captures'
    $runManifestPath = Join-Path $logRoot 'run-manifest.json'
} else {
    $logRoot = Resolve-ConfiguredDirectory -Configured (Get-Setting -Values $environmentValues -Name 'BOT_LOG_DIR') -Fallback 'logs' -Root $runtimeRoot
    $captureRoot = Resolve-ConfiguredDirectory -Configured (Get-Setting -Values $environmentValues -Name 'BOT_CAPTURE_DIR') -Fallback 'captures' -Root $runtimeRoot
}

Write-FleetLog -Level INFO -Message ("Cấu hình hợp lệ: shards={0}, affinity={1}, admin_ports={2}..{3}, env={4}" -f $ShardCount, $affinity, $adminBasePort, ($adminBasePort + $ShardCount - 1), $EnvironmentPath)
Write-FleetLog -Level INFO -Message 'Ngân sách đăng nhập/packet trong ENV là trần toàn fleet và được runtime chia theo shard; supervisor không chia lần hai.'
if ($soakEnabled) {
    Write-FleetLog -Level INFO -Message ("Soak profile hợp lệ: run_id={0}, thư_mục={1}, metrics={2}s, process_quan_sát={3}." -f $runId, $logRoot, $monitorSeconds, ($observedProcesses -join ','))
}
if ($ValidateOnly) {
    Write-FleetLog -Level INFO -Message 'VALIDATION_OK; không khởi động process.'
    exit 0
}

if ($soakEnabled -and (Test-Path -LiteralPath $logRoot)) {
    throw "Thư mục soak đã tồn tại: $logRoot. Dùng BOT_SOAK_RUN_ID mới để không trộn bằng chứng giữa hai lượt chạy."
}
[void][IO.Directory]::CreateDirectory($logRoot)
[void][IO.Directory]::CreateDirectory($captureRoot)
$script:FleetLogPath = Join-Path $logRoot 'fleet-supervisor.log'
Write-FleetLog -Level INFO -Message ("Ghi nhật ký supervisor tại {0}; log bot/capture được tách thư mục theo shard." -f $script:FleetLogPath)

$mutexHash = [Security.Cryptography.SHA256]::Create().ComputeHash([Text.Encoding]::UTF8.GetBytes($ExecutablePath.ToLowerInvariant()))
$mutexSuffix = ([BitConverter]::ToString($mutexHash).Replace('-', '').Substring(0, 20))
$mutexName = 'Global\KiemThe.LoginProbe.Fleet.' + $mutexSuffix
try {
    $supervisorMutex = New-Object Threading.Mutex($false, $mutexName)
} catch [UnauthorizedAccessException] {
    $mutexName = 'Local\KiemThe.LoginProbe.Fleet.' + $mutexSuffix
    $supervisorMutex = New-Object Threading.Mutex($false, $mutexName)
    Write-FleetLog -Level WARN -Message 'Không tạo được mutex toàn máy; dùng mutex trong phiên Windows hiện tại. Named account lease vẫn chặn login trùng.'
}
$mutexOwned = $false
try {
    try {
        $mutexOwned = $supervisorMutex.WaitOne(0, $false)
    } catch [Threading.AbandonedMutexException] {
        $mutexOwned = $true
    }
    if (-not $mutexOwned) {
        throw 'Đã có một supervisor quản lý executable này; không khởi động supervisor thứ hai.'
    }

    $existingWorkers = Find-ExistingWorkers -Executable $ExecutablePath -ExpectedCount $ShardCount -ExpectedAffinity $affinity -ExpectedAdminBasePort $adminBasePort
    if ($soakEnabled -and $existingWorkers.Count -gt 0) {
        throw 'Soak run mới không nhận worker đã chạy sẵn vì không thể chứng minh đường dẫn log/ENV mà process cũ đã kế thừa. Hãy dừng fleet cũ có kiểm soát rồi dùng run_id mới.'
    }
    if ($soakEnabled) {
        $effectiveEnvironment['BOT_SOAK_RUN_ID'] = $runId
        $effectiveEnvironment['BOT_SOAK_ENABLED'] = 'true'
        Write-RunManifest -Path $runManifestPath -RunId $runId -Executable $ExecutablePath -EnvironmentFile $EnvironmentPath -EnvironmentValues $effectiveEnvironment `
            -ShardCount $ShardCount -Affinity $affinity -AdminBasePort $adminBasePort -LogRoot $logRoot -CaptureRoot $captureRoot `
            -MonitorSeconds $monitorSeconds -ObservedProcesses $observedProcesses `
            -RuntimeLogMaxFileBytes ([long]$runtimeLogMaxFileMB * 1MB) -RuntimeLogMaxTotalBytes ([long]$runtimeLogMaxTotalMB * 1MB) `
            -SupervisorLogMaxFileBytes $script:FleetLogMaxFileBytes -SupervisorLogMaxTotalBytes $script:FleetLogMaxTotalBytes `
            -MetricsMaxFileBytes $metricsMaxFileBytes -MetricsMaxTotalBytes $metricsMaxTotalBytes `
            -StderrMaxFileBytes $stderrMaxFileBytes -StderrMaxTotalBytes $stderrMaxTotalBytes
        Write-FleetLog -Level NOTICE -Message ("Đã khóa manifest cho lượt soak tại {0}." -f $runManifestPath)
    }
    $states = New-Object 'System.Collections.Generic.List[object]'
    $now = [DateTimeOffset]::Now
    for ($index = 0; $index -lt $ShardCount; $index++) {
        $existing = $null
        if ($existingWorkers.ContainsKey($index)) {
            $existing = $existingWorkers[$index]
            Write-FleetLog -Level NOTICE -Message ("Nhận quản lý worker đang sống: shard={0}/{1}, pid={2}; không đăng nhập lại hoặc rebalance." -f $index, $ShardCount, $existing.Id)
        }
        $states.Add((New-ShardState -Index $index -Process $existing -NextStartAt $now.AddSeconds($index * $startIntervalSeconds)))
    }

    $lastStartAt = [DateTimeOffset]::MinValue
    $lastMetricAt = [DateTimeOffset]::MinValue
    $lastStatusAt = [DateTimeOffset]::MinValue
    $healthySince = [DateTimeOffset]::MinValue
    $brokerReady = $false
    $metricsAvailableWarningSent = $false
    $metricsWriteWarningSent = $false
    $observedCpuState = @{}
    $fleetMetricsPath = Join-Path $logRoot 'fleet-metrics.csv'
    $observedMetricsPath = Join-Path $logRoot 'observed-process-metrics.csv'
    $systemPressure = Get-SystemPressure

    while ($true) {
        $now = [DateTimeOffset]::Now
        foreach ($state in $states) {
            if ($null -eq $state.Process) {
                continue
            }
            try {
                Drain-WorkerErrorCapture -Process $state.Process
            } catch {
                if (-not $state.StderrWarningSent) {
                    Write-FleetLog -Level WARN -Message ("Không ghi được stderr có rotation cho shard {0}: {1}" -f $state.Index, $_.Exception.Message)
                    $state.StderrWarningSent = $true
                }
            }
            $exited = $false
            try {
                $exited = $state.Process.HasExited
            } catch {
                $exited = $true
            }
            if (-not $exited) {
                continue
            }

            $exitCode = -1
            try { $exitCode = $state.Process.ExitCode } catch { }
            $uptimeSeconds = 0
            if ($state.StartedAt -ne [DateTimeOffset]::MinValue) {
                $uptimeSeconds = [int][math]::Max(0, ($now - $state.StartedAt).TotalSeconds)
            }
            if ($uptimeSeconds -ge $restartStableSeconds) {
                $state.Failures = 0
                $state.RestartTimes.Clear()
            }
            $state.Failures++
            $cutoff = $now.AddSeconds(-$restartWindowSeconds)
            for ($position = $state.RestartTimes.Count - 1; $position -ge 0; $position--) {
                if ($state.RestartTimes[$position] -lt $cutoff) {
                    $state.RestartTimes.RemoveAt($position)
                }
            }
            $state.RestartTimes.Add($now)
            $delay = Get-RestartDelaySeconds -Failures $state.Failures -Minimum $restartMinimumSeconds -Maximum $restartMaximumSeconds -Index $state.Index
            if ($state.RestartTimes.Count -gt $restartMaximumPerWindow) {
                $windowRelease = $state.RestartTimes[0].AddSeconds($restartWindowSeconds)
                $delay = [int][math]::Max($delay, ($windowRelease - $now).TotalSeconds)
                Write-FleetLog -Level ERROR -Message ("Shard {0}/{1} vượt {2} lần restart/{3}s; giữ nguyên ownership và cách ly tới {4}." -f $state.Index, $ShardCount, $restartMaximumPerWindow, $restartWindowSeconds, $windowRelease.ToString('o'))
            }
            $state.NextStartAt = $now.AddSeconds($delay)
            Write-FleetLog -Level WARN -Message ("Worker thoát: shard={0}/{1}, pid={2}, exit={3}, uptime={4}s, restart_sau={5}s." -f $state.Index, $ShardCount, $state.Process.Id, $exitCode, $uptimeSeconds, $delay)
            Close-WorkerErrorCapture -Process $state.Process
            $state.Process.Dispose()
            $state.Process = $null
            if ($state.Index -eq 0) {
                $brokerReady = $false
            }
            $state.CpuPercent = 0.0
            $state.MemoryMB = 0.0
            $state.PrivateMemoryMB = 0.0
            $state.Handles = 0
            $state.Threads = 0
        }

        if (($now - $lastMetricAt).TotalSeconds -ge $monitorSeconds) {
            $systemPressure = Get-SystemPressure
            $lastMetricAt = $now
            $fleetMemoryMB = 0.0
            $fleetCpuPercent = 0.0
            foreach ($state in $states) {
                if ($null -eq $state.Process) {
                    continue
                }
                try {
                    $state.Process.Refresh()
                    $state.MemoryMB = [math]::Round($state.Process.WorkingSet64 / 1MB, 1)
                    $state.PrivateMemoryMB = [math]::Round($state.Process.PrivateMemorySize64 / 1MB, 1)
                    $state.Handles = $state.Process.HandleCount
                    $state.Threads = $state.Process.Threads.Count
                    $fleetMemoryMB += $state.MemoryMB
                    $cpuNow = $state.Process.TotalProcessorTime
                    if ($state.LastCpuSampleAt -ne [DateTimeOffset]::MinValue) {
                        $elapsed = ($now - $state.LastCpuSampleAt).TotalSeconds
                        if ($elapsed -gt 0) {
                            $cpuDelta = ($cpuNow - $state.LastCpuTime).TotalSeconds
                            $state.CpuPercent = [math]::Round(($cpuDelta / $elapsed / [Environment]::ProcessorCount) * 100.0, 1)
                        }
                    }
                    $state.LastCpuTime = $cpuNow
                    $state.LastCpuSampleAt = $now
                    $fleetCpuPercent += $state.CpuPercent
                } catch {
                    continue
                }
            }

            if ($metricsEnabled) {
                try {
                    $metricTimestamp = $now.ToString('o')
                    $alive = @($states | Where-Object { $null -ne $_.Process }).Count
                    $totalMemoryText = if ($systemPressure.Available) { $systemPressure.TotalMemoryMB } else { '' }
                    $usedMemoryText = if ($systemPressure.Available) { $systemPressure.UsedMemoryMB } else { '' }
                    $availableMemoryText = if ($systemPressure.Available) { $systemPressure.AvailableMemoryMB } else { '' }
                    $systemCpuMetric = if ($systemPressure.Available) { $systemPressure.SystemCpuPercent } else { '' }
                    Write-RotatingCsvRow -Path $fleetMetricsPath `
                        -Columns @('timestamp','alive_shards','configured_shards','fleet_cpu_percent','fleet_working_set_mb','system_cpu_percent','system_memory_total_mb','system_memory_used_mb','system_memory_available_mb') `
                        -Values @($metricTimestamp,$alive,$ShardCount,[math]::Round($fleetCpuPercent,1),[math]::Round($fleetMemoryMB,1),$systemCpuMetric,$totalMemoryText,$usedMemoryText,$availableMemoryText) `
                        -MaxFileBytes $metricsMaxFileBytes -MaxTotalBytes $metricsMaxTotalBytes
                    foreach ($state in $states) {
                        $tag = 'shard-{0:D2}-of-{1:D2}' -f $state.Index, $ShardCount
                        $shardMetricsPath = Join-Path (Join-Path $logRoot $tag) 'resource-metrics.csv'
                        $pidValue = if ($null -ne $state.Process) { $state.Process.Id } else { '' }
                        $statusValue = if ($null -ne $state.Process) { 'alive' } else { 'stopped' }
                        $uptimeValue = if ($null -ne $state.Process -and $state.StartedAt -ne [DateTimeOffset]::MinValue) { [int][math]::Max(0, ($now - $state.StartedAt).TotalSeconds) } else { 0 }
                        Write-RotatingCsvRow -Path $shardMetricsPath `
                            -Columns @('timestamp','shard_index','shard_count','status','pid','cpu_percent','working_set_mb','private_memory_mb','handles','threads','uptime_seconds','failures') `
                            -Values @($metricTimestamp,$state.Index,$ShardCount,$statusValue,$pidValue,$state.CpuPercent,$state.MemoryMB,$state.PrivateMemoryMB,$state.Handles,$state.Threads,$uptimeValue,$state.Failures) `
                            -MaxFileBytes $metricsMaxFileBytes -MaxTotalBytes $metricsMaxTotalBytes
                    }
                    foreach ($observed in @(Get-ObservedProcessMetrics -Names $observedProcesses -CpuState $observedCpuState -Now $now)) {
                        Write-RotatingCsvRow -Path $observedMetricsPath `
                            -Columns @('timestamp','process_name','pid','cpu_percent','working_set_mb','private_memory_mb','handles','threads','uptime_seconds') `
                            -Values @($metricTimestamp,$observed.Name,$observed.Pid,$observed.CpuPercent,$observed.WorkingSetMB,$observed.PrivateMemoryMB,$observed.Handles,$observed.Threads,$observed.UptimeSeconds) `
                            -MaxFileBytes $metricsMaxFileBytes -MaxTotalBytes $metricsMaxTotalBytes
                    }
                } catch {
                    if (-not $metricsWriteWarningSent) {
                        Write-FleetLog -Level WARN -Message ("Không ghi được metric soak có rotation: {0}" -f $_.Exception.Message)
                        $metricsWriteWarningSent = $true
                    }
                }
            }

            $pressureReasons = New-Object 'System.Collections.Generic.List[string]'
            if ($systemPressure.Available) {
                if ($systemPressure.AvailableMemoryMB -lt $memoryReserveMB) {
                    $pressureReasons.Add(('RAM_trống={0}MB<{1}MB' -f $systemPressure.AvailableMemoryMB, $memoryReserveMB))
                }
                if ($systemPressure.SystemCpuPercent -gt $systemCpuCeiling) {
                    $pressureReasons.Add(('CPU_hệ_thống={0}%>{1}%' -f $systemPressure.SystemCpuPercent, $systemCpuCeiling))
                }
            } elseif (-not $metricsAvailableWarningSent) {
                Write-FleetLog -Level WARN -Message 'Không đọc được CPU/RAM hệ thống qua CIM; vẫn theo dõi CPU/RAM của worker và giữ stagger/backoff.'
                $metricsAvailableWarningSent = $true
            }
            if ($fleetMemoryMB -gt $fleetMemoryWarningMB) {
                $pressureReasons.Add(('RAM_fleet={0}MB>{1}MB' -f [math]::Round($fleetMemoryMB, 1), $fleetMemoryWarningMB))
            }
            foreach ($state in $states) {
                if ($state.MemoryMB -gt $processMemoryWarningMB) {
                    $pressureReasons.Add(('shard_{0}_RAM={1}MB>{2}MB' -f $state.Index, $state.MemoryMB, $processMemoryWarningMB))
                }
            }
            if ($pressureReasons.Count -eq 0) {
                if ($healthySince -eq [DateTimeOffset]::MinValue) {
                    $healthySince = $now
                }
            } else {
                $healthySince = [DateTimeOffset]::MinValue
                Write-FleetLog -Level WARN -Message ("Áp lực tài nguyên; không start/restart thêm worker, không kill worker đang online: {0}" -f ($pressureReasons -join ', '))
            }

            if (($now - $lastStatusAt).TotalSeconds -ge $statusSeconds) {
                $alive = @($states | Where-Object { $null -ne $_.Process }).Count
                $availableText = if ($systemPressure.Available) { [string]$systemPressure.AvailableMemoryMB } else { 'unknown' }
                $systemCpuText = if ($systemPressure.Available) { [string]$systemPressure.SystemCpuPercent } else { 'unknown' }
                Write-FleetLog -Level INFO -Message ("Trạng thái fleet: alive={0}/{1}, worker_cpu={2}%, worker_ram={3}MB, system_cpu={4}%, ram_trống={5}MB." -f $alive, $ShardCount, [math]::Round($fleetCpuPercent, 1), [math]::Round($fleetMemoryMB, 1), $systemCpuText, $availableText)
                $lastStatusAt = $now
            }
        }

        $healthyLongEnough = $healthySince -ne [DateTimeOffset]::MinValue -and ($now - $healthySince).TotalSeconds -ge $pressureClearSeconds
        foreach ($state in $states) {
            if ($null -ne $state.Process -or $now -lt $state.NextStartAt) {
                continue
            }
            if ($state.Index -gt 0) {
                $broker = $states[0]
                if ($null -eq $broker.Process) {
                    $brokerReady = $false
                } elseif (-not $brokerReady -and ($now - $broker.StartedAt).TotalSeconds -ge $shard0SettleSeconds) {
                    $brokerReady = Test-LocalTcpPort -Port $adminBasePort
                    if ($brokerReady) {
                        Write-FleetLog -Level INFO -Message ("Shard 0 đã mở broker/admin tại 127.0.0.1:{0}; cho phép start shard kế tiếp." -f $adminBasePort)
                    }
                }
                if (-not $brokerReady) {
                    $state.NextStartAt = $now.AddSeconds($pressureRetrySeconds)
                    break
                }
            }
            if (-not $healthyLongEnough) {
                $state.NextStartAt = $now.AddSeconds($pressureRetrySeconds)
                continue
            }
            if ($lastStartAt -ne [DateTimeOffset]::MinValue -and ($now - $lastStartAt).TotalSeconds -lt $startIntervalSeconds) {
                continue
            }
            try {
                $worker = New-WorkerProcess -Executable $ExecutablePath -WorkingDirectory $runtimeRoot -Index $state.Index -Count $ShardCount -Affinity $affinity -AdminBasePort $adminBasePort -LogRoot $logRoot -CaptureRoot $captureRoot -RunId $runId -EffectiveEnvironment $effectiveEnvironment -StderrMaxFileBytes $stderrMaxFileBytes -StderrMaxTotalBytes $stderrMaxTotalBytes
                $state.Process = $worker
                $state.StartedAt = $now
                $state.LastCpuTime = [TimeSpan]::Zero
                $state.LastCpuSampleAt = [DateTimeOffset]::MinValue
                $state.StderrWarningSent = $false
                $lastStartAt = $now
                Write-FleetLog -Level NOTICE -Message ("Đã start worker cố định: shard={0}/{1}, pid={2}, admin=127.0.0.1:{3}, stderr={4}." -f $state.Index, $ShardCount, $worker.Id, ($adminBasePort + $state.Index), $worker.SupervisorErrorCapture.Path)
            } catch {
                $state.Failures++
                $delay = Get-RestartDelaySeconds -Failures $state.Failures -Minimum $restartMinimumSeconds -Maximum $restartMaximumSeconds -Index $state.Index
                $state.NextStartAt = $now.AddSeconds($delay)
                Write-FleetLog -Level ERROR -Message ("Không start được shard {0}/{1}: {2}; thử lại sau {3}s." -f $state.Index, $ShardCount, $_.Exception.Message, $delay)
            }
            break
        }

        Start-Sleep -Milliseconds 1000
    }
} finally {
    Write-FleetLog -Level NOTICE -Message 'Supervisor dừng; các worker đang online không bị kill để tránh disconnect/login burst.'
    if ($mutexOwned) {
        try { $supervisorMutex.ReleaseMutex() } catch { }
    }
    $supervisorMutex.Dispose()
}
