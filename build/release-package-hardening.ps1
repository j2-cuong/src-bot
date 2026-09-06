[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [ValidateSet('VerifyIssuer', 'AssertSanitizedEnv', 'WriteManifest', 'PruneArchive')]
    [string]$Action,

    [string]$TrustedIssuerSource = '',
    [string]$ApprovedIssuerSource = '',
    [string]$EnvironmentPath = '',
    [string]$StageDirectory = '',
    [string]$ManifestName = 'release-manifest.json',
    [string]$BuildProfile = '',
    [string]$ToolchainLock = '',
    [string]$GoExecutable = '',
    [string]$GarbleExecutable = '',
    [string]$PythonExecutable = '',
    [string]$GoVersion = '',
    [string]$GarbleVersion = '',
    [string]$BuildDirectory = '',
    [string]$ArchiveDirectory = '',
    [string]$OutputDirectory = '',
    [string]$PreviousOutput = '',
    [ValidateRange(1, 1024)]
    [int]$ArchiveMaxEntries = 8,
    [long]$ArchiveMaxBytes = 1GB
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'
# [FIX_BUILD 2026-09-06] Windows PowerShell có thể chỉ auto-load binary cmdlet của
# Utility trước các script function; import tường minh để checksum luôn tồn tại.
Import-Module Microsoft.PowerShell.Utility -ErrorAction Stop
$script:SensitiveSettingNamePattern = '(?i)(?:PASSWORD|PASSPHRASE|PASS|SECRET|TOKEN|PRIVATE_KEY|API_KEY|AUTH|CREDENTIAL|COOKIE|DSN)'
$script:ArchiveNamePattern = '^(?:runtime-backup|stale-package|failed-package)-(?<stamp>\d{8}-\d{6}-\d{7})$'

function Resolve-FullPath {
    param([string]$Path, [string]$Description)

    if ([string]::IsNullOrWhiteSpace($Path)) {
        throw "$Description is required."
    }
    try {
        return [IO.Path]::GetFullPath($Path)
    } catch {
        throw "$Description has invalid path syntax: $($_.Exception.Message)"
    }
}

function Get-RegularFile {
    param([string]$Path, [string]$Description)

    $fullPath = Resolve-FullPath -Path $Path -Description $Description
    if (-not (Test-Path -LiteralPath $fullPath -PathType Leaf)) {
        throw "$Description was not found."
    }
    $item = Get-Item -LiteralPath $fullPath -Force
    if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
        throw "$Description must be a regular non-reparse file."
    }
    return $item
}

function Get-ApprovedIssuerDigest {
    param([string]$Path, [switch]$AllowUnconfigured)

    $item = Get-RegularFile -Path $Path -Description 'Independent issuer approval source'
    $source = Get-Content -Raw -LiteralPath $item.FullName -Encoding UTF8
    $matches = [regex]::Matches(
        $source,
        '(?m)^\s*const\s+approvedIssuerPublicKeySHA256\s*=\s*"(?<digest>[^"]*)"\s*$')
    if ($matches.Count -ne 1) {
        throw 'The independent issuer approval lock is missing or ambiguous.'
    }
    $digest = $matches[0].Groups['digest'].Value
    if ([string]::IsNullOrEmpty($digest) -and $AllowUnconfigured) {
        return $null
    }
    if ($digest -notmatch '^[0-9a-f]{64}$') {
        throw 'The independent issuer approval lock is unconfigured or malformed.'
    }
    return $digest
}

function Get-GeneratedIssuerDigest {
    param([string]$Path, [switch]$AllowPlaceholder)

    $item = Get-RegularFile -Path $Path -Description 'Generated issuer key source'
    $source = Get-Content -Raw -LiteralPath $item.FullName -Encoding UTF8
    $digestMatch = [regex]::Match(
        $source,
        '(?s)\bvar\s+issuerExpectedPublicKeyDigest\s*=\s*\[32\]byte\s*\{(?<body>.*?)\}')
    if (-not $digestMatch.Success) {
        if ($AllowPlaceholder -and $source -match '\btrustedIssuerPublicKeyBytes\s*=\s*\[32\]byte\s*\{\s*\}') {
            return $null
        }
        throw 'The generated issuer key source does not expose its expected public-key digest.'
    }
    if ($source -notmatch '\bissuerShardDispatch\b' -or $item.Length -lt 4096) {
        throw 'The generated issuer key source is not a hardened issuer key.'
    }
    $body = $digestMatch.Groups['body'].Value
    $byteMatches = [regex]::Matches($body, '0x(?<hex>[0-9a-fA-F]{2})')
    $residue = [regex]::Replace($body, '0x[0-9a-fA-F]{2}|[\s,]', '')
    if ($byteMatches.Count -ne 32 -or $residue.Length -ne 0) {
        throw 'The generated issuer public-key digest has an invalid encoding.'
    }
    return (($byteMatches | ForEach-Object { $_.Groups['hex'].Value }) -join '').ToLowerInvariant()
}

function Assert-IssuerTrust {
    $approvedDigest = Get-ApprovedIssuerDigest -Path $ApprovedIssuerSource
    $generatedDigest = Get-GeneratedIssuerDigest -Path $TrustedIssuerSource
    if ($approvedDigest -cne $generatedDigest) {
        throw 'The generated issuer key does not match the independently approved fingerprint.'
    }
}

function Assert-SanitizedEnvironment {
    $item = Get-RegularFile -Path $EnvironmentPath -Description 'Staged ENV'
    $unsafe = New-Object 'System.Collections.Generic.List[string]'
    foreach ($raw in Get-Content -LiteralPath $item.FullName -Encoding UTF8) {
        $line = $raw.Trim()
        if (-not $line -or $line.StartsWith('#') -or
            $line -notmatch '^([A-Za-z0-9_]+)\s*=\s*(.*)$') {
            continue
        }
        $name = $matches[1]
        if ($name -match $script:SensitiveSettingNamePattern -and
            -not [string]::IsNullOrWhiteSpace($matches[2])) {
            [void]$unsafe.Add($name)
        }
    }
    if ($unsafe.Count -gt 0) {
        $names = @($unsafe | Sort-Object -Unique) -join ', '
        throw "Package ENV contains non-empty sensitive fields: $names. Values are suppressed."
    }
}

function Get-SafeTreeFiles {
    param([string]$Root)

    $rootPath = Resolve-FullPath -Path $Root -Description 'Tree root'
    if (-not (Test-Path -LiteralPath $rootPath -PathType Container)) {
        throw 'Tree root was not found.'
    }
    $rootItem = Get-Item -LiteralPath $rootPath -Force
    if (($rootItem.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
        throw 'Tree root must not be a reparse point.'
    }
    $directories = New-Object 'System.Collections.Generic.Queue[string]'
    $files = New-Object 'System.Collections.Generic.List[System.IO.FileInfo]'
    $directories.Enqueue($rootItem.FullName)
    while ($directories.Count -gt 0) {
        $directory = $directories.Dequeue()
        foreach ($child in Get-ChildItem -LiteralPath $directory -Force) {
            if (($child.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
                throw "Reparse points are forbidden in protected trees: $($child.FullName)"
            }
            if ($child.PSIsContainer) {
                $directories.Enqueue($child.FullName)
            } else {
                [void]$files.Add($child)
            }
        }
    }
    return $files.ToArray()
}

function Get-TreeSize {
    param([string]$Root)

    $rootPath = Resolve-FullPath -Path $Root -Description 'Archive entry'
    $rootItem = Get-Item -LiteralPath $rootPath -Force
    if (-not $rootItem.PSIsContainer -or
        ($rootItem.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
        throw 'Archive entry must be a regular non-reparse directory.'
    }
    $directories = New-Object 'System.Collections.Generic.Queue[string]'
    $directories.Enqueue($rootItem.FullName)
    $total = 0L
    while ($directories.Count -gt 0) {
        $directory = $directories.Dequeue()
        foreach ($child in Get-ChildItem -LiteralPath $directory -Force) {
            if (($child.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
                throw "Reparse points are forbidden in archives: $($child.FullName)"
            }
            if ($child.PSIsContainer) {
                $directories.Enqueue($child.FullName)
                continue
            }
            $length = [long]$child.Length
            if ($total -gt ([long]::MaxValue - $length)) {
                throw 'Archive byte count overflowed Int64.'
            }
            $total += $length
        }
    }
    return $total
}

function Remove-OldArchiveEntries {
    if ($ArchiveMaxBytes -le 0) {
        throw 'Archive byte limit must be positive.'
    }
    $build = (Resolve-FullPath -Path $BuildDirectory -Description 'Build directory').TrimEnd('\')
    $archive = (Resolve-FullPath -Path $ArchiveDirectory -Description 'Archive directory').TrimEnd('\')
    $buildItem = Get-Item -LiteralPath $build -Force
    if (-not $buildItem.PSIsContainer -or
        ($buildItem.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
        throw 'Build directory must be a regular non-reparse directory.'
    }
    $archiveParent = ([IO.Path]::GetDirectoryName($archive)).TrimEnd('\')
    if (-not $archiveParent.Equals($build, [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Archive pruning is restricted to a direct child of the build directory.'
    }
    foreach ($protectedPath in @($build, $OutputDirectory, $StageDirectory, $PreviousOutput)) {
        if ([string]::IsNullOrWhiteSpace($protectedPath)) {
            continue
        }
        $resolved = (Resolve-FullPath -Path $protectedPath -Description 'Protected build path').TrimEnd('\')
        if ($archive.Equals($resolved, [StringComparison]::OrdinalIgnoreCase)) {
            throw 'Archive directory collides with a protected build path.'
        }
    }
    if (-not (Test-Path -LiteralPath $archive)) {
        return
    }
    $archiveItem = Get-Item -LiteralPath $archive -Force
    if (-not $archiveItem.PSIsContainer -or
        ($archiveItem.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
        throw 'Archive root must be a regular non-reparse directory.'
    }

    $entries = New-Object 'System.Collections.Generic.List[object]'
    foreach ($item in Get-ChildItem -LiteralPath $archive -Force) {
        $match = [regex]::Match($item.Name, $script:ArchiveNamePattern)
        if (-not $match.Success) {
            continue
        }
        if (-not $item.PSIsContainer -or
            ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
            throw "Managed archive entry is not a regular directory: $($item.Name)"
        }
        $timestamp = [DateTime]::ParseExact(
            $match.Groups['stamp'].Value,
            'yyyyMMdd-HHmmss-fffffff',
            [Globalization.CultureInfo]::InvariantCulture,
            [Globalization.DateTimeStyles]::AssumeLocal)
        [void]$entries.Add([pscustomobject]@{
            Item = $item
            Timestamp = $timestamp
            Bytes = (Get-TreeSize -Root $item.FullName)
        })
    }

    $ordered = New-Object 'System.Collections.Generic.List[object]'
    foreach ($entry in @($entries.ToArray() | Sort-Object -Property Timestamp)) {
        [void]$ordered.Add($entry)
    }
    $totalBytes = 0L
    foreach ($entry in $ordered) {
        $entryBytes = [long]$entry.Bytes
        if ($totalBytes -gt ([long]::MaxValue - $entryBytes)) {
            throw 'Aggregate archive byte count overflowed Int64.'
        }
        $totalBytes += $entryBytes
    }
    while ($ordered.Count -gt $ArchiveMaxEntries -or $totalBytes -gt $ArchiveMaxBytes) {
        $victim = $ordered[0]
        $target = [IO.Path]::GetFullPath($victim.Item.FullName).TrimEnd('\')
        if (-not ([IO.Path]::GetDirectoryName($target)).TrimEnd('\').Equals(
                $archive, [StringComparison]::OrdinalIgnoreCase) -or
            $victim.Item.Name -notmatch $script:ArchiveNamePattern) {
            throw 'Refusing to prune an archive entry outside the exact archive root.'
        }
        $current = Get-Item -LiteralPath $target -Force
        if (-not $current.PSIsContainer -or
            ($current.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
            throw 'Refusing to prune a non-directory or reparse archive entry.'
        }
        Remove-Item -LiteralPath $target -Recurse -Force -ErrorAction Stop
        if (Test-Path -LiteralPath $target) {
            throw 'Archive entry remained after pruning.'
        }
        $totalBytes -= [long]$victim.Bytes
        $ordered.RemoveAt(0)
        Write-Host ("[CLEAN] Pruned archive entry name={0} bytes={1}" -f
            $victim.Item.Name, $victim.Bytes)
    }
}

function Write-ReleaseManifest {
    if ($BuildProfile -notin @('release', 'diagnostic')) {
        throw 'Build profile must be release or diagnostic.'
    }
    if ($ManifestName -cne 'release-manifest.json') {
        throw 'Release manifest name is fixed by the package schema.'
    }
    $stage = (Resolve-FullPath -Path $StageDirectory -Description 'Stage directory').TrimEnd('\')
    $manifestPath = [IO.Path]::GetFullPath((Join-Path $stage $ManifestName))
    if (-not ([IO.Path]::GetDirectoryName($manifestPath)).TrimEnd('\').Equals(
            $stage, [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Release manifest must be a direct child of the stage directory.'
    }
    if (Test-Path -LiteralPath $manifestPath) {
        throw 'Release manifest already exists in the fresh stage directory.'
    }

    $approvedDigest = Get-ApprovedIssuerDigest -Path $ApprovedIssuerSource -AllowUnconfigured
    $generatedDigest = Get-GeneratedIssuerDigest -Path $TrustedIssuerSource -AllowPlaceholder
    if ($approvedDigest -and $generatedDigest -and $approvedDigest -cne $generatedDigest) {
        throw 'Approved and generated issuer fingerprints differ.'
    }
    if ($BuildProfile -eq 'release' -and
        (-not $approvedDigest -or -not $generatedDigest)) {
        throw 'Release manifests require an independently approved issuer fingerprint.'
    }
    $issuerDigest = if ($generatedDigest) { $generatedDigest } else { $approvedDigest }
    $issuerKeyID = if ($issuerDigest) { $issuerDigest.Substring(0, 16) } else { $null }
    $issuerApproved = [bool]($approvedDigest -and $generatedDigest -and
        $approvedDigest -ceq $generatedDigest)

    $goItem = Get-RegularFile -Path $GoExecutable -Description 'Go executable'
    $pythonItem = Get-RegularFile -Path $PythonExecutable -Description 'Python executable'
    $goHash = (Get-FileHash -LiteralPath $goItem.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    $pythonHash = (Get-FileHash -LiteralPath $pythonItem.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($BuildProfile -eq 'release') {
        $lockItem = Get-RegularFile -Path $ToolchainLock -Description 'Release toolchain lock'
        $garbleItem = Get-RegularFile -Path $GarbleExecutable -Description 'Garble executable'
        $lock = Get-Content -Raw -LiteralPath $lockItem.FullName -Encoding UTF8 | ConvertFrom-Json
        if ($lock.format -ne 'KT_RELEASE_TOOLCHAIN2' -or
            [string]$lock.go_version -cne $GoVersion -or
            [string]$lock.garble_version -cne $GarbleVersion -or
            [string]::IsNullOrWhiteSpace([string]$lock.python_identity)) {
            throw 'Release toolchain lock format is unsupported.'
        }
        $garbleHash = (Get-FileHash -LiteralPath $garbleItem.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($goHash -cne [string]$lock.go_sha256 -or
            $garbleHash -cne [string]$lock.garble_sha256 -or
            $pythonHash -cne [string]$lock.python_sha256) {
            throw 'Release manifest toolchain hashes differ from the approved lock.'
        }
        $pythonIdentity = [string]$lock.python_identity
        $garbleRecord = [ordered]@{
            used = $true
            version = [string]$lock.garble_version
            executable_sha256 = $garbleHash
        }
    } else {
        $identityScript = 'import platform,sys;print(sys.implementation.name+chr(32)+platform.python_version())'
        $pythonOutput = @(& $pythonItem.FullName -I -S -c $identityScript)
        if ($LASTEXITCODE -ne 0) {
            throw 'Could not read the diagnostic Python identity.'
        }
        $pythonIdentity = (($pythonOutput -join '').Trim())
        if ($pythonIdentity -notmatch '^cpython 3\.[0-9]+\.[0-9]+$') {
            throw 'Diagnostic Python identity is unsupported.'
        }
        $garbleRecord = [ordered]@{
            used = $false
            version = $null
            executable_sha256 = $null
        }
    }

    $artifactRows = New-Object 'System.Collections.Generic.List[object]'
    foreach ($file in @(Get-SafeTreeFiles -Root $stage | Sort-Object FullName)) {
        if ($file.FullName.Equals($manifestPath, [StringComparison]::OrdinalIgnoreCase)) {
            continue
        }
        $relative = $file.FullName.Substring($stage.Length + 1).Replace('\', '/')
        [void]$artifactRows.Add([ordered]@{
            path = $relative
            bytes = [long]$file.Length
            sha256 = (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
        })
    }
    $manifest = [ordered]@{
        format = 'KT_RELEASE_MANIFEST1'
        schema_version = 1
        profile = $BuildProfile
        created_utc = [DateTime]::UtcNow.ToString('o')
        architecture = 'amd64'
        issuer = [ordered]@{
            sha256 = $issuerDigest
            key_id = $issuerKeyID
            independently_approved = $issuerApproved
        }
        toolchain = [ordered]@{
            go = [ordered]@{
                version = $GoVersion
                executable_sha256 = $goHash
            }
            garble = $garbleRecord
            python = [ordered]@{
                identity = $pythonIdentity
                executable_sha256 = $pythonHash
            }
        }
        artifact_hash_scope = 'all package files except release-manifest.json'
        artifacts = $artifactRows.ToArray()
    }
    $json = $manifest | ConvertTo-Json -Depth 8
    [IO.File]::WriteAllText($manifestPath, $json + [Environment]::NewLine,
        (New-Object Text.UTF8Encoding($false)))
}

switch ($Action) {
    'VerifyIssuer' { Assert-IssuerTrust; break }
    'AssertSanitizedEnv' { Assert-SanitizedEnvironment; break }
    'WriteManifest' { Write-ReleaseManifest; break }
    'PruneArchive' { Remove-OldArchiveEntries; break }
}
