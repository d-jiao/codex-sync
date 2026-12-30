<#
.SYNOPSIS
  Registers a daily Windows scheduled task that runs codex-sync pull, then push.

.DESCRIPTION
  The counterpart of `make install-launchd` on macOS. The task runs as the
  current user while signed in, at 03:00 or as soon as possible after a missed
  start, and once right away. It needs no administrator rights. Push is skipped
  when pull fails. CODEX_HOME is baked in when it is set.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File install-task.ps1
  powershell -ExecutionPolicy Bypass -File install-task.ps1 -Uninstall
#>
param(
  [string]$Binary,
  [string]$At = '03:00',
  [string]$TaskName = 'codex-sync',
  [switch]$NoRun,
  [switch]$Uninstall
)
$ErrorActionPreference = 'Stop'

if ($Uninstall) {
  Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false
  Write-Host "Removed scheduled task '$TaskName'."
  return
}

if (-not $Binary) {
  $found = Get-Command codex-sync.exe -ErrorAction SilentlyContinue
  if (-not $found) { throw 'codex-sync.exe is not on PATH; pass -Binary <path>.' }
  $Binary = $found.Source
}
$Binary = (Resolve-Path -LiteralPath $Binary).ProviderPath
$configDir = Join-Path $env:USERPROFILE '.codex-sync'
New-Item -ItemType Directory -Force -Path $configDir | Out-Null
$log = Join-Path $configDir 'sync.log'

# Single-quoted PowerShell literals: only the quote itself needs doubling.
function Quote([string]$s) { "'" + $s.Replace("'", "''") + "'" }

$run = "& $(Quote $Binary)"
$to = "2>&1 | Out-File -Append -Encoding utf8 -LiteralPath $(Quote $log)"
$script = "$run pull -q $to; if (`$LASTEXITCODE -eq 0) { $run push -q $to }; exit `$LASTEXITCODE"
if ($env:CODEX_HOME) { $script = "`$env:CODEX_HOME = $(Quote $env:CODEX_HOME); $script" }

$powershell = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$action = New-ScheduledTaskAction -Execute $powershell `
  -Argument "-NoProfile -NonInteractive -WindowStyle Hidden -Command `"$script`""
$trigger = New-ScheduledTaskTrigger -Daily -At $At
$settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -AllowStartIfOnBatteries `
  -DontStopIfGoingOnBatteries -MultipleInstances IgnoreNew -ExecutionTimeLimit (New-TimeSpan -Hours 2)
$user = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited

Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Settings $settings `
  -Principal $principal -Description 'codex-sync: pull, then push' -Force | Out-Null
if (-not $NoRun) { Start-ScheduledTask -TaskName $TaskName }
Write-Host "Installed scheduled task '$TaskName': daily at $At. Log: $log"
