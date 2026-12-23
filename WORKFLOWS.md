# GitHub Actions workflows

This document describes the workflow graph and security boundaries enforced by
the repository. All third-party actions are pinned to full commit SHAs, and
workflows use restricted runner egress where configured.

See [workflows.svg](workflows.svg) for a graphical overview.

## Workflow inventory

| Workflow | Trigger | Purpose |
| --- | --- | --- |
| [go.yml](.github/workflows/go.yml) | Push to `main`; pull requests targeting `main` | Format, vet, test, fuzz, and snapshot-build Go code. |
| [dependency-review.yml](.github/workflows/dependency-review.yml) | Pull requests targeting `main` | Review dependency manifest changes for vulnerable versions. |
| [auto-merge.yml](.github/workflows/auto-merge.yml) | Dependabot pull requests | Approve and enable squash auto-merge only for eligible GitHub Actions patch/minor updates. |
| [release.yml](.github/workflows/release.yml) | Tags matching `v*` | Generate source metadata, then validate the tag, build and sign assets, and call attestation and verification jobs. |
| [release-attest.yml](.github/workflows/release-attest.yml) | Reusable workflow call | Match the draft assets to the build manifest, attest build assets, and upload provenance/VSA bundles. |
| [release-verify.yml](.github/workflows/release-verify.yml) | Reusable workflow call | Match the final draft asset set and independently verify provenance for every expected build asset. |
| [scorecard.yml](.github/workflows/scorecard.yml) | Schedule, `main` push, branch-protection rule | Run OpenSSF Scorecard and publish analysis results. |
| [compute_slsa_source.yml](.github/workflows/compute_slsa_source.yml) | Pushes to `main` and non-`v*` tags; reusable workflow call | Delegate source-level provenance computation to the pinned SLSA reusable workflow. |

## Release asset trust boundary

For a release tag, the release workflow calls the source workflow as its first
job; that workflow delegates to the pinned SLSA source generator. The build
depends on its successful completion, so a failed source job prevents draft
creation. The source workflow's push trigger does not also run for `v*` tags.
This is a generation gate, not independent source-level verification; inspect
the source job's result and signed metadata as needed.
The upstream reusable source workflow controls its own runner; the release
build's egress restrictions do not apply to that job.

The release build job creates the exact six standalone binaries, a
`checksums.txt` SHA-256 manifest, and `checksums.txt.sig` detached signature.
It derives a compact deterministic manifest containing those eight exact
entries and their SHA-256 digests, exposes that manifest as a job output, and
passes it to both reusable jobs. The asset names are:

```text
mikrotik-fleet-autopilot_<version>_linux_amd64
mikrotik-fleet-autopilot_<version>_linux_arm64
mikrotik-fleet-autopilot_<version>_darwin_amd64
mikrotik-fleet-autopilot_<version>_darwin_arm64
mikrotik-fleet-autopilot_<version>_windows_amd64.exe
mikrotik-fleet-autopilot_<version>_windows_arm64.exe
checksums.txt
checksums.txt.sig
```

The reusable attestation job downloads assets by ID from the selected draft
and compares the complete downloaded file set and contents to the build
manifest before attestation. It rejects missing, extra, duplicate, malformed
or changed assets, including stale provenance/VSA bundles. The reusable
verification job independently selects the draft, downloads its assets by ID,
performs the same exact asset-set check, expects both
`release-${TAG}.provenance.intoto.jsonl` and
`release-${TAG}.vsa.intoto.jsonl`, and verifies provenance only for the eight
build assets. Bundle files are excluded from the provenance subject set.
Malformed or empty manifests fail closed.

This binding protects the downloaded draft at attestation and verification time.
It does not protect against a compromised build runner or workflow, compromise
of the build job's signing credentials, or release edits made after a successful
check. Repository rules and independently reviewed tags/signers remain required.
The workflow does not demonstrate a SLSA build level.

### Permissions and credentials

- `release.yml` grants the build job `contents: write` for publishing and
  `release-attest.yml`/`release-verify.yml` receive a narrow workflow contract.
  The build job receives the GPG private key and release token; it does not
  receive attestation permissions.
- Its source-generation job needs `contents: write` for git notes and
  `id-token: write` for signing.
- The attestation reusable job needs `contents: write` to upload bundles,
  `id-token: write` for OIDC/Sigstore, and `attestations: write`.
- The verification reusable job has only `contents: read`.
  `gh attestation verify --bundle` uses the downloaded local bundle without
  fetching attestations, so it does not need attestation or OIDC permissions.
- GPG import, signing and cleanup use one runner-temporary `GNUPGHOME`; cleanup
  is scoped to that directory and runs through `always()` so early failures do
  not leave the keyring behind or delete an unrelated keyring.

## Dependabot patch/minor policy

The auto-merge workflow is intended to use `pull_request_target` so the
workflow token can receive `contents: write` and `pull-requests: write`.
Execution is restricted to pull requests whose author is `dependabot[bot]`.
The metadata action verifies the author and commit context, and the workflow:

- does not check out or execute PR code;
- does not interpolate PR-controlled values into shell commands;
- does not pass extra secrets or use PR-provided secrets;
- approves and enables squash auto-merge with branch deletion only when the
  package ecosystem is `github_actions`;
- allows only metadata update types explicitly equal to `semver-patch` or
  `semver-minor`;
- fails closed for major, unknown, or missing update types.

Actual auto-merge availability remains subject to repository settings and branch
rules.

## Release recovery

Publication refuses an existing release and must not overwrite an existing
release. A build or asset-check failure may leave a draft; it must not be
published until the workflow and draft have been inspected.

The actual recovery sequence depends on the failing stage:

1. Use the Actions run and draft metadata to confirm that the run owns the draft
   and tag.
2. If asset matching fails, inspect the draft and build logs. Remove unexpected
   files; restore missing or modified required build assets only from their
   exact original bytes. The manifest contains digests, not bytes: deleting a
   mismatched required asset alone cannot pass the check. If the original
   bytes cannot be restored, delete the confirmed-owned draft and restart the
   build; otherwise rerun the failed reusable job with the successful build
   and manifest.
3. If attestation or bundle upload fails after matching, confirm that the draft
   belongs to this run, remove any existing
   `release-${TAG}.provenance.intoto.jsonl` or
   `release-${TAG}.vsa.intoto.jsonl` bundle, and rerun the attestation job with
   the existing successful build and manifest. The asset check rejects stale
   attestation bundles before retrying attestation.
4. If provenance verification fails, inspect the draft and the workflow logs.
   Verification expects all eight build assets plus both bundle names. Resolve
   the failure before rerunning verification; do not weaken the check.
5. If the build itself failed or must be restarted, delete a draft only after
   confirming ownership and tag. Never delete or overwrite another run's release.
6. Manually review the completed draft before publishing.

Live draft download, OIDC attestation, restricted permissions, verification,
retry behavior and `pull_request_target` Dependabot behavior require an
explicitly authorized test repository/run.

## Repository Settings

Workflow changes do not establish repository rules or secrets. Administrators
must independently verify tag creation/update/deletion restrictions, protected
branch review, protection of `.github/workflows/` and `.goreleaser.yaml`,
GPG secret and fingerprint configuration, and branch-rule bypass privileges.
