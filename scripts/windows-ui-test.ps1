$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes
Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class CompanionUiTest {
    [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr window, uint message, IntPtr wParam, IntPtr lParam);
}
'@
$root = Split-Path -Parent $PSScriptRoot
$package = Join-Path $root 'dist/windows'
$data = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'AIS Companion Prototype/pairing.dpapi'
if (Test-Path -LiteralPath $data) { throw 'Use a clean development profile for this install test.' }
$endpoint = 'http://127.0.0.1:41891'
$process = $null
$installed = $false
function Invoke-Button([string]$text) {
    $test = [Windows.Automation.PropertyCondition]::new([Windows.Automation.AutomationElement]::NameProperty, $text)
    $item = $window.FindFirst([Windows.Automation.TreeScope]::Descendants, $test)
    if (!$item) { throw "Companion control unavailable: $text" }
    if ($item.Current.ProcessId -ne $process.Id -or !$item.Current.NativeWindowHandle) {
        throw 'Unexpected button owner.'
    }
    if (![CompanionUiTest]::PostMessage([IntPtr]$item.Current.NativeWindowHandle, 0xf5, [IntPtr]::Zero, [IntPtr]::Zero)) {
        throw "Could not click companion control: $text"
    }
}
function Wait-Probe([scriptblock]$test) {
    $timer = [Diagnostics.Stopwatch]::StartNew()
    do {
        try { if (& $test) { return $timer.Elapsed.TotalMilliseconds } } catch {}
        Start-Sleep -Milliseconds 60
    } while ($timer.Elapsed.TotalSeconds -lt 12)
    throw 'Companion test operation timed out'
}
function Snapshot {
    $process.Refresh()
    $worker.Refresh()
    [ordered]@{ workingSetMiB = [Math]::Round(($process.WorkingSet64 + $worker.WorkingSet64)/1MB, 2)
                privateMiB = [Math]::Round(($process.PrivateMemorySize64 + $worker.PrivateMemorySize64)/1MB, 2)
                treeCpuSeconds = [Math]::Round(($process.TotalProcessorTime.TotalSeconds + $worker.TotalProcessorTime.TotalSeconds), 4) }
}
try {
    $launcher = & (Join-Path $package 'Install.ps1')
    $installed = $true
    $process = Start-Process -FilePath $launcher -PassThru
    $uiMs = Wait-Probe { $process.Refresh(); $process.MainWindowHandle -ne 0 }
    $window = [Windows.Automation.AutomationElement]::FromHandle($process.MainWindowHandle)
    $process.Refresh()
    $stoppedWindow = [ordered]@{ workingSetMiB=[Math]::Round($process.WorkingSet64 / 1MB,2); privateMiB=[Math]::Round($process.PrivateMemorySize64 / 1MB,2) }
    Invoke-Button '启动服务'
    $startMs = Wait-Probe { (Invoke-RestMethod "$endpoint/health" -TimeoutSec 1).engine -eq 'mag-client-spidermonkey-fixture' }
    $workerPid = (Get-NetTCPConnection -LocalAddress 127.0.0.1 -LocalPort 41891 -State Listen).OwningProcess
    $worker = Get-Process -Id $workerPid
    if ($worker.Path -ne (Join-Path (Split-Path -Parent $launcher) 'ais-service.exe')) {throw 'Unexpected listener'}
    $idleStart = Snapshot
    Start-Sleep -Seconds 10
    $idleEnd = Snapshot
    if (!(Test-Path -LiteralPath $data)) { throw 'DPAPI file was not created' }
    Add-Type -AssemblyName System.Security.Cryptography.ProtectedData
    $raw = [Security.Cryptography.ProtectedData]::Unprotect(
        [IO.File]::ReadAllBytes($data), $null, [Security.Cryptography.DataProtectionScope]::CurrentUser)
    $key = [Convert]::ToBase64String($raw).TrimEnd('=').Replace('+', '-').Replace('/', '_')
    [Array]::Clear($raw, 0, $raw.Length)
    $model = Invoke-RestMethod "$endpoint/v1/models" -Headers @{Authorization="Bearer $key"}
    if ($model.data[0].id -ne 'ais-offline') { throw 'Wrong model' }
    $body = @{ model='ais-offline'; stream=$false; messages=@(@{role='user'; content=('x'*1MB)}) } | ConvertTo-Json -Depth 4 -Compress
    $reply = Invoke-RestMethod "$endpoint/v1/chat/completions" -Method Post -ContentType 'application/json' -Body $body -Headers @{Authorization="Bearer $key"}
    if ($reply.choices[0].message.content -ne '本地响应🙂') { throw 'Wrong fixture completion' }
    $afterLong = Snapshot
    Invoke-Button '停止服务'
    $null = Wait-Probe { $worker.HasExited }
    Invoke-Button '启动服务'
    $null = Wait-Probe { (Invoke-RestMethod "$endpoint/v1/models" -TimeoutSec 1 -Headers @{Authorization="Bearer $key"}).data[0].id -eq 'ais-offline' }
    Invoke-Button '删除密钥并停止'
    $null = Wait-Probe { !(Test-Path -LiteralPath $data) }
    $result = [ordered]@{ uiMs=$uiMs; clickToHealthMs=$startMs; stoppedWindow=$stoppedWindow
        initializedFixture=$idleStart; idleAfter10Seconds=$idleEnd; after1MiBRequest=$afterLong
        usedDpapi=$true; persistedAcrossRestart=$true; removePairing=$true }
} finally {
    if ($process -and !$process.HasExited) { $null = $process.CloseMainWindow(); $null = $process.WaitForExit(7000) }
    if ($installed) { & (Join-Path $package 'Uninstall.ps1') }
}
$result.installedAndUninstalled = $installed
$result | ConvertTo-Json -Depth 5
