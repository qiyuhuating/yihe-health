# PowerShell 7, administrator shell. Captures an owned WPR session in memory.
param(
 [Parameter(Mandatory)][string]$OutputDirectory,
 [string]$Distribution='Ubuntu-24.04',
 [string]$LinuxUser='xiaofeng',
 [string]$LinuxRepo='/home/xiaofeng/projects/yihe-commit-tail-20261128',
 [string]$IsolatedRoot='/tmp/yihe-engine-waits-20261128'
)
$ErrorActionPreference='Stop'
if(-not [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)){
 throw 'Run in an administrator PowerShell 7 session.'
}
if(Test-Path -LiteralPath $OutputDirectory){throw 'Choose a new output directory.'}
$status=(& wpr -status 2>&1 | Out-String)
if($LASTEXITCODE -ne 0 -or $status -notmatch 'WPR is not recording'){throw 'Cannot verify WPR is idle; no existing session will be modified.'}
New-Item -ItemType Directory -Path $OutputDirectory | Out-Null
$traceName='barrier-syscall-etw-'+[DateTime]::UtcNow.ToString('yyyyMMddHHmmss')
function Invoke-ClockAnchors {
 param([string]$Phase)
 foreach($i in 1..5){
  $before=[DateTimeOffset]::UtcNow
  $guest=(& wsl.exe -d $Distribution -u $LinuxUser -- date -u +%s.%N | Out-String).Trim()
  $after=[DateTimeOffset]::UtcNow
  if($LASTEXITCODE -ne 0 -or $guest -notmatch '^\d+\.\d{9}$'){throw 'Guest clock anchor failed'}
  [pscustomobject]@{phase=$Phase;host_before=$before.ToString('o');guest_unix_seconds=$guest;host_after=$after.ToString('o')}
 }
}
$anchors=@(Invoke-ClockAnchors 'before')
$owned=$false
try {
 # Memory-mode avoids ETL writes on the measured SSD. Check event loss afterwards.
 & wpr -start DiskIO -start FileIO
 if($LASTEXITCODE -ne 0){throw 'WPR start failed'}
 $owned=$true
 $start=[DateTimeOffset]::UtcNow.ToString('o')
 & wsl.exe -d $Distribution -u $LinuxUser -- bash "$LinuxRepo/scripts/reliability/run-barrier-syscall-trace.sh" $IsolatedRoot "$IsolatedRoot/barrier-syscall.test" $traceName
 $workloadCode=$LASTEXITCODE
 $end=[DateTimeOffset]::UtcNow.ToString('o')
 [pscustomobject]@{start=$start;end=$end;guest_trace=$traceName;workload_exit=$workloadCode} | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $OutputDirectory 'capture-window.json')
 if($workloadCode -ne 0){throw "Guest workload failed: $workloadCode"}
} finally {
 if($owned){
  & wpr -stop (Join-Path $OutputDirectory 'storage.etl') 'Yihe isolated MySQL flush correlation'
  if($LASTEXITCODE -ne 0){Write-Warning 'WPR stop failed: inspect wpr -status in this administrator shell.'}
 }
 $anchors+=@(Invoke-ClockAnchors 'after')
 $anchors | Export-Csv -LiteralPath (Join-Path $OutputDirectory 'clock-anchors.csv') -Encoding utf8
}
