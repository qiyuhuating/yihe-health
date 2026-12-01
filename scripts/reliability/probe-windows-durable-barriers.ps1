# Run in PowerShell 7 on the Windows host, not in WSL.
param([Parameter(Mandatory)][string]$OutputPath)
$ErrorActionPreference='Stop'
$root=Join-Path $env:TEMP ('yihe-barrier-'+[Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $root | Out-Null
$all=@()
try {
 for($arm=1;$arm -le 2;$arm++){
  $files=@()
  $buffers=@([byte[]]::new(8192),[byte[]]::new(32768))
  $init=[byte[]]::new(1MB)
  [Random]::new(123).NextBytes($init)
  $times=@([System.Collections.Generic.List[double]]::new(),[System.Collections.Generic.List[double]]::new())
  try {
   for($j=0;$j -lt 2;$j++){
    $path=Join-Path $root "arm-${arm}-$j"
    $files+= [IO.FileStream]::new($path,[IO.FileMode]::CreateNew,[IO.FileAccess]::ReadWrite,[IO.FileShare]::None,4096,[IO.FileOptions]::None)
    for($k=0;$k -lt 8;$k++){$files[$j].Write($init,0,$init.Length)}
    $files[$j].Flush($true)
    [Random]::new(45+$j).NextBytes($buffers[$j])
   }
   $watch=[Diagnostics.Stopwatch]::StartNew()
   for($i=0;$i -lt 512;$i++){
    for($j=0;$j -lt 2;$j++){
     $f=$files[$j];$b=$buffers[$j]
     $f.Position=($i*$b.Length)%8MB
     $f.Write($b,0,$b.Length)
     $start=[Diagnostics.Stopwatch]::GetTimestamp()
     $f.Flush($true)
     $times[$j].Add(([Diagnostics.Stopwatch]::GetTimestamp()-$start)*1000.0/[Diagnostics.Stopwatch]::Frequency)
    }
   }
   $watch.Stop()
   $m=@()
   foreach($t in $times){
    $v=@($t|Sort-Object)
    $m+=@{count=$v.Count;p50_ms=$v[255];p99_ms=$v[506];max_ms=$v[-1];mean_ms=($v|Measure-Object -Average).Average}
   }
   $all+=@{arm=$arm;wall_ms=$watch.Elapsed.TotalMilliseconds;redo=$m[0];binlog=$m[1];bytes=20971520;root_drive=[IO.Path]::GetPathRoot($root)}
  } finally {foreach($f in $files){$f.Dispose()}}
 }
 $all | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath $OutputPath -Encoding utf8
} finally {Get-ChildItem -LiteralPath $root -File | Remove-Item; Remove-Item -LiteralPath $root}
