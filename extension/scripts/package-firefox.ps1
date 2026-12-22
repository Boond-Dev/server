param(
    [string]$Source = (Join-Path $PSScriptRoot '..\firefox'),
    [string]$Output = (Join-Path $PSScriptRoot '..\boond-firefox.zip')
)

$ErrorActionPreference = 'Stop'
$Source = (Resolve-Path $Source).Path
$Output = [IO.Path]::GetFullPath($Output)

$required = @(
    'manifest.json',
    'background.js',
    'index.html',
    'welcome/index.html',
    'welcome/logic.js',
    'welcome/server.js',
    '_locales/en/messages.json'
)

foreach ($relative in $required) {
    $file = Join-Path $Source $relative
    if (-not (Test-Path $file -PathType Leaf)) {
        throw "Cannot package: missing $relative"
    }
}

$nested = Get-ChildItem $Source -Filter '*.zip' -File
if ($nested) {
    throw "Cannot package: remove nested archive(s): $($nested.Name -join ', ')"
}

$manifest = Get-Content (Join-Path $Source 'manifest.json') -Raw | ConvertFrom-Json
if ($manifest.manifest_version -ne 3) {
    throw 'Cannot package: manifest_version must be 3'
}
if (-not $manifest.browser_specific_settings.gecko.data_collection_permissions.required) {
    throw 'Cannot package: Firefox data_collection_permissions.required is missing'
}

if (Test-Path $Output) {
    Remove-Item $Output -Force
}

Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem

# Compress-Archive writes backslashes on Windows. Firefox expects ZIP entries with
# forward slashes, otherwise directories such as welcome/ and _locales/ are invisible.
$archive = [IO.Compression.ZipFile]::Open($Output, [IO.Compression.ZipArchiveMode]::Create)
try {
    Get-ChildItem $Source -Recurse -File | ForEach-Object {
        $relative = $_.FullName.Substring($Source.Length + 1).Replace('\', '/')
        $entry = $archive.CreateEntry($relative, [IO.Compression.CompressionLevel]::Optimal)
        $inFile = [IO.File]::OpenRead($_.FullName)
        try {
            $outFile = $entry.Open()
            try { $inFile.CopyTo($outFile) } finally { $outFile.Dispose() }
        } finally { $inFile.Dispose() }
    }
} finally {
    $archive.Dispose()
}

$zip = [IO.Compression.ZipFile]::OpenRead($Output)
try {
    $names = $zip.Entries | ForEach-Object FullName
    foreach ($needed in @('manifest.json', 'welcome/index.html', '_locales/en/messages.json')) {
        if ($names -notcontains $needed) {
            throw "Packaged archive is missing $needed"
        }
    }
} finally {
    $zip.Dispose()
}

Write-Host "Wrote $Output"
