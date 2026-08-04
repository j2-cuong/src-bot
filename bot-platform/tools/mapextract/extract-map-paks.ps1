[CmdletBinding()]
param(
    [string]$ServerPak,
    [string]$ServerPartner,
    [string]$ClientPak,
    [string]$EngineDll,
    [string]$MapList,
    [string]$SelectionFile,
    [string]$OutputRoot,
    [ValidateSet("Pathfinding", "MapResources", "All")]
    [string]$Scope = "Pathfinding",
    [switch]$ExcludeFaction,
    [switch]$SkipClient,
    [ValidateRange(0, 1000000)]
    [int]$MaxServerFiles = 0
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"
$scriptBoundParameters = @{} + $PSBoundParameters

function Restart-InX86PowerShell($BoundParameters) {
    if ([IntPtr]::Size -eq 4) {
        return
    }

    $x86PowerShell = Join-Path $env:WINDIR "SysWOW64\WindowsPowerShell\v1.0\powershell.exe"
    if (-not (Test-Path -LiteralPath $x86PowerShell -PathType Leaf)) {
        throw "32-bit Windows PowerShell was not found: $x86PowerShell"
    }

    $arguments = @("-NoProfile", "-ExecutionPolicy", "Bypass", "-File", $PSCommandPath)
    foreach ($item in $BoundParameters.GetEnumerator()) {
        if ($item.Value -is [Management.Automation.SwitchParameter]) {
            if ($item.Value.IsPresent) {
                $arguments += "-$($item.Key)"
            }
            continue
        }
        $arguments += "-$($item.Key)"
        $arguments += [string]$item.Value
    }

    & $x86PowerShell @arguments
    exit $LASTEXITCODE
}

Restart-InX86PowerShell $scriptBoundParameters

$repoRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot "..\..\.."))
$workspaceRoot = Split-Path -Parent $repoRoot
if ([string]::IsNullOrWhiteSpace($ServerPak)) {
    $ServerPak = Join-Path $workspaceRoot "Sever\Gameserver\pak\map_publish_s.pak"
}
if ([string]::IsNullOrWhiteSpace($ServerPartner)) {
    $ServerPartner = Join-Path $workspaceRoot "Sever\Gameserver\pak\map_publish_s.pak.txt"
}
if ([string]::IsNullOrWhiteSpace($ClientPak)) {
    $ClientPak = Join-Path $workspaceRoot "Client\pak\map_publish_c.pak"
}
if ([string]::IsNullOrWhiteSpace($EngineDll)) {
    $EngineDll = Join-Path $workspaceRoot "Client\engine.dll"
}
if ([string]::IsNullOrWhiteSpace($MapList)) {
    $MapList = Join-Path $workspaceRoot "Sever\Gameserver\setting\map\maplist.txt"
}
if ([string]::IsNullOrWhiteSpace($SelectionFile)) {
    $SelectionFile = Join-Path $repoRoot "map.txt"
}
if ([string]::IsNullOrWhiteSpace($OutputRoot)) {
    $OutputRoot = Join-Path $repoRoot "build\map-assets-extracted"
}

function Resolve-RequiredFile([string]$Path, [string]$Label) {
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw "$Label was not found: $Path"
    }
    return (Resolve-Path -LiteralPath $Path).Path
}

$ServerPak = Resolve-RequiredFile $ServerPak "Server PAK"
$ServerPartner = Resolve-RequiredFile $ServerPartner "Server partner list"
$EngineDll = Resolve-RequiredFile $EngineDll "Engine DLL"
$MapList = Resolve-RequiredFile $MapList "Map list"
$SelectionFile = Resolve-RequiredFile $SelectionFile "Map selection file"
if (-not $SkipClient) {
    $ClientPak = Resolve-RequiredFile $ClientPak "Client PAK"
}

$OutputRoot = [IO.Path]::GetFullPath($OutputRoot)
$forbiddenRoots = @(
    [IO.Path]::GetPathRoot($OutputRoot).TrimEnd('\'),
    [IO.Path]::GetFullPath($repoRoot).TrimEnd('\'),
    [IO.Path]::GetFullPath($workspaceRoot).TrimEnd('\'),
    [IO.Path]::GetFullPath($PSScriptRoot).TrimEnd('\')
)
if ($forbiddenRoots -contains $OutputRoot.TrimEnd('\')) {
    throw "Unsafe output root: $OutputRoot"
}
if (Test-Path -LiteralPath $OutputRoot) {
    $outputItem = Get-Item -LiteralPath $OutputRoot -Force
    if (($outputItem.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
        throw "Output root must not be a reparse point: $OutputRoot"
    }
}

if (-not ("MapPakNativeV1.Engine" -as [type])) {
    Add-Type -Language CSharp -TypeDefinition @'
using System;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;

namespace MapPakNativeV1
{
    public sealed class Engine : IDisposable
    {
        [UnmanagedFunctionPointer(CallingConvention.Cdecl)]
        private delegate int DecompressDelegate(IntPtr source, uint sourceLength, IntPtr target, uint targetLength);

        [UnmanagedFunctionPointer(CallingConvention.Cdecl)]
        private delegate uint FileNameHashDelegate(IntPtr fileName);

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern IntPtr LoadLibraryExW(string path, IntPtr file, uint flags);

        [DllImport("kernel32.dll", CharSet = CharSet.Ansi, SetLastError = true)]
        private static extern IntPtr GetProcAddress(IntPtr module, string name);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool FreeLibrary(IntPtr module);

        private IntPtr module;
        private DecompressDelegate decompress;
        private FileNameHashDelegate fileNameHash;

        public Engine(string path)
        {
            if (IntPtr.Size != 4)
                throw new PlatformNotSupportedException("The game engine is x86 and requires a 32-bit process.");

            string fullPath = Path.GetFullPath(path);
            module = LoadLibraryExW(fullPath, IntPtr.Zero, 0x00000008U);
            if (module == IntPtr.Zero)
                throw new InvalidOperationException("LoadLibrary failed for " + fullPath + ": " + Marshal.GetLastWin32Error());

            decompress = LoadExport<DecompressDelegate>("CD_LCU_D");
            fileNameHash = LoadExport<FileNameHashDelegate>("g_FileNameHash");
        }

        private T LoadExport<T>(string name) where T : class
        {
            IntPtr address = GetProcAddress(module, name);
            if (address == IntPtr.Zero)
                throw new MissingMethodException("engine.dll export was not found: " + name);
            return (T)(object)Marshal.GetDelegateForFunctionPointer(address, typeof(T));
        }

        public byte[] Decompress(byte[] source, int targetLength)
        {
            if (source == null || source.Length == 0)
                throw new ArgumentException("Compressed input is empty.", "source");
            if (targetLength < 0)
                throw new ArgumentOutOfRangeException("targetLength");

            byte[] target = new byte[targetLength];
            GCHandle sourceHandle = GCHandle.Alloc(source, GCHandleType.Pinned);
            GCHandle targetHandle = GCHandle.Alloc(target, GCHandleType.Pinned);
            try
            {
                int result = decompress(sourceHandle.AddrOfPinnedObject(), (uint)source.Length,
                                        targetHandle.AddrOfPinnedObject(), (uint)target.Length);
                if (result != 1)
                    throw new InvalidDataException("CD_LCU_D rejected the compressed payload with result " + result + ".");
                return target;
            }
            finally
            {
                targetHandle.Free();
                sourceHandle.Free();
            }
        }

        public uint Hash(string path)
        {
            byte[] encoded = Encoding.ASCII.GetBytes(path + "\0");
            GCHandle handle = GCHandle.Alloc(encoded, GCHandleType.Pinned);
            try
            {
                return fileNameHash(handle.AddrOfPinnedObject());
            }
            finally
            {
                handle.Free();
            }
        }

        public void Dispose()
        {
            decompress = null;
            fileNameHash = null;
            if (module != IntPtr.Zero)
            {
                FreeLibrary(module);
                module = IntPtr.Zero;
            }
        }
    }

    public static class Checksums
    {
        private static readonly uint[] CrcTable = BuildCrcTable();

        private static uint[] BuildCrcTable()
        {
            uint[] table = new uint[256];
            for (uint index = 0; index < table.Length; index++)
            {
                uint value = index;
                for (int bit = 0; bit < 8; bit++)
                    value = (value & 1) != 0 ? 0xedb88320U ^ (value >> 1) : value >> 1;
                table[index] = value;
            }
            return table;
        }

        public static uint Crc32(byte[] data)
        {
            uint crc = 0xffffffffU;
            for (int index = 0; index < data.Length; index++)
                crc = CrcTable[(crc ^ data[index]) & 0xff] ^ (crc >> 8);
            return crc ^ 0xffffffffU;
        }

        public static string Sha256(byte[] data)
        {
            using (SHA256 hash = SHA256.Create())
                return ToHex(hash.ComputeHash(data));
        }

        private static string ToHex(byte[] data)
        {
            StringBuilder result = new StringBuilder(data.Length * 2);
            for (int index = 0; index < data.Length; index++)
                result.Append(data[index].ToString("x2"));
            return result.ToString();
        }
    }
}
'@
}

function Read-Pak([string]$Path) {
    $stream = [IO.File]::Open($Path, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
    $reader = New-Object IO.BinaryReader($stream)
    try {
        if ($stream.Length -lt 32) {
            throw "PAK header is truncated: $Path"
        }
        $signature = [Text.Encoding]::ASCII.GetString($reader.ReadBytes(4))
        $count = $reader.ReadUInt32()
        $indexOffset = $reader.ReadUInt32()
        $dataOffset = $reader.ReadUInt32()
        $archiveCrc = $reader.ReadUInt32()
        $pakTime = $reader.ReadUInt32()
        [void]$reader.ReadBytes(8)

        if ($signature -ne "PACK") {
            throw "Invalid PAK signature in $Path"
        }
        if ($count -gt 200000 -or $dataOffset -lt 32 -or $dataOffset -gt $indexOffset) {
            throw "Invalid PAK header bounds: $Path"
        }
        $indexEnd = [uint64]$indexOffset + [uint64]$count * 16
        if ($indexOffset -lt 32 -or $indexEnd -ne [uint64]$stream.Length) {
            throw "PAK index is outside the archive: $Path"
        }

        $stream.Position = $indexOffset
        [byte[]]$indexBytes = $reader.ReadBytes([int]([uint64]$count * 16))
        if ($indexBytes.Length -ne ([uint64]$count * 16)) {
            throw "PAK index is truncated: $Path"
        }
        $calculatedIndexCrc = [MapPakNativeV1.Checksums]::Crc32($indexBytes)
        if ($calculatedIndexCrc -ne $archiveCrc) {
            throw ("PAK index CRC mismatch in {0}: expected {1:x8}, got {2:x8}" -f $Path, $archiveCrc, $calculatedIndexCrc)
        }
        $indexStream = New-Object IO.MemoryStream(,$indexBytes)
        $indexReader = New-Object IO.BinaryReader($indexStream)
        $entries = New-Object 'object[]' $count
        $byId = New-Object 'Collections.Generic.Dictionary[uint32,object]'
        try {
            for ($index = 0; $index -lt $count; $index++) {
                $id = $indexReader.ReadUInt32()
                $offset = $indexReader.ReadUInt32()
                $size = $indexReader.ReadUInt32()
                $flags = $indexReader.ReadUInt32()
                $storedSize = $flags -band 0x07ffffff
                $method = $flags -band 0xf0000000
                $end = [uint64]$offset + [uint64]$storedSize
                if ($offset -lt $dataOffset -or $end -gt [uint64]$indexOffset) {
                    throw "PAK entry $index points outside the data area: $Path"
                }
                if ($method -ne 0 -and $method -ne 0x10000000 -and $method -ne 0x20000000) {
                    throw ("Unsupported PAK method 0x{0:x8} at entry {1}" -f $method, $index)
                }
                if ($byId.ContainsKey($id)) {
                    throw ("Duplicate PAK id 0x{0:x8}: {1}" -f $id, $Path)
                }
                $entry = [pscustomobject]@{
                    Index = $index
                    Id = $id
                    Offset = $offset
                    Size = $size
                    Flags = $flags
                    StoredSize = $storedSize
                    Method = $method
                }
                $entries[$index] = $entry
                $byId.Add($id, $entry)
            }
        }
        finally {
            $indexReader.Dispose()
            $indexStream.Dispose()
        }
        return [pscustomobject]@{
            Path = $Path
            Length = $stream.Length
            Count = $count
            IndexOffset = $indexOffset
            DataOffset = $dataOffset
            ArchiveCrc = $archiveCrc
            PakTime = $pakTime
            Entries = $entries
            ById = $byId
        }
    }
    finally {
        $reader.Dispose()
        $stream.Dispose()
    }
}

function Normalize-PakPath([string]$Path) {
    $normalized = $Path.Replace('/', '\')
    if ($normalized.StartsWith('\\')) {
        throw "Unsafe archive path: $Path"
    }
    if ($normalized.StartsWith('\')) {
        $normalized = $normalized.Substring(1)
    }
    if ([string]::IsNullOrWhiteSpace($normalized) -or $normalized.Contains(':') -or [IO.Path]::IsPathRooted($normalized)) {
        throw "Unsafe archive path: $Path"
    }
    $invalidChars = [IO.Path]::GetInvalidFileNameChars()
    foreach ($segment in $normalized.Split('\')) {
        if ([string]::IsNullOrWhiteSpace($segment) -or $segment -eq '.' -or $segment -eq '..') {
            throw "Unsafe archive path: $Path"
        }
        if ($segment.EndsWith('.') -or $segment.EndsWith(' ') -or
            $segment -match '^(?i:con|prn|aux|nul|com[1-9]|lpt[1-9])(?:\..*)?$') {
            throw "Unsafe archive path: $Path"
        }
        foreach ($character in $segment.ToCharArray()) {
            if ($invalidChars -contains $character) {
                throw "Unsafe archive path: $Path"
            }
        }
    }
    if (-not $normalized.StartsWith('map_publish\', [StringComparison]::OrdinalIgnoreCase)) {
        throw "Archive path is outside map_publish: $Path"
    }
    return $normalized.ToLowerInvariant()
}

function Read-ServerPartner([string]$Path, $Pak) {
    $lines = [IO.File]::ReadLines($Path)
    $lineNumber = 0
    $records = New-Object 'Collections.Generic.List[object]'
    $paths = New-Object 'Collections.Generic.HashSet[string]' ([StringComparer]::OrdinalIgnoreCase)
    foreach ($line in $lines) {
        if ($lineNumber -eq 0) {
            if ($line -notmatch '^TotalFile:(\d+).*PakTimeSave:([0-9a-fA-F]+).*CRC:([0-9a-fA-F]+)') {
                throw "Invalid server partner metadata: $Path"
            }
            if ([uint32]$Matches[1] -ne $Pak.Count) {
                throw "Partner file count does not match the server PAK"
            }
            $partnerPakTime = [uint32]::Parse($Matches[2], [Globalization.NumberStyles]::HexNumber)
            if ($partnerPakTime -ne $Pak.PakTime) {
                throw "Partner PAK time does not match the server PAK header"
            }
            $partnerArchiveCrc = [uint32]::Parse($Matches[3], [Globalization.NumberStyles]::HexNumber)
            if ($partnerArchiveCrc -ne $Pak.ArchiveCrc) {
                throw "Partner archive CRC does not match the server PAK header"
            }
            $lineNumber++
            continue
        }
        if ($lineNumber -eq 1) {
            $lineNumber++
            continue
        }

        $columns = $line.Split("`t")
        if ($columns.Length -lt 8) {
            throw "Invalid partner row at line $($lineNumber + 1)"
        }
        $index = [int]::Parse($columns[0], [Globalization.CultureInfo]::InvariantCulture)
        if ($index -ne ($lineNumber - 2) -or $index -ge $Pak.Entries.Length) {
            throw "Partner index is out of sequence at line $($lineNumber + 1)"
        }
        $id = [uint32]::Parse($columns[1], [Globalization.NumberStyles]::HexNumber)
        $size = [uint32]::Parse($columns[4], [Globalization.CultureInfo]::InvariantCulture)
        $storedSize = [uint32]::Parse($columns[5], [Globalization.CultureInfo]::InvariantCulture)
        $compressFlag = [int]::Parse($columns[6], [Globalization.CultureInfo]::InvariantCulture)
        $crc = [uint32]::Parse($columns[7], [Globalization.NumberStyles]::HexNumber)
        $normalizedPath = Normalize-PakPath $columns[3]
        if (-not $paths.Add($normalizedPath)) {
            throw "Duplicate path in server partner: $normalizedPath"
        }

        $entry = $Pak.Entries[$index]
        if ($entry.Id -ne $id -or $entry.Size -ne $size -or $entry.StoredSize -ne $storedSize) {
            throw "Partner metadata differs from PAK entry $index"
        }
        $expectedMethod = if ($compressFlag -eq 4) { [uint32]0x20000000 } elseif ($compressFlag -eq 0) { [uint32]0 } else { throw "Unsupported partner compression flag $compressFlag" }
        if ($entry.Method -ne $expectedMethod) {
            throw "Partner compression method differs from PAK entry $index"
        }

        $records.Add([pscustomobject]@{
            Path = $normalizedPath
            HashPath = '\' + $normalizedPath
            ExpectedCrc = $crc
            Entry = $entry
        })
        $lineNumber++
    }
    if ($records.Count -ne $Pak.Count) {
        throw "Partner row count does not match the server PAK"
    }
    return ,$records
}

function Read-MapResources([string]$Path, [string]$SelectedPath, [bool]$IncludeFaction) {
    $officialRows = New-Object 'Collections.Generic.List[object]'
    $officialById = New-Object 'Collections.Generic.Dictionary[int,object]'
    $lineNumber = 0
    foreach ($line in [IO.File]::ReadLines($Path)) {
        if ($lineNumber -lt 2) {
            $lineNumber++
            continue
        }
        $columns = $line.Split("`t")
        if ($columns.Length -lt 5) {
            $lineNumber++
            continue
        }
        $resource = $columns[2].Trim().ToLowerInvariant()
        $mapId = 0
        if ([string]::IsNullOrWhiteSpace($resource) -or -not [int]::TryParse($columns[1].Trim(), [ref]$mapId)) {
            $lineNumber++
            continue
        }
        $mapType = $columns[4].Trim().ToLowerInvariant()
        if ($officialById.ContainsKey($mapId)) {
            throw "Duplicate map ID in official map list: $mapId"
        }
        $row = [pscustomobject]@{
            MapId = $mapId
            Name = $columns[0].Trim()
            Resource = $resource
            InfoFile = $columns[3].Trim()
            Type = $mapType
        }
        $officialRows.Add($row)
        $officialById.Add($mapId, $row)
        $lineNumber++
    }

    $selectedIds = New-Object 'Collections.Generic.HashSet[int]'
    $selectionSource = New-Object 'Collections.Generic.Dictionary[int,string]'
    $headers = @('firstMapId', 'resource', 'mapIdCount', 'mapIds', 'mapNames', 'mapTypes', 'nativePathAvailable')
    $selectionRows = @(Import-Csv -LiteralPath $SelectedPath -Header $headers)
    if ($selectionRows.Count -eq 0) {
        throw "Map selection file is empty: $SelectedPath"
    }
    foreach ($selection in $selectionRows) {
        $resource = $selection.resource.Trim().ToLowerInvariant()
        if ([string]::IsNullOrWhiteSpace($resource)) {
            throw "Map selection contains an empty resource"
        }
        $ids = @($selection.mapIds.Split(',') | ForEach-Object {
            $parsed = 0
            if (-not [int]::TryParse($_.Trim(), [ref]$parsed)) {
                throw "Invalid map ID in selection for resource ${resource}: $_"
            }
            $parsed
        })
        if ([int]$selection.mapIdCount -ne $ids.Count -or [int]$selection.firstMapId -ne $ids[0]) {
            throw "Selection count/first ID mismatch for resource: $resource"
        }
        if ($resource -eq 'linanfu') {
            if ($ids -notcontains 29) {
                throw "The linanfu selection must contain map ID 29"
            }
            $ids = @(29)
        }
        foreach ($mapId in $ids) {
            if (-not $officialById.ContainsKey($mapId)) {
                throw "Selected map ID does not exist in official map list: $mapId"
            }
            $official = $officialById[$mapId]
            if ($official.Resource -ne $resource) {
                throw "Selected map ID $mapId belongs to $($official.Resource), not $resource"
            }
            if ($selectedIds.Add($mapId)) {
                $selectionSource.Add($mapId, 'map.txt')
            }
        }
    }

    if ($IncludeFaction) {
        foreach ($official in $officialRows) {
            if ($official.Type -ne 'faction') {
                continue
            }
            if ($selectedIds.Add($official.MapId)) {
                $selectionSource.Add($official.MapId, 'faction')
            }
        }
    }

    $selectedRows = New-Object 'Collections.Generic.List[object]'
    $resources = New-Object 'Collections.Generic.Dictionary[string,object]' ([StringComparer]::OrdinalIgnoreCase)
    $safeMapCount = 0
    foreach ($mapId in @($selectedIds | Sort-Object)) {
        $official = $officialById[$mapId]
        $selectedRows.Add([pscustomobject]@{
            MapId = $official.MapId
            Name = $official.Name
            Resource = $official.Resource
            InfoFile = $official.InfoFile
            Type = $official.Type
            SelectionSource = $selectionSource[$mapId]
        })
        $safe = $official.Type -eq 'village' -or $official.Type -eq 'city' -or $official.Type -eq 'tasksafe'
        if (-not $resources.ContainsKey($official.Resource)) {
            $resources.Add($official.Resource, [pscustomobject]@{
                Resource = $official.Resource
                MapIds = New-Object 'Collections.Generic.List[int]'
                Safe = $false
            })
        }
        $resources[$official.Resource].MapIds.Add($mapId)
        if ($safe) {
            $resources[$official.Resource].Safe = $true
            $safeMapCount++
        }
    }
    $linanIds = @($selectedRows | Where-Object Resource -eq 'linanfu' | ForEach-Object MapId)
    if ($linanIds.Count -ne 1 -or $linanIds[0] -ne 29) {
        throw "Final linanfu selection must contain only map ID 29"
    }
    return [pscustomobject]@{
        Resources = $resources
        SelectedRows = $selectedRows
        MapCount = $selectedRows.Count
        SafeMapCount = $safeMapCount
        SafeResourceCount = @($resources.Values | Where-Object Safe).Count
        SelectionFile = $SelectedPath
        IncludeFaction = $IncludeFaction
    }
}

function Get-ResourceForPath([string]$Path) {
    if (-not $Path.StartsWith('map_publish\', [StringComparison]::OrdinalIgnoreCase)) {
        return $null
    }
    $remainder = $Path.Substring('map_publish\'.Length)
    $separator = $remainder.IndexOf('\')
    if ($separator -ge 0) {
        return $remainder.Substring(0, $separator)
    }
    if ($remainder.EndsWith('.wor', [StringComparison]::OrdinalIgnoreCase)) {
        return $remainder.Substring(0, $remainder.Length - 4)
    }
    return $null
}

function Select-ServerRecords($Records, $MapInfo, [string]$SelectionScope) {
    $selected = New-Object 'Collections.Generic.List[object]'
    foreach ($record in $Records) {
        if ($SelectionScope -eq 'All') {
            $selected.Add($record)
            continue
        }
        $resource = Get-ResourceForPath $record.Path
        if ($null -eq $resource -or -not $MapInfo.Resources.ContainsKey($resource)) {
            continue
        }
        if ($SelectionScope -eq 'MapResources') {
            $selected.Add($record)
            continue
        }
        $leaf = [IO.Path]::GetFileName($record.Path)
        if ($record.Path -eq "map_publish\$resource.wor" -or
            $leaf -eq 'path.txt' -or
            $leaf.EndsWith('_region_s.dat', [StringComparison]::OrdinalIgnoreCase)) {
            $selected.Add($record)
        }
    }
    if ($MaxServerFiles -gt 0 -and $selected.Count -gt $MaxServerFiles) {
        $limited = New-Object 'Collections.Generic.List[object]'
        for ($index = 0; $index -lt $MaxServerFiles; $index++) {
            $limited.Add($selected[$index])
        }
        return ,$limited
    }
    return ,$selected
}

function Read-BytesExact($Reader, [int]$Count, [string]$Context) {
    [byte[]]$bytes = $Reader.ReadBytes($Count)
    if ($bytes.Length -ne $Count) {
        throw "Truncated PAK payload: $Context"
    }
    return ,$bytes
}

function Expand-PakEntry($Reader, $Entry, [MapPakNativeV1.Engine]$Native) {
    if ($Entry.Size -gt [int]::MaxValue -or $Entry.StoredSize -gt [int]::MaxValue) {
        throw "PAK entry is too large for this extractor: $($Entry.Index)"
    }
    if ($Entry.Method -eq 0) {
        if ($Entry.StoredSize -ne $Entry.Size) {
            throw "Plain PAK entry has different stored and logical sizes: $($Entry.Index)"
        }
        $Reader.BaseStream.Position = $Entry.Offset
        return ,(Read-BytesExact $Reader ([int]$Entry.StoredSize) "entry $($Entry.Index)")
    }
    if ($Entry.Method -eq 0x20000000) {
        $Reader.BaseStream.Position = $Entry.Offset
        [byte[]]$compressed = Read-BytesExact $Reader ([int]$Entry.StoredSize) "entry $($Entry.Index)"
        return ,$Native.Decompress($compressed, [int]$Entry.Size)
    }

    $Reader.BaseStream.Position = $Entry.Offset
    $fragmentCount = $Reader.ReadUInt32()
    $tableOffset = $Reader.ReadUInt32()
    $tableSize = [uint64]$fragmentCount * 12
    if ($fragmentCount -eq 0 -or [uint64]$tableOffset + $tableSize -ne [uint64]$Entry.StoredSize) {
        throw "Invalid fragmented entry header: $($Entry.Index)"
    }

    [byte[]]$output = New-Object byte[] ([int]$Entry.Size)
    $outputOffset = 0
    [uint64]$previousFragmentEnd = 8
    for ($fragmentIndex = 0; $fragmentIndex -lt $fragmentCount; $fragmentIndex++) {
        $Reader.BaseStream.Position = [uint64]$Entry.Offset + [uint64]$tableOffset + [uint64]$fragmentIndex * 12
        $relativeOffset = $Reader.ReadUInt32()
        $logicalSize = $Reader.ReadUInt32()
        $flags = $Reader.ReadUInt32()
        $storedSize = $flags -band 0x07ffffff
        $method = $flags -band 0xf0000000
        if ($method -ne 0 -and $method -ne 0x20000000) {
            throw ("Unsupported fragment method 0x{0:x8} in entry {1}" -f $method, $Entry.Index)
        }
        if ([uint64]$relativeOffset -lt $previousFragmentEnd -or
            [uint64]$relativeOffset + [uint64]$storedSize -gt [uint64]$tableOffset -or
            [uint64]$outputOffset + [uint64]$logicalSize -gt [uint64]$output.Length) {
            throw "Fragment bounds are invalid in entry $($Entry.Index)"
        }
        $Reader.BaseStream.Position = [uint64]$Entry.Offset + [uint64]$relativeOffset
        [byte[]]$stored = Read-BytesExact $Reader ([int]$storedSize) "entry $($Entry.Index), fragment $fragmentIndex"
        if ($method -eq 0) {
            if ($storedSize -ne $logicalSize) {
                throw "Plain fragment has different stored and logical sizes in entry $($Entry.Index)"
            }
            [Buffer]::BlockCopy($stored, 0, $output, $outputOffset, [int]$logicalSize)
        }
        else {
            [byte[]]$expanded = $Native.Decompress($stored, [int]$logicalSize)
            [Buffer]::BlockCopy($expanded, 0, $output, $outputOffset, [int]$logicalSize)
        }
        $previousFragmentEnd = [uint64]$relativeOffset + [uint64]$storedSize
        $outputOffset += [int]$logicalSize
    }
    if ($outputOffset -ne $output.Length -or $previousFragmentEnd -ne [uint64]$tableOffset) {
        throw "Fragmented entry did not produce the declared size: $($Entry.Index)"
    }
    return ,$output
}

function Get-SafeOutputPath([string]$Root, [string]$RelativePath) {
    $fullRoot = [IO.Path]::GetFullPath($Root).TrimEnd('\') + '\'
    $candidate = [IO.Path]::GetFullPath((Join-Path $Root $RelativePath))
    if (-not $candidate.StartsWith($fullRoot, [StringComparison]::OrdinalIgnoreCase)) {
        throw "Output path escapes the staging root: $RelativePath"
    }
    return $candidate
}

function Get-MethodName([uint32]$Method) {
    if ($Method -eq 0) { return 'plain' }
    if ($Method -eq 0x10000000) { return 'fragmented' }
    if ($Method -eq 0x20000000) { return 'ucl' }
    return ('0x{0:x8}' -f $Method)
}

function Extract-Records([string]$Source, [string]$PakPath, $Records, [string]$StagingRoot, [MapPakNativeV1.Engine]$Native) {
    $stream = [IO.File]::Open($PakPath, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
    $reader = New-Object IO.BinaryReader($stream)
    $manifestRows = New-Object 'Collections.Generic.List[object]'
    try {
        $position = 0
        foreach ($record in $Records) {
            $position++
            if (($position % 250) -eq 0 -or $position -eq $Records.Count) {
                Write-Progress -Activity "Extracting $Source map assets" -Status "$position / $($Records.Count)" -PercentComplete (($position * 100) / [Math]::Max(1, $Records.Count))
            }
            [byte[]]$bytes = Expand-PakEntry $reader $record.Entry $Native
            $crc = [MapPakNativeV1.Checksums]::Crc32($bytes)
            if ($null -ne $record.ExpectedCrc -and $crc -ne $record.ExpectedCrc) {
                throw ("CRC mismatch for {0}: expected {1:x8}, got {2:x8}" -f $record.Path, $record.ExpectedCrc, $crc)
            }
            $relativeOutput = "$Source\$($record.Path)"
            $target = Get-SafeOutputPath $StagingRoot $relativeOutput
            $parent = Split-Path -Parent $target
            [void][IO.Directory]::CreateDirectory($parent)
            [IO.File]::WriteAllBytes($target, $bytes)
            $manifestRows.Add([pscustomobject]@{
                source = $Source
                index = $record.Entry.Index
                id = ('{0:x8}' -f $record.Entry.Id)
                path = $record.Path
                output = $relativeOutput
                size = $record.Entry.Size
                storedSize = $record.Entry.StoredSize
                method = Get-MethodName $record.Entry.Method
                crc32 = ('{0:x8}' -f $crc)
                expectedCrc32 = if ($null -eq $record.ExpectedCrc) { $null } else { '{0:x8}' -f $record.ExpectedCrc }
                sha256 = [MapPakNativeV1.Checksums]::Sha256($bytes)
            })
        }
        Write-Progress -Activity "Extracting $Source map assets" -Completed
        return ,$manifestRows
    }
    finally {
        $reader.Dispose()
        $stream.Dispose()
    }
}

function Build-ClientRecords($ServerRecords, $MapInfo, $ClientPakInfo, [MapPakNativeV1.Engine]$Native, [string]$SelectionScope) {
    $pathSet = New-Object 'Collections.Generic.HashSet[string]' ([StringComparer]::OrdinalIgnoreCase)
    foreach ($resource in $MapInfo.Resources.Keys) {
        [void]$pathSet.Add("map_publish\$resource\path.txt")
        if ($SelectionScope -ne 'Pathfinding') {
            [void]$pathSet.Add("map_publish\$resource.wor")
        }
    }
    if ($SelectionScope -ne 'Pathfinding') {
        foreach ($record in $ServerRecords) {
            if ($record.Path.EndsWith('_region_s.dat', [StringComparison]::OrdinalIgnoreCase)) {
                [void]$pathSet.Add($record.Path.Substring(0, $record.Path.Length - '_region_s.dat'.Length) + '_region_c.dat')
            }
            else {
                [void]$pathSet.Add($record.Path)
            }
        }
    }

    $records = New-Object 'Collections.Generic.List[object]'
    $candidateRows = New-Object 'Collections.Generic.List[object]'
    $unmatchedPaths = New-Object 'Collections.Generic.List[string]'
    $firstPathById = New-Object 'Collections.Generic.Dictionary[uint32,string]'
    $collisionIds = New-Object 'Collections.Generic.HashSet[uint32]'
    foreach ($path in @($pathSet | Sort-Object)) {
        $id = $Native.Hash('\' + $path)
        if (-not $ClientPakInfo.ById.ContainsKey($id)) {
            $candidateRows.Add([pscustomobject]@{
                path = $path
                id = ('{0:x8}' -f $id)
                matched = $false
                method = $null
            })
            $unmatchedPaths.Add($path)
            continue
        }
        $entry = $ClientPakInfo.ById[$id]
        $candidateRows.Add([pscustomobject]@{
            path = $path
            id = ('{0:x8}' -f $id)
            matched = $true
            method = Get-MethodName $entry.Method
        })
        if ($firstPathById.ContainsKey($id) -and $firstPathById[$id] -ne $path) {
            [void]$collisionIds.Add($id)
        }
        else {
            $firstPathById[$id] = $path
        }
        $records.Add([pscustomobject]@{
            Path = $path
            HashPath = '\' + $path
            ExpectedCrc = $null
            Entry = $entry
        })
    }
    $sortedRecords = New-Object 'Collections.Generic.List[object]'
    foreach ($record in @($records | Sort-Object { $_.Entry.Index }, Path)) {
        $sortedRecords.Add($record)
    }
    return [pscustomobject]@{
        CandidateCount = $pathSet.Count
        CollisionIdCount = $collisionIds.Count
        CandidateRows = $candidateRows
        UnmatchedPaths = $unmatchedPaths
        MatchedUniqueIds = $firstPathById.Count
        Records = $sortedRecords
    }
}

function Write-TsvManifest([string]$Path, $Rows) {
    $writer = New-Object IO.StreamWriter($Path, $false, (New-Object Text.UTF8Encoding($false)))
    try {
        $writer.WriteLine("source`tindex`tid`tpath`toutput`tsize`tstored_size`tmethod`tcrc32`texpected_crc32`tsha256")
        foreach ($row in $Rows) {
            $writer.WriteLine("$($row.source)`t$($row.index)`t$($row.id)`t$($row.path)`t$($row.output)`t$($row.size)`t$($row.storedSize)`t$($row.method)`t$($row.crc32)`t$($row.expectedCrc32)`t$($row.sha256)")
        }
    }
    finally {
        $writer.Dispose()
    }
}

function Write-ClientCandidateManifest([string]$Path, $Rows) {
    $writer = New-Object IO.StreamWriter($Path, $false, (New-Object Text.UTF8Encoding($false)))
    try {
        $writer.WriteLine("path`tid`tmatched`tmethod")
        foreach ($row in $Rows) {
            $writer.WriteLine("$($row.path)`t$($row.id)`t$($row.matched)`t$($row.method)")
        }
    }
    finally {
        $writer.Dispose()
    }
}

function Write-SelectedMapManifest([string]$Path, $Rows) {
    $writer = New-Object IO.StreamWriter($Path, $false, (New-Object Text.UTF8Encoding($false)))
    try {
        $writer.WriteLine("map_id`tmap_name`tresource`tinfo_file`tmap_type`tselection_source")
        foreach ($row in $Rows) {
            $writer.WriteLine("$($row.MapId)`t$($row.Name)`t$($row.Resource)`t$($row.InfoFile)`t$($row.Type)`t$($row.SelectionSource)")
        }
    }
    finally {
        $writer.Dispose()
    }
}

function Install-Staging([string]$StagingRoot, [string]$DestinationRoot, [string]$RunId) {
    if (-not (Test-Path -LiteralPath $DestinationRoot)) {
        Move-Item -LiteralPath $StagingRoot -Destination $DestinationRoot
        return
    }

    $backupRoot = "$DestinationRoot.backup-$RunId"
    if (Test-Path -LiteralPath $backupRoot) {
        throw "Backup path already exists: $backupRoot"
    }
    Move-Item -LiteralPath $DestinationRoot -Destination $backupRoot
    try {
        Move-Item -LiteralPath $StagingRoot -Destination $DestinationRoot
    }
    catch {
        if (-not (Test-Path -LiteralPath $DestinationRoot) -and (Test-Path -LiteralPath $backupRoot)) {
            Move-Item -LiteralPath $backupRoot -Destination $DestinationRoot
        }
        throw
    }
    Remove-Item -LiteralPath $backupRoot -Recurse -Force
}

$serverPakInfo = Read-Pak $ServerPak
$serverPartnerRecords = Read-ServerPartner $ServerPartner $serverPakInfo
$mapInfo = Read-MapResources $MapList $SelectionFile (-not $ExcludeFaction)
$selectedServerRecords = Select-ServerRecords $serverPartnerRecords $mapInfo $Scope
if ($selectedServerRecords.Count -eq 0) {
    throw "The selected scope did not match any server PAK entries"
}

$native = New-Object MapPakNativeV1.Engine($EngineDll)
$runId = (Get-Date).ToUniversalTime().ToString('yyyyMMdd-HHmmss') + '-' + $PID
$stagingRoot = "$OutputRoot.staging-$runId"
if (Test-Path -LiteralPath $stagingRoot) {
    throw "Staging path already exists: $stagingRoot"
}
[void][IO.Directory]::CreateDirectory((Join-Path $stagingRoot 'manifest'))

try {
    $hashProbe = $native.Hash($serverPartnerRecords[0].HashPath)
    if ($hashProbe -ne $serverPartnerRecords[0].Entry.Id) {
        throw ("g_FileNameHash self-check failed: expected {0:x8}, got {1:x8}" -f $serverPartnerRecords[0].Entry.Id, $hashProbe)
    }

    $serverRows = Extract-Records 'server' $ServerPak $selectedServerRecords $stagingRoot $native
    $clientRows = New-Object 'Collections.Generic.List[object]'
    $clientPakInfo = $null
    $clientSelection = $null
    if (-not $SkipClient) {
        $clientPakInfo = Read-Pak $ClientPak
        $clientSelection = Build-ClientRecords $selectedServerRecords $mapInfo $clientPakInfo $native $Scope
        if ($clientSelection.Records.Count -gt 0) {
            $clientRows = Extract-Records 'client-named' $ClientPak $clientSelection.Records $stagingRoot $native
        }
    }

    $manifestDirectory = Join-Path $stagingRoot 'manifest'
    Write-TsvManifest (Join-Path $manifestDirectory "server-files-$runId.tsv") $serverRows
    Write-TsvManifest (Join-Path $manifestDirectory "client-files-$runId.tsv") $clientRows
    Write-SelectedMapManifest (Join-Path $manifestDirectory "selected-map-ids-$runId.tsv") $mapInfo.SelectedRows
    if (-not $SkipClient) {
        Write-ClientCandidateManifest (Join-Path $manifestDirectory "client-candidates-$runId.tsv") $clientSelection.CandidateRows
    }

    $serverArchiveSha = (Get-FileHash -Algorithm SHA256 -LiteralPath $ServerPak).Hash.ToLowerInvariant()
    $clientArchiveSha = if ($SkipClient) { $null } else { (Get-FileHash -Algorithm SHA256 -LiteralPath $ClientPak).Hash.ToLowerInvariant() }
    $summary = [ordered]@{
        generatedUtc = (Get-Date).ToUniversalTime().ToString('o')
        scope = $Scope
        maxServerFiles = $MaxServerFiles
        outputRoot = $OutputRoot
        mapList = [ordered]@{
            selectionFile = $mapInfo.SelectionFile
            includeFaction = $mapInfo.IncludeFaction
            rows = $mapInfo.MapCount
            resources = $mapInfo.Resources.Count
            safeRows = $mapInfo.SafeMapCount
            safeResources = $mapInfo.SafeResourceCount
        }
        server = [ordered]@{
            archive = $ServerPak
            archiveBytes = $serverPakInfo.Length
            archiveSha256 = $serverArchiveSha
            headerCrc32 = ('{0:x8}' -f $serverPakInfo.ArchiveCrc)
            archiveEntries = $serverPakInfo.Count
            selectedEntries = $serverRows.Count
            verifiedCrcEntries = $serverRows.Count
            logicalBytes = ($serverRows | Measure-Object -Property size -Sum).Sum
            storedBytes = ($serverRows | Measure-Object -Property storedSize -Sum).Sum
        }
        client = if ($SkipClient) { $null } else { [ordered]@{
            archive = $ClientPak
            archiveBytes = $clientPakInfo.Length
            archiveSha256 = $clientArchiveSha
            headerCrc32 = ('{0:x8}' -f $clientPakInfo.ArchiveCrc)
            archiveEntries = $clientPakInfo.Count
            candidatePaths = $clientSelection.CandidateCount
            matchedPaths = $clientRows.Count
            matchedUniqueEntries = $clientSelection.MatchedUniqueIds
            hashCollisionIds = $clientSelection.CollisionIdCount
            unmatchedExpectedPaths = @($clientSelection.UnmatchedPaths)
            anonymousEntries = $clientPakInfo.Count - $clientSelection.MatchedUniqueIds
            fingerprintedSha256Paths = $clientRows.Count
            logicalBytes = ($clientRows | Measure-Object -Property size -Sum).Sum
            storedBytes = ($clientRows | Measure-Object -Property storedSize -Sum).Sum
        } }
    }
    $summaryPath = Join-Path $manifestDirectory "map-paks-$runId.json"
    [IO.File]::WriteAllText($summaryPath, ($summary | ConvertTo-Json -Depth 8), (New-Object Text.UTF8Encoding($false)))

    Install-Staging $stagingRoot $OutputRoot $runId
    Write-Host "Extraction completed."
    Write-Host "Output: $OutputRoot"
    Write-Host "Manifest: $(Join-Path $OutputRoot "manifest\map-paks-$runId.json")"
    Write-Host "Server files: $($serverRows.Count)"
    if (-not $SkipClient) {
        Write-Host "Client files: $($clientRows.Count) / $($clientSelection.CandidateCount) named candidates"
    }
}
catch {
    Write-Warning "Extraction failed; staging was preserved for inspection: $stagingRoot"
    throw
}
finally {
    $native.Dispose()
}
