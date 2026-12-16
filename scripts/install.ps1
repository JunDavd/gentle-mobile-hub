# Install the gentle-mobile-hub server binary on Windows (amd64).
#
#   irm https://github.com/JunDavd/gentle-mobile-hub/releases/latest/download/install.ps1 | iex
#
# Or, to pass parameters:
#   & ([scriptblock]::Create((irm https://github.com/JunDavd/gentle-mobile-hub/releases/latest/download/install.ps1))) -Version v0.2.0 -AddToPath
#
# Environment: VERSION and INSTALL_DIR are defaults for -Version and -InstallDir.
# GENTLE_MOBILE_HUB_DOWNLOAD_BASE replaces the release download URL
# (assets are read from "$Base/<asset>"; http(s) URL or local directory).
# The binary is verified against the release SHA256SUMS and run once before it replaces
# anything, so a failed download, verification or start leaves an existing install untouched.
[CmdletBinding()]
param(
    [string]$Version = $(if ($env:VERSION) { $env:VERSION } else { 'latest' }),
    [string]$InstallDir = $(if ($env:INSTALL_DIR) { $env:INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'gentle-mobile-hub\bin' }),
    [switch]$AddToPath
)

# Everything runs in a child scope: under `irm | iex` the script shares the caller's scope,
# and preferences or variables set here must not leak into the user's session.
# (Only the TLS 1.2 flag below is process-wide; it is additive.)
& {
    param([string]$Version, [string]$InstallDir, [bool]$AddToPath)

    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'

    $Repo = 'JunDavd/gentle-mobile-hub'
    $Asset = 'gentle-mobile-hub-windows-amd64.exe'
    $Bin = 'gentle-mobile-hub.exe'

    # Throw instead of exit: under `irm | iex`, exit would close the user's terminal.
    function Fail([string]$Message) {
        throw "gentle-mobile-hub install: $Message"
    }

    # Windows PowerShell 5.1 may default to TLS 1.0/1.1, which GitHub rejects.
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $arch = $env:PROCESSOR_ARCHITECTURE
    if ($env:PROCESSOR_ARCHITEW6432) { $arch = $env:PROCESSOR_ARCHITEW6432 }
    if ($arch -ne 'AMD64') { Fail "unsupported architecture: $arch (supported: AMD64)" }

    if ($env:GENTLE_MOBILE_HUB_DOWNLOAD_BASE) {
        $Base = $env:GENTLE_MOBILE_HUB_DOWNLOAD_BASE.TrimEnd('/', '\')
    } elseif ($Version -eq 'latest') {
        $Base = "https://github.com/$Repo/releases/latest/download"
    } else {
        $Tag = if ($Version.StartsWith('v')) { $Version } else { "v$Version" }
        $Base = "https://github.com/$Repo/releases/download/$Tag"
    }

    $Tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("gentle-mobile-hub-" + [System.Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $Tmp | Out-Null
    $Staged = $null

    function Get-Asset([string]$Name, [string]$OutFile) {
        try {
            if ($Base -match '^https?://') {
                Invoke-WebRequest -UseBasicParsing -Uri "$Base/$Name" -OutFile $OutFile
            } else {
                Copy-Item -LiteralPath (Join-Path $Base $Name) -Destination $OutFile
            }
        } catch {
            Fail "download failed: $Base/$Name ($($_.Exception.Message))"
        }
    }

    try {
        Write-Host "Downloading $Asset ($Version)..."
        $AssetPath = Join-Path $Tmp $Asset
        $SumsPath = Join-Path $Tmp 'SHA256SUMS'
        Get-Asset $Asset $AssetPath
        Get-Asset 'SHA256SUMS' $SumsPath

        $Expected = $null
        foreach ($line in Get-Content -LiteralPath $SumsPath) {
            $parts = $line.Trim() -split '\s+', 2
            if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $Asset) { $Expected = $parts[0]; break }
        }
        if (-not $Expected) { Fail "SHA256SUMS has no entry for $Asset; refusing to install" }

        $Actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $AssetPath).Hash
        if ($Actual.ToLowerInvariant() -ne $Expected.ToLowerInvariant()) {
            Fail "checksum mismatch for $Asset (expected $($Expected.ToLowerInvariant()), got $($Actual.ToLowerInvariant())); refusing to install"
        }
        Write-Host 'Checksum verified.'

        New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
        $Target = Join-Path $InstallDir $Bin
        $Staged = Join-Path $InstallDir ".gentle-mobile-hub.$PID.new.exe"
        Copy-Item -LiteralPath $AssetPath -Destination $Staged -Force
        & $Staged version
        if ($LASTEXITCODE -ne 0) { Fail "the downloaded binary does not run from $InstallDir; the existing installation was left untouched" }
        Move-Item -LiteralPath $Staged -Destination $Target -Force
        $Staged = $null
        Write-Host "Installed $Target"

        $UserPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        $OnPath = ($UserPath -split ';') -contains $InstallDir
        if ($AddToPath -and -not $OnPath) {
            $NewPath = if ($UserPath) { "$UserPath;$InstallDir" } else { $InstallDir }
            [Environment]::SetEnvironmentVariable('Path', $NewPath, 'User')
            Write-Host "Added $InstallDir to your user PATH. Open a new terminal to use it."
        } elseif (-not $OnPath) {
            Write-Host "Add $InstallDir to your PATH, or re-run with -AddToPath."
        }
        Write-Host "Next: run 'gentle-mobile-hub doctor' to check the Android SDK, agent-device and expo-device-hub."
    } finally {
        if ($Staged -and (Test-Path -LiteralPath $Staged)) { Remove-Item -LiteralPath $Staged -Force }
        Remove-Item -LiteralPath $Tmp -Recurse -Force -ErrorAction SilentlyContinue
    }
} $Version $InstallDir $AddToPath.IsPresent
