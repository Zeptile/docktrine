# Tests install-cli.ps1, in the PowerShell it's run with:
#
#   scripts/test-install-cli.ps1 <server url>
#
# It changes the user's PATH, so it's for CI, not for a machine someone uses.
param([Parameter(Mandatory)][string]$Url)

$ErrorActionPreference = "Stop"
function Check($ok, $what) { if (-not $ok) { throw "FAIL: $what" }; "ok   $what" }
function UserPath { (Get-Item HKCU:\Environment).GetValue("Path", "", "DoNotExpandEnvironmentNames") }

$dir = Join-Path $env:LOCALAPPDATA "Programs\docktrine"
[Microsoft.Win32.Registry]::CurrentUser.OpenSubKey("Environment", $true).SetValue("Path", "%USERPROFILE%\keepme", "ExpandString")

# Information is where Write-Host goes. Nobody's there to be asked
$out = (Invoke-RestMethod "$Url/cli.ps1" | Invoke-Expression) *>&1 | Out-String
$out
Check ($out -match "Installed docktrine v" -and $out.Contains("docktrine login $Url")) "cli.ps1"
Check ((UserPath) -eq "%USERPROFILE%\keepme;$dir") "the PATH entry, and the others as they were"
docktrine --version
Check ($LASTEXITCODE -eq 0) "docktrine in this window"

(Invoke-RestMethod "$Url/cli.ps1" | Invoke-Expression) *>&1 | Out-Null
Check ((UserPath) -eq "%USERPROFILE%\keepme;$dir") "the PATH entry once, after a second run"

$env:Path = [Environment]::GetEnvironmentVariable("Path", "Machine") + ";" + [Environment]::GetEnvironmentVariable("Path", "User")
cmd /d /c "docktrine --version"
Check ($LASTEXITCODE -eq 0) "docktrine in a new cmd window"
