param(
    [switch]$KeepPairing,
    [string]$ProgramsDirectory = (Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Programs'),
    [string]$DataDirectory = (Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'AIS Companion Prototype'),
    [switch]$SkipShellIntegration
)
$ErrorActionPreference = 'Stop'
if (-not ('AisUninstallNative' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Text;
public static class AisUninstallNative {
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern uint GetLongPathName(string shortPath, StringBuilder longPath, uint buffer);
    public static string NormalizeLongPath(string path) {
        string full = System.IO.Path.GetFullPath(path);
        var sb = new StringBuilder(Math.Max(260, full.Length + 64));
        uint len = GetLongPathName(full, sb, (uint)sb.Capacity);
        if (len > sb.Capacity) {
            sb = new StringBuilder((int)len + 1);
            len = GetLongPathName(full, sb, (uint)sb.Capacity);
        }
        string resolved = (len > 0 && len < sb.Capacity) ? sb.ToString() : full;
        string root = System.IO.Path.GetPathRoot(resolved);
        if (!string.Equals(resolved, root, StringComparison.OrdinalIgnoreCase)) {
            resolved = resolved.TrimEnd('\\', '/');
        }
        return resolved;
    }
}
'@
}
function Get-ScopedShutdownEventName([string]$dir) {
    $norm = [AisUninstallNative]::NormalizeLongPath($dir).ToUpperInvariant()
    $sha = [Security.Cryptography.SHA256]::Create()
    try {
        $bytes = $sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($norm))
        return 'Local\AisCompanionShutdown_' + ([BitConverter]::ToString($bytes, 0, 8).Replace('-', '').ToLowerInvariant())
    } finally { $sha.Dispose() }
}
$parent = [AisUninstallNative]::NormalizeLongPath($ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($ProgramsDirectory))
if (Test-Path -LiteralPath $parent) {
    $parentItem = Get-Item -LiteralPath $parent -Force
    if (!$parentItem.PSIsContainer -or ($parentItem.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'The companion programs directory must be a local directory.'
    }
}
$target = Join-Path $parent 'AIS Companion Prototype'
$launcher = Join-Path $target 'AIS Companion.exe'
$payload = @('AIS Companion.exe','ais-service.exe','Uninstall.ps1','Update.ps1','LICENSE-upstream.txt','version.txt')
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

function Remove-WithRetry([string]$path, [switch]$EmptyDirectory) {
    for ($attempt = 0; $attempt -lt 20; $attempt++) {
        if (!(Test-Path -LiteralPath $path)) { return }
        try {
            if ($EmptyDirectory) {
                $item = Get-Item -LiteralPath $path -Force
                if (!$item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
                    throw "Unsafe companion directory: $path"
                }
                if ($item.Attributes -band [IO.FileAttributes]::ReadOnly) {
                    $item.Attributes = $item.Attributes -band (-bnot [IO.FileAttributes]::ReadOnly)
                }
                [IO.Directory]::Delete($path)
            }
            else { Remove-Item -LiteralPath $path -Force -ErrorAction Stop }
            return
        } catch {
            if ($attempt -eq 19) { throw }
            Start-Sleep -Milliseconds 150
        }
    }
}

function Remove-LocalDataTree([string]$path, [string]$root) {
    if (!(Test-Path -LiteralPath $path)) { return }
    $item = Get-Item -LiteralPath $path -Force
    if (!$item.FullName.StartsWith($root + [IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase) -or
        ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw "Unsafe companion data path: $path"
    }
    if ($item.PSIsContainer) {
        foreach ($entry in @(Get-ChildItem -LiteralPath $item.FullName -Force)) {
            Remove-LocalDataTree $entry.FullName $root
        }
        Remove-WithRetry $item.FullName -EmptyDirectory
    } else {
        Remove-WithRetry $item.FullName
    }
}

function Get-InstallProcesses([string]$directory) {
    $expectedApp = [AisUninstallNative]::NormalizeLongPath((Join-Path $directory 'AIS Companion.exe'))
    $expectedWorker = [AisUninstallNative]::NormalizeLongPath((Join-Path $directory 'ais-service.exe'))
    Get-Process 'AIS Companion','ais-service' -ErrorAction SilentlyContinue | Where-Object {
        if (!$_.Path) { return $false }
        $procPath = [AisUninstallNative]::NormalizeLongPath($_.Path)
        $procPath.Equals($expectedApp, [StringComparison]::OrdinalIgnoreCase) -or
            $procPath.Equals($expectedWorker, [StringComparison]::OrdinalIgnoreCase)
    }
}

function Remove-Payload([string]$directory) {
    if (!(Test-Path -LiteralPath $directory)) { return }
    $item = Get-Item -LiteralPath $directory -Force
    if (!$item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'The companion installation must be a local directory.'
    }
    if ((Get-Location).Provider.Name -eq 'FileSystem' -and
        ((Get-Location).Path -eq $directory -or (Get-Location).Path.StartsWith("$directory\", [StringComparison]::OrdinalIgnoreCase))) {
        Set-Location -LiteralPath $parent
    }
    if ([Environment]::CurrentDirectory -eq $directory -or
        [Environment]::CurrentDirectory.StartsWith("$directory\", [StringComparison]::OrdinalIgnoreCase)) {
        [Environment]::CurrentDirectory = $parent
    }
    # Validate every directory before traversing it. Preserve unknown user files.
    $extensionRoot = Join-Path $directory 'extensions'
    if (Test-Path -LiteralPath $extensionRoot) {
        foreach ($relative in @('extensions','extensions/firefox','extensions/chrome-edge','extensions/firefox/icons','extensions/chrome-edge/icons')) {
            $dirPath = Join-Path $directory $relative
            if (!(Test-Path -LiteralPath $dirPath)) { continue }
            $dirItem = Get-Item -LiteralPath $dirPath -Force
            if (!$dirItem.PSIsContainer -or ($dirItem.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Unsafe extension directory: $relative" }
            foreach ($child in @(Get-ChildItem -LiteralPath $dirPath -Force)) {
                $rel = "$relative/$($child.Name)"
                if (($child.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
                    ($child.PSIsContainer -and $rel -notin $extensionDirs) -or
                    (!$child.PSIsContainer -and $rel -notin $extensionFiles)) { throw "Unexpected extension file: $rel" }
            }
        }
    }
    foreach ($entry in @(Get-ChildItem -LiteralPath $directory -Force)) {
        if ($entry.Name -eq 'extensions' -and $entry.PSIsContainer -and !($entry.Attributes -band [IO.FileAttributes]::ReparsePoint)) { continue }
        if ($entry.Name -notin $payload -or $entry.PSIsContainer -or
            ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw "Unexpected content in the companion program directory: $($entry.Name)"
        }
    }
    $procs = @(Get-InstallProcesses $directory)
    $guiProcs = @($procs | Where-Object ProcessName -eq 'AIS Companion')
    if ($guiProcs.Count -gt 0) {
        $scopedEvent = Get-ScopedShutdownEventName $directory
        try {
            $sig = [Threading.EventWaitHandle]::OpenExisting($scopedEvent)
            try { $null = $sig.Set() } finally { $sig.Dispose() }
        } catch {}
        foreach ($process in $guiProcs) { $null = $process.CloseMainWindow() }
    } else {
        foreach ($orphan in @($procs | Where-Object ProcessName -eq 'ais-service')) {
            try { Stop-Process -Id $orphan.Id -Force -ErrorAction SilentlyContinue } catch {}
        }
    }
    $clock = [Diagnostics.Stopwatch]::StartNew()
    while ((Get-InstallProcesses $directory) -and $clock.Elapsed.TotalSeconds -lt 10) {
        Start-Sleep -Milliseconds 150
    }
    if (Get-InstallProcesses $directory) { throw 'Close the companion and stop its worker before uninstalling.' }

    foreach ($name in $extensionFiles) { Remove-WithRetry (Join-Path $directory $name) }
    foreach ($name in $extensionDirs) { Remove-WithRetry (Join-Path $directory $name) -EmptyDirectory }
    foreach ($name in $payload) { Remove-WithRetry (Join-Path $directory $name) }
    if (Get-ChildItem -LiteralPath $directory -Force) { throw 'Unexpected files remain in the companion program directory.' }
    Remove-WithRetry $directory -EmptyDirectory
}

$commit = [Threading.Mutex]::new($false, 'Local\AisCompanionUpdate')
$ownsCommit = $false
try {
    try { $ownsCommit = $commit.WaitOne(0) }
    catch [Threading.AbandonedMutexException] { $ownsCommit = $true }
    if (!$ownsCommit) { throw 'Another companion installation operation is in progress.' }
    Remove-Payload $target
    if (Test-Path -LiteralPath $parent -PathType Container) {
        Get-ChildItem -LiteralPath $parent -Directory -Force | Where-Object {
            $_.Name -match '^AIS Companion (Rollback|Stage) [a-fA-F0-9]{32}$' -and
            !($_.Attributes -band [IO.FileAttributes]::ReparsePoint)
        } | ForEach-Object { Remove-Payload $_.FullName }
    }
    $journalFile = Join-Path $parent 'AIS Companion Update Journal.json'
    foreach ($file in @($journalFile, "$journalFile.tmp")) {
        if (Test-Path -LiteralPath $file -PathType Leaf) { Remove-WithRetry $file }
    }

    if (!$SkipShellIntegration) {
        $classKey = 'HKCU:\Software\Classes\ais-companion'
        $command = Get-Item -LiteralPath "$classKey\shell\open\command" -ErrorAction SilentlyContinue
        if ($command -and $command.GetValue('') -eq ('"' + $launcher + '"')) {
            foreach ($suffix in @('\shell\open\command','\shell\open','\shell','')) {
                Remove-Item -LiteralPath "$classKey$suffix"
            }
        }
        $shortcutPath = Join-Path ([Environment]::GetFolderPath('Programs')) 'AIS 本地伴侣.lnk'
        if (Test-Path -LiteralPath $shortcutPath) {
            $shell = New-Object -ComObject WScript.Shell
            if ($shell.CreateShortcut($shortcutPath).TargetPath -eq $launcher) { Remove-WithRetry $shortcutPath }
        }
        $runKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
        if (Test-Path -LiteralPath $runKey) {
            $autoVal = (Get-Item -LiteralPath $runKey).GetValue('AISCompanion')
            $quotedLauncher = '"' + $launcher + '"'
            if ($autoVal -is [string] -and ($autoVal -eq $quotedLauncher -or $autoVal -eq "$quotedLauncher --autostart")) {
                Remove-ItemProperty -LiteralPath $runKey -Name 'AISCompanion' -ErrorAction SilentlyContinue
            }
        }
    }

    if (Test-Path -LiteralPath $DataDirectory) {
        $data = Get-Item -LiteralPath $DataDirectory -Force
        if (!$data.PSIsContainer -or ($data.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw 'The companion data directory must be a local directory.'
        }
        $stateFiles = @(
            'offline-account.dpapi','offline-account.dpapi.new',
            'managed-account.dpapi','managed-account.dpapi.new',
            'accounts-v2.json','accounts-v2.json.new',
            'app-config.json','app-config.json.new',
            'network-config.dpapi','network-config.dpapi.new'
        )
        if (!$KeepPairing) { $stateFiles += 'pairing.dpapi' }
        foreach ($name in $stateFiles) {
            $path = Join-Path $DataDirectory $name
            if (Test-Path -LiteralPath $path -PathType Leaf) { Remove-WithRetry $path }
        }
        $accountsDir = Join-Path $DataDirectory 'accounts'
        Remove-LocalDataTree $accountsDir ($data.FullName.TrimEnd('\', '/'))
        if (!$KeepPairing) {
            Get-ChildItem -LiteralPath $DataDirectory -File -Force | Where-Object {
                $_.Name -match '^pairing\.dpapi\.[a-fA-F0-9]{32}$'
            } | ForEach-Object { Remove-WithRetry $_.FullName }
        }
        $runtimeCache = Join-Path $DataDirectory 'runtime-cache'
        Remove-LocalDataTree $runtimeCache ($data.FullName.TrimEnd('\', '/'))
        if (!(Get-ChildItem -LiteralPath $DataDirectory -Force)) { Remove-WithRetry $DataDirectory -EmptyDirectory }
    }
} finally {
    if ($ownsCommit) { $commit.ReleaseMutex() }
    $commit.Dispose()
}
