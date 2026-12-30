# CI check for install-task.ps1: registers the task under a throwaway name, runs
# the exact command line it registered, and removes it again.
$ErrorActionPreference = 'Stop'
$installer = Join-Path $PSScriptRoot 'install-task.ps1'
$name = 'codex-sync-test'
# A space and an apostrophe, as in C:\Users\Pat O'Neil.
$dir = Join-Path $env:TEMP "codex sync o'test"
$log = Join-Path $env:USERPROFILE '.codex-sync\sync.log'
$calls = Join-Path $env:TEMP 'codex-sync-calls.txt'
New-Item -ItemType Directory -Force -Path $dir | Out-Null

function Invoke-Case([int]$pullExit, [string]$expected, [int]$expectedExit) {
  Remove-Item $calls, $log -ErrorAction SilentlyContinue
  $stub = Join-Path $dir 'stub.cmd'
  Set-Content -Path $stub -Encoding ascii -Value @(
    '@echo off', "echo %1 %2 %CODEX_HOME%>>`"$calls`"", 'echo ran %1', 'echo note 1>&2',
    "if `"%1`"==`"pull`" exit /b $pullExit", 'exit /b 0')
  & $installer -Binary $stub -TaskName $name -NoRun
  $action = (Get-ScheduledTask -TaskName $name).Actions[0]
  $p = Start-Process -FilePath $action.Execute -ArgumentList $action.Arguments -Wait -PassThru
  $got = ((Get-Content $calls) | ForEach-Object { $_.Trim() }) -join '; '
  if ($got -ne $expected) { throw "calls: got '$got', want '$expected'" }
  if ($p.ExitCode -ne $expectedExit) { throw "exit code: got $($p.ExitCode), want $expectedExit" }
  if (-not (Select-String -Path $log -Pattern 'ran pull' -Quiet)) { throw 'the log lacks the output' }
}

$env:CODEX_HOME = ''
Invoke-Case 0 'pull -q; push -q' 0
Invoke-Case 3 'pull -q' 3
$env:CODEX_HOME = "D:\it's codex"
Invoke-Case 0 "pull -q D:\it's codex; push -q D:\it's codex" 0

& $installer -TaskName $name -Uninstall
if (Get-ScheduledTask -TaskName $name -ErrorAction SilentlyContinue) { throw 'the task is still registered' }
Write-Host 'install-task.ps1 OK'
