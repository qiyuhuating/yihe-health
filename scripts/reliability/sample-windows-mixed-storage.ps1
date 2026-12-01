# PowerShell 7. Read-only counters; process I/O includes non-disk operations.
param([Parameter(Mandatory)][string]$OutputPath,
      [ValidateRange(2,300)][int]$Samples=55)
$ErrorActionPreference='Stop'
$stats=[System.Collections.Generic.List[object]]::new()
$previous=@{}
for($i=0;$i -lt $Samples;$i++){
 $start=[DateTimeOffset]::UtcNow
 $d=Get-CimInstance Win32_PerfRawData_PerfDisk_PhysicalDisk | Where-Object Name -eq '_Total'
 $now=@{}
 $writes=@()
 foreach($p in Get-CimInstance Win32_PerfRawData_PerfProc_Process){
  if($p.Name -in '_Total','Idle' -or $p.IDProcess -eq 0){continue}
  $key="$($p.IDProcess):$($p.ElapsedTime)"
  $value=[uint64]$p.IOWriteBytesPersec
  $now[$key]=$value
  if($previous.ContainsKey($key) -and $value -ge $previous[$key]){
   $delta=$value-$previous[$key]
   if($delta -gt 0){$writes+=@{name=$p.Name;pid=$p.IDProcess;io_write_bytes=$delta}}
  }
 }
 $previous=$now
 $stats.Add([pscustomobject]@{utc=$start.ToString('o');end_utc=[DateTimeOffset]::UtcNow.ToString('o');ticks=[uint64]$d.Timestamp_PerfTime;frequency=[uint64]$d.Frequency_PerfTime;write_ticks=[uint64]$d.AvgDisksecPerWrite;write_count=[uint64]$d.AvgDisksecPerWrite_Base;write_bytes=[uint64]$d.DiskWriteBytesPersec;queue=[uint64]$d.CurrentDiskQueueLength;top_io=@($writes|Sort-Object io_write_bytes -Descending|Select-Object -First 6)})
 if($i+1 -lt $Samples){Start-Sleep -Seconds 2}
}
ConvertTo-Json -InputObject @($stats) -Depth 6 | Set-Content -LiteralPath $OutputPath -Encoding utf8
