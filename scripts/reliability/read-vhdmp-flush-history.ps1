# PowerShell 7; read existing logs, no elevation or new ETW session.
param(
 [Parameter(Mandatory)][string]$VhdPath,
 [Parameter(Mandatory)][string]$OutputPath,
 [ValidateRange(1,10000)][int]$MaxEvents=120
)
$ErrorActionPreference='Stop'
$rows=@()
foreach($e in Get-WinEvent -FilterHashtable @{LogName='Microsoft-Windows-VHDMP-Operational';Id=300} -MaxEvents $MaxEvents){
 $xml=[xml]$e.ToXml()
 $fields=@($xml.Event.EventData.Data | ForEach-Object {
  [pscustomobject]@{name=$_.Name;value=$_.'#text'}
 })
 $path=@($fields | Where-Object name -eq 'VhdFile')
 if($path.Count -ne 1 -or $path[0].value -ne $VhdPath){continue}
 $rows+=@{utc=$e.TimeCreated.ToUniversalTime().ToString('o');id=$e.Id;record=$e.RecordId;fields=$fields}
}
if(-not $rows.Count){throw 'No matching VHDMP Flush summaries'}
ConvertTo-Json -InputObject @($rows) -Depth 8 | Set-Content -LiteralPath $OutputPath -Encoding utf8
