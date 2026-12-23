  [![Go](https://github.com/jbfavre/mikrotik-fleet-autopilot/actions/workflows/go.yml/badge.svg)](https://github.com/jbfavre/mikrotik-fleet-autopilot/actions/workflows/go.yml)
  [![OpenSSF Scorecard](https://img.shields.io/ossf-scorecard/github.com/jbfavre/mikrotik-fleet-autopilot?label=OpenSSF+Scorecard&style=flat-square)](https://scorecard.dev/viewer/?uri=github.com/jbfavre/mikrotik-fleet-autopilot)
  [![CodeQL](https://github.com/jbfavre/mikrotik-fleet-autopilot/actions/workflows/github-code-scanning/codeql/badge.svg)](https://github.com/jbfavre/mikrotik-fleet-autopilot/actions/workflows/github-code-scanning/codeql)
  [![OpenSSF Best Practices](https://www.bestpractices.dev/projects/17456/badge)](https://www.bestpractices.dev/projects/17456)

# MikroTik Fleet Autopilot

Automate. Control. Scale. Your MikroTik fleet on autopilot.

For workflow behavior and security boundaries, see [WORKFLOWS.md](WORKFLOWS.md).

## Usage

```bash
./mikrotik-fleet-autopilot --help
```

## Prerequisites

- Router identity is the unique fleet key and **must** match the DNS shortname (for example identity `router1` must resolve through your SSH config to `router1.<your-domain>`).
- Device identities must be unique across the fleet.
- DNS records are an administrator responsibility and must be maintained before using non-enroll workflows.
- All commands expect identity-based hosts. The only exception is `enroll`, which may initially connect by IP before identity/DNS are in place.

### Global Options

Available for all commands:

- `--host <host>`, `-H <host>`  MikroTik router identities (comma-separated for multiple routers). If omitted with `--mndp`, hosts are resolved from topology discovery first and fall back to local `router*.rsc` files with a warning. Without `--mndp`, hosts are discovered from local `router*.rsc` files.
- `--ssh-user <username>`, `-u <username>` - MikroTik router SSH username (default: "admin")
- `--ssh-password <password>`, `-p <password>` - MikroTik router SSH password
- `--ssh-passphrase <passphrase>`, `-P <passphrase>` - User private SSH key passphrase
- `--debug` - Enable debug logging
- `--buffered-output` - Force buffered host progress output with deterministic final flush (default prefers live output on TTY)

**Example:**
```bash
mikrotik-fleet-autopilot --host router1,router2 --ssh-user admin --ssh-password secret --debug export
```

### Available Commands

#### topology
Discover and display the LLDP topology graph across dynamically discovered routers.

```bash
mikrotik-fleet-autopilot --mndp topology [options]
```

MNDP handling is identity-centric and multi-homed aware:
- one node per identity
- all MNDP interface sightings are merged for that identity
- every MNDP node always renders interface metadata lines prefixed with `📡`
- LLDP edge metadata remains independent from MNDP node metadata

**Options:**
- `--connected-to <device-identity>` - Add a synthetic `mfa` node connected to the specified discovered LLDP identity or configured source host, and defer its admin path in the upgrade preview.

**Examples:**
```bash
# Discover and print topology graph
mikrotik-fleet-autopilot --mndp topology

# Show the local mfa computer as connected to a topology node identity
mikrotik-fleet-autopilot --mndp topology --connected-to router1
```

#### export
Export MikroTik router configuration to `.rsc` files.

```bash
mikrotik-fleet-autopilot export [options]
```

**Options:**
- `--show-sensitive` - Include sensitive information (passwords, secrets) in the export
- `--output-dir <dir>` - Directory where to save the exported configuration (default: current directory)

**Examples:**
```bash
# Export configuration for locally discovered routers
mikrotik-fleet-autopilot export

# Export configuration with discovery-first host resolution (MNDP/LLDP, then local fallback)
mikrotik-fleet-autopilot --mndp export

# Export with sensitive data to a specific directory
mikrotik-fleet-autopilot export --show-sensitive --output-dir ./backups

# Export specific routers
mikrotik-fleet-autopilot --host router1,router2 export
```

#### updates
Check for and optionally apply MikroTik RouterOS and RouterBoard updates.

```bash
mikrotik-fleet-autopilot updates [options]
```

**Options:**
- `--updates-apply` - Automatically download and install available updates (default: false, check only)
- `--connected-to <device-identity>` - Manually specify the device where the admin computer is attached; requires `--updates-apply`.

Behavior notes:
- check-only mode (`updates` without `--updates-apply`) keeps host processing order as provided by `--host` or host resolution.
- apply mode (`--updates-apply`) builds a discovery topology and computes leaf-first upgrade waves.
- with `--connected-to`, off-path devices are scheduled first, followed by each upgradeable device on the spanning-tree path from the specified attachment toward its component's root in a separate wave. Other components participate in the off-path phase. Non-upgradeable nodes are traversed but not upgraded, and unknown identities cause a planning error. Without this option, waves are unchanged.
- the planner root is the first source host in each connected component, not necessarily the displayed graph root or a verified internet gateway. The synthetic `mfa` node is only shown in the topology graph, never upgraded or used as an SSH target.
- waves are executed sequentially, while hosts inside a wave still use `--max-concurrent-hosts` parallelism.
- if topology discovery or plan construction fails in apply mode, the command fails (no fallback to unordered apply).
- execution and failure handling are unchanged; scheduling does not guarantee successful upgrades or uninterrupted access.

**Examples:**
```bash
# Check for updates (no installation)
mikrotik-fleet-autopilot updates

# Check and apply updates
mikrotik-fleet-autopilot updates --updates-apply

# Preview and apply the same admin-path schedule
mikrotik-fleet-autopilot --mndp topology --connected-to router1
mikrotik-fleet-autopilot --mndp updates --updates-apply --connected-to router1

# Update specific routers
mikrotik-fleet-autopilot --host router1 updates --updates-apply
```

## Building

With the Go version specified in `go.mod` installed, build for the current host:

```bash
make build
./bin/mikrotik-fleet-autopilot --version
```

`go build .` and `make install` are also available. Ordinary Go builds and
Makefile builds report `0.1.0` by default; set `VERSION` to override the
Makefile build version. Tagged release binaries report the exact Git tag.

### Release snapshots

Install GoReleaser v2.20.5 (the release workflow version) and run:

```bash
goreleaser check
goreleaser release --snapshot --clean --skip=sign
```

Snapshots work without tags or publishing credentials and do not create a
release. They report a non-release version containing the commit hash.
`--clean` removes the GoReleaser output directory `dist/` before building;
do not keep unrelated files there.

The standalone binary assets support these six targets:

| OS | Architectures |
| --- | --- |
| Linux | amd64, arm64 |
| macOS (`darwin`) | amd64, arm64 |
| Windows | amd64, arm64 |

Assets are named `mikrotik-fleet-autopilot_<version>_<os>_<arch>`, with
`.exe` appended on Windows. The version in the asset name omits the tag's
leading `v`. `checksums.txt` contains SHA-256 checksums for all six binaries;
place the binaries and manifest into the same directory and run
`sha256sum -c checksums.txt` on Linux to verify them. In a local snapshot,
the binaries are in target-specific subdirectories of `dist/`; `dist/artifacts.json`
maps the release asset names to their local paths. Cross-compilation does not
verify discovery behavior on each target platform.

### Verify a tagged release

Obtain the release signing public key and its full primary fingerprint through a
separately trusted channel. Import the key into a dedicated GPG keyring, check
the fingerprint against that trusted value, then verify the manifest **before**
checking its files:

```bash
set -euo pipefail
EXPECTED_FINGERPRINT=FULL_TRUSTED_PRIMARY_KEY_FINGERPRINT
export GNUPGHOME="$(mktemp -d)"
trap 'gpgconf --kill all || true; rm -rf -- "$GNUPGHOME"' EXIT
gpg --import release-signing-key.asc
mapfile -t fingerprints < <(gpg --with-colons --list-keys | awk -F: '$1=="pub" {primary=1; next} primary && $1=="fpr" {print $10; primary=0}')
[[ ${#fingerprints[@]} == 1 && "${fingerprints[0]}" == "$EXPECTED_FINGERPRINT" ]]
gpg --verify checksums.txt.sig checksums.txt
sha256sum --strict --check checksums.txt
```

The key fingerprint is a trust decision; a key downloaded alongside the release
is not sufficient. The manifest signature authenticates the checksums, not the
build process.

The downloadable provenance file (`release-${TAG}.provenance.intoto.jsonl`)
contains signed provenance for the exact build assets; the separate
`release-${TAG}.vsa.intoto.jsonl` file contains the verification-summary
bundle. Do not verify the bundle files themselves as build subjects. With a
recent GitHub CLI, verify each downloaded build asset against an independently
approved signer digest and the expected source tag **and** commit:

```bash
TAG=v1.2.3
SOURCE_COMMIT=FULL_EXPECTED_TAG_COMMIT_SHA
APPROVED_SIGNER_DIGEST=FULL_APPROVED_WORKFLOW_COMMIT_SHA
for binary in \
  mikrotik-fleet-autopilot_${TAG#v}_linux_amd64 \
  mikrotik-fleet-autopilot_${TAG#v}_linux_arm64 \
  mikrotik-fleet-autopilot_${TAG#v}_darwin_amd64 \
  mikrotik-fleet-autopilot_${TAG#v}_darwin_arm64 \
  mikrotik-fleet-autopilot_${TAG#v}_windows_amd64.exe \
  mikrotik-fleet-autopilot_${TAG#v}_windows_arm64.exe; do
  gh attestation verify "$binary" \
    --repo jbfavre/mikrotik-fleet-autopilot \
    --signer-workflow jbfavre/mikrotik-fleet-autopilot/.github/workflows/release-attest.yml \
    --signer-digest "$APPROVED_SIGNER_DIGEST" \
    --source-ref "refs/tags/${TAG}" --source-digest "$SOURCE_COMMIT" \
    --deny-self-hosted-runners \
    --bundle "release-${TAG}.provenance.intoto.jsonl" || exit 1
done
```

In this same-repository design the signer digest is the commit containing the
reusable workflow, normally the tagged source commit, **not** a hash of the
workflow file. Independently review and approve that commit's caller, reusable
workflow, release scripts and GoReleaser configuration before adding its digest
to your own allowlist. Do not derive the approved digest solely from the
attestation or release being verified. Repeat the approval for each new signer
commit, even if the workflow file is unchanged. Check that the tag resolves to
the expected commit using a trusted source; the tag name alone can be moved.

Verification with a local bundle still requires trusted roots; for offline verification,
download them separately as described in
[GitHub's offline verification guide](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/verify-attestations-offline).
The repository identity is checked against the name recorded in the signing
certificate, which may not reflect a later rename.

### Release operation

For `v*` tags, the release workflow first runs the pinned SLSA source generator
in the same workflow run. The build waits for that job to succeed; the separate
source workflow still handles `main` and non-release tags. Generation does not
by itself establish an independently verified source level.

The workflow then builds, signs the checksum manifest and creates a
draft release with GoReleaser on a GitHub-hosted runner. The build job derives
a deterministic SHA-256 manifest for the six named binaries, `checksums.txt`,
and `checksums.txt.sig`; that manifest is passed only to the reusable
attestation and verification jobs. Both reusable jobs keep downloading the
draft, then compare the complete downloaded asset set and file contents with
the build manifest before they attest or verify assets. Missing, duplicate,
extra, stale bundle or changed files fail closed. Empty or malformed manifests
also fail; bundle files are not treated as build subjects.

The build job has access to the signing key and release publishing credentials,
but not attestation permissions. The attestation job has write access to
contents and attestation/OIDC permissions, but receives no signing key. The
verification job has only `contents: read`; `gh attestation verify --bundle`
uses the downloaded local bundle without fetching attestations. It does not
need OIDC, attestation or content-write permissions. GoReleaser supplies the
six named binaries, checksum and
signature. Prerelease tags produce prerelease drafts. The repository must
configure `GPG_PRIVATE_KEY` and
`GPG_PASSPHRASE` secrets and the uppercase full primary-key fingerprint in the
`GPG_FINGERPRINT` repository variable.

This binding protects against edits or replacement of draft assets after the
build, and rejects unexpected or stale attestation bundles at attestation and
verification time. It does **not** protect against a compromised build job or
workflow, or against later edits made after verification. Repository rules,
reviewed tags, signing-key custody and the independently approved signer
commit remain separate controls.

Before creating release tags, an administrator must verify that tag rules
restrict creation, update and deletion to trusted release maintainers; that the
tag points to a reviewed commit; and that branch rules require independent
review and protect `.github/workflows/` and
`.goreleaser.yaml` (including rule changes and bypass privileges). These
controls are not established by this workflow and must be audited in repository
settings. A local reusable-workflow reference follows the caller's commit.

Publication refuses an existing release rather than overwriting assets. A
failed build or asset check may leave a draft with no completed verification.
Do not publish it; inspect the workflow run and the draft before deciding
whether a retry or restart is appropriate.

If exact asset matching fails, inspect the draft and build logs. Remove
unexpected files; restore missing or modified required build assets only from
the exact original bytes. The build manifest contains digests, not asset
bytes, and deleting a mismatched required asset alone will not pass the check.
If those bytes cannot be restored, confirm that the draft belongs to this run,
delete it, and restart the build. Otherwise rerun the failed reusable job with
the successful build and manifest.

If a bundle upload partially succeeds, first confirm draft ownership and remove
any existing `release-${TAG}.provenance.intoto.jsonl` or
`release-${TAG}.vsa.intoto.jsonl` bundle before rerunning attestation; its
asset check rejects stale bundles. Do not delete or overwrite a release
created by another run. Manually review the completed draft before publishing.

Dependabot automation runs under `pull_request_target` so the metadata and
merge actions have the permissions that the repository grants. It does not
checkout or execute PR code and must not receive PR-controlled shell values or
extra secrets. Only GitHub Actions updates with Dependabot metadata reporting
`semver-patch` or `semver-minor` are eligible for approval and auto-merge;
major or unknown update types fail closed. GitHub repository settings still
control whether auto-merge is available and enforce branch protection.

**SLSA Build Level 3 is not demonstrated.** GitHub's signed attestation and
certificate provide provenance authenticity subject to GitHub and Sigstore's
trust roots; verification checks the hosted runner, signer and source identity.
The workflow has not been assessed against every requirement in the
[SLSA v1.2 Build track](https://slsa.dev/spec/v1.2/build-requirements), so no
SLSA Build Level is claimed. Signed checksums, signed provenance and SLSA
conformance are separate properties.

## Development

### Running Tests

Run all tests:
```bash
make test # runs go test -v ./... behind the scene
```

Run tests with coverage:
```bash
make test-coverage
```

Run parser fuzz tests (30 seconds per target by default):
```bash
make fuzz
```

Run them longer:
```bash
make fuzz FUZZ_TIME=5m
```

If CI finds a failing input, download its target's `fuzz-inputs-<target>` artifact and
copy its contents into the package's `testdata/fuzz/<target>/` directory to reproduce it.

### Running Benchmarks

Run all benchmarks:
```bash
make test-benchmark
```
