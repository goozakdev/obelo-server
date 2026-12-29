<#
.SYNOPSIS
    Builds the Obelo Server Windows Inno Setup installer (.exe).

.DESCRIPTION
    Stages the Windows release payload (obelo.exe, ffmpeg.exe, ffprobe.exe,
    LICENSE, README.md, FFMPEG-LICENSE.txt, FFMPEG-SOURCE.txt), obelo-tray.exe
    (built automatically with a version-stamped .syso resource object when
    -TrayBinaryPath is omitted), packaging/assets/obelo.ico, and
    packaging/windows/obelo.env, then invokes Inno Setup 6 (ISCC.exe) to
    produce <OutDir>/obelo_<Version>_windows_<Arch>_setup.exe (supporting
    amd64 and arm64).

.PARAMETER Version
    Release version without a leading "v" (for example, "0.2.0" or "0.0.0-dev").

.PARAMETER ArchivePath
    Path to obelo_<version>_windows_<arch>.zip (amd64 or arm64) produced by
    scripts/package-release.sh, or to an extracted directory containing
    obelo.exe, ffmpeg.exe, ffprobe.exe, LICENSE, README.md,
    FFMPEG-LICENSE.txt, and FFMPEG-SOURCE.txt.

.PARAMETER OutDir
    Destination directory for the compiled setup executable. Defaults to "dist".

.PARAMETER TrayBinaryPath
    Optional path to a pre-built obelo-tray.exe matching -Arch. When omitted,
    this script generates cmd/obelo-tray/rsrc_windows_<Arch>.syso via
    cmd/obelo-tray/genrsrc, compiles obelo-tray.exe with CGO_ENABLED=0
    GOOS=windows GOARCH=<Arch> and -ldflags "-H=windowsgui", and removes the
    temporary .syso afterward.

.PARAMETER IsccPath
    Optional explicit path to ISCC.exe. Auto-discovered on PATH or standard
    Inno Setup 6 install locations when omitted.

.PARAMETER Arch
    Target Windows architecture ("amd64" or "arm64"). Defaults to "amd64".
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$Version,

    [Parameter(Mandatory = $true)]
    [string]$ArchivePath,

    [string]$OutDir = "dist",

    [string]$TrayBinaryPath = "",

    [string]$IsccPath = "",

    [ValidateSet("amd64", "arm64")]
    [string]$Arch = "amd64"
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

function Resolve-IsccExecutable {
    param([string]$ExplicitPath)

    if (-not [string]::IsNullOrWhiteSpace($ExplicitPath)) {
        if (-not (Test-Path -LiteralPath $ExplicitPath -PathType Leaf)) {
            throw "Specified IsccPath does not exist: $ExplicitPath"
        }
        return (Resolve-Path -LiteralPath $ExplicitPath).Path
    }

    foreach ($cmdName in @("iscc.exe", "iscc")) {
        $cmd = Get-Command -Name $cmdName -ErrorAction SilentlyContinue
        if ($null -ne $cmd -and -not [string]::IsNullOrWhiteSpace($cmd.Source)) {
            return $cmd.Source
        }
    }

    $candidates = @()
    if (-not [string]::IsNullOrWhiteSpace(${env:ProgramFiles(x86)})) {
        $candidates += (Join-Path (Join-Path ${env:ProgramFiles(x86)} "Inno Setup 6") "ISCC.exe")
    }
    if (-not [string]::IsNullOrWhiteSpace($env:ProgramFiles)) {
        $candidates += (Join-Path (Join-Path $env:ProgramFiles "Inno Setup 6") "ISCC.exe")
    }
    if (-not [string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) {
        $candidates += (Join-Path (Join-Path (Join-Path $env:LOCALAPPDATA "Programs") "Inno Setup 6") "ISCC.exe")
    }

    foreach ($candidate in $candidates) {
        if (Test-Path -LiteralPath $candidate -PathType Leaf) {
            return $candidate
        }
    }

    throw "Could not find Inno Setup 6 compiler (ISCC.exe). Install Inno Setup 6 or pass -IsccPath."
}

function Find-PayloadRoot {
    param([string]$RootDir)

    if (Test-Path -LiteralPath (Join-Path $RootDir "obelo.exe") -PathType Leaf) {
        return $RootDir
    }

    $subdirs = @(Get-ChildItem -LiteralPath $RootDir -Directory)
    if ($subdirs.Count -eq 1) {
        $nested = $subdirs[0].FullName
        if (Test-Path -LiteralPath (Join-Path $nested "obelo.exe") -PathType Leaf) {
            return $nested
        }
    }

    throw "Could not locate obelo.exe inside archive/directory: $RootDir"
}

$trimmedVersion = $Version.Trim()
if ([string]::IsNullOrWhiteSpace($trimmedVersion)) {
    throw "Version must not be empty."
}
if ($trimmedVersion.StartsWith("v") -or $trimmedVersion.StartsWith("V")) {
    throw "Version must not have a leading 'v': $trimmedVersion"
}

if (-not (Test-Path -LiteralPath $ArchivePath)) {
    throw "ArchivePath does not exist: $ArchivePath"
}
$resolvedArchivePath = (Resolve-Path -LiteralPath $ArchivePath).Path

$resolvedTrayInput = ""
if (-not [string]::IsNullOrWhiteSpace($TrayBinaryPath)) {
    if (-not (Test-Path -LiteralPath $TrayBinaryPath -PathType Leaf)) {
        throw "TrayBinaryPath does not exist: $TrayBinaryPath"
    }
    $resolvedTrayInput = (Resolve-Path -LiteralPath $TrayBinaryPath).Path
}

$resolvedIscc = Resolve-IsccExecutable -ExplicitPath $IsccPath

$repoRoot = (Resolve-Path -LiteralPath (Split-Path -Parent $PSScriptRoot)).Path
$issPath = Join-Path (Join-Path (Join-Path $repoRoot "packaging") "windows") "obelo.iss"
$iconPath = Join-Path (Join-Path (Join-Path $repoRoot "packaging") "assets") "obelo.ico"
$envTemplatePath = Join-Path (Join-Path (Join-Path $repoRoot "packaging") "windows") "obelo.env"
$licensePath = Join-Path $repoRoot "LICENSE"
$sysoPath = Join-Path (Join-Path (Join-Path $repoRoot "cmd") "obelo-tray") "rsrc_windows_${Arch}.syso"

foreach ($requiredRepoFile in @($issPath, $iconPath, $envTemplatePath, $licensePath)) {
    if (-not (Test-Path -LiteralPath $requiredRepoFile -PathType Leaf)) {
        throw "Missing required repository file: $requiredRepoFile"
    }
}

$resolvedOutDir = if ([System.IO.Path]::IsPathRooted($OutDir)) {
    $OutDir
} else {
    Join-Path (Get-Location).Path $OutDir
}
$null = New-Item -ItemType Directory -Path $resolvedOutDir -Force
$resolvedOutDir = (Resolve-Path -LiteralPath $resolvedOutDir).Path

$tempRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("obelo-win-installer-" + [System.Guid]::NewGuid().ToString("N"))
$stageDir = Join-Path $tempRoot "stage"
$extractDir = Join-Path $tempRoot "extract"
$generatedSyso = $false

$prevCgoEnabled = $env:CGO_ENABLED
$prevGoos = $env:GOOS
$prevGoarch = $env:GOARCH

Push-Location -LiteralPath $repoRoot
try {
    $null = New-Item -ItemType Directory -Path $stageDir -Force

    if (Test-Path -LiteralPath $resolvedArchivePath -PathType Leaf) {
        $null = New-Item -ItemType Directory -Path $extractDir -Force
        Write-Host "Extracting release archive: $resolvedArchivePath"
        Expand-Archive -LiteralPath $resolvedArchivePath -DestinationPath $extractDir -Force
        $payloadRoot = Find-PayloadRoot -RootDir $extractDir
    } else {
        $payloadRoot = Find-PayloadRoot -RootDir $resolvedArchivePath
    }

    $archiveFiles = @(
        "obelo.exe",
        "ffmpeg.exe",
        "ffprobe.exe",
        "LICENSE",
        "README.md",
        "FFMPEG-LICENSE.txt",
        "FFMPEG-SOURCE.txt"
    )

    foreach ($name in $archiveFiles) {
        $src = Join-Path $payloadRoot $name
        if (-not (Test-Path -LiteralPath $src -PathType Leaf)) {
            throw "Release archive/directory is missing required file '$name' (looked in $payloadRoot)"
        }
        Copy-Item -LiteralPath $src -Destination (Join-Path $stageDir $name) -Force
    }

    $stagedTrayExe = Join-Path $stageDir "obelo-tray.exe"
    if (-not [string]::IsNullOrWhiteSpace($resolvedTrayInput)) {
        Write-Host "Using pre-built obelo-tray.exe: $resolvedTrayInput"
        Copy-Item -LiteralPath $resolvedTrayInput -Destination $stagedTrayExe -Force
    } else {
        Write-Host "Generating Windows COFF resources (.syso) for obelo-tray.exe (windows/$Arch, version $trimmedVersion)..."
        # Run genrsrc for the host OS/arch before setting Windows cross-compile vars.
        Remove-Item Env:GOOS -ErrorAction SilentlyContinue
        Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
        & go run ./cmd/obelo-tray/genrsrc --version $trimmedVersion --arch $Arch --out $sysoPath
        if ($LASTEXITCODE -ne 0) {
            throw "cmd/obelo-tray/genrsrc failed with exit code $LASTEXITCODE"
        }
        $generatedSyso = $true

        Write-Host "Building obelo-tray.exe (windows/$Arch, CGO_ENABLED=0)..."
        $env:CGO_ENABLED = "0"
        $env:GOOS = "windows"
        $env:GOARCH = $Arch
        & go build -ldflags "-H=windowsgui" -o $stagedTrayExe ./cmd/obelo-tray
        if ($LASTEXITCODE -ne 0) {
            throw "go build ./cmd/obelo-tray failed with exit code $LASTEXITCODE"
        }
    }

    Copy-Item -LiteralPath $iconPath -Destination (Join-Path $stageDir "obelo.ico") -Force
    Copy-Item -LiteralPath $envTemplatePath -Destination (Join-Path $stageDir "obelo.env") -Force

    $requiredStagedFiles = @(
        "obelo.exe",
        "obelo-tray.exe",
        "ffmpeg.exe",
        "ffprobe.exe",
        "LICENSE",
        "README.md",
        "FFMPEG-LICENSE.txt",
        "FFMPEG-SOURCE.txt",
        "obelo.ico",
        "obelo.env"
    )

    foreach ($name in $requiredStagedFiles) {
        $stagedPath = Join-Path $stageDir $name
        if (-not (Test-Path -LiteralPath $stagedPath -PathType Leaf)) {
            throw "Staging verification failed: missing $name"
        }
        $item = Get-Item -LiteralPath $stagedPath
        if ($item.Length -le 0) {
            throw "Staging verification failed: empty file $name"
        }
    }

    $outputBaseFilename = "obelo_${trimmedVersion}_windows_${Arch}_setup"
    $expectedInstaller = Join-Path $resolvedOutDir ($outputBaseFilename + ".exe")

    Write-Host "Compiling Inno Setup installer ($Arch) with $resolvedIscc..."
    & $resolvedIscc `
        "/DMyAppVersion=$trimmedVersion" `
        "/DMyArch=$Arch" `
        "/DMyStageDir=$stageDir" `
        "/DMyOutputDir=$resolvedOutDir" `
        "/DMyOutputBaseFilename=$outputBaseFilename" `
        "/DMyIconPath=$iconPath" `
        "/DMyLicensePath=$licensePath" `
        $issPath
    if ($LASTEXITCODE -ne 0) {
        throw "ISCC.exe failed with exit code $LASTEXITCODE"
    }

    if (-not (Test-Path -LiteralPath $expectedInstaller -PathType Leaf)) {
        throw "Expected installer was not produced: $expectedInstaller"
    }
    $installerInfo = Get-Item -LiteralPath $expectedInstaller
    if ($installerInfo.Length -le 0) {
        throw "Produced installer is empty: $expectedInstaller"
    }

    Write-Host "Wrote $expectedInstaller ($($installerInfo.Length) bytes)"
} finally {
    if ($null -eq $prevCgoEnabled) {
        Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue
    } else {
        $env:CGO_ENABLED = $prevCgoEnabled
    }
    if ($null -eq $prevGoos) {
        Remove-Item Env:GOOS -ErrorAction SilentlyContinue
    } else {
        $env:GOOS = $prevGoos
    }
    if ($null -eq $prevGoarch) {
        Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
    } else {
        $env:GOARCH = $prevGoarch
    }

    if ($generatedSyso -and (Test-Path -LiteralPath $sysoPath -PathType Leaf)) {
        Remove-Item -LiteralPath $sysoPath -Force -ErrorAction SilentlyContinue
    }
    if (Test-Path -LiteralPath $tempRoot) {
        Remove-Item -LiteralPath $tempRoot -Recurse -Force -ErrorAction SilentlyContinue
    }
    Pop-Location
}
