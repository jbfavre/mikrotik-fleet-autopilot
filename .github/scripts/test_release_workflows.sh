#!/usr/bin/env bash
set -euo pipefail

root=$(git rev-parse --show-toplevel)
workflows="$root/.github/workflows"

extract_run() {
  local file=$1 name=$2
  awk -v name="      - name: \"$2\"" '
    $0 == name { found = 1; next }
    found && $0 == "        run: |" { running = 1; next }
    running && $0 !~ /^          / && $0 != "" { exit }
    running { print substr($0, 11) }
  ' "$workflows/$file"
}

run_step() {
  local file=$1 name=$2
  shift 2
  local script
  script=$(extract_run "$file" "$name")
  [[ -n "$script" ]] || {
    echo "could not find workflow step: $name" >&2
    return 1
  }
  env "$@" bash -eo pipefail -c "$script"
}

commit=$(printf '%040d' 1)
common_env=(
  "RELEASE_TAG=v1.2.3-rc1"
  "RELEASE_COMMIT=$commit"
  "ASSET_MANIFEST={}"
  "GITHUB_REF=refs/tags/v1.2.3-rc1"
  "GITHUB_SHA=$commit"
)

for workflow in release-attest.yml release-verify.yml; do
  run_step "$workflow" "Validate release inputs" "${common_env[@]}"
  for invalid in \
    "RELEASE_TAG=../bad" \
    "GITHUB_REF=refs/heads/main" \
    "RELEASE_COMMIT=$(printf '%040d' 2)" \
    "ASSET_MANIFEST="; do
    if run_step "$workflow" "Validate release inputs" "${common_env[@]}" "$invalid" >/dev/null 2>&1; then
      echo "invalid release inputs unexpectedly passed in $workflow: $invalid" >&2
      exit 1
    fi
  done
done

tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
mkdir "$tmp/bin"
cat > "$tmp/bin/gpgconf" <<'EOF'
#!/usr/bin/env bash
printf '%s' "$GNUPGHOME" > "$MARKER"
EOF
chmod +x "$tmp/bin/gpgconf"
home="$tmp/release-signing-gnupg"
unrelated="$tmp/.gnupg"
mkdir "$unrelated"
printf unrelated > "$unrelated/key"
cleanup_env=(
  "GNUPGHOME=$home"
  "PATH=$tmp/bin:$PATH"
  "MARKER=$tmp/killed"
)
run_step release.yml "Remove signing key" "${cleanup_env[@]}"
[[ ! -e "$tmp/killed" ]]
mkdir "$home"
printf temporary > "$home/key"
run_step release.yml "Remove signing key" "${cleanup_env[@]}"
[[ ! -e "$home" ]]
[[ "$(cat "$tmp/killed")" == "$home" ]]
[[ -f "$unrelated/key" ]]
rm "$tmp/killed"
ln -s "$unrelated" "$home"
run_step release.yml "Remove signing key" "${cleanup_env[@]}"
[[ ! -e "$tmp/killed" ]]
[[ -f "$unrelated/key" ]]

cat > "$tmp/bin/gh" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$CALLS"
exit "${MOCK_STATUS:-0}"
EOF
chmod +x "$tmp/bin/gh"
verify_env=(
  "PATH=$tmp/bin:$PATH"
  "CALLS=$tmp/calls"
  "GH_REPO=owner/repo"
  "RELEASE_TAG=v1.2.3"
  "RELEASE_COMMIT=$commit"
  'ASSET_MANIFEST={"a":"x","b":"y"}'
)
run_step release-verify.yml "Verify release artifacts attestation" "${verify_env[@]}"
[[ $(wc -l < "$tmp/calls") -eq 2 ]]
rm "$tmp/calls"
if run_step release-verify.yml "Verify release artifacts attestation" "${verify_env[@]}" "MOCK_STATUS=1" >/dev/null 2>&1; then
  echo "verification failure unexpectedly passed" >&2
  exit 1
fi
[[ $(wc -l < "$tmp/calls") -eq 1 ]]

echo "release workflow fixture checks passed"
