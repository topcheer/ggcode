# Store Submission via GitHub Pipeline — One-time Setup

The `store-submission.yml` workflow builds MSIX packages and submits them to Microsoft Store certification. It runs on every `v*` tag (version from the tag, `v1.3.269` → `1.3.269.0`) and on manual dispatch (Actions → **store-submission** → Run workflow). It needs four repo secrets from a one-time Azure AD / Partner Center setup.

## One-time Partner Center + Entra setup (manual, ~15 min)

1. **Entra app registration**: portal.azure.com → Microsoft Entra ID → App registrations → New registration. Note the **Tenant ID** and **Client ID**.
2. **Client secret**: in the app, Certificates & secrets → New client secret. Copy the VALUE immediately (shown once).
3. **Link the app to Partner Center**: Partner Center → Account settings → User management → Azure AD applications → add the app with the **Developer** role (or a custom role with submission rights).
4. **Product ID**: Partner Center → GGCode Desktop product → the id in the URL `.../products/<PRODUCT_ID>/packages`.

## Repo secrets (Settings → Secrets → Actions)

| Secret | Value |
|---|---|
| `STORE_TENANT_ID` | Entra tenant (directory) id |
| `STORE_CLIENT_ID` | App registration application id |
| `STORE_CLIENT_SECRET` | Client secret value |
| `STORE_PRODUCT_ID` | Partner Center product id for GGCode Desktop |

## Dispatch inputs

| Input | Required | Value |
|---|---|---|
| `version` | yes (dispatch) | four-part package version, e.g. `1.3.269.0` |
| `release_notes` | no | What's new text for the submission |
| `resume_submission_id` | no | existing draft submission id, for crash recovery |

Each run builds one MSIX per architecture (`x64`, `arm64`), uploads both and commits the submission; certification takes 1–3 business days. Both packages must appear in the run's `applicationPackages echoed by the API:` line. The packages are kept as the `submitted-msix` artifact, also when the submit step fails.

## Constraints

- One in-flight submission per product. If the previous version is still in certification, the run defers with `Windows publish for <version> deferred - re-dispatch store-submission after it publishes`; re-dispatch once it has published.
- Never delete a committed submission to make room (it skips a Store version irreversibly). `-DeletePendingSubmission` on `submit-store.ps1` is the explicit opt-in; the workflow never passes it.
- An uploaded package must also be referenced in the submission body: the API-created draft lists only published packages, so an unreferenced ZIP is ignored and the run can certify while shipping nothing. The script adds each built `.msix` as a `PendingUpload` entry and logs `applicationPackages sent:` / `applicationPackages echoed by the API:`; confirm the new version's file name appears in both lines. `pwsh -NoProfile -File scripts/release/submit-store.test.ps1` pins this contract without touching the Store API.
- `submit-store.ps1` follows the Partner Center submission API v1.0 shape; adjust the PUT body if the live API rejects a field. `InvalidState: Submission has active validation errors which cannot be exposed via API` must be read in Partner Center.
- Treat a first run as a shakedown: watch the run log and confirm the submission in Partner Center → Submissions.
