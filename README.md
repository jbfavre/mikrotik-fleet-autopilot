  [![Go](https://github.com/jbfavre/mikrotik-fleet-autopilot/actions/workflows/go.yml/badge.svg)](https://github.com/jbfavre/mikrotik-fleet-autopilot/actions/workflows/go.yml)
  [![OpenSSF Scorecard](https://img.shields.io/ossf-scorecard/github.com/jbfavre/mikrotik-fleet-autopilot?label=OpenSSF+Scorecard&style=flat-square)](https://scorecard.dev/viewer/?uri=github.com/jbfavre/mikrotik-fleet-autopilot)
  [![CodeQL](https://github.com/jbfavre/mikrotik-fleet-autopilot/actions/workflows/github-code-scanning/codeql/badge.svg)](https://github.com/jbfavre/mikrotik-fleet-autopilot/actions/workflows/github-code-scanning/codeql)
  [![OpenSSF Best Practices](https://www.bestpractices.dev/projects/17456/badge)](https://www.bestpractices.dev/projects/17456)

# MikroTik Fleet Autopilot

Automate. Control. Scale. Your MikroTik fleet on autopilot.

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
- `--connected-to <device-identity>` - Add a synthetic `mfa` node to the topology graph and show it as connected to the specified topology node identity. This can be a discovered LLDP device identity or a configured source host already present in the graph.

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

Behavior notes:
- check-only mode (`updates` without `--updates-apply`) keeps host processing order as provided by `--host` or host resolution.
- apply mode (`--updates-apply`) builds a discovery topology and computes upgrade waves to preserve graph connectivity while routers reboot.
- waves are executed sequentially, while hosts inside a wave still use `--max-concurrent-hosts` parallelism.
- if topology discovery or plan construction fails in apply mode, the command fails (no fallback to unordered apply).

**Examples:**
```bash
# Check for updates (no installation)
mikrotik-fleet-autopilot updates

# Check and apply updates
mikrotik-fleet-autopilot updates --updates-apply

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

Install GoReleaser v2.12.7 and run:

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

### Draft releases

**Publication is blocked until the maintainer establishes and independently
verifies both the public-key distribution point and fingerprint.** Replace
these placeholders in this documentation before publishing:

- Public key: `<independently authenticated public-key URL>`
- Full fingerprint: `<independently verified full fingerprint>`

A key downloaded from the same release as its signature is not an independent
trust anchor. The detached signature authenticates `checksums.txt`, which
authenticates the six binaries; it is not native executable signing or
notarization.

#### Maintainer setup

1. Enable Actions in **Settings → Actions → General**. Keep the default token
   permissions restrictive; the release job requests `contents: write` for
   the built-in `GITHUB_TOKEN` in this repository. No PAT or manually created
   token secret is needed. Confirm organization policy allows this permission
   and the pinned actions.
2. Protect `main` with the existing branch ruleset, including review of changes
   to workflows and `.goreleaser.yaml`, and limit merge/bypass to trusted
   maintainers. Create a tag ruleset in **Settings → Rules → Rulesets** targeting
   `v*`, restricting creation, update, and deletion, with bypass only for
   trusted release actors. Confirm the effective policy is available for the
   repository's plan and test that an unauthorized actor cannot create, move,
   or delete a protected release tag. The workflow's `main` ancestry check is
   defense in depth, **not** a security boundary: tag workflows run the code
   at the tag, and a trusted bypass actor can access release secrets.
3. On a trusted machine, use `gpg --list-secret-keys --keyid-format long`
   and `gpg --fingerprint <key>` to select the existing release key. Record
   the full primary and signing-subkey fingerprints and confirm the signing
   key is usable, unexpired, unrevoked, and passphrase-protected. Keep an
   offline protected backup and revocation material. Prefer an ASCII-armored
   signing-subkey export using
   `gpg --armor --export-secret-subkeys '<signing-subkey-fingerprint>!'`
   only if a suitable exportable signing subkey exists; the `!` selects that
   subkey instead of exporting all subkeys. Test the export can sign in an
   isolated keyring. Otherwise, consciously provision a suitable subkey rather
   than silently exporting the primary private key. Never post or commit
   private key material, passphrases, or unprotected exports.
4. Publish the corresponding public key at an independently controlled HTTPS
   or other authenticated source. Confirm its full fingerprint through a
   separate trusted channel, and replace the placeholders above. Keep the
   independently trusted fingerprint available to consumers.
5. In **Settings → Secrets and variables → Actions**, set repository secrets
   `GPG_PRIVATE_KEY` to the ASCII-armored private signing-subkey export and
   `GPG_PASSPHRASE` to its passphrase. Set repository variable
   `GPG_FINGERPRINT` to the full verified primary or signing-subkey
   fingerprint. The selected key must belong to that public identity and
   actually be able to sign. Alternatively use `gh secret set` interactively
   or stream the export directly to it, and `gh variable set` for the public
   fingerprint. Do not put secret values in command arguments, print them, or
   leave unprotected exports behind.

#### Create and verify a release

Merge the reviewed configuration and confirm normal CI, including the snapshot,
passes. Fetch `main`, confirm the intended commit is on it and CI passed, then
as an authorized release actor create and push a new SemVer tag:

```bash
git fetch origin main
git merge-base --is-ancestor HEAD origin/main
git tag v1.2.3
git push origin v1.2.3
```

The workflow accepts `v`-prefixed SemVer, including prereleases such as
`v1.2.3-rc.1`. It tests, signs the checksum manifest, and uploads a **draft**
GitHub release; prerelease tags are marked prerelease. It never publishes the
draft. Review the Actions run, draft and release notes. The upload host
`uploads.github.com` is allowlisted, but network policy, GitHub permissions,
secrets and asset uploads must be confirmed by an authorized real tag run;
a snapshot cannot prove them. Do not manually create or publish a release for
the same tag while the workflow is running: the existence check and GoReleaser
upload are not atomic, and GoReleaser can update a release created in between.

Before manually publishing, use an authorized account to download the draft's
actual assets to a clean directory: the six binaries, `checksums.txt`, and
`checksums.txt.sig`. Obtain the public key separately from the independently
authenticated source and compare its full fingerprint with the separately
trusted fingerprint **before** importing it. For example, on Linux:

```bash
export GNUPGHOME="$(mktemp -d)"
chmod 700 "$GNUPGHOME"
gpg --show-keys --with-fingerprint /path/to/independently-obtained-public-key
# Stop unless the full fingerprint matches the separately trusted fingerprint.
gpg --import /path/to/independently-obtained-public-key
gpg --verify checksums.txt.sig checksums.txt
sha256sum --strict -c checksums.txt
gpgconf --kill all
rm -rf "$GNUPGHOME"
unset GNUPGHOME
```

Inspect the manifest and downloaded files to confirm exactly the six expected
OS/architecture names from the table above, plus the manifest and its
signature, with no missing or unexpected entries. Check the host-compatible
binary's `--version` matches the tag. On macOS use GNU coreutils or an
equivalent SHA-256 process that checks every named file. Publish the draft
manually **only** after every check succeeds; confirm a prerelease remains
marked as such.

#### Failure and key rotation

Never publish a partial draft. Inspect failures without exposing secrets. The
workflow checks for existing drafts and published releases before starting
GoReleaser; it is not configured to replace assets. After fixing an environmental or credential issue,
an authorized maintainer can verify the release is still a draft, delete that
partial draft and its assets in GitHub, and rerun the failed workflow for the
same tag. If it has been published, do not delete or overwrite it as a retry.
If the immutable tag points to code requiring a fix, make a new version/tag
instead of moving it. This recovery path must be tested with an authorized
release; it has not been validated by a snapshot.

If a key is compromised, stop releases, revoke and rotate it, update the
secret and fingerprint, publish the replacement public key, and communicate
the change through the independent trust channel. Retain old public keys for
historical verification.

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
