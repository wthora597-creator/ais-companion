$ErrorActionPreference = 'Stop'
$target = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Programs/AIS Companion Prototype'
$launcher = Join-Path $target 'AIS Companion.exe'
$classKey = 'HKCU:\Software\Classes\ais-companion'
$shortcutPath = Join-Path ([Environment]::GetFolderPath('Programs')) 'AIS 本地伴侣.lnk'
$payload = @('AIS Companion.exe', 'ais-service.exe', 'Uninstall.ps1', 'Update.ps1', 'LICENSE-upstream.txt')
if (Test-Path -LiteralPath $target) { throw 'Remove the previous prototype before installing this build.' }
if ((Test-Path -LiteralPath $classKey) -or (Test-Path -LiteralPath $shortcutPath)) {
    throw 'The companion URL scheme or shortcut already exists.'
}
$hashes = Get-Content -LiteralPath (Join-Path $PSScriptRoot 'payload.json') -Raw | ConvertFrom-Json
foreach ($name in $payload) {
    $source = Join-Path $PSScriptRoot $name
    if ((Get-FileHash -LiteralPath $source).Hash -ne $hashes.$name) { throw "Payload mismatch for $name" }
}
New-Item -ItemType Directory -Path $target | Out-Null
foreach ($name in $payload) { Copy-Item -LiteralPath (Join-Path $PSScriptRoot $name) -Destination $target }
Set-Content -LiteralPath (Join-Path $target 'version.txt') -Value '0.1.0' -Encoding ascii
New-Item -Path $classKey -Force -Value 'URL:AIS Companion' | Out-Null
New-ItemProperty -Path $classKey -Name 'URL Protocol' -Value '' -Force | Out-Null
New-Item -Path "$classKey\shell\open\command" -Force -Value ('"' + $launcher + '"') | Out-Null
$shell = New-Object -ComObject WScript.Shell
$shortcut = $shell.CreateShortcut($shortcutPath)
$shortcut.TargetPath = $launcher
$shortcut.WorkingDirectory = $target
$shortcut.Save()
Write-Output $launcher
