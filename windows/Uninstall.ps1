param(
    [switch]$KeepPairing,
    [string]$ProgramsDirectory = (Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Programs'),
    [string]$DataDirectory = (Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'AIS Companion Prototype'),
    [switch]$SkipShellIntegration
)
$ErrorActionPreference = 'Stop'
$parent = (Resolve-Path -LiteralPath $ProgramsDirectory).Path
$target = Join-Path $parent 'AIS Companion Prototype'
$launcher = Join-Path $target 'AIS Companion.exe'
$payload = @('AIS Companion.exe','ais-service.exe','Uninstall.ps1','Update.ps1','LICENSE-upstream.txt','version.txt')

function Remove-WithRetry([string]$path, [switch]$EmptyDirectory) {
    for ($attempt = 0; $attempt -lt 20; $attempt++) {
        if (!(Test-Path -LiteralPath $path)) { return }
        try {
            if ($EmptyDirectory) { [IO.Directory]::Delete($path) }
            else { Remove-Item -LiteralPath $path -Force -ErrorAction Stop }
            return
        } catch {
            if ($attempt -eq 19) { throw }
            Start-Sleep -Milliseconds 150
        }
    }
}

function Get-InstallProcesses([string]$directory) {
    Get-Process 'AIS Companion','ais-service' -ErrorAction SilentlyContinue | Where-Object {
        $_.Path -and $_.Path -in @((Join-Path $directory 'AIS Companion.exe'), (Join-Path $directory 'ais-service.exe'))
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
    foreach ($entry in @(Get-ChildItem -LiteralPath $directory -Force)) {
        if ($entry.Name -notin $payload -or $entry.PSIsContainer -or
            ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw "Unexpected content in the companion program directory: $($entry.Name)"
        }
    }
    $procs = @(Get-InstallProcesses $directory)
    if ($procs | Where-Object ProcessName -eq 'AIS Companion') {
        try {
            $sig = [Threading.EventWaitHandle]::OpenExisting('Local\AisCompanionShutdown')
            try { $null = $sig.Set() } finally { $sig.Dispose() }
        } catch {}
    }
    foreach ($process in $procs) {
        if ($process.ProcessName -eq 'AIS Companion') { $null = $process.CloseMainWindow() }
    }
    $clock = [Diagnostics.Stopwatch]::StartNew()
    while ((Get-InstallProcesses $directory) -and $clock.Elapsed.TotalSeconds -lt 10) {
        Start-Sleep -Milliseconds 150
    }
    if (Get-InstallProcesses $directory) { throw 'Close the companion and stop its worker before uninstalling.' }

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
    Get-ChildItem -LiteralPath $parent -Directory -Force | Where-Object {
        $_.Name -match '^AIS Companion (Rollback|Stage) [a-fA-F0-9]{32}$' -and
        !($_.Attributes -band [IO.FileAttributes]::ReparsePoint)
    } | ForEach-Object { Remove-Payload $_.FullName }
    $journalFile = Join-Path $parent 'AIS Companion Update Journal.json'
    if (Test-Path -LiteralPath $journalFile -PathType Leaf) { Remove-WithRetry $journalFile }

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
            $autoVal = (Get-ItemProperty -LiteralPath $runKey -Name 'AISCompanion' -ErrorAction SilentlyContinue).AISCompanion
            if ($autoVal -and $autoVal.IndexOf($launcher, [StringComparison]::OrdinalIgnoreCase) -ge 0) {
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
        if (Test-Path -LiteralPath $accountsDir -PathType Container) {
            Remove-Item -LiteralPath $accountsDir -Recurse -Force -ErrorAction SilentlyContinue
        }
        if (!$KeepPairing) {
            Get-ChildItem -LiteralPath $DataDirectory -File -Force | Where-Object {
                $_.Name -match '^pairing\.dpapi\.[a-fA-F0-9]{32}$'
            } | ForEach-Object { Remove-WithRetry $_.FullName }
        }
        $runtimeCache = Join-Path $DataDirectory 'runtime-cache'
        if (Test-Path -LiteralPath $runtimeCache -PathType Container) {
            Remove-Item -LiteralPath $runtimeCache -Recurse -Force -ErrorAction SilentlyContinue
        }
        if (!(Get-ChildItem -LiteralPath $DataDirectory -Force)) { Remove-WithRetry $DataDirectory -EmptyDirectory }
    }
} finally {
    if ($ownsCommit) { $commit.ReleaseMutex() }
    $commit.Dispose()
}
