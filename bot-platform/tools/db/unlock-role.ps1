param(
    [Parameter(Mandatory = $true)]
    [string]$RoleName
)

$ErrorActionPreference = 'Stop'

$root = 'D:\Soucre\dev_kiemthe'
$engineDir = Join-Path $root 'Sever\Gameserver'
$connector = Join-Path $root 'old_src\tool\biztool\fseyesolution\tools\fseye\Lib\MySql.Data.dll'
$iniPath = Join-Path $root 'Sever\Paysys\jxsf8_paysys.ini'
$backupRoot = Join-Path $root 'bot-platform\generated\db-backups'

if (-not [Environment]::Is64BitProcess -eq $false) {
    throw 'Run this script with 32-bit Windows PowerShell (SysWOW64).'
}

[Environment]::CurrentDirectory = $engineDir

Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;

public static class EngineNative
{
    [DllImport("engine.dll", CallingConvention = CallingConvention.Cdecl)]
    public static extern int CD_LCU_I();

    [DllImport("engine.dll", CallingConvention = CallingConvention.Cdecl)]
    public static extern int CD_LCU_C(byte[] source, uint sourceLength,
        byte[] destination, ref uint destinationLength, int level);

    [DllImport("engine.dll", CallingConvention = CallingConvention.Cdecl)]
    public static extern int CD_LCU_D(byte[] source, uint sourceLength,
        byte[] destination, uint extractedLength);

    [DllImport("engine.dll", CallingConvention = CallingConvention.Cdecl)]
    public static extern uint Misc_CRC32(uint crc, byte[] buffer, uint length);
}
'@

Add-Type -Path $connector

function Read-U16([byte[]]$Buffer, [int]$Offset) {
    return [BitConverter]::ToUInt16($Buffer, $Offset)
}

function Read-U32([byte[]]$Buffer, [int]$Offset) {
    return [BitConverter]::ToUInt32($Buffer, $Offset)
}

function Write-U32([byte[]]$Buffer, [int]$Offset, [uint32]$Value) {
    [BitConverter]::GetBytes($Value).CopyTo($Buffer, $Offset)
}

function Test-RoleBlob([byte[]]$Blob) {
    if ($Blob.Length -lt 32) { throw 'FullInfo is too short.' }
    $dataLength = Read-U32 $Blob 24
    if ($dataLength + 4 -ne $Blob.Length) { throw 'FullInfo dwDataLen does not match blob length.' }
    $stored = Read-U32 $Blob $dataLength
    $data = New-Object byte[] $dataLength
    [Array]::Copy($Blob, 0, $data, 0, $dataLength)
    $actual = [EngineNative]::Misc_CRC32(0, $data, $dataLength)
    if ($stored -ne $actual) { throw ('FullInfo CRC mismatch: stored={0:X8}, actual={1:X8}' -f $stored, $actual) }
    return $dataLength
}

function Get-TaskModule([byte[]]$Blob) {
    $headLength = Read-U16 $Blob 2
    if ($headLength -lt 32 -or (($headLength - 28) % 4) -ne 0) { throw 'Invalid TRoleDataEx header.' }
    $moduleCount = ($headLength - 28) / 4
    if ($moduleCount -le 4) { throw 'FullInfo has no task module.' }
    $offset = Read-U32 $Blob (28 + 3 * 4)
    $next = Read-U32 $Blob (28 + 4 * 4)
    if ($offset -lt $headLength -or $next -le $offset -or $next -gt (Read-U32 $Blob 24)) {
        throw 'Invalid task module offsets.'
    }
    $moduleHeadLength = Read-U16 $Blob ($offset + 2)
    if ((Read-U16 $Blob $offset) -ne 2 -or $moduleHeadLength -ne 8) {
        throw 'Unexpected task module version/header.'
    }
    return @{ Offset = [int]$offset; Next = [int]$next; HeadLength = [int]$moduleHeadLength; ModuleCount = [int]$moduleCount }
}

function Expand-TaskData([byte[]]$Blob, $Module) {
    $payloadOffset = $Module.Offset + $Module.HeadLength
    $payloadLength = $Module.Next - $payloadOffset
    if ($payloadLength -lt 4) { throw 'Compressed task payload is too short.' }
    $expandedLength = Read-U32 $Blob $payloadOffset
    if ($expandedLength -eq 0 -or ($expandedLength % 8) -ne 0 -or $expandedLength -gt 262144) {
        throw 'Invalid expanded task data length.'
    }
    $compressed = New-Object byte[] ($payloadLength - 4)
    [Array]::Copy($Blob, $payloadOffset + 4, $compressed, 0, $compressed.Length)
    $expanded = New-Object byte[] $expandedLength
    if ([EngineNative]::CD_LCU_D($compressed, $compressed.Length, $expanded, $expandedLength) -eq 0) {
        throw 'CD_LCU_D failed for task module.'
    }
    return ,$expanded
}

function Find-TaskOffsets([byte[]]$Expanded) {
    $result = @{}
    for ($offset = 0; $offset -lt $Expanded.Length; $offset += 8) {
        $id = [BitConverter]::ToInt32($Expanded, $offset)
        if ($id -eq 2044 -or $id -eq 2045) {
            if ($result.ContainsKey($id)) { throw "Duplicate task id $id in FullInfo." }
            $result[$id] = $offset
        }
    }
    # Current GS stores the legacy (0, taskId) keys in the composite task namespace.
    # The adjacent 1001:3/1001:4 records are the live ForbitCode/ForbitTime pair;
    # their timestamp matches the lock event written by GS.
    if (-not $result.ContainsKey(2044) -or -not $result.ContainsKey(2045)) {
        $result = @{}
        for ($offset = 0; $offset -lt $Expanded.Length; $offset += 8) {
            $id = [BitConverter]::ToInt32($Expanded, $offset)
            if ($id -eq 65601539) { $result[2044] = $offset }
            if ($id -eq 65601540) { $result[2045] = $offset }
        }
    }
    if (-not $result.ContainsKey(2044) -and -not $result.ContainsKey(2045)) {
        $nearby = for ($offset = 0; $offset -lt $Expanded.Length; $offset += 8) {
            $id = [BitConverter]::ToInt32($Expanded, $offset)
            if ($id -ge 2000 -and $id -le 2100) { $id }
        }
        $firstIds = for ($offset = 0; $offset -lt $Expanded.Length; $offset += 8) {
            '{0}:{1}' -f [BitConverter]::ToInt32($Expanded, $offset), [BitConverter]::ToInt32($Expanded, $offset + 4)
        }
        throw "Forbit task ids 2044/2045 were not both found. First ids: $($firstIds -join ','); Nearby ids: $($nearby -join ',')"
    }
    return ,$result
}

function Remove-ForbitRecords([byte[]]$Expanded) {
    $kept = New-Object System.Collections.Generic.List[byte]
    $removed = 0
    for ($offset = 0; $offset -lt $Expanded.Length; $offset += 8) {
        $id = [BitConverter]::ToInt32($Expanded, $offset)
        if ($id -eq 2044 -or $id -eq 2045 -or $id -eq 65601539 -or $id -eq 65601540) {
            $removed++
            continue
        }
        for ($i = 0; $i -lt 8; $i++) { $kept.Add($Expanded[$offset + $i]) }
    }
    if ($removed -eq 0) { throw 'No Forbit records found to remove.' }
    return ,([byte[]]$kept.ToArray())
}

function Compress-TaskData([byte[]]$Expanded) {
    $capacity = [Math]::Max(4096, $Expanded.Length * 2 + 1024)
    $compressed = New-Object byte[] $capacity
    [uint32]$compressedLength = $capacity
    if ([EngineNative]::CD_LCU_C($Expanded, $Expanded.Length, $compressed, [ref]$compressedLength, 5) -eq 0) {
        throw 'CD_LCU_C failed for task module.'
    }
    $result = New-Object byte[] (4 + $compressedLength)
    Write-U32 $result 0 $Expanded.Length
    [Array]::Copy($compressed, 0, $result, 4, $compressedLength)
    return $result
}

function Build-UpdatedBlob([byte[]]$Original, $Module, [byte[]]$TaskPayload) {
    $oldModuleLength = $Module.Next - $Module.Offset
    $newModuleLength = $Module.HeadLength + $TaskPayload.Length
    $delta = $newModuleLength - $oldModuleLength
    $oldDataLength = Read-U32 $Original 24
    $newDataLength = $oldDataLength + $delta
    $updated = New-Object byte[] ($newDataLength + 4)

    [Array]::Copy($Original, 0, $updated, 0, $Module.Offset + $Module.HeadLength)
    [Array]::Copy($TaskPayload, 0, $updated, $Module.Offset + $Module.HeadLength, $TaskPayload.Length)
    [Array]::Copy($Original, $Module.Next, $updated, $Module.Offset + $newModuleLength, $oldDataLength - $Module.Next)

    for ($i = 4; $i -lt $Module.ModuleCount; $i++) {
        $offsetPosition = 28 + $i * 4
        Write-U32 $updated $offsetPosition ((Read-U32 $Original $offsetPosition) + $delta)
    }
    Write-U32 $updated 24 $newDataLength

    $crcData = New-Object byte[] $newDataLength
    [Array]::Copy($updated, 0, $crcData, 0, $newDataLength)
    $crc = [EngineNative]::Misc_CRC32(0, $crcData, $newDataLength)
    Write-U32 $updated $newDataLength $crc
    return ,$updated
}

$databaseSection = $false
$dbPassword = $null
foreach ($line in Get-Content $iniPath) {
    if ($line -match '^\s*\[(.+)\]\s*$') {
        $databaseSection = $Matches[1] -eq 'Database'
        continue
    }
    if ($databaseSection -and $line -match '^\s*Password=(.*)$') {
        $dbPassword = $Matches[1]
        break
    }
}
if ($null -eq $dbPassword) { throw 'Database password was not found in Paysys config.' }

[void][EngineNative]::CD_LCU_I()
$connectionString = "Server=127.0.0.1;Port=3306;Database=wsjx_goddess;Uid=root;Pwd=$dbPassword;Charset=latin1"
$connection = New-Object MySql.Data.MySqlClient.MySqlConnection($connectionString)
$connection.Open()
$transaction = $connection.BeginTransaction()

try {
    $select = $connection.CreateCommand()
    $select.Transaction = $transaction
    $select.CommandText = 'SELECT Account, FullInfo, LastModify FROM role WHERE RoleName=@role FOR UPDATE'
    [void]$select.Parameters.AddWithValue('@role', $RoleName)
    $reader = $select.ExecuteReader()
    if (-not $reader.Read()) { throw 'Target role was not found.' }
    $account = $reader.GetString(0)
    [byte[]]$original = $reader.GetValue(1)
    $lastModify = $reader.GetString(2)
    $reader.Close()

    [void](Test-RoleBlob $original)
    $module = Get-TaskModule $original
    $expanded = Expand-TaskData $original $module
    $taskOffsets = Find-TaskOffsets $expanded
    $before2044 = if ($taskOffsets.ContainsKey(2044)) { [BitConverter]::ToInt32($expanded, $taskOffsets[2044] + 4) } else { 0 }
    $before2045 = if ($taskOffsets.ContainsKey(2045)) { [BitConverter]::ToInt32($expanded, $taskOffsets[2045] + 4) } else { 0 }

    $stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
    $backupDir = Join-Path $backupRoot ("$stamp-$RoleName")
    [void](New-Item -ItemType Directory -Path $backupDir -Force)
    [IO.File]::WriteAllBytes((Join-Path $backupDir 'FullInfo.bin'), $original)
    @{
        Database = 'wsjx_goddess'
        Table = 'role'
        RoleName = $RoleName
        Account = $account
        LastModify = $lastModify
        BlobLength = $original.Length
        ForbitCode = $before2044
        ForbitTime = $before2045
    } | ConvertTo-Json | Set-Content -Encoding UTF8 (Join-Path $backupDir 'metadata.json')

    $expanded = Remove-ForbitRecords $expanded
    $newPayload = Compress-TaskData $expanded
    $updated = Build-UpdatedBlob $original $module $newPayload
    [void](Test-RoleBlob $updated)

    $verifyModule = Get-TaskModule $updated
    $verifyExpanded = Expand-TaskData $updated $verifyModule
    $verifyIds = for ($i = 0; $i -lt $verifyExpanded.Length; $i += 8) { [BitConverter]::ToInt32($verifyExpanded, $i) }
    if ($verifyIds -contains 2044 -or $verifyIds -contains 2045 -or $verifyIds -contains 65601539 -or $verifyIds -contains 65601540) {
        throw 'In-memory verification failed: Forbit records remain.'
    }

    $update = $connection.CreateCommand()
    $update.Transaction = $transaction
    $update.CommandText = 'UPDATE role SET FullInfo=@blob, LastModify=DATE_FORMAT(NOW(), ''%Y-%m-%d %H:%i:%s'') WHERE RoleName=@role'
    $blobType = [Enum]::Parse([MySql.Data.MySqlClient.MySqlDbType], 'Blob')
    $blobParameter = $update.Parameters.Add('@blob', $blobType, $updated.Length)
    $blobParameter.Value = $updated
    [void]$update.Parameters.AddWithValue('@role', $RoleName)
    if ($update.ExecuteNonQuery() -ne 1) { throw 'Unexpected number of updated rows.' }

    $transaction.Commit()
    "Unlocked role '$RoleName': removed Forbit records (2044=$before2044, 2045=$before2045); backup=$backupDir"
}
catch {
    try { $transaction.Rollback() } catch {}
    throw
}
finally {
    $connection.Close()
}
