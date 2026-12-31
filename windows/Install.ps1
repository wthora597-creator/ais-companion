param(
    [string]$ProgramsDirectory = (Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Programs'),
    [switch]$SkipShellIntegration
)
$ErrorActionPreference = 'Stop'
$parentItem = New-Item -ItemType Directory -Force -Path $ProgramsDirectory
if ($parentItem.Attributes -band [IO.FileAttributes]::ReparsePoint) {
    throw 'The companion programs directory must be a local directory.'
}
$parent = $parentItem.FullName
$target = Join-Path $parent 'AIS Companion Prototype'
$launcher = Join-Path $target 'AIS Companion.exe'
$classKey = 'HKCU:\Software\Classes\ais-companion'
$shortcutPath = Join-Path ([Environment]::GetFolderPath('Programs')) 'AIS 本地伴侣.lnk'
$payload = @('AIS Companion.exe', 'ais-service.exe', 'Uninstall.ps1', 'Update.ps1', 'LICENSE-upstream.txt')
$extensionFiles = @(
    'extensions/firefox/manifest.json',
    'extensions/firefox/background.js',
    'extensions/firefox/popup.html',
    'extensions/firefox/popup.js',
    'extensions/firefox/icons/icon.svg',
    'extensions/firefox/ais-companion-keepalive.xpi',
    'extensions/firefox/安装说明.txt',
    'extensions/chrome-edge/background.js',
    'extensions/chrome-edge/popup.html',
    'extensions/chrome-edge/popup.js',
    'extensions/chrome-edge/安装说明.txt',
    'extensions/chrome-edge/manifest.json',
    'extensions/chrome-edge/icons/icon16.png',
    'extensions/chrome-edge/icons/icon32.png',
    'extensions/chrome-edge/icons/icon48.png',
    'extensions/chrome-edge/icons/icon128.png'
)
$extensionDirs = @('extensions/firefox/icons', 'extensions/chrome-edge/icons', 'extensions/firefox', 'extensions/chrome-edge', 'extensions')
$payload += $extensionFiles
$hashes = Get-Content -LiteralPath (Join-Path $PSScriptRoot 'payload.json') -Raw | ConvertFrom-Json
$stage = Join-Path $parent ('AIS Companion Stage ' + [Guid]::NewGuid().ToString('N'))
$commit = [Threading.Mutex]::new($false, 'Local\AisCompanionUpdate')
$ownsCommit = $createdInstall = $createdProtocol = $createdShortcut = $false
try {
    try { $ownsCommit = $commit.WaitOne(0) }
    catch [Threading.AbandonedMutexException] { $ownsCommit = $true }
    if (!$ownsCommit) { throw 'Another companion installation operation is in progress.' }
    if (Test-Path -LiteralPath $target) { throw 'Use the signed updater for an existing companion installation.' }
    if (!$SkipShellIntegration -and ((Test-Path -LiteralPath $classKey) -or (Test-Path -LiteralPath $shortcutPath))) {
        throw 'The companion URL scheme or shortcut already exists.'
    }
    New-Item -ItemType Directory -Path $stage | Out-Null
    foreach ($name in $payload) {
        $file = Join-Path $stage $name
        [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($file)) | Out-Null
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot $name) -Destination $file
        if ((Get-FileHash -LiteralPath $file).Hash -ne $hashes.$name) { throw "Payload mismatch for $name" }
    }
    Set-Content -LiteralPath (Join-Path $stage 'version.txt') -Value '1.3.0' -Encoding ascii
    [IO.Directory]::Move($stage, $target)
    $createdInstall = $true
    if (!$SkipShellIntegration) {
        New-Item -Path $classKey -Value 'URL:AIS Companion' | Out-Null
        $createdProtocol = $true
        New-ItemProperty -Path $classKey -Name 'URL Protocol' -Value '' | Out-Null
        New-Item -Path "$classKey\shell\open\command" -Force -Value ('"' + $launcher + '"') | Out-Null
        $shell = New-Object -ComObject WScript.Shell
        $shortcut = $shell.CreateShortcut($shortcutPath)
        $shortcut.TargetPath = $launcher
        $shortcut.WorkingDirectory = $target
        $createdShortcut = $true
        $shortcut.Save()
    }
} catch {
    if ($createdShortcut -and (Test-Path -LiteralPath $shortcutPath)) { Remove-Item -LiteralPath $shortcutPath }
    if ($createdProtocol) {
        foreach ($suffix in @('\shell\open\command','\shell\open','\shell','')) {
            $key = "$classKey$suffix"
            if (Test-Path -LiteralPath $key) { Remove-Item -LiteralPath $key }
        }
    }
    if ($createdInstall) { [IO.Directory]::Move($target, $stage) }
    throw
} finally {
    if (Test-Path -LiteralPath $stage) {
        foreach ($name in $payload + 'version.txt') {
            $file = Join-Path $stage $name
            if (Test-Path -LiteralPath $file -PathType Leaf) { Remove-Item -LiteralPath $file }
        }
        foreach ($relative in $extensionDirs) {
            $dir = Join-Path $stage $relative
            if ((Test-Path -LiteralPath $dir -PathType Container) -and !(Get-ChildItem -LiteralPath $dir -Force)) { [IO.Directory]::Delete($dir) }
        }
        if (!(Get-ChildItem -LiteralPath $stage -Force)) { Remove-Item -LiteralPath $stage }
    }
    if ($ownsCommit) { $commit.ReleaseMutex() }
    $commit.Dispose()
}
Write-Output $launcher
