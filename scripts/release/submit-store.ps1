
param(
  [Parameter(Mandatory=$true)][string]$TenantId,
  [Parameter(Mandatory=$true)][string]$ClientId,
  [Parameter(Mandatory=$true)][string]$ClientSecret,
  [Parameter(Mandatory=$true)][string]$ProductId,
  [string]$PackageDir,
  [string]$ReleaseNotes = "",
  [string]$ResumeSubmissionId = "",
  # Explicit opt-in only: delete a pending submission that is already committed to Store
  # certification (empty fileUploadUrl) and create a fresh one. Skipping a Store version is
  # irreversible, so this never happens automatically (v1.3.300 store-submission postmortem).
  [switch]$DeletePendingSubmission
)

$ErrorActionPreference = "Stop"
$api = "https://manage.devcenter.microsoft.com"

if (-not $PackageDir) { $PackageDir = (Get-Location).Path }
$msixFiles = Get-ChildItem (Join-Path $PackageDir "*.msix") -ErrorAction SilentlyContinue
if (-not $msixFiles -or $msixFiles.Count -eq 0) { throw "no .msix files found in $PackageDir" }
# Package version (four-part) from the first msix file name: <Name>_<version>_<arch>.msix
$pkgVersion = if ($msixFiles[0].Name -match '_(\d+\.\d+\.\d+\.\d+)_') { $Matches[1] } else { "<unknown>" }

$tokenResp = Invoke-RestMethod -Method Post -Uri "https://login.microsoftonline.com/$TenantId/oauth2/v2.0/token" -Body @{
  grant_type = "client_credentials"; client_id = $ClientId
  client_secret = $ClientSecret
  scope = "$api/.default"
} -ContentType "application/x-www-form-urlencoded"
$hdr = @{ Authorization = "Bearer $($tokenResp.access_token)" }
Write-Host "token acquired (expires in $($tokenResp.expires_in)s)"

$app = Invoke-RestMethod -Method Get -Headers $hdr -Uri "$api/v1.0/my/applications/$ProductId"
Write-Host "app: $($app.primaryName) (id=$($app.id))"

# If a submission is already in flight, resume it instead of creating a new
# one (the Ingestion API rejects creating on top of an in-flight submission).
# Resuming makes reruns idempotent: a draft left dangling by an earlier failed
# step (e.g. the pre-#5048 Invoke-AzUpload crash) gets its package uploaded and
# committed instead of blocking every future run until 30-day expiry.
if ($ResumeSubmissionId) {
  $subId = $ResumeSubmissionId
  Write-Host "resuming explicit submission $subId (-ResumeSubmissionId)"
  $sub = Invoke-RestMethod -Method Get -Headers $hdr -Uri "$api/v1.0/my/applications/$ProductId/submissions/$subId"
} elseif ($app.pendingApplicationSubmission) {
  # Store API surfaces a blocked draft as "pendingApplicationSubmission" on
  # the application resource (not "inFlightSubmissionId") - verified against
  # the app JSON logged by run 41968716223. Resuming it instead of creating
  # avoids the 409 Conflict create-submission rejects with.
  $subId = $app.pendingApplicationSubmission.id
  Write-Host "pending submission $subId found; resuming it instead of creating a new one"
  $sub = Invoke-RestMethod -Method Get -Headers $hdr -Uri "$api/v1.0/my/applications/$ProductId/submissions/$subId"
} elseif ($app.inFlightSubmissionId) {
  $subId = $app.inFlightSubmissionId
  Write-Host "in-flight submission $subId found; resuming it instead of creating a new one"
  $sub = Invoke-RestMethod -Method Get -Headers $hdr -Uri "$api/v1.0/my/applications/$ProductId/submissions/$subId"
} else {
  # Create-submission takes no request body; a non-empty JSON body would be
  # parsed as a draft submission and rejected ("The size of Listings must be
  # 1 or more"). PS 7 keeps the explicit JSON content-type on a bodyless POST.
  # On Conflict (a draft exists that GET application did not surface via
  # inFlightSubmissionId) there is nothing to recover the id from, so surface
  # the app JSON to make diagnosis possible and fail loudly.
  try {
    $sub = Invoke-RestMethod -Method Post -Headers $hdr -Uri "$api/v1.0/my/applications/$ProductId/submissions" -ContentType "application/json"
  } catch {
    Write-Host "create-submission failed; app JSON for diagnosis:"
    $app | ConvertTo-Json -Depth 8 | Write-Host
    throw
  }
  $subId = $sub.id
  Write-Host "submission created: $subId (state=$($sub.status))"
}

# A pending / in-flight submission whose fileUploadUrl is empty has already been committed to
# Store certification: the SAS upload URL is consumed on commit, and the Ingestion API rejects
# creating a second submission while one is pending. Resuming it would fail at the upload with
# "Cannot validate argument on parameter 'Uri'" (v1.3.300 run 46333670014). Defer this version's
# Windows publish instead of failing the whole release; deleting a committed submission - which
# skips a Store version irreversibly - only happens on explicit request (-DeletePendingSubmission).
if (-not $sub.fileUploadUrl) {
  $since = if ($sub.creationDate) { $sub.creationDate } else { "<unknown>" }
  if ($DeletePendingSubmission) {
    Write-Host "submission $subId (created $since) is committed to Store certification; deleting it (-DeletePendingSubmission) and creating a new one"
    $null = Invoke-RestMethod -Method Delete -Headers $hdr -Uri "$api/v1.0/my/applications/$ProductId/submissions/$subId"
    try {
      $sub = Invoke-RestMethod -Method Post -Headers $hdr -Uri "$api/v1.0/my/applications/$ProductId/submissions" -ContentType "application/json"
    } catch {
      Write-Host "create-submission failed after delete; app JSON for diagnosis:"
      $app | ConvertTo-Json -Depth 8 | Write-Host
      throw
    }
    $subId = $sub.id
    Write-Host "submission created: $subId (state=$($sub.status))"
  } elseif ($ResumeSubmissionId) {
    throw "submission $subId (created $since) is already committed to Store certification and has no upload URL; nothing to resume"
  } else {
    Write-Host "submission $subId already committed to Store certification since $since (status=$($sub.status)); Windows publish for $pkgVersion deferred - re-dispatch store-submission after it publishes"
    Write-Host "::notice title=Windows publish deferred::$pkgVersion - Store submission $subId ($since) is still in certification; re-dispatch store-submission later"
    exit 0
  }
}

# Reference the uploaded packages in the submission body. MS docs (Manage
# app submissions, "Create an app submission", update step): "If you are
# adding new files for the submission, make sure you update the submission
# data to refer to the name and relative path of these files in the ZIP
# archive." The API-created draft clones the published package list, and an
# uploaded ZIP that no entry refers to is ignored: run 47460080067 attempt 2
# uploaded 1.3.302.0 x64, committed and reached Certification with ONLY the
# published 1.3.268 packages in the submission - a "successful" push that
# shipped nothing. A new entry carries just the file name and fileStatus
# PendingUpload; the Store fills in id / version / architecture when it
# processes the upload. Existing entries are kept (other architectures stay
# published) and a file already referenced is not duplicated (resume path).
function Add-PendingPackages {
  param($Submission, [string[]]$FileNames)
  $existing = @($Submission.applicationPackages | Where-Object { $null -ne $_ -and $_.fileName })
  $known = @($existing | ForEach-Object { $_.fileName })
  $pending = @($FileNames | Where-Object { $_ -and ($_ -notin $known) } | ForEach-Object {
    [PSCustomObject]@{ fileName = $_; fileStatus = 'PendingUpload' }
  })
  $Submission | Add-Member -NotePropertyName applicationPackages -NotePropertyValue (@($existing) + @($pending)) -Force
}

$zipPath = Join-Path $env:TEMP "store-sub-$subId.zip"
Compress-Archive -Path ($msixFiles.FullName) -DestinationPath $zipPath -Force
$az = $sub.fileUploadUrl
# Upload via plain Azure Blob REST PUT against the submission's SAS URL —
# no Az PowerShell module (the old Invoke-AzUpload call never existed and
# crashed the run after the submission draft was created).
Invoke-RestMethod -Method Put -Uri $az -Headers @{ "x-ms-blob-type" = "BlockBlob" } `
  -InFile $zipPath -ContentType "application/zip"
Write-Host "packages uploaded ($($msixFiles.Count) msix, $((Get-Item $zipPath).Length) bytes zipped)"

if ($ReleaseNotes) {
  $sub | Add-Member -NotePropertyName releaseNotes -NotePropertyValue $ReleaseNotes -Force
}
# Draft submissions created via the API can carry placeholder market pricing
# (priceId "Base"), which the Ingestion API rejects on PUT ("'Base' is not a
# valid PriceId for base price."). Normalize to the Free tier ("0") before
# round-tripping the submission body.
#
# Round 9 (runs 41954855268/41958211337): three shape assumptions in a row
# (flattened listing -> market map -> baseListing nesting) each missed, and the
# round-8 log probe ("normalizing priceId" never printed) proved the loop body
# never executed - so the shape is none of the three. Stop guessing: dump the
# raw listings subtree (evidence for THIS run's log) and normalize recursively,
# shape-agnostic: walk every object/array node under listings and rewrite any
# string priceId that is not "0". Covers object-map AND array marketPricings,
# baseListing nesting, and any future depth change.
$rawShape = ($sub.listings | ConvertTo-Json -Depth 12 -Compress)
if ($rawShape.Length -gt 4000) { $rawShape = $rawShape.Substring(0, 4000) + "...(truncated)" }
Write-Host "listings shape (raw, pre-normalize): $rawShape"
# Round 10 (run 41971159695): listings dump proved listings carries NO priceId
# at all ("0 fix(es) applied") while the API error targets "pricing" - the
# offending "Base" priceId lives in the submission-level pricing subtree
# (sibling of listings), which rounds 1-9 never touched. Dump pricing too and
# normalize the WHOLE submission object so the offender is caught wherever it
# sits (pricing, listings, or any future sibling).
$pricingShape = ($sub.pricing | ConvertTo-Json -Depth 12 -Compress)
if (-not $pricingShape) { $pricingShape = "<absent>" }
if ($pricingShape.Length -gt 2000) { $pricingShape = $pricingShape.Substring(0, 2000) + "...(truncated)" }
Write-Host "pricing shape (raw, pre-normalize): $pricingShape"
# Evidence chain (runs 41947777908..41982183318):
# - '0' rejected: "'0' is not a valid 'PriceId' value" (41978717488)
# - 'Base' rejected: "'Base' is not a valid PriceId for base price"
#   (41982183318) - 'Base' is Partner Center labeling that GET returns
#   verbatim, not an Ingestion API price tier.
# - MS docs (MSIX schedule-pricing-changes): "You can set the Base price
#   to Free, or you can choose an available price tier" - the free tier's
#   API identifier is 'Free'.
$sub.pricing.priceId = "Free"
Write-Host "priceId set to 'Free' (original visible in the raw shape line above)"

# Run 47460080067: the Store commit fails with "InvalidState: Submission has
# active validation errors which cannot be exposed via API" plus the warning
# "SalesUnsupportedWarning: The sales resource is no longer supported. To view
# or edit the sales data for this submission, use the Dev Center dashboard."
# The GET body still echoes an EMPTY `sales` array which this script PUTs back
# verbatim. Stop sending the retired resource when it carries nothing (a
# non-empty array is left untouched so dashboard-configured data is never lost).
if ($null -ne $sub.pricing -and $null -ne $sub.pricing.sales -and @($sub.pricing.sales).Count -eq 0) {
  $sub.pricing.PSObject.Properties.Remove('sales')
  Write-Host "pricing.sales removed (retired by the Store API; it was empty)"
}

# Run 41989824196: with priceId settled ('Free' accepted), the API moved to
# the next gap: "AllowTargetFutureDeviceFamilies needs to be initialized
# for all supported platform, [Desktop, Mobile, Xbox, Holographic]".
# The GET body omits/nulls the field; the PUT requires all four platforms
# explicit. Standard desktop distribution: Desktop true, the rest false.
$devFamOrig = ($sub.allowTargetFutureDeviceFamilies | ConvertTo-Json -Compress -Depth 4)
Write-Host "allowTargetFutureDeviceFamilies (raw): $devFamOrig"
$sub.allowTargetFutureDeviceFamilies = [PSCustomObject]@{
  Desktop     = $true
  Mobile      = $false
  Xbox        = $false
  Holographic = $false
}
Write-Host "allowTargetFutureDeviceFamilies initialized (Desktop=true, others=false)"
Add-PendingPackages -Submission $sub -FileNames @($msixFiles | ForEach-Object { $_.Name })
Write-Host "applicationPackages sent: $((@($sub.applicationPackages) | ForEach-Object { "$($_.fileName)=$($_.fileStatus)" }) -join ', ')"
$updated = Invoke-RestMethod -Method Put -Headers $hdr `
  -Uri "$api/v1.0/my/applications/$ProductId/submissions/$subId" `
  -ContentType "application/json" -Body ($sub | ConvertTo-Json -Depth 32)
Write-Host "submission body updated"
Write-Host "applicationPackages echoed by the API: $((@($updated.applicationPackages) | ForEach-Object { "$($_.fileName)=$($_.fileStatus)" }) -join ', ')"

# Run 41992932188: commit POST without a body let PowerShell send a
# form content type -> "Only JSON content is accepted" (target=mediaType).
# Send an explicit empty JSON document with the JSON content type.
$null = Invoke-RestMethod -Method Post -Headers $hdr `
  -Uri "$api/v1.0/my/applications/$ProductId/submissions/$subId/commit" `
  -ContentType "application/json" -Body "{}"
Write-Host "committed; polling status..."

$deadline = (Get-Date).AddMinutes(10)
do {
  Start-Sleep -Seconds 30
  $st = Invoke-RestMethod -Method Get -Headers $hdr `
    -Uri "$api/v1.0/my/applications/$ProductId/submissions/$subId/status"
  Write-Host "status: $($st.status) / step: $($st.status.additionalDetails) errors=$($st.status.errors.Count)"
  if ($st.status -eq "CommitFailed") { throw "commit failed: $($st | ConvertTo-Json -Depth 8)" }
} while ($st.status -in @("PendingCommit","CommitStarted") -and (Get-Date) -lt $deadline)
Write-Host "=== submission $subId handed off (status $($st.status)) ==="

function Invoke-AzUpload([string]$SasUri, [string]$FilePath) {

  $bytes = [System.IO.File]::ReadAllBytes($FilePath)
  Invoke-RestMethod -Method Put -Uri $SasUri -Body $bytes -ContentType "application/zip" -Headers @{ "x-ms-blob-type" = "BlockBlob" }
}
