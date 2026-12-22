#!/usr/bin/env bash
set -euo pipefail

root=$(git rev-parse --show-toplevel)
script="$root/.github/scripts/release-assets.sh"
tag=v1.2.3-rc.1
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
mkdir -p "$tmp/build" "$tmp/downloads"
entries='[]'
assets='[]'

for os in linux darwin windows; do
  for arch in amd64 arm64; do
    name="mikrotik-fleet-autopilot_1.2.3-rc.1_${os}_${arch}"
    [[ "$os" != windows ]] || name+=.exe
    path="$tmp/build/$name"
    printf 'fixture %s\n' "$name" > "$path"
    cp -- "$path" "$tmp/downloads/$name"
    entries=$(jq -c --arg name "$name" --arg path "$path" \
      '. + [{"name": $name, "path": $path, "type": "Binary", "internal_type": 2},
            {"name": "mikrotik-fleet-autopilot", "path": $path,
             "type": "Binary", "internal_type": 4}]' <<< "$entries")
    assets=$(jq -c --arg name "$name" '. + [{"name": $name, "state": "uploaded"}]' <<< "$assets")
  done
done

for name in checksums.txt checksums.txt.sig; do
  path="$tmp/build/$name"
  printf 'fixture %s\n' "$name" > "$path"
  cp -- "$path" "$tmp/downloads/$name"
  if [[ "$name" == checksums.txt ]]; then
    kind=Checksum
    internal=12
  else
    kind=Signature
    internal=13
  fi
  entries=$(jq -c --arg name "$name" --arg path "$path" --arg kind "$kind" \
    --argjson internal "$internal" \
    '. + [{"name": $name, "path": $path, "type": $kind, "internal_type": $internal}]' <<< "$entries")
  assets=$(jq -c --arg name "$name" '. + [{"name": $name, "state": "uploaded"}]' <<< "$assets")
done

printf '{}' > "$tmp/build/metadata.json"
entries=$(jq -c --arg path "$tmp/build/metadata.json" \
  '. + [{"name": "metadata.json", "path": $path, "type": "Metadata", "internal_type": 36}]' <<< "$entries")
jq -n --argjson entries "$entries" '$entries' > "$tmp/artifacts.json"
jq -n --argjson assets "$assets" '[$assets]' > "$tmp/assets.json"
manifest=$(bash "$script" create "$tag" "$tmp/artifacts.json")
[[ $(wc -l <<< "$manifest") -eq 8 ]]
[[ "$manifest" == "$(bash "$script" create "$tag" "$tmp/artifacts.json")" ]]

check() {
  local mode=${1:-attest}
  printf '%s\n' "$manifest" | bash "$script" check "$tag" "$tmp/downloads" "$tmp/assets.json" "$mode"
}

expect_failure() {
  if check "${1:-attest}" >/dev/null 2>&1; then
    echo "expected release asset check to fail" >&2
    exit 1
  fi
}

check

cp "$tmp/assets.json" "$tmp/assets.original.json"
jq '.[0] = .[0][:-1]' "$tmp/assets.json" > "$tmp/assets.changed.json"
cp "$tmp/assets.changed.json" "$tmp/assets.json"
expect_failure
cp "$tmp/assets.original.json" "$tmp/assets.json"

jq '.[0] += [.[0][0]]' "$tmp/assets.json" > "$tmp/assets.changed.json"
cp "$tmp/assets.changed.json" "$tmp/assets.json"
expect_failure
cp "$tmp/assets.original.json" "$tmp/assets.json"

jq '.[0][0].state = "new"' "$tmp/assets.json" > "$tmp/assets.changed.json"
cp "$tmp/assets.changed.json" "$tmp/assets.json"
expect_failure
cp "$tmp/assets.original.json" "$tmp/assets.json"

jq '.[0] += [{"name":"unexpected","state":"uploaded"}]' "$tmp/assets.json" > "$tmp/assets.changed.json"
cp "$tmp/assets.changed.json" "$tmp/assets.json"
expect_failure
cp "$tmp/assets.original.json" "$tmp/assets.json"

first=$(find "$tmp/downloads" -mindepth 1 -maxdepth 1 -type f -printf '%p\n' | sort | head -n1)
cp "$first" "$tmp/file.original"
printf 'changed\n' > "$first"
expect_failure
cp "$tmp/file.original" "$first"
rm "$first"
expect_failure
cp "$tmp/file.original" "$first"
printf extra > "$tmp/downloads/extra"
expect_failure
rm "$tmp/downloads/extra"
rm "$first"
ln -s "$tmp/build/checksums.txt" "$first"
expect_failure
rm "$first"
cp "$tmp/file.original" "$first"

printf '%s\n' "$manifest" | sed '1d' | bash "$script" check "$tag" "$tmp/downloads" "$tmp/assets.json" attest >/dev/null 2>&1 && {
  echo "missing manifest entry unexpectedly passed" >&2
  exit 1
}
printf '{}' | bash "$script" check "$tag" "$tmp/downloads" "$tmp/assets.json" attest >/dev/null 2>&1 && {
  echo "malformed manifest unexpectedly passed" >&2
  exit 1
}
printf '%s\n%s\n' "$manifest" "$manifest" | bash "$script" check "$tag" "$tmp/downloads" "$tmp/assets.json" attest >/dev/null 2>&1 && {
  echo "duplicate manifest unexpectedly passed" >&2
  exit 1
}

cp "$tmp/artifacts.json" "$tmp/artifacts.original.json"
jq 'del(.[] | select(.name == "checksums.txt"))' "$tmp/artifacts.json" > "$tmp/artifacts.changed.json"
cp "$tmp/artifacts.changed.json" "$tmp/artifacts.json"
if bash "$script" create "$tag" "$tmp/artifacts.json" >/dev/null 2>&1; then
  echo "missing build asset unexpectedly passed" >&2
  exit 1
fi
jq '. + [.[0]]' "$tmp/artifacts.original.json" > "$tmp/artifacts.json"
if bash "$script" create "$tag" "$tmp/artifacts.json" >/dev/null 2>&1; then
  echo "duplicate build asset unexpectedly passed" >&2
  exit 1
fi
jq '. + [{"name":"extra","path":"/missing","type":"Binary","internal_type":2}]' \
  "$tmp/artifacts.original.json" > "$tmp/artifacts.json"
if bash "$script" create "$tag" "$tmp/artifacts.json" >/dev/null 2>&1; then
  echo "extra build asset unexpectedly passed" >&2
  exit 1
fi

for name in "release-$tag.provenance.intoto.jsonl" "release-$tag.vsa.intoto.jsonl"; do
  printf 'bundle\n' > "$tmp/downloads/$name"
  assets=$(jq -c --arg name "$name" '.[0] += [{"name": $name, "state": "uploaded"}]' "$tmp/assets.json")
  printf '%s\n' "$assets" > "$tmp/assets.json"
done
expect_failure attest
check verify
rm "$tmp/downloads/release-$tag.vsa.intoto.jsonl"
expect_failure verify

echo "release asset fixture checks passed"
