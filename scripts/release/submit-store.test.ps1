# Contract tests for submit-store.ps1's package referencing.
#
# The script's top level talks to the Store API, so nothing here executes it.
# The parser validates the whole file's syntax, then only the
# Add-PendingPackages function definition is extracted and exercised.
#
#   pwsh -NoProfile -File scripts/release/submit-store.test.ps1
$ErrorActionPreference = 'Stop'

$script = Join-Path $PSScriptRoot 'submit-store.ps1'
$tokens = $null; $parseErrors = $null
$ast = [System.Management.Automation.Language.Parser]::ParseFile($script, [ref]$tokens, [ref]$parseErrors)
if ($parseErrors.Count -gt 0) { throw "submit-store.ps1 does not parse: $($parseErrors[0].Message)" }

$fn = $ast.Find({
    param($n)
    $n -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq 'Add-PendingPackages'
  }, $true)
if (-not $fn) { throw 'Add-PendingPackages is not defined in submit-store.ps1' }
Invoke-Expression $fn.Extent.Text

$call = $ast.Find({
    param($n)
    $n -is [System.Management.Automation.Language.CommandAst] -and $n.GetCommandName() -eq 'Add-PendingPackages'
  }, $true)
if (-not $call) { throw 'Add-PendingPackages is defined but never called in submit-store.ps1' }

$script:failures = 0
function Assert-That([bool]$Condition, [string]$Message) {
  if (-not $Condition) { Write-Host "FAIL: $Message"; $script:failures++ } else { Write-Host "ok:   $Message" }
}
function New-Draft { param($Packages)
  $d = [PSCustomObject]@{ status = 'PendingCommit' }
  if ($null -ne $Packages) { $d | Add-Member -NotePropertyName applicationPackages -NotePropertyValue $Packages }
  $d
}

# 1. The incident shape: draft cloned from the published 1.3.268 pair, one new file.
$published = @(
  [PSCustomObject]@{ fileName = 'ggcode-desktop_1.3.268.0_windows_arm64.msix'; fileStatus = 'Uploaded'; id = '1'; version = '1.3.268.0' },
  [PSCustomObject]@{ fileName = 'ggcode-desktop_1.3.268.0_windows_x64.msix'; fileStatus = 'Uploaded'; id = '2'; version = '1.3.268.0' }
)
$draft = New-Draft $published
Add-PendingPackages -Submission $draft -FileNames @('ggcode-desktop_1.3.302.0_windows_x64.msix')
$pkgs = @($draft.applicationPackages)
Assert-That ($pkgs.Count -eq 3) "two published + one new => 3 entries (got $($pkgs.Count))"
$new = @($pkgs | Where-Object { $_.fileName -eq 'ggcode-desktop_1.3.302.0_windows_x64.msix' })
Assert-That ($new.Count -eq 1 -and $new[0].fileStatus -eq 'PendingUpload') 'the new file is referenced as PendingUpload'
$members = @($new[0].PSObject.Properties.Name | Sort-Object)
Assert-That (($members -join ',') -eq 'fileName,fileStatus') "a new entry carries only fileName + fileStatus (got: $($members -join ','))"
Assert-That ($pkgs[0].id -eq '1' -and $pkgs[1].id -eq '2' -and $pkgs[1].fileStatus -eq 'Uploaded') 'existing entries are kept untouched (other architectures stay published)'

# 2. JSON round-trip the way the script PUTs it: applicationPackages must stay a JSON array.
$json = $draft | ConvertTo-Json -Depth 32
Assert-That ($json -match '"applicationPackages"\s*:\s*\[') 'applicationPackages serializes as a JSON array'
$parsed = $json | ConvertFrom-Json
Assert-That (@($parsed.applicationPackages).Count -eq 3) 'the PUT body carries all 3 packages'

# 3. Resume path: a file that is already referenced must not be duplicated.
Add-PendingPackages -Submission $draft -FileNames @('ggcode-desktop_1.3.302.0_windows_x64.msix')
Assert-That (@($draft.applicationPackages).Count -eq 3) 're-referencing the same file is a no-op'

# 4. First-ever package (no published packages at all) still serializes as an array.
$fresh = New-Draft $null
Add-PendingPackages -Submission $fresh -FileNames @('ggcode-desktop_1.0.0.0_windows_x64.msix', $null, '')
Assert-That (@($fresh.applicationPackages).Count -eq 1) 'null / empty file names are ignored'
$freshJson = $fresh | ConvertTo-Json -Depth 32
Assert-That ($freshJson -match '"applicationPackages"\s*:\s*\[\s*\{') 'a single entry still serializes as a JSON array (API requires an array)'

if ($script:failures -gt 0) { Write-Host "$($script:failures) assertion(s) failed"; exit 1 }
Write-Host 'all Add-PendingPackages contract checks passed'
