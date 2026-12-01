param([switch]$KeepPairing)
$ErrorActionPreference = 'Stop'
$target = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Programs/AIS Companion Prototype'
$shell = Get-Process 'AIS Companion','ais-service' -ErrorAction SilentlyContinue
foreach ($process in $shell) {
    if ($process.Path -and (Split-Path -Parent $process.Path) -eq $target) {
        throw 'Close the companion and stop its worker before uninstalling.'
    }
}
$classKey = 'HKCU:\Software\Classes\ais-companion'
$command = Get-Item -LiteralPath "$classKey\shell\open\command" -ErrorAction SilentlyContinue
if ($command -and $command.GetValue('') -eq ('"' + (Join-Path $target 'AIS Companion.exe') + '"')) {
    foreach ($suffix in @('\shell\open\command','\shell\open','\shell','')) {
        Remove-Item -LiteralPath "$classKey$suffix"
    }
}
$shortcut = Join-Path ([Environment]::GetFolderPath('Programs')) 'AIS 本地伴侣.lnk'
if (Test-Path -LiteralPath $shortcut) { Remove-Item -LiteralPath $shortcut }
foreach ($name in @('AIS Companion.exe','ais-service.exe','Uninstall.ps1','Update.ps1','LICENSE-upstream.txt','version.txt')) {
    $path = Join-Path $target $name
    if (Test-Path -LiteralPath $path) { Remove-Item -LiteralPath $path }
}
if (Test-Path -LiteralPath $target) {
    if (!(Get-ChildItem -LiteralPath $target -Force)) { Remove-Item -LiteralPath $target }
}
if (!$KeepPairing) {
    $data = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'AIS Companion Prototype/pairing.dpapi'
    if (Test-Path -LiteralPath $data) { Remove-Item -LiteralPath $data }
}
