# Store Submission via GitHub Pipeline — One-time Setup

The `store-submission.yml` workflow builds MSIX packages and submits them to
Microsoft Store certification. It runs on every `v*` tag (version taken from
the tag, `v1.3.269` → `1.3.269.0`) and on manual dispatch. It needs four repo
secrets that come from a one-time Azure AD / Partner Center configuration.

## One-time Partner Center + Entra setup (manual, ~15 min)

1. **Entra app registration** — portal.azure.com → Microsoft Entra ID →
   App registrations → New registration. Note the **Tenant ID** (Directory ID,
   on the Overview page) and **Client ID** (Application ID).
2. **Client secret** — in the app: Certificates & secrets → New client secret.
   Copy the secret VALUE immediately (shown once).
3. **Link the app to Partner Center** — Partner Center → Account settings →
   User management → Azure AD applications → Add the app you just created.
   Assign the **Developer** role (or a custom role with submission rights).
4. **Product ID** — Partner Center → your GGCode Desktop product → the
   product id is in the URL: `.../products/<PRODUCT_ID>/packages`. Note it.

## Repo secrets (Settings → Secrets → Actions)

| Secret | Value |
|---|---|
| `STORE_TENANT_ID` | Entra tenant (directory) id |
| `STORE_CLIENT_ID` | App registration application id |
| `STORE_CLIENT_SECRET` | Client secret value |
| `STORE_PRODUCT_ID` | Partner Center product id for GGCode Desktop |

## Usage

Automatic: push a `vX.Y.Z` tag; the workflow runs with the other release
pipelines (see `docs/release-process.md`).

Manual: Actions → **store-submission** → Run workflow, with these inputs:

| Input | Required | Value |
|---|---|---|
| `version` | yes (dispatch) | four-part package version, e.g. `1.3.269.0` |
| `release_notes` | no | What's new text for the submission |
| `resume_submission_id` | no | existing draft submission id, for crash recovery |

Each run builds one MSIX per architecture (`x64` and `arm64`), uploads both
and commits the submission; certification then takes the usual 1–3 business
days. Both packages should appear in the run's `applicationPackages echoed by
the API:` line. The packages are kept as the `submitted-msix` artifact, also
when the submit step fails.

## Notes & constraints

- Only ONE in-flight submission per product: wait for a submission to finish
  (publish or reject) before the next. If the previous version's submission is
  still in certification, the run defers with
  `Windows publish for <version> deferred - re-dispatch store-submission after it publishes`
  instead of failing; re-dispatch once it has published.
- Never delete a committed submission to make room: that skips a Store version
  irreversibly. `-DeletePendingSubmission` on `submit-store.ps1` is the explicit
  opt-in; the workflow never passes it.
- **An uploaded package must also be referenced in the submission body.** The
  API-created draft only lists the already-published packages; a ZIP that no
  `applicationPackages` entry refers to is ignored, so the run can commit and
  certify while shipping nothing. The script adds each built `.msix` as a
  `PendingUpload` entry before the PUT and logs `applicationPackages sent:` /
  `applicationPackages echoed by the API:`. When checking a run, confirm the new
  version's file name appears in both lines — "packages uploaded" alone does
  not mean it will ship. `pwsh -NoProfile -File scripts/release/submit-store.test.ps1`
  pins this contract without touching the Store API.
- `submit-store.ps1` follows the Partner Center submission API v1.0 shape; if
  the live API rejects a field, adjust the PUT body in the script. A commit that
  fails with `InvalidState: Submission has active validation errors which cannot
  be exposed via API` must be read in Partner Center.
- Treat a first run as a shakedown: watch the run log, and confirm the
  submission appears in Partner Center → Submissions.
