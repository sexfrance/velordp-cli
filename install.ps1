# Install the velordp CLI on Windows.
#
#   irm https://raw.githubusercontent.com/sexfrance/velordp-cli/main/install.ps1 | iex
#
# Downloads the release .zip for your system from GitHub, checks it against the
# published SHA-256 checksums, puts velordp.exe in
# %LOCALAPPDATA%\Programs\velordp and adds that folder to your user PATH.
# No administrator rights are needed.
#
# Options: $env:VELORDP_VERSION = "v0.1.0" installs that version.

$ErrorActionPreference = "Stop"
$repo = "sexfrance/velordp-cli"

$arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }

if ($env:VELORDP_VERSION) {
    $tag = "v" + $env:VELORDP_VERSION.TrimStart("v")
} else {
    try {
        $tag = (Invoke-RestMethod "https://api.github.com/repos/$repo/releases/latest").tag_name
    } catch {
        throw "No release is published yet, or GitHub could not be reached. Build from source: go install github.com/$repo@latest"
    }
}
$version = $tag.TrimStart("v")
$archive = "velordp_${version}_windows_${arch}.zip"
$base = "https://github.com/$repo/releases/download/$tag"
$tmp = Join-Path ([IO.Path]::GetTempPath()) ("velordp-" + [Guid]::NewGuid())
New-Item -ItemType Directory -Path $tmp | Out-Null

try {
    Write-Host "Downloading velordp $version for windows/$arch..."
    Invoke-WebRequest "$base/$archive" -OutFile (Join-Path $tmp $archive) -UseBasicParsing
    Invoke-WebRequest "$base/checksums.txt" -OutFile (Join-Path $tmp "checksums.txt") -UseBasicParsing

    $line = Get-Content (Join-Path $tmp "checksums.txt") | Where-Object { $_ -match ("  " + [regex]::Escape($archive) + "$") }
    if (-not $line) { throw "$archive is not in checksums.txt." }
    $expected = ($line -split "\s+")[0].ToLower()
    $actual = (Get-FileHash (Join-Path $tmp $archive) -Algorithm SHA256).Hash.ToLower()
    if ($expected -ne $actual) { throw "Checksum mismatch for ${archive}: the download is damaged or was changed. Nothing was installed." }

    $dest = Join-Path $env:LOCALAPPDATA "Programs\velordp"
    New-Item -ItemType Directory -Force -Path $dest | Out-Null
    Expand-Archive (Join-Path $tmp $archive) -DestinationPath $tmp -Force
    Copy-Item (Join-Path $tmp "velordp.exe") (Join-Path $dest "velordp.exe") -Force

    $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
    if (($userPath -split ";") -notcontains $dest) {
        [Environment]::SetEnvironmentVariable("Path", ($userPath.TrimEnd(";") + ";" + $dest), "User")
        Write-Host "Added $dest to your PATH. Open a new terminal to use it."
    }
    Write-Host "Installed velordp $version to $dest\velordp.exe"
    Write-Host "Next: velordp login   (create a token at https://velordp.cloud/settings?tab=api)"
} finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
