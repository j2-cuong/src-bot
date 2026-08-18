[CmdletBinding()]
param(
    [ValidateRange(0, 64)]
    [int]$ShardCount = 0,

    [string]$ExecutablePath = '',

    [string]$EnvironmentPath = '',

    # Trusted launch-time hard cap. This is deliberately not read from ENV so
    # editing a client-side key cannot silently change fleet admission.
    [ValidateRange(0, 960)]
    [int]$MaxActiveBots = 0,

    [switch]$ValidateOnly,

    # -Stop dừng mọi worker đang chạy rồi thoát, không start gì cả. Đây là cách
    # tắt fleet đúng: đóng cửa sổ .bat chỉ giết PowerShell, loginprobe.exe vẫn
    # sống vì nó không dùng chung console với cửa sổ đó.
    [switch]$Stop,

    # -LeaveWorkersRunning giữ hành vi cũ: supervisor thoát nhưng worker vẫn
    # online. Chỉ dùng khi CHỦ Ý restart supervisor mà không muốn bot rớt.
    [switch]$LeaveWorkersRunning,

    # Thời gian chờ worker tự thoát sau khi thấy cờ dừng, trước khi kill cứng.
    [ValidateRange(5, 600)]
    [int]$StopTimeoutSeconds = 90
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'
$script:FleetLogPath = ''
$script:WorkerJob = $null
$script:Utf8NoBom = New-Object Text.UTF8Encoding($false)
$script:FleetLogMaxFileBytes = 16MB
$script:FleetLogMaxTotalBytes = 64MB
$script:FleetDiagnosticDiskCeilingMB = 1024
$script:FleetDiagnosticHeadroomMB = 64
$script:FleetAggregateLogMaxTotalMB = $script:FleetDiagnosticDiskCeilingMB - $script:FleetDiagnosticHeadroomMB
$script:SupervisorMaxLineBytes = 256KB
$script:FleetLogFailureReported = $false
$script:ShutdownRequested = $false
$script:SensitiveBotSettingNamePattern = '(?i)(?:PASSWORD|PASSPHRASE|PASS|SECRET|TOKEN|PRIVATE_KEY|API_KEY|AUTH|CREDENTIAL|COOKIE|DSN)'
$script:AllowedEnvironmentPrefixes = @('BOT_LOG_', 'BOT_CAPTURE_')
$script:AllowedEnvironmentKeys = New-Object 'System.Collections.Generic.HashSet[string]' ([StringComparer]::OrdinalIgnoreCase)
foreach ($name in @(
    'BOT_DB_HOST', 'BOT_DB_PORT', 'BOT_DB_USER', 'BOT_DB_PASSWORD', 'BOT_DB_NAME',
    'BOT_GAMESERVER_DIR', 'BOT_LICENSE_DIR',
    'BOT_SHARD_COUNT', 'BOT_SHARD_INDEX', 'BOT_ADMIN_BASE_PORT',
    'BOT_GOMAXPROCS', 'BOT_GOMEMLIMIT_MB', 'BOT_SUPERVISOR_LOG_BUDGET_PER_SHARD',
    'BOT_FLEET_SHARD_COUNT', 'BOT_FLEET_START_INTERVAL_SECONDS',
    'BOT_FLEET_SHARD0_SETTLE_SECONDS', 'BOT_FLEET_MONITOR_SECONDS',
    'BOT_FLEET_STATUS_SECONDS', 'BOT_FLEET_RESTART_MIN_SECONDS',
    'BOT_FLEET_RESTART_MAX_SECONDS', 'BOT_FLEET_RESTART_STABLE_SECONDS',
    'BOT_FLEET_RESTART_WINDOW_SECONDS', 'BOT_FLEET_RESTART_MAX_PER_WINDOW',
    'BOT_FLEET_PRESSURE_RETRY_SECONDS', 'BOT_FLEET_PRESSURE_CLEAR_SECONDS',
    'BOT_FLEET_MEMORY_RESERVE_MB', 'BOT_FLEET_MAX_ACTIVE_BOTS',
    'BOT_FLEET_START_CPU_MAX_PERCENT', 'BOT_FLEET_PROCESS_MEMORY_WARN_MB',
    'BOT_FLEET_TOTAL_MEMORY_WARN_MB', 'BOT_GS_PRIVATE_MEMORY_START_MAX_MB',
    'BOT_FLEET_METRICS_ENABLED', 'BOT_FLEET_LOG_MAX_FILE_MB',
    'BOT_FLEET_LOG_MAX_TOTAL_MB', 'BOT_FLEET_METRICS_MAX_FILE_MB',
    'BOT_FLEET_METRICS_MAX_TOTAL_MB', 'BOT_FLEET_CONSOLE_QUEUE_LINES',
    'BOT_FLEET_STDOUT_MAX_FILE_MB', 'BOT_FLEET_STDOUT_MAX_TOTAL_MB',
    'BOT_FLEET_STDERR_MAX_FILE_MB', 'BOT_FLEET_STDERR_MAX_TOTAL_MB',
    'BOT_SOAK_ENABLED', 'BOT_SOAK_PROFILE', 'BOT_SOAK_EXPECTED_BOTS',
    'BOT_SOAK_RUN_ID', 'BOT_SOAK_RUN_ROOT', 'BOT_SOAK_DISK_RESERVE_MB',
    'BOT_SOAK_OBSERVED_PROCESSES'
)) {
    [void]$script:AllowedEnvironmentKeys.Add($name)
}

function Test-AllowedEnvironmentKey {
    param([string]$Name)

    if ($script:AllowedEnvironmentKeys.Contains($Name)) {
        return $true
    }
    foreach ($prefix in $script:AllowedEnvironmentPrefixes) {
        if ($Name.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) {
            return $true
        }
    }
    return $false
}

function Initialize-WindowsJobApi {
    if ('KiemThe.LoginProbe.NativeJob' -as [type]) {
        return
    }
    Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

namespace KiemThe.LoginProbe {
    public static class NativeJob {
        internal const int JobObjectExtendedLimitInformation = 9;
        internal const uint JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE = 0x00002000;

        [StructLayout(LayoutKind.Sequential)]
        internal struct IO_COUNTERS {
            internal ulong ReadOperationCount;
            internal ulong WriteOperationCount;
            internal ulong OtherOperationCount;
            internal ulong ReadTransferCount;
            internal ulong WriteTransferCount;
            internal ulong OtherTransferCount;
        }

        [StructLayout(LayoutKind.Sequential)]
        internal struct JOBOBJECT_BASIC_LIMIT_INFORMATION {
            internal long PerProcessUserTimeLimit;
            internal long PerJobUserTimeLimit;
            internal uint LimitFlags;
            internal UIntPtr MinimumWorkingSetSize;
            internal UIntPtr MaximumWorkingSetSize;
            internal uint ActiveProcessLimit;
            internal UIntPtr Affinity;
            internal uint PriorityClass;
            internal uint SchedulingClass;
        }

        [StructLayout(LayoutKind.Sequential)]
        internal struct JOBOBJECT_EXTENDED_LIMIT_INFORMATION {
            internal JOBOBJECT_BASIC_LIMIT_INFORMATION BasicLimitInformation;
            internal IO_COUNTERS IoInfo;
            internal UIntPtr ProcessMemoryLimit;
            internal UIntPtr JobMemoryLimit;
            internal UIntPtr PeakProcessMemoryUsed;
            internal UIntPtr PeakJobMemoryUsed;
        }

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        internal static extern SafeFileHandle CreateJobObject(IntPtr securityAttributes, string name);

        [DllImport("kernel32.dll", SetLastError = true)]
        [return: MarshalAs(UnmanagedType.Bool)]
        internal static extern bool SetInformationJobObject(
            SafeFileHandle job,
            int informationClass,
            IntPtr information,
            uint informationLength);

        [DllImport("kernel32.dll", SetLastError = true)]
        [return: MarshalAs(UnmanagedType.Bool)]
        internal static extern bool AssignProcessToJobObject(SafeFileHandle job, IntPtr process);

        public static SafeFileHandle CreateKillOnCloseJob() {
            SafeFileHandle job = CreateJobObject(IntPtr.Zero, null);
            if (job == null || job.IsInvalid) {
                throw new Win32Exception(Marshal.GetLastWin32Error(), "CreateJobObject failed");
            }
            JOBOBJECT_EXTENDED_LIMIT_INFORMATION information = new JOBOBJECT_EXTENDED_LIMIT_INFORMATION();
            information.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
            int size = Marshal.SizeOf(typeof(JOBOBJECT_EXTENDED_LIMIT_INFORMATION));
            IntPtr buffer = Marshal.AllocHGlobal(size);
            try {
                Marshal.StructureToPtr(information, buffer, false);
                if (!SetInformationJobObject(job, JobObjectExtendedLimitInformation, buffer, (uint)size)) {
                    int error = Marshal.GetLastWin32Error();
                    job.Dispose();
                    throw new Win32Exception(error, "SetInformationJobObject failed");
                }
            } finally {
                Marshal.FreeHGlobal(buffer);
            }
            return job;
        }

        public static void Assign(SafeFileHandle job, IntPtr processHandle) {
            if (job == null || job.IsInvalid || job.IsClosed) {
                throw new InvalidOperationException("Worker Job Object is not available.");
            }
            if (!AssignProcessToJobObject(job, processHandle)) {
                throw new Win32Exception(Marshal.GetLastWin32Error(), "AssignProcessToJobObject failed");
            }
        }
    }
}
'@
}

function New-WorkerJob {
    Initialize-WindowsJobApi
    return [KiemThe.LoginProbe.NativeJob]::CreateKillOnCloseJob()
}

function Add-WorkerToJob {
    param([Diagnostics.Process]$Process)

    # Không có Job Object là trạng thái HỢP LỆ: -LeaveWorkersRunning cố tình
    # không tạo job để worker sống sót qua lần supervisor này. Ném lỗi ở đây sẽ
    # làm hỏng luôn đường khởi động đó ngay ở worker đầu tiên. Cảnh báo đã được
    # ghi một lần lúc khởi động, nên ở đây chỉ việc bỏ qua.
    if ($null -eq $script:WorkerJob) {
        return
    }
    [KiemThe.LoginProbe.NativeJob]::Assign($script:WorkerJob, $Process.Handle)
}

function Limit-Utf8Line {
    param(
        [AllowEmptyString()]
        [string]$Line,
        [long]$MaximumBytes
    )

    if ($null -eq $Line) {
        return ''
    }
    if ($MaximumBytes -lt 64) {
        throw 'MaximumBytes is too small for a diagnostic line.'
    }
    if ($script:Utf8NoBom.GetByteCount($Line) -le $MaximumBytes) {
        return $Line
    }

    $suffix = ' diagnostic_line_truncated=true'
    $budget = $MaximumBytes - $script:Utf8NoBom.GetByteCount($suffix)
    $low = 0
    $high = $Line.Length
    while ($low -lt $high) {
        $middle = [int][math]::Ceiling(($low + $high) / 2.0)
        if ($script:Utf8NoBom.GetByteCount($Line.Substring(0, $middle)) -le $budget) {
            $low = $middle
        } else {
            $high = $middle - 1
        }
    }
    if ($low -gt 0 -and [char]::IsHighSurrogate($Line[$low - 1])) {
        $low--
    }
    return $Line.Substring(0, $low) + $suffix
}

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
    $lineCount = [math]::Max(1, $Lines.Count)
    $newlineBytes = $script:Utf8NoBom.GetByteCount([Environment]::NewLine)
    $perLineBudget = [long][math]::Floor(($MaxFileBytes - ($lineCount * $newlineBytes)) / [double]$lineCount)
    if ($perLineBudget -lt 64) {
        throw "Batch log có quá nhiều dòng cho giới hạn file: $Path"
    }
    $maximumLineBytes = [math]::Min($script:SupervisorMaxLineBytes, $perLineBudget)
    $boundedLines = @($Lines | ForEach-Object { Limit-Utf8Line -Line ([string]$_) -MaximumBytes $maximumLineBytes })
    $payload = ($boundedLines -join [Environment]::NewLine) + [Environment]::NewLine
    $payloadBytes = $script:Utf8NoBom.GetByteCount($payload)
    $currentSize = 0L
    if (Test-Path -LiteralPath $Path -PathType Leaf) {
        $currentSize = (Get-Item -LiteralPath $Path).Length
    }
    if ($currentSize -gt 0 -and ($currentSize + $payloadBytes) -gt $MaxFileBytes) {
        $baseName = [IO.Path]::GetFileNameWithoutExtension($Path)
        $extension = [IO.Path]::GetExtension($Path)
        $stamp = [DateTimeOffset]::Now.ToString('yyyyMMdd-HHmmss.fff')
        $rotated = $false
        for ($sequence = 1; $sequence -le 9999; $sequence++) {
            $archive = Join-Path $directory ('{0}-{1}-{2:D3}{3}' -f $baseName, $stamp, $sequence, $extension)
            if (-not (Test-Path -LiteralPath $archive)) {
                Move-Item -LiteralPath $Path -Destination $archive
                $rotated = $true
                break
            }
        }
        if (-not $rotated) {
            throw "Không tìm được tên archive trống để xoay log: $Path"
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
            if (-not $script:FleetLogFailureReported) {
                $script:FleetLogFailureReported = $true
                Write-Host ("{0} [ERROR] FLEET_LOG_WRITE_FAILED path={1} error={2}" -f $timestamp, $script:FleetLogPath, $_.Exception.Message)
            }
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
        if (-not (Test-AllowedEnvironmentKey -Name $key)) {
            Write-Warning "Bỏ qua khóa ENV không thuộc deployment/log ở dòng ${lineNumber}: $key"
            continue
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

function Clear-RuntimeLogDirectory {
    param(
        [string]$Path,
        [string]$Label
    )

    if ([string]::IsNullOrWhiteSpace($Path)) {
        return
    }
    $full = [IO.Path]::GetFullPath($Path)
    # Chặn xoá nhầm gốc ổ đĩa hoặc thư mục runtime (nơi chứa loginprobe.exe,
    # credentials và queue-state). Chỉ thư mục log/capture riêng mới được dọn.
    $volumeRoot = [IO.Path]::GetPathRoot($full)
    if ([string]::Equals($full.TrimEnd('\'), $volumeRoot.TrimEnd('\'), [StringComparison]::OrdinalIgnoreCase)) {
        Write-FleetLog -Level WARN -Message ("Bỏ qua dọn thư mục {0}: '{1}' là gốc ổ đĩa." -f $Label, $full)
        return
    }
    if (-not (Test-Path -LiteralPath $full)) {
        return
    }
    try {
        $entries = @(Get-ChildItem -LiteralPath $full -Force -ErrorAction Stop)
    } catch {
        Write-FleetLog -Level WARN -Message ("Không liệt kê được thư mục {0} '{1}': {2}" -f $Label, $full, $_.Exception.Message)
        return
    }
    if ($entries.Count -eq 0) {
        return
    }
    $removed = 0
    $freedBytes = [long]0
    $failed = 0
    foreach ($entry in $entries) {
        try {
            if ($entry.PSIsContainer) {
                $freedBytes += [long](Get-ChildItem -LiteralPath $entry.FullName -Force -Recurse -File -ErrorAction SilentlyContinue |
                    Measure-Object -Property Length -Sum).Sum
            } else {
                $freedBytes += [long]$entry.Length
            }
            Remove-Item -LiteralPath $entry.FullName -Recurse -Force -Confirm:$false -ErrorAction Stop
            $removed++
        } catch {
            # File đang bị worker của lần chạy trước giữ thì bỏ qua, không chặn khởi động.
            $failed++
        }
    }
    Write-FleetLog -Level INFO -Message ("Đã dọn thư mục {0} '{1}': xoá {2} mục (~{3}MB), bỏ qua {4} mục đang bị khoá." -f `
        $Label, $full, $removed, [math]::Round($freedBytes / 1MB, 1), $failed)
}

function Get-VolumeSpace {
    param([string]$Path)

    $volumeRoot = [IO.Path]::GetPathRoot([IO.Path]::GetFullPath($Path))
    if ([string]::IsNullOrWhiteSpace($volumeRoot)) {
        throw "Không xác định được volume chứa đường dẫn: $Path"
    }
    $drive = New-Object IO.DriveInfo($volumeRoot)
    if (-not $drive.IsReady) {
        throw "Volume chưa sẵn sàng: $volumeRoot"
    }
    return [pscustomobject]@{
        Root = $volumeRoot
        AvailableFreeBytes = [long]$drive.AvailableFreeSpace
        TotalBytes = [long]$drive.TotalSize
    }
}

function Assert-SoakSetting {
    param(
        [Collections.Generic.Dictionary[string,string]]$Values,
        [string]$Name,
        [string]$Expected
    )

    $actual = (Get-Setting -Values $Values -Name $Name).Trim().ToLowerInvariant()
    if ($actual -ne $Expected.ToLowerInvariant()) {
        throw ("Profile soak yêu cầu {0}={1}; giá trị hiện tại là '{2}'." -f $Name, $Expected, $actual)
    }
}

function Assert-SoakProfile {
    param(
        [Collections.Generic.Dictionary[string,string]]$Values,
        [string]$Profile,
        [int]$ExpectedBots,
        [int]$ShardCount
    )

    switch ($Profile) {
        'character-state-10' {
            if ($ExpectedBots -ne 10) {
                throw 'Profile character-state-10 yêu cầu BOT_SOAK_EXPECTED_BOTS=10.'
            }
            if ($ShardCount -gt 3) {
                throw 'Profile character-state-10 chỉ hỗ trợ tối đa 3 shard để BOT_LOG_SAMPLE_SIZE=32 bao phủ đủ cả 10 bot trong trường hợp phân bố lệch.'
            }
            foreach ($setting in @(
                @('BOT_LOG_TASK_TRANSITIONS', 'audit'),
                @('BOT_LOG_TASK', 'detail'),
                @('BOT_LOG_COMBAT', 'off'),
                @('BOT_LOG_ORG', 'detail'),
                @('BOT_LOG_ITEM', 'detail'),
                @('BOT_LOG_MOVEMENT', 'detail'),
                @('BOT_LOG_PACKET', 'off'),
                @('BOT_LOG_CONSOLE', 'summary'),
                @('BOT_LOG_QUEUE_LINES', '32768'),
                @('BOT_FLEET_CONSOLE_QUEUE_LINES', '1024'),
                @('BOT_LOG_SAMPLE_SIZE', '32'),
                @('BOT_LOG_SAMPLE_STATES', 'any'),
                @('BOT_CAPTURE_PHASE6', 'false')
            )) {
                Assert-SoakSetting -Values $Values -Name $setting[0] -Expected $setting[1]
            }
        }
        'character-state-300' {
            if ($ExpectedBots -ne 300) {
                throw 'Profile character-state-300 yêu cầu BOT_SOAK_EXPECTED_BOTS=300.'
            }
            foreach ($setting in @(
                @('BOT_LOG_TASK_TRANSITIONS', 'minimal'),
                @('BOT_LOG_TASK', 'summary'),
                @('BOT_LOG_COMBAT', 'off'),
                @('BOT_LOG_ORG', 'summary'),
                @('BOT_LOG_ITEM', 'summary'),
                @('BOT_LOG_MOVEMENT', 'summary'),
                @('BOT_LOG_PACKET', 'off'),
                @('BOT_LOG_CONSOLE', 'summary'),
                @('BOT_LOG_QUEUE_LINES', '8192'),
                @('BOT_FLEET_CONSOLE_QUEUE_LINES', '1024'),
                @('BOT_LOG_SAMPLE_SIZE', '8'),
                @('BOT_CAPTURE_PHASE6', 'false'),
                @('BOT_CAPTURE_SLOTS', '1'),
                @('BOT_CAPTURE_STATES', 'lifecycle:login_sync')
            )) {
                Assert-SoakSetting -Values $Values -Name $setting[0] -Expected $setting[1]
            }
            $sampleStates = ',' + (Get-Setting -Values $Values -Name 'BOT_LOG_SAMPLE_STATES').ToUpperInvariant().Replace(' ', '') + ','
            foreach ($required in @('TASK:FAILED_SAFE', 'TASK:FAILED_RETRYABLE', 'LIFECYCLE:DEAD', 'LIFECYCLE:REVIVING')) {
                if (-not $sampleStates.Contains(',' + $required + ',')) {
                    throw "Profile character-state-300 thiếu state lấy mẫu bắt buộc: $required"
                }
            }
            if ($sampleStates.Contains(',ANY,')) {
                throw 'Profile character-state-300 không cho BOT_LOG_SAMPLE_STATES=ANY vì sẽ khuếch đại detail ở tải 300 bot.'
            }
        }
        default {
            throw "BOT_SOAK_PROFILE không hỗ trợ: $Profile. Dùng character-state-10 hoặc character-state-300."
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
        if ($key -match $script:SensitiveBotSettingNamePattern) {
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
        if ($name -match '^BOT_[A-Z0-9_]+$' -and (Test-AllowedEnvironmentKey -Name $name)) {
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
        [string]$Profile,
        [int]$ExpectedBots,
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
        [long]$StdoutMaxFileBytes,
        [long]$StdoutMaxTotalBytes,
        [long]$StderrMaxFileBytes,
        [long]$StderrMaxTotalBytes,
        [long]$CaptureMaxFileBytes,
        [long]$CaptureMaxTotalBytes,
        [string]$VolumeRoot,
        [long]$FreeDiskBytesAtStart,
        [int]$DiskReserveMB
    )

    $os = Get-CimInstance -ClassName Win32_OperatingSystem -ErrorAction SilentlyContinue
    $processors = @(Get-CimInstance -ClassName Win32_Processor -ErrorAction SilentlyContinue)
    $environmentItem = Get-Item -LiteralPath $EnvironmentFile -ErrorAction Stop
    $safeSettings = Get-SafeManifestSettings -Values $EnvironmentValues
    $settingsJson = $safeSettings | ConvertTo-Json -Depth 4 -Compress
    $metricsStreamCount = $ShardCount + 2
    $runtimeLogsUnlimited = $RuntimeLogMaxTotalBytes -eq 0
    $aggregateLogMaxTotalBytes = ($RuntimeLogMaxTotalBytes * $ShardCount) + $SupervisorLogMaxTotalBytes + `
        ($MetricsMaxTotalBytes * $metricsStreamCount) + ($StdoutMaxTotalBytes * $ShardCount) + `
        ($StderrMaxTotalBytes * $ShardCount) + `
        $CaptureMaxTotalBytes
    $shards = @()
    for ($index = 0; $index -lt $ShardCount; $index++) {
        $tag = 'shard-{0:D2}-of-{1:D2}' -f $index, $ShardCount
        $shards += [ordered]@{
            index = $index
            admin_port = $AdminBasePort + $index
            log_directory = Join-Path $LogRoot $tag
            runtime_log = Join-Path (Join-Path $LogRoot $tag) 'bots.log'
            stdout_log = Join-Path (Join-Path $LogRoot $tag) 'worker-stdout.log'
            stderr_log = Join-Path (Join-Path $LogRoot $tag) 'worker-stderr.log'
            resource_metrics = Join-Path (Join-Path $LogRoot $tag) 'resource-metrics.csv'
            capture_directory = Join-Path $CaptureRoot $tag
        }
    }
    $manifest = [ordered]@{
        schema_version = 2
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
        uat = [ordered]@{
            profile = $Profile
            expected_bots = $ExpectedBots
            logging = [ordered]@{
                task_transitions = Get-Setting -Values $EnvironmentValues -Name 'BOT_LOG_TASK_TRANSITIONS'
                task = Get-Setting -Values $EnvironmentValues -Name 'BOT_LOG_TASK'
                packet = Get-Setting -Values $EnvironmentValues -Name 'BOT_LOG_PACKET'
                combat = Get-Setting -Values $EnvironmentValues -Name 'BOT_LOG_COMBAT'
                organization = Get-Setting -Values $EnvironmentValues -Name 'BOT_LOG_ORG'
                item = Get-Setting -Values $EnvironmentValues -Name 'BOT_LOG_ITEM'
                movement = Get-Setting -Values $EnvironmentValues -Name 'BOT_LOG_MOVEMENT'
                console = Get-Setting -Values $EnvironmentValues -Name 'BOT_LOG_CONSOLE'
                runtime_queue_lines_per_shard = Get-Setting -Values $EnvironmentValues -Name 'BOT_LOG_QUEUE_LINES'
                supervisor_console_queue_lines_per_stream = Get-Setting -Values $EnvironmentValues -Name 'BOT_FLEET_CONSOLE_QUEUE_LINES'
                sample_size_fleet = Get-Setting -Values $EnvironmentValues -Name 'BOT_LOG_SAMPLE_SIZE'
                sample_states = Get-Setting -Values $EnvironmentValues -Name 'BOT_LOG_SAMPLE_STATES'
                capture_enabled = Get-Setting -Values $EnvironmentValues -Name 'BOT_CAPTURE_PHASE6'
                capture_slots_fleet = Get-Setting -Values $EnvironmentValues -Name 'BOT_CAPTURE_SLOTS'
                capture_states = Get-Setting -Values $EnvironmentValues -Name 'BOT_CAPTURE_STATES'
            }
        }
        storage = [ordered]@{
            volume_root = $VolumeRoot
            free_bytes_at_start = $FreeDiskBytesAtStart
            free_mb_at_start = [math]::Round($FreeDiskBytesAtStart / 1MB, 1)
            required_free_mb_at_start = $script:FleetDiagnosticDiskCeilingMB + $DiskReserveMB
            post_run_reserve_mb = $DiskReserveMB
        }
        paths = [ordered]@{
            root = [IO.Path]::GetDirectoryName($Path)
            fleet_supervisor_log = Join-Path $LogRoot 'fleet-supervisor.log'
            fleet_metrics = Join-Path $LogRoot 'fleet-metrics.csv'
            observed_process_metrics = Join-Path $LogRoot 'observed-process-metrics.csv'
            capture_root = $CaptureRoot
        }
        rotation = [ordered]@{
            aggregate_log_max_total_mb = [math]::Round($aggregateLogMaxTotalBytes / 1MB, 1)
            aggregate_excludes_unlimited_runtime_logs = $runtimeLogsUnlimited
            aggregate_content_ceiling_mb = $script:FleetAggregateLogMaxTotalMB
            diagnostic_disk_ceiling_mb = $script:FleetDiagnosticDiskCeilingMB
            filesystem_overhead_headroom_mb = $script:FleetDiagnosticHeadroomMB
            runtime_stream_count = $ShardCount
            runtime_log_max_file_mb = [math]::Round($RuntimeLogMaxFileBytes / 1MB, 1)
            runtime_log_max_total_mb = [math]::Round($RuntimeLogMaxTotalBytes / 1MB, 1)
            runtime_log_retention = if ($runtimeLogsUnlimited) { 'unlimited' } else { 'size_capped' }
            supervisor_log_max_file_mb = [math]::Round($SupervisorLogMaxFileBytes / 1MB, 1)
            supervisor_log_max_total_mb = [math]::Round($SupervisorLogMaxTotalBytes / 1MB, 1)
            metrics_stream_count = $metricsStreamCount
            metrics_max_file_mb = [math]::Round($MetricsMaxFileBytes / 1MB, 1)
            metrics_max_total_mb = [math]::Round($MetricsMaxTotalBytes / 1MB, 1)
            stdout_stream_count = $ShardCount
            stdout_max_file_mb = [math]::Round($StdoutMaxFileBytes / 1MB, 1)
            stdout_max_total_mb = [math]::Round($StdoutMaxTotalBytes / 1MB, 1)
            stderr_stream_count = $ShardCount
            stderr_max_file_mb = [math]::Round($StderrMaxFileBytes / 1MB, 1)
            stderr_max_total_mb = [math]::Round($StderrMaxTotalBytes / 1MB, 1)
            capture_stream_count = $ShardCount
            capture_max_file_mb = [math]::Round($CaptureMaxFileBytes / 1MB, 1)
            capture_max_total_mb = [math]::Round($CaptureMaxTotalBytes / 1MB, 1)
        }
        shards = $shards
    }
    $manifestBytes = $script:Utf8NoBom.GetBytes(($manifest | ConvertTo-Json -Depth 10))
    $stream = [IO.File]::Open($Path, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::Read)
    try {
        $stream.Write($manifestBytes, 0, $manifestBytes.Length)
        $stream.Flush($true)
    } finally {
        $stream.Dispose()
    }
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

function Get-RequiredWorkerArgument {
    param(
        [string]$CommandLine,
        [string]$Name,
        [int]$ProcessId
    )

    $escapedName = [regex]::Escape($Name)
    $occurrences = [regex]::Matches($CommandLine, '(?i)(?:^|\s)--' + $escapedName + '(?==|\s|$)')
    if ($occurrences.Count -ne 1) {
        throw "Process ID $ProcessId must contain exactly one explicit --$Name argument; found $($occurrences.Count)."
    }
    $matches = [regex]::Matches($CommandLine,
        '(?i)(?:^|\s)--' + $escapedName + '(?:=|\s+)(?:"([^"]+)"|([^\s"]+))(?=\s|$)')
    if ($matches.Count -ne 1) {
        throw "Process ID $ProcessId has an invalid --$Name argument."
    }
    if ($matches[0].Groups[1].Success) {
        return $matches[0].Groups[1].Value
    }
    return $matches[0].Groups[2].Value
}

function Get-RequiredWorkerIntegerArgument {
    param(
        [string]$CommandLine,
        [string]$Name,
        [int]$ProcessId
    )

    $raw = Get-RequiredWorkerArgument -CommandLine $CommandLine -Name $Name -ProcessId $ProcessId
    $value = 0
    if (-not [int]::TryParse($raw, [ref]$value)) {
        throw "Process ID $ProcessId has a non-integer --$Name value '$raw'."
    }
    return $value
}

function Get-OptionalWorkerArgument {
    param(
        [string]$CommandLine,
        [string]$Name,
        [int]$ProcessId
    )

    $escapedName = [regex]::Escape($Name)
    $occurrences = [regex]::Matches($CommandLine, '(?i)(?:^|\s)--' + $escapedName + '(?==|\s|$)')
    if ($occurrences.Count -eq 0) {
        return $null
    }
    if ($occurrences.Count -ne 1) {
        throw "Process ID $ProcessId must contain at most one explicit --$Name argument; found $($occurrences.Count)."
    }
    return Get-RequiredWorkerArgument -CommandLine $CommandLine -Name $Name -ProcessId $ProcessId
}

function Find-ExistingWorkers {
    param(
        [string]$Executable,
        [int]$ExpectedCount,
        [int]$ExpectedAdminBasePort,
        [int]$ExpectedMaxActiveBots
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
        $count = Get-RequiredWorkerIntegerArgument -CommandLine $commandLine -Name 'shard-count' -ProcessId ([int]$candidate.ProcessId)
        $index = Get-RequiredWorkerIntegerArgument -CommandLine $commandLine -Name 'shard-index' -ProcessId ([int]$candidate.ProcessId)
        $adminBasePort = Get-RequiredWorkerIntegerArgument -CommandLine $commandLine -Name 'admin-base-port' -ProcessId ([int]$candidate.ProcessId)
        $maxActiveBots = Get-RequiredWorkerIntegerArgument -CommandLine $commandLine -Name 'fleet-max-active-bots' -ProcessId ([int]$candidate.ProcessId)
        $legacyAffinity = Get-OptionalWorkerArgument -CommandLine $commandLine -Name 'shard-affinity' -ProcessId ([int]$candidate.ProcessId)
        if ($null -ne $legacyAffinity -and $legacyAffinity -ne 'organization') {
            throw "Process ID $($candidate.ProcessId) dùng shard-affinity=$legacyAffinity; supervisor chỉ nhận organization để không tách Gia tộc/Bang hội/đội liên quan."
        }
        if ($count -ne $ExpectedCount) {
            throw "Đã có loginprobe.exe cùng đường dẫn chạy shard-count=$count; supervisor từ chối tạo fleet shard-count=$ExpectedCount để tránh chồng ownership."
        }
        if ($adminBasePort -ne $ExpectedAdminBasePort) {
            throw "Process ID $($candidate.ProcessId) dùng admin-base-port=$adminBasePort, khác cấu hình supervisor $ExpectedAdminBasePort; không trộn route giữa worker cũ và mới."
        }
        if ($maxActiveBots -ne $ExpectedMaxActiveBots) {
            throw "Process ID $($candidate.ProcessId) dùng fleet-max-active-bots=$maxActiveBots, khác cấu hình supervisor $ExpectedMaxActiveBots; không nhận ownership worker cũ hoặc khác hard cap."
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

function Get-ShutdownSentinelPath {
    param([string]$Executable)

    # Cùng thư mục với loginprobe.exe và KHÔNG có hậu tố shard: một cờ dừng
    # duy nhất phải tắt cả fleet, không phải từng shard một.
    return (Join-Path ([IO.Path]::GetDirectoryName([IO.Path]::GetFullPath($Executable))) 'loginprobe.stop')
}

function Get-ShutdownSentinelStamp {
    param([string]$Path)

    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        return $null
    }
    try {
        $item = Get-Item -LiteralPath $Path -ErrorAction Stop
        if ($item.Length -gt 64KB) {
            return 'unreadable:oversized'
        }
        $hasher = [Security.Cryptography.SHA256]::Create()
        try {
            $bytes = [IO.File]::ReadAllBytes($Path)
            $digest = [BitConverter]::ToString($hasher.ComputeHash($bytes)).Replace('-', '')
        } finally {
            $hasher.Dispose()
        }
        return ('{0}:{1}:{2}' -f $item.Length, $item.LastWriteTimeUtc.Ticks, $digest)
    } catch {
        # Không đoán rằng một cờ không đọc được là cờ cũ; giữ nó để chặn start.
        return ('unreadable:{0}' -f $_.Exception.GetType().FullName)
    }
}

function Remove-StaleShutdownSentinel {
    param(
        [string]$Path,
        [AllowNull()]
        [string]$BeforeMutexStamp
    )

    $currentStamp = Get-ShutdownSentinelStamp -Path $Path
    if ($null -eq $currentStamp) {
        return
    }
    if ($null -eq $BeforeMutexStamp -or
        $BeforeMutexStamp.StartsWith('unreadable:', [StringComparison]::Ordinal) -or
        -not [string]::Equals($BeforeMutexStamp, $currentStamp, [StringComparison]::Ordinal)) {
        throw "Phát hiện yêu cầu dừng mới tại $Path trong lúc supervisor khởi động; hủy start để không chạy ngược lệnh stop."
    }
    Remove-Item -LiteralPath $Path -Force -ErrorAction Stop
    if (Test-Path -LiteralPath $Path) {
        throw "Không dọn được cờ dừng cũ: $Path"
    }
    Write-FleetLog -Level NOTICE -Message ("Đã dọn cờ dừng cũ không đổi từ trước phiên start: {0}." -f $Path)
}

function Remove-ShutdownSentinelAfterFleetStop {
    param(
        [string]$Executable,
        [bool]$WorkersStopped
    )

    if (-not $WorkersStopped) {
        return
    }
    $remaining = @(Find-AnyWorkerProcess -Executable $Executable)
    if ($remaining.Count -gt 0) {
        Write-FleetLog -Level ERROR -Message ("Còn {0} worker; giữ nguyên cờ dừng." -f $remaining.Count)
        return
    }
    $sentinel = Get-ShutdownSentinelPath -Executable $Executable
    try {
        Remove-Item -LiteralPath $sentinel -Force -ErrorAction SilentlyContinue
        Write-FleetLog -Level NOTICE -Message 'Supervisor đã thoát vòng quản lý, toàn bộ worker đã dừng và cờ dừng đã được dọn.'
    } catch {
        Write-FleetLog -Level WARN -Message ("Toàn bộ worker đã dừng nhưng không dọn được cờ {0}: {1}" -f $sentinel, $_.Exception.Message)
    }
}

function Find-AnyWorkerProcess {
    param([string]$Executable)

    # Bản rút gọn của Find-ExistingWorkers dùng cho lúc TẮT: không kiểm
    # shard-count/affinity/port. Lúc dừng thì mọi worker cùng đường dẫn đều
    # phải tắt, kể cả worker sót lại từ một cấu hình khác — đó chính là những
    # tiến trình mà trước đây phải vào Task Manager mới giết được.
    $executableFull = [IO.Path]::GetFullPath($Executable)
    $name = [IO.Path]::GetFileName($executableFull).Replace("'", "''")
    $found = New-Object 'System.Collections.Generic.List[object]'
    $candidates = @(Get-CimInstance -ClassName Win32_Process -Filter "Name='$name'" -ErrorAction SilentlyContinue)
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
        try {
            $found.Add((Get-Process -Id ([int]$candidate.ProcessId) -ErrorAction Stop))
        } catch {
            continue
        }
    }
    return $found.ToArray()
}

function Stop-FleetWorkers {
    param(
        [string]$Executable,
        [int]$TimeoutSeconds
    )

    $sentinel = Get-ShutdownSentinelPath -Executable $Executable
    $sentinelWritten = $false
    try {
        [IO.File]::WriteAllText($sentinel, ("stop_requested_at={0}`nrequester_pid={1}`n" -f ([DateTimeOffset]::Now.ToString('o')), $PID), $script:Utf8NoBom)
        $sentinelWritten = $true
    } catch {
        Write-FleetLog -Level ERROR -Message ("Không ghi được cờ dừng {0}: {1}; chuyển sang kill trực tiếp." -f $sentinel, $_.Exception.Message)
    }

    # Ghi cờ TRƯỚC khi liệt kê process. Như vậy supervisor đang ở khe giữa hai
    # lần start cũng nhìn thấy lệnh dừng và không thể sinh worker mới sau đó.
    $workers = @(Find-AnyWorkerProcess -Executable $Executable)
    if ($workers.Count -eq 0) {
        if ($sentinelWritten) {
            Write-FleetLog -Level NOTICE -Message ("Đã ghi yêu cầu dừng tại {0}; hiện chưa có worker, supervisor đang chạy (nếu có) sẽ tự thoát." -f $sentinel)
            return $true
        }
        return $false
    }
    Write-FleetLog -Level NOTICE -Message ("Yêu cầu dừng {0} worker qua cờ {1}; chờ tối đa {2}s để bot thoát êm." -f $workers.Count, $sentinel, $TimeoutSeconds)

    $deadline = [DateTimeOffset]::Now.AddSeconds($TimeoutSeconds)
    while ([DateTimeOffset]::Now -lt $deadline) {
        $alive = @($workers | Where-Object { -not $_.HasExited })
        if ($alive.Count -eq 0) {
            break
        }
        Start-Sleep -Milliseconds 500
        foreach ($worker in $alive) {
            try { $worker.Refresh() } catch { }
        }
    }

    $stubborn = @($workers | Where-Object { -not $_.HasExited })
    foreach ($worker in $stubborn) {
        Write-FleetLog -Level WARN -Message ("Worker pid={0} chưa thoát sau {1}s; kill cứng." -f $worker.Id, $TimeoutSeconds)
        try { $worker.Kill() } catch { }
        try { [void]$worker.WaitForExit(5000) } catch { }
    }

    $remaining = @(Find-AnyWorkerProcess -Executable $Executable)
    if ($remaining.Count -eq 0) {
        # Tiến trình -Stop không được xóa cờ ở đây: supervisor có thể chưa kịp
        # quan sát và sẽ restart worker nếu cờ biến mất. Supervisor chính dọn
        # cờ trong finally, sau khi đã thoát vòng quản lý.
        Write-FleetLog -Level NOTICE -Message 'Đã dừng toàn bộ worker; giữ cờ dừng cho tới khi supervisor chính thoát.'
        return $sentinelWritten
    }
    Write-FleetLog -Level ERROR -Message ("Còn {0} worker chưa tắt được; giữ nguyên cờ dừng {1}." -f $remaining.Count, $sentinel)
    return $false
}

function Register-WorkerStreamCapture {
    param(
        [Diagnostics.Process]$Process,
        [string]$StreamName,
        [string]$EventName,
        [string]$BeginMethod,
        [string]$Path,
        [long]$MaxFileBytes,
        [long]$MaxTotalBytes,
        [int]$QueueLines
    )

    $queue = New-Object 'Collections.Concurrent.BlockingCollection[string]' ([int]$QueueLines)
    $dropSignal = New-Object Threading.ManualResetEventSlim($false)
    $capture = [pscustomobject]@{
        Name = $StreamName
        Path = $Path
        Queue = $queue
        DropSignal = $dropSignal
        EventJob = $null
        SourceIdentifier = ''
        MaxFileBytes = $MaxFileBytes
        MaxTotalBytes = $MaxTotalBytes
    }
    $capture.SourceIdentifier = 'KiemThe.LoginProbe.{0}.{1}.{2}' -f $StreamName, $Process.Id, ([guid]::NewGuid().ToString('N'))
    try {
        $capture.EventJob = Register-ObjectEvent -InputObject $Process -EventName $EventName -SourceIdentifier $capture.SourceIdentifier -MessageData $capture -Action {
            if ($null -eq $EventArgs.Data) {
                return
            }
            $text = [string]$EventArgs.Data
            # Keep a bounded object in the event queue even if a child writes a huge line.
            if ($text.Length -gt 4096) {
                $text = $text.Substring(0, 4096) + ' source_line_truncated=true'
            }
            if (-not $Event.MessageData.Queue.TryAdd($text, 0)) {
                [void]$Event.MessageData.DropSignal.Set()
            }
        }
        if ($BeginMethod -eq 'stdout') {
            $Process.BeginOutputReadLine()
        } else {
            $Process.BeginErrorReadLine()
        }
    } catch {
        try { Unregister-Event -SourceIdentifier $capture.SourceIdentifier -ErrorAction SilentlyContinue } catch { }
        if ($null -ne $capture.EventJob) {
            try { Remove-Job -Job $capture.EventJob -Force -ErrorAction SilentlyContinue } catch { }
        }
        try { $capture.Queue.CompleteAdding() } catch { }
        try { $capture.Queue.Dispose() } catch { }
        try { $capture.DropSignal.Dispose() } catch { }
        throw
    }
    return $capture
}

function New-WorkerProcess {
    param(
        [string]$Executable,
        [string]$WorkingDirectory,
        [int]$Index,
        [int]$Count,
        [int]$AdminBasePort,
        [int]$MaxActiveBots,
        [string]$LogRoot,
        [string]$CaptureRoot,
        [string]$RunId,
        [Collections.Generic.Dictionary[string,string]]$EffectiveEnvironment,
        [long]$StdoutMaxFileBytes,
        [long]$StdoutMaxTotalBytes,
        [long]$StderrMaxFileBytes,
        [long]$StderrMaxTotalBytes,
        [int]$ConsoleQueueLines
    )

    $tag = 'shard-{0:D2}-of-{1:D2}' -f $Index, $Count
    $workerLogDirectory = Join-Path $LogRoot $tag
    [void][IO.Directory]::CreateDirectory($workerLogDirectory)
    $stdoutPath = Join-Path $workerLogDirectory 'worker-stdout.log'
    $stderrPath = Join-Path $workerLogDirectory 'worker-stderr.log'
    $startInfo = New-Object Diagnostics.ProcessStartInfo
    $startInfo.FileName = $Executable
    $startInfo.Arguments = '--shard-count {0} --shard-index {1} --admin-base-port {2} --fleet-max-active-bots {3}' -f $Count, $Index, $AdminBasePort, $MaxActiveBots
    $startInfo.WorkingDirectory = $WorkingDirectory
    $startInfo.UseShellExecute = $false
    $startInfo.CreateNoWindow = $true
    $startInfo.RedirectStandardOutput = $true
    $startInfo.RedirectStandardError = $true
    foreach ($key in @($startInfo.EnvironmentVariables.Keys)) {
        $name = [string]$key
        if ($name -match '^BOT_[A-Z0-9_]+$' -and -not (Test-AllowedEnvironmentKey -Name $name)) {
            $startInfo.EnvironmentVariables.Remove($name)
        }
    }
    foreach ($entry in $EffectiveEnvironment.GetEnumerator()) {
        $startInfo.EnvironmentVariables[$entry.Key] = $entry.Value
    }
    $startInfo.EnvironmentVariables['BOT_SHARD_COUNT'] = [string]$Count
    $startInfo.EnvironmentVariables['BOT_SHARD_INDEX'] = [string]$Index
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
        Add-WorkerToJob -Process $process
    } catch {
        if (-not $process.HasExited) {
            try { $process.Kill() } catch { }
        }
        $process.Dispose()
        throw
    }
    $captures = New-Object 'System.Collections.Generic.List[object]'
    try {
        $captures.Add((Register-WorkerStreamCapture -Process $process -StreamName 'stdout' -EventName OutputDataReceived -BeginMethod stdout -Path $stdoutPath -MaxFileBytes $StdoutMaxFileBytes -MaxTotalBytes $StdoutMaxTotalBytes -QueueLines $ConsoleQueueLines))
        $captures.Add((Register-WorkerStreamCapture -Process $process -StreamName 'stderr' -EventName ErrorDataReceived -BeginMethod stderr -Path $stderrPath -MaxFileBytes $StderrMaxFileBytes -MaxTotalBytes $StderrMaxTotalBytes -QueueLines $ConsoleQueueLines))
    } catch {
        foreach ($capture in $captures) {
            try { Unregister-Event -SourceIdentifier $capture.SourceIdentifier -ErrorAction SilentlyContinue } catch { }
            if ($null -ne $capture.EventJob) {
                try { Remove-Job -Job $capture.EventJob -Force -ErrorAction SilentlyContinue } catch { }
            }
            try { $capture.Queue.CompleteAdding() } catch { }
            try { $capture.Queue.Dispose() } catch { }
            try { $capture.DropSignal.Dispose() } catch { }
        }
        try { $process.Kill() } catch { }
        try { [void]$process.WaitForExit(5000) } catch { }
        $process.Dispose()
        throw
    }
    $process | Add-Member -MemberType NoteProperty -Name SupervisorConsoleCaptures -Value $captures.ToArray()
    $process | Add-Member -MemberType NoteProperty -Name SupervisorOutputCapture -Value $captures[0]
    $process | Add-Member -MemberType NoteProperty -Name SupervisorErrorCapture -Value $captures[1]
    return $process
}

function Drain-WorkerConsoleCapture {
    param([Diagnostics.Process]$Process)

    if ($null -eq $Process) {
        return
    }
    $property = $Process.PSObject.Properties['SupervisorConsoleCaptures']
    if ($null -eq $property) {
        return
    }
    foreach ($capture in @($property.Value)) {
        for ($batch = 0; $batch -lt 8; $batch++) {
            $lines = New-Object 'System.Collections.Generic.List[string]'
            for ($index = 0; $index -lt 256; $index++) {
                $line = $null
                if (-not $capture.Queue.TryTake([ref]$line, 0)) {
                    break
                }
                $lines.Add([string]$line)
            }
            if ($capture.DropSignal.IsSet) {
                $lines.Add(("ts={0} WORKER_{1}_BACKPRESSURE stream={1} dropped=true" -f ([DateTimeOffset]::Now.ToString('o'), $capture.Name.ToUpperInvariant())))
                Write-FleetLog -Level ERROR -Message ("WORKER_{0}_BACKPRESSURE pid={1} dropped=true; UAT phải fail." -f $capture.Name.ToUpperInvariant(), $Process.Id)
                $capture.DropSignal.Reset()
            }
            if ($lines.Count -eq 0) {
                break
            }
            Write-RotatingLines -Path $capture.Path -Lines $lines.ToArray() -MaxFileBytes $capture.MaxFileBytes -MaxTotalBytes $capture.MaxTotalBytes
        }
    }
}

function Close-WorkerConsoleCapture {
    param([Diagnostics.Process]$Process)

    if ($null -eq $Process) {
        return
    }
    $property = $Process.PSObject.Properties['SupervisorConsoleCaptures']
    if ($null -eq $property) {
        return
    }
    foreach ($capture in @($property.Value)) {
        if ($capture.Name -eq 'stdout') {
            try { $Process.CancelOutputRead() } catch { }
        } else {
            try { $Process.CancelErrorRead() } catch { }
        }
        try { Unregister-Event -SourceIdentifier $capture.SourceIdentifier -ErrorAction SilentlyContinue } catch { }
        if ($null -ne $capture.EventJob) {
            try { Remove-Job -Job $capture.EventJob -Force -ErrorAction SilentlyContinue } catch { }
        }
    }
    try { Drain-WorkerConsoleCapture -Process $Process } catch { }
    foreach ($capture in @($property.Value)) {
        try { $capture.Queue.CompleteAdding() } catch { }
        try { $capture.Queue.Dispose() } catch { }
        try { $capture.DropSignal.Dispose() } catch { }
    }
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
        ConsoleWarningSent = $false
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
$shutdownSentinelPath = Get-ShutdownSentinelPath -Executable $ExecutablePath
# Chụp dấu vết thật sớm. Sau khi lấy mutex, chỉ cờ đã tồn tại trước phiên start
# VÀ không đổi trong lúc chờ mutex mới được coi là stale để xóa.
$startupSentinelStamp = Get-ShutdownSentinelStamp -Path $shutdownSentinelPath
if ([string]::IsNullOrWhiteSpace($EnvironmentPath)) {
    $EnvironmentPath = Join-Path $runtimeRoot 'loginprobe.env'
}
$EnvironmentPath = [IO.Path]::GetFullPath($EnvironmentPath)
$environmentValues = Read-EnvironmentFile -Path $EnvironmentPath
$effectiveEnvironment = Get-EffectiveEnvironmentValues -FileValues $environmentValues

if ($ShardCount -eq 0) {
    $ShardCount = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_SHARD_COUNT' -DefaultValue 2 -Minimum 1 -Maximum 64
}
$affinity = 'organization'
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
if ($MaxActiveBots -gt 0) {
    # Tham số dòng lệnh luôn thắng để không phá cách gọi cũ.
    $maxActiveBots = $MaxActiveBots
} else {
    $maxActiveBots = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_MAX_ACTIVE_BOTS' -DefaultValue 0 -Minimum 0 -Maximum 960
}
$effectiveMemoryReserveMB = $memoryReserveMB
$systemCpuCeiling = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_START_CPU_MAX_PERCENT' -DefaultValue 80 -Minimum 10 -Maximum 100
$processMemoryWarningMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_PROCESS_MEMORY_WARN_MB' -DefaultValue 1024 -Minimum 64 -Maximum 1048576
$fleetMemoryWarningMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_TOTAL_MEMORY_WARN_MB' -DefaultValue 4096 -Minimum 128 -Maximum 1048576
$gsPrivateMemoryStartMaxMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_GS_PRIVATE_MEMORY_START_MAX_MB' -DefaultValue 2800 -Minimum 512 -Maximum 3800
$metricsEnabled = Get-BooleanSetting -Values $environmentValues -Name 'BOT_FLEET_METRICS_ENABLED' -DefaultValue $false
$fleetLogMaxFileMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_LOG_MAX_FILE_MB' -DefaultValue 16 -Minimum 1 -Maximum 4096
$fleetLogMaxTotalMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_LOG_MAX_TOTAL_MB' -DefaultValue 64 -Minimum $fleetLogMaxFileMB -Maximum 1048576
$metricsFleetMaxFileMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_METRICS_MAX_FILE_MB' -DefaultValue 16 -Minimum 1 -Maximum 4096
$metricsFleetMaxTotalMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_METRICS_MAX_TOTAL_MB' -DefaultValue 128 -Minimum $metricsFleetMaxFileMB -Maximum 1048576
$metricsStreamCount = $ShardCount + 2
$metricsMaxTotalMB = [int][math]::Floor($metricsFleetMaxTotalMB / [double]$metricsStreamCount)
if ($metricsMaxTotalMB -lt 1) {
    throw ('BOT_FLEET_METRICS_MAX_TOTAL_MB={0} không đủ chia cho {1} luồng metric.' -f $metricsFleetMaxTotalMB, $metricsStreamCount)
}
$metricsMaxFileMB = [math]::Min($metricsFleetMaxFileMB, $metricsMaxTotalMB)
$metricsMaxFileMB = [math]::Min($metricsMaxFileMB, [math]::Max(1, [int][math]::Floor($metricsMaxTotalMB / 4.0)))
$metricsAggregateMaxTotalMB = $metricsMaxTotalMB * $metricsStreamCount
$consoleQueueLines = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_CONSOLE_QUEUE_LINES' -DefaultValue 1024 -Minimum 1024 -Maximum 65536
$stdoutFleetMaxFileMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_STDOUT_MAX_FILE_MB' -DefaultValue 32 -Minimum 1 -Maximum 4096
$stdoutFleetMaxTotalMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_STDOUT_MAX_TOTAL_MB' -DefaultValue 128 -Minimum $stdoutFleetMaxFileMB -Maximum 1048576
if ($stdoutFleetMaxTotalMB -lt (4 * $stdoutFleetMaxFileMB)) {
    throw 'BOT_FLEET_STDOUT_MAX_TOTAL_MB phải lớn hơn hoặc bằng 4 lần BOT_FLEET_STDOUT_MAX_FILE_MB.'
}
$stdoutMaxTotalMB = [int][math]::Floor($stdoutFleetMaxTotalMB / [double]$ShardCount)
if ($stdoutMaxTotalMB -lt 4) {
    throw ('BOT_FLEET_STDOUT_MAX_TOTAL_MB={0} không đủ giữ nhiều file cho {1} shard.' -f $stdoutFleetMaxTotalMB, $ShardCount)
}
$stdoutMaxFileMB = [math]::Max(1, [int][math]::Floor($stdoutFleetMaxFileMB / [double]$ShardCount))
$stdoutMaxFileMB = [math]::Min($stdoutMaxFileMB, [int][math]::Floor($stdoutMaxTotalMB / 4.0))
$stdoutAggregateMaxTotalMB = $stdoutMaxTotalMB * $ShardCount
$stderrFleetMaxFileMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_STDERR_MAX_FILE_MB' -DefaultValue 32 -Minimum 1 -Maximum 4096
$stderrFleetMaxTotalMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_FLEET_STDERR_MAX_TOTAL_MB' -DefaultValue 128 -Minimum $stderrFleetMaxFileMB -Maximum 1048576
if ($stderrFleetMaxTotalMB -lt (4 * $stderrFleetMaxFileMB)) {
    throw 'BOT_FLEET_STDERR_MAX_TOTAL_MB phải lớn hơn hoặc bằng 4 lần BOT_FLEET_STDERR_MAX_FILE_MB.'
}
$stderrMaxTotalMB = [int][math]::Floor($stderrFleetMaxTotalMB / [double]$ShardCount)
if ($stderrMaxTotalMB -lt 4) {
    throw ('BOT_FLEET_STDERR_MAX_TOTAL_MB={0} không đủ giữ nhiều file cho {1} shard.' -f $stderrFleetMaxTotalMB, $ShardCount)
}
$stderrMaxFileMB = [math]::Max(1, [math]::Floor($stderrFleetMaxFileMB / [double]$ShardCount))
$stderrMaxFileMB = [math]::Min($stderrMaxFileMB, [int][math]::Floor($stderrMaxTotalMB / 4.0))
$stderrAggregateMaxTotalMB = $stderrMaxTotalMB * $ShardCount
$captureFleetMaxFileMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_CAPTURE_MAX_MB' -DefaultValue 1 -Minimum 1 -Maximum 4
$captureFleetMaxTotalMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_CAPTURE_MAX_TOTAL_MB' -DefaultValue 128 -Minimum $captureFleetMaxFileMB -Maximum 4096
$soakEnabled = Get-BooleanSetting -Values $environmentValues -Name 'BOT_SOAK_ENABLED' -DefaultValue $false
$soakProfile = ''
$soakExpectedBots = 0
$soakDiskReserveMB = 0
$soakVolumeSpace = $null
$observedProcesses = Get-ObservedProcessNames -Configured (Get-Setting -Values $environmentValues -Name 'BOT_SOAK_OBSERVED_PROCESSES' -DefaultValue 'Gameserver,Gamecenter,Bishop,Goddess,S3Relay')
if ($observedProcesses -notcontains 'Gameserver') {
    $observedProcesses += 'Gameserver'
}
$runtimeLogFleetMaxFileMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_LOG_MAX_FILE_MB' -DefaultValue 64 -Minimum 1 -Maximum 128
$runtimeLogRequestedFleetMaxTotalMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_LOG_MAX_TOTAL_MB' -DefaultValue 0 -Minimum 0 -Maximum 1024
$runtimeLogsUnlimited = $runtimeLogRequestedFleetMaxTotalMB -eq 0
$nonRuntimeAggregateMaxTotalMB = $fleetLogMaxTotalMB + $metricsAggregateMaxTotalMB + `
    $stdoutAggregateMaxTotalMB + $stderrAggregateMaxTotalMB + $captureFleetMaxTotalMB
$runtimeLogMaxFileMB = [math]::Max(1, [int][math]::Floor($runtimeLogFleetMaxFileMB / [double]$ShardCount))
if ($runtimeLogsUnlimited) {
    $runtimeLogFleetMaxTotalMB = 0
    $runtimeLogMaxTotalMB = 0
} else {
    if ($runtimeLogRequestedFleetMaxTotalMB -lt (4 * $runtimeLogFleetMaxFileMB)) {
        throw 'BOT_LOG_MAX_TOTAL_MB phải bằng 0 (không giới hạn) hoặc lớn hơn hay bằng 4 lần BOT_LOG_MAX_FILE_MB.'
    }
    $runtimeLogAvailableFleetMaxTotalMB = $script:FleetAggregateLogMaxTotalMB - $nonRuntimeAggregateMaxTotalMB
    $runtimeLogMinimumFleetMaxTotalMB = 4 * $ShardCount
    if ($runtimeLogAvailableFleetMaxTotalMB -lt $runtimeLogMinimumFleetMaxTotalMB) {
        throw ('Quota supervisor/metrics/stderr/capture dùng {0}MB, không còn tối thiểu {1}MB cho {2} runtime shard trong trần tổng {3}MB.' -f $nonRuntimeAggregateMaxTotalMB, $runtimeLogMinimumFleetMaxTotalMB, $ShardCount, $script:FleetAggregateLogMaxTotalMB)
    }
    $runtimeLogFleetMaxTotalMB = [math]::Min($runtimeLogRequestedFleetMaxTotalMB, $runtimeLogAvailableFleetMaxTotalMB)
    $runtimeLogMaxTotalMB = [int][math]::Floor($runtimeLogFleetMaxTotalMB / [double]$ShardCount)
    if ($runtimeLogMaxTotalMB -lt 4) {
        throw ('BOT_LOG_MAX_TOTAL_MB={0} không đủ chia cho {1} shard; cần ít nhất 4 MB/shard để giữ nhiều file xoay.' -f $runtimeLogFleetMaxTotalMB, $ShardCount)
    }
    $runtimeLogMaxFileMB = [math]::Min($runtimeLogMaxFileMB, [int][math]::Floor($runtimeLogMaxTotalMB / 4.0))
}
$effectiveEnvironment['BOT_LOG_MAX_FILE_MB'] = [string]$runtimeLogMaxFileMB
$effectiveEnvironment['BOT_LOG_MAX_TOTAL_MB'] = [string]$runtimeLogMaxTotalMB
$effectiveEnvironment['BOT_SUPERVISOR_LOG_BUDGET_PER_SHARD'] = 'true'
$effectiveEnvironment['BOT_CAPTURE_MAX_MB'] = [string]$captureFleetMaxFileMB
$effectiveEnvironment['BOT_CAPTURE_MAX_TOTAL_MB'] = [string]$captureFleetMaxTotalMB
$runtimeLogAggregateMaxTotalMB = if ($runtimeLogsUnlimited) { 0 } else { $runtimeLogMaxTotalMB * $ShardCount }
$aggregateLogMaxTotalMB = $runtimeLogAggregateMaxTotalMB + $nonRuntimeAggregateMaxTotalMB
if ($aggregateLogMaxTotalMB -gt $script:FleetAggregateLogMaxTotalMB) {
    throw ('Lỗi nội bộ khi chia quota log: tổng {0}MB vượt trần {1}MB.' -f $aggregateLogMaxTotalMB, $script:FleetAggregateLogMaxTotalMB)
}
$script:FleetLogMaxFileBytes = [long]$fleetLogMaxFileMB * 1MB
$script:FleetLogMaxTotalBytes = [long]$fleetLogMaxTotalMB * 1MB
$metricsMaxFileBytes = [long]$metricsMaxFileMB * 1MB
$metricsMaxTotalBytes = [long]$metricsMaxTotalMB * 1MB
$stdoutMaxFileBytes = [long]$stdoutMaxFileMB * 1MB
$stdoutMaxTotalBytes = [long]$stdoutMaxTotalMB * 1MB
$stderrMaxFileBytes = [long]$stderrMaxFileMB * 1MB
$stderrMaxTotalBytes = [long]$stderrMaxTotalMB * 1MB

$runId = ''
$runManifestPath = ''
if ($soakEnabled) {
    $metricsEnabled = $true
    $runId = Get-Setting -Values $environmentValues -Name 'BOT_SOAK_RUN_ID'
    if ([string]::IsNullOrWhiteSpace($runId)) {
        throw 'BOT_SOAK_RUN_ID là bắt buộc để hai lượt UAT không thể vô tình dùng chung thư mục.'
    }
    if ($runId.Length -gt 80 -or $runId -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]*$' -or $runId.Contains('..')) {
        throw 'BOT_SOAK_RUN_ID chỉ được dùng chữ, số, dấu chấm, gạch ngang/gạch dưới; tối đa 80 ký tự và không chứa "..".'
    }
    $soakProfile = (Get-Setting -Values $environmentValues -Name 'BOT_SOAK_PROFILE').ToLowerInvariant()
    if ([string]::IsNullOrWhiteSpace($soakProfile)) {
        throw 'BOT_SOAK_PROFILE là bắt buộc khi BOT_SOAK_ENABLED=true.'
    }
    $soakExpectedBots = Get-IntegerSetting -Values $environmentValues -Name 'BOT_SOAK_EXPECTED_BOTS' -DefaultValue 0 -Minimum 1 -Maximum 960
    Assert-SoakProfile -Values $environmentValues -Profile $soakProfile -ExpectedBots $soakExpectedBots -ShardCount $ShardCount
    $soakDiskReserveMB = Get-IntegerSetting -Values $environmentValues -Name 'BOT_SOAK_DISK_RESERVE_MB' -DefaultValue 2048 -Minimum 512 -Maximum 1048576
    $runRoot = Resolve-ConfiguredDirectory -Configured (Get-Setting -Values $environmentValues -Name 'BOT_SOAK_RUN_ROOT') -Fallback 'soak-runs' -Root $runtimeRoot
    $logRoot = Join-Path $runRoot $runId
    $captureRoot = Join-Path $logRoot 'captures'
    $runManifestPath = Join-Path $logRoot 'run-manifest.json'
    $soakVolumeSpace = Get-VolumeSpace -Path $runRoot
    $requiredFreeMB = $script:FleetDiagnosticDiskCeilingMB + $soakDiskReserveMB
    if ($soakVolumeSpace.AvailableFreeBytes -lt ([long]$requiredFreeMB * 1MB)) {
        throw ('Không đủ dung lượng cho soak run: volume={0}, free={1}MB, cần tối thiểu {2}MB gồm trần chẩn đoán và reserve.' -f $soakVolumeSpace.Root, [math]::Round($soakVolumeSpace.AvailableFreeBytes / 1MB, 1), $requiredFreeMB)
    }
    $effectiveEnvironment['BOT_SOAK_PROFILE'] = $soakProfile
    $effectiveEnvironment['BOT_SOAK_EXPECTED_BOTS'] = [string]$soakExpectedBots
    $effectiveEnvironment['BOT_SOAK_DISK_RESERVE_MB'] = [string]$soakDiskReserveMB
} else {
    $logRoot = Resolve-ConfiguredDirectory -Configured (Get-Setting -Values $environmentValues -Name 'BOT_LOG_DIR') -Fallback 'logs' -Root $runtimeRoot
    $captureRoot = Resolve-ConfiguredDirectory -Configured (Get-Setting -Values $environmentValues -Name 'BOT_CAPTURE_DIR') -Fallback 'captures' -Root $runtimeRoot
}

Write-FleetLog -Level INFO -Message ("Cấu hình hợp lệ: shards={0}, affinity={1}, admin_ports={2}..{3}, env={4}" -f $ShardCount, $affinity, $adminBasePort, ($adminBasePort + $ShardCount - 1), $EnvironmentPath)
Write-FleetLog -Level INFO -Message 'Ngân sách đăng nhập/packet nằm trong profile code và là trần toàn fleet; runtime chia theo shard, supervisor không chia lần hai.'
if ($runtimeLogsUnlimited) {
    Write-FleetLog -Level INFO -Message ("Lưu log runtime không giới hạn; mỗi shard xoay file ở {0}MB và không xóa archive cũ." -f $runtimeLogMaxFileMB)
} else {
    Write-FleetLog -Level INFO -Message ("Quota log runtime: yêu_cầu={0}MB, fleet_hiệu_lực={1}MB; mỗi shard file={2}MB, total={3}MB; tổng worker tối đa={4}MB." -f $runtimeLogRequestedFleetMaxTotalMB, $runtimeLogFleetMaxTotalMB, $runtimeLogMaxFileMB, $runtimeLogMaxTotalMB, $runtimeLogAggregateMaxTotalMB)
}
Write-FleetLog -Level INFO -Message ("Quota disk chẩn đoán có giới hạn: supervisor={0}MB, metrics={1}MB/{2} luồng, stdout={3}MB, stderr={4}MB, capture={5}MB; content={6}MB/{7}MB, disk_ceiling={8}MB, overhead_headroom={9}MB; runtime_log={10}." -f $fleetLogMaxTotalMB, $metricsAggregateMaxTotalMB, $metricsStreamCount, $stdoutAggregateMaxTotalMB, $stderrAggregateMaxTotalMB, $captureFleetMaxTotalMB, $aggregateLogMaxTotalMB, $script:FleetAggregateLogMaxTotalMB, $script:FleetDiagnosticDiskCeilingMB, $script:FleetDiagnosticHeadroomMB, $(if ($runtimeLogsUnlimited) { 'unlimited' } else { "$runtimeLogAggregateMaxTotalMB`MB" }))
if ($soakEnabled) {
    Write-FleetLog -Level INFO -Message ("Soak profile hợp lệ: run_id={0}, profile={1}, expected_bots={2}, thư_mục={3}, metrics={4}s, process_quan_sát={5}." -f $runId, $soakProfile, $soakExpectedBots, $logRoot, $monitorSeconds, ($observedProcesses -join ','))
}
if ($ValidateOnly) {
    Write-FleetLog -Level INFO -Message 'VALIDATION_OK; không khởi động process.'
    exit 0
}

if (-not $soakEnabled) {
    # Validation phải tuyệt đối read-only. Lượt start thường giữ nguyên log cũ;
    # runtime sẽ xoay bots.log và bảo toàn mọi archive để phục vụ điều tra lỗi.
    Clear-RuntimeLogDirectory -Path $captureRoot -Label 'capture'
    [void][IO.Directory]::CreateDirectory($logRoot)
    [void][IO.Directory]::CreateDirectory($captureRoot)
    $script:FleetLogPath = Join-Path $logRoot 'fleet-supervisor.log'
    Write-FleetLog -Level INFO -Message ("Ghi nhật ký supervisor tại {0}; log bot/capture được tách thư mục theo shard." -f $script:FleetLogPath)
}

# -Stop chạy TRƯỚC khi giữ mutex: supervisor đang chạy (nếu có) giữ mutex đó,
# và người dùng gọi -Stop chính là để tắt nó.
if ($Stop) {
    if (Stop-FleetWorkers -Executable $ExecutablePath -TimeoutSeconds $StopTimeoutSeconds) {
        exit 0
    }
    exit 1
}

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
$runReservationStream = $null
try {
    try {
        $mutexOwned = $supervisorMutex.WaitOne(0, $false)
    } catch [Threading.AbandonedMutexException] {
        $mutexOwned = $true
    }
    if (-not $mutexOwned) {
        throw 'Đã có một supervisor quản lý executable này; không khởi động supervisor thứ hai.'
    }

    Remove-StaleShutdownSentinel -Path $shutdownSentinelPath -BeforeMutexStamp $startupSentinelStamp

    if ($LeaveWorkersRunning) {
        Write-FleetLog -Level WARN -Message '-LeaveWorkersRunning vô hiệu hóa Job Object kill-on-close; chỉ dùng khi chủ ý bàn giao worker cho supervisor kế tiếp.'
    } else {
        $script:WorkerJob = New-WorkerJob
        Write-FleetLog -Level INFO -Message 'Đã tạo Windows Job Object với KILL_ON_JOB_CLOSE; worker mới sẽ không thể sống sót khi supervisor bị đóng cưỡng bức.'
    }

    $existingWorkers = Find-ExistingWorkers -Executable $ExecutablePath -ExpectedCount $ShardCount -ExpectedAdminBasePort $adminBasePort -ExpectedMaxActiveBots $maxActiveBots
    if ($null -ne $script:WorkerJob -and $existingWorkers.Count -gt 0) {
        throw 'Worker cũ đang chạy không có bảo đảm cùng Job Object. Hãy dùng stop-loginprobe.bat để dừng fleet cũ rồi khởi động lại.'
    }
    if ($soakEnabled -and $existingWorkers.Count -gt 0) {
        throw 'Soak run mới không nhận worker đã chạy sẵn vì không thể chứng minh đường dẫn log/ENV mà process cũ đã kế thừa. Hãy dừng fleet cũ có kiểm soát rồi dùng run_id mới.'
    }
    if ($soakEnabled) {
        if (Test-Path -LiteralPath $logRoot) {
            throw "Thư mục soak đã tồn tại: $logRoot. Dùng BOT_SOAK_RUN_ID mới để không trộn bằng chứng giữa hai lượt chạy."
        }
        $soakVolumeSpace = Get-VolumeSpace -Path $logRoot
        $requiredFreeMB = $script:FleetDiagnosticDiskCeilingMB + $soakDiskReserveMB
        if ($soakVolumeSpace.AvailableFreeBytes -lt ([long]$requiredFreeMB * 1MB)) {
            throw ('Dung lượng đã thay đổi trước lúc khóa run: free={0}MB, cần {1}MB.' -f [math]::Round($soakVolumeSpace.AvailableFreeBytes / 1MB, 1), $requiredFreeMB)
        }
        [void][IO.Directory]::CreateDirectory($logRoot)
        [void][IO.Directory]::CreateDirectory($captureRoot)
        $reservationPath = Join-Path $logRoot 'run-reservation.lock'
        try {
            $runReservationStream = [IO.File]::Open($reservationPath, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::Read)
        } catch {
            throw "Không khóa độc quyền được run_id '$runId': $($_.Exception.Message)"
        }
        $reservationText = "run_id=$runId`nprofile=$soakProfile`nexpected_bots=$soakExpectedBots`nsupervisor_pid=$PID`ncreated_at=$([DateTimeOffset]::Now.ToString('o'))`n"
        $reservationBytes = $script:Utf8NoBom.GetBytes($reservationText)
        $runReservationStream.Write($reservationBytes, 0, $reservationBytes.Length)
        $runReservationStream.Flush($true)
        $script:FleetLogPath = Join-Path $logRoot 'fleet-supervisor.log'
        Write-FleetLog -Level NOTICE -Message ("UAT_RUN_RESERVED run_id={0} profile={1} expected_bots={2} path={3} free_mb={4}." -f $runId, $soakProfile, $soakExpectedBots, $logRoot, [math]::Round($soakVolumeSpace.AvailableFreeBytes / 1MB, 1))
        Write-FleetLog -Level INFO -Message ("UAT_DIAGNOSTIC_QUOTA bounded_content={0}MB/{1}MB runtime_log={2} disk_ceiling={3}MB reserve={4}MB." -f $aggregateLogMaxTotalMB, $script:FleetAggregateLogMaxTotalMB, $(if ($runtimeLogsUnlimited) { 'unlimited' } else { "$runtimeLogAggregateMaxTotalMB`MB" }), $script:FleetDiagnosticDiskCeilingMB, $soakDiskReserveMB)
        $effectiveEnvironment['BOT_SOAK_RUN_ID'] = $runId
        $effectiveEnvironment['BOT_SOAK_ENABLED'] = 'true'
        Write-RunManifest -Path $runManifestPath -RunId $runId -Profile $soakProfile -ExpectedBots $soakExpectedBots -Executable $ExecutablePath -EnvironmentFile $EnvironmentPath -EnvironmentValues $effectiveEnvironment `
            -ShardCount $ShardCount -Affinity $affinity -AdminBasePort $adminBasePort -LogRoot $logRoot -CaptureRoot $captureRoot `
            -MonitorSeconds $monitorSeconds -ObservedProcesses $observedProcesses `
            -RuntimeLogMaxFileBytes ([long]$runtimeLogMaxFileMB * 1MB) -RuntimeLogMaxTotalBytes ([long]$runtimeLogMaxTotalMB * 1MB) `
            -SupervisorLogMaxFileBytes $script:FleetLogMaxFileBytes -SupervisorLogMaxTotalBytes $script:FleetLogMaxTotalBytes `
            -MetricsMaxFileBytes $metricsMaxFileBytes -MetricsMaxTotalBytes $metricsMaxTotalBytes `
            -StdoutMaxFileBytes $stdoutMaxFileBytes -StdoutMaxTotalBytes $stdoutMaxTotalBytes `
            -StderrMaxFileBytes $stderrMaxFileBytes -StderrMaxTotalBytes $stderrMaxTotalBytes `
            -CaptureMaxFileBytes ([long]$captureFleetMaxFileMB * 1MB) -CaptureMaxTotalBytes ([long]$captureFleetMaxTotalMB * 1MB) `
            -VolumeRoot $soakVolumeSpace.Root -FreeDiskBytesAtStart $soakVolumeSpace.AvailableFreeBytes -DiskReserveMB $soakDiskReserveMB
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
        if (Test-Path -LiteralPath $shutdownSentinelPath -PathType Leaf) {
            $script:ShutdownRequested = $true
            Write-FleetLog -Level NOTICE -Message ("Supervisor đã nhận cờ dừng {0}; thoát vòng quản lý và dừng fleet." -f $shutdownSentinelPath)
            break
        }
        $now = [DateTimeOffset]::Now
        foreach ($state in $states) {
            if ($null -eq $state.Process) {
                continue
            }
            try {
                Drain-WorkerConsoleCapture -Process $state.Process
            } catch {
                if (-not $state.ConsoleWarningSent) {
                    Write-FleetLog -Level WARN -Message ("Không ghi được stdout/stderr có rotation cho shard {0}: {1}" -f $state.Index, $_.Exception.Message)
                    $state.ConsoleWarningSent = $true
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

            # Process.WaitForExit also waits for asynchronous stdout/stderr events.
            try { $state.Process.WaitForExit() } catch { }
            try { Drain-WorkerConsoleCapture -Process $state.Process } catch { }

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
            Close-WorkerConsoleCapture -Process $state.Process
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
            $observedMetrics = @(Get-ObservedProcessMetrics -Names $observedProcesses -CpuState $observedCpuState -Now $now)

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
                    foreach ($observed in $observedMetrics) {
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
                if ($systemPressure.AvailableMemoryMB -lt $effectiveMemoryReserveMB) {
                    $pressureReasons.Add(('RAM_trống={0}MB<{1}MB' -f $systemPressure.AvailableMemoryMB, $effectiveMemoryReserveMB))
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
            foreach ($observed in $observedMetrics) {
                if ($observed.Name -ieq 'Gameserver' -and $observed.PrivateMemoryMB -gt $gsPrivateMemoryStartMaxMB) {
                    $pressureReasons.Add(('GS_pid_{0}_private={1}MB>{2}MB' -f $observed.Pid, $observed.PrivateMemoryMB, $gsPrivateMemoryStartMaxMB))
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

        if (Test-Path -LiteralPath $shutdownSentinelPath -PathType Leaf) {
            $script:ShutdownRequested = $true
            Write-FleetLog -Level NOTICE -Message ("Supervisor nhận cờ dừng trước bước start/restart: {0}." -f $shutdownSentinelPath)
            break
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
                $worker = New-WorkerProcess -Executable $ExecutablePath -WorkingDirectory $runtimeRoot -Index $state.Index -Count $ShardCount -AdminBasePort $adminBasePort -MaxActiveBots $maxActiveBots -LogRoot $logRoot -CaptureRoot $captureRoot -RunId $runId -EffectiveEnvironment $effectiveEnvironment -StdoutMaxFileBytes $stdoutMaxFileBytes -StdoutMaxTotalBytes $stdoutMaxTotalBytes -StderrMaxFileBytes $stderrMaxFileBytes -StderrMaxTotalBytes $stderrMaxTotalBytes -ConsoleQueueLines $consoleQueueLines
                $state.Process = $worker
                $state.StartedAt = $now
                $state.LastCpuTime = [TimeSpan]::Zero
                $state.LastCpuSampleAt = [DateTimeOffset]::MinValue
                $state.ConsoleWarningSent = $false
                $lastStartAt = $now
                Write-FleetLog -Level NOTICE -Message ("Đã start worker cố định: shard={0}/{1}, pid={2}, admin=127.0.0.1:{3}, stdout={4}, stderr={5}." -f $state.Index, $ShardCount, $worker.Id, ($adminBasePort + $state.Index), $worker.SupervisorOutputCapture.Path, $worker.SupervisorErrorCapture.Path)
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
    # Mặc định: supervisor tắt thì fleet tắt theo. Giữ worker sống khi cửa sổ
    # .bat đã đóng nghĩa là loginprobe.exe thành tiến trình mồ côi mà không
    # kênh nào chạm tới được nữa — phải vào Task Manager mới giết được, và
    # những worker mồ côi đó vẫn ghi đè các tệp trạng thái dùng chung
    # (org_teams.tsv) bằng dữ liệu rỗng.
    $workersStopped = $false
    if ($LeaveWorkersRunning -and -not $script:ShutdownRequested) {
        Write-FleetLog -Level NOTICE -Message 'Supervisor dừng; giữ worker online theo yêu cầu -LeaveWorkersRunning. Dùng "-Stop" để tắt hẳn.'
    } else {
        Write-FleetLog -Level NOTICE -Message 'Supervisor dừng; đang tắt các worker để không bỏ lại tiến trình mồ côi.'
        try {
            $workersStopped = Stop-FleetWorkers -Executable $ExecutablePath -TimeoutSeconds $StopTimeoutSeconds
        } catch {
            Write-FleetLog -Level ERROR -Message ("Không dừng được worker khi thoát: {0}" -f $_.Exception.Message)
        }
    }
    if ($null -ne $script:WorkerJob) {
        try { $script:WorkerJob.Dispose() } catch { }
        $script:WorkerJob = $null
    }
    if (-not ($LeaveWorkersRunning -and -not $script:ShutdownRequested)) {
        Remove-ShutdownSentinelAfterFleetStop -Executable $ExecutablePath -WorkersStopped $workersStopped
    }
    if ($null -ne $runReservationStream) {
        try { $runReservationStream.Dispose() } catch { }
    }
    if ($mutexOwned) {
        try { $supervisorMutex.ReleaseMutex() } catch { }
    }
    $supervisorMutex.Dispose()
}
