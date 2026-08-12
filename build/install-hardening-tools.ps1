[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$requiredGoVersion = 'go1.26.4'
$requiredGoModVersion = '1.25.0'
$garbleVersion = 'v0.17.0'
$requiredGarbleVersion = "mvdan.cc/garble $garbleVersion"
$toolDirectory = Join-Path $PSScriptRoot '.tools'
$garblePath = Join-Path $toolDirectory 'garble.exe'
$lockPath = Join-Path $toolDirectory 'release-toolchain-lock.json'
$localPythonPath = if ([string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) {
    $null
} else {
    Join-Path $env:LOCALAPPDATA 'Python\bin\python.exe'
}

if (-not [string]::IsNullOrWhiteSpace($env:GOFLAGS)) {
    throw 'GOFLAGS must be empty while provisioning the release toolchain.'
}
if (-not [string]::IsNullOrWhiteSpace($env:GOWORK) -and $env:GOWORK -ne 'off') {
    throw 'GOWORK must be unset or off while provisioning the release toolchain.'
}
if (-not [string]::IsNullOrWhiteSpace($env:GOTOOLCHAIN) -and $env:GOTOOLCHAIN -ne 'local') {
    throw 'GOTOOLCHAIN must be unset or local while provisioning the release toolchain.'
}
if (-not [string]::IsNullOrWhiteSpace($env:GOROOT)) {
    throw 'GOROOT must be unset while provisioning the release toolchain.'
}
if (-not [string]::IsNullOrWhiteSpace($env:GOCACHEPROG)) {
    throw 'GOCACHEPROG must be unset while provisioning the release toolchain.'
}

$env:GOENV = 'off'
$env:GOWORK = 'off'
$env:GOFLAGS = ''
$env:GOTOOLCHAIN = 'local'
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
$env:GOAMD64 = 'v1'
$env:CGO_ENABLED = '0'
$env:GOROOT = $null
$env:GOCACHEPROG = $null

$goCommand = Get-Command go.exe -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
if (-not $goCommand) {
    throw 'Go was not found in PATH.'
}
$goExecutable = (Get-Item -LiteralPath $goCommand.Source -ErrorAction Stop).FullName
$goItem = Get-Item -LiteralPath $goExecutable -ErrorAction Stop
if ($goItem.PSIsContainer -or
    ($goItem.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
    throw "go.exe must be a regular non-reparse file: $goExecutable"
}

$pythonExecutable = if ($localPythonPath -and (Test-Path -LiteralPath $localPythonPath)) {
    (Get-Item -LiteralPath $localPythonPath -ErrorAction Stop).FullName
} else {
    $pythonCommand = Get-Command python.exe -CommandType Application -ErrorAction SilentlyContinue |
        Select-Object -First 1
    if (-not $pythonCommand) {
        throw "Python was not found at $localPythonPath or in PATH."
    }
    (Get-Item -LiteralPath $pythonCommand.Source -ErrorAction Stop).FullName
}
$pythonItem = Get-Item -LiteralPath $pythonExecutable -ErrorAction Stop
if ($pythonItem.PSIsContainer -or
    ($pythonItem.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
    throw "python.exe must be a regular non-reparse file: $pythonExecutable"
}
$pythonIdentityCommand =
    'import platform,sys;print(sys.implementation.name+chr(32)+platform.python_version())'
$pythonIdentity = ((@(& $pythonExecutable -I -S -c $pythonIdentityCommand) -join '').Trim())
if ($LASTEXITCODE -ne 0 -or $pythonIdentity -notmatch '^cpython 3\.[0-9]+\.[0-9]+$') {
    throw "Expected a CPython 3 interpreter; observed $pythonIdentity"
}

$observedGoVersion = ((@(& $goExecutable env GOVERSION) -join '').Trim())
if ($LASTEXITCODE -ne 0 -or $observedGoVersion -ne $requiredGoVersion) {
    throw "Expected exactly $requiredGoVersion; observed $observedGoVersion"
}
$modulePath = Join-Path $PSScriptRoot '..\bot-platform\go.mod'
$moduleSource = Get-Content -Raw -LiteralPath $modulePath -Encoding UTF8
if ($moduleSource -notmatch ('(?m)^go\s+' + [regex]::Escape($requiredGoModVersion) + '\s*$')) {
    throw "go.mod must declare exactly go $requiredGoModVersion"
}

New-Item -ItemType Directory -Force -Path $toolDirectory | Out-Null
$env:GOBIN = $toolDirectory

Write-Host "Installing pinned Garble $garbleVersion with $requiredGoVersion..."
& $goExecutable install "mvdan.cc/garble@$garbleVersion"
if ($LASTEXITCODE -ne 0) {
    throw "go install garble failed with exit code $LASTEXITCODE"
}

if (-not (Test-Path -LiteralPath $garblePath -PathType Leaf)) {
    throw "garble was not found at $garblePath"
}
$garbleItem = Get-Item -LiteralPath $garblePath -ErrorAction Stop
if (($garbleItem.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
    throw "garble.exe must be a regular non-reparse file: $garblePath"
}

$garbleOutput = @(& $garblePath version)
$garbleExitCode = $LASTEXITCODE
$observedGarbleVersion = ([string]($garbleOutput | Select-Object -First 1)).Trim()
if ($garbleExitCode -ne 0 -or $observedGarbleVersion -ne $requiredGarbleVersion) {
    throw "Expected exactly $requiredGarbleVersion; observed $observedGarbleVersion"
}

$lock = [ordered]@{
    format = 'KT_RELEASE_TOOLCHAIN2'
    go_version = $requiredGoVersion
    go_executable = $goExecutable
    go_sha256 = (Get-FileHash -LiteralPath $goExecutable -Algorithm SHA256).Hash.ToLowerInvariant()
    garble_version = $requiredGarbleVersion
    garble_sha256 = (Get-FileHash -LiteralPath $garblePath -Algorithm SHA256).Hash.ToLowerInvariant()
    python_identity = $pythonIdentity
    python_executable = $pythonExecutable
    python_sha256 = (Get-FileHash -LiteralPath $pythonExecutable -Algorithm SHA256).Hash.ToLowerInvariant()
    generated_utc = [DateTime]::UtcNow.ToString('o')
}
$json = $lock | ConvertTo-Json
$temporaryLockPath = Join-Path $toolDirectory (
    '.release-toolchain-lock.' + [Guid]::NewGuid().ToString('N') + '.tmp')
try {
    [IO.File]::WriteAllText($temporaryLockPath, $json + [Environment]::NewLine,
        (New-Object Text.UTF8Encoding($false)))
    if (Test-Path -LiteralPath $lockPath -PathType Leaf) {
        [IO.File]::Replace($temporaryLockPath, $lockPath, $null, $true)
    } else {
        [IO.File]::Move($temporaryLockPath, $lockPath)
    }
} finally {
    if (Test-Path -LiteralPath $temporaryLockPath) {
        Remove-Item -LiteralPath $temporaryLockPath -Force
    }
}

Write-Host "Ready: set BOT_BUILD_PROFILE=release before running build-loginprobe.bat for production."
Write-Host "Approved toolchain lock: $lockPath"
