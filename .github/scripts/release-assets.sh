#!/usr/bin/env bash
set -euo pipefail

asset_temp_dir=''

cleanup() {
  [[ -z "$asset_temp_dir" ]] || rm -rf -- "$asset_temp_dir"
}
trap cleanup EXIT

fail() {
  echo "release-assets: $*" >&2
  exit 1
}

valid_tag() {
  local tag=$1 identifier
  [[ "$tag" =~ ^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-([0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*))?(\+([0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*))?$ ]] || return 1
  IFS=. read -r -a identifiers <<< "${BASH_REMATCH[5]:-}"
  for identifier in "${identifiers[@]}"; do
    if [[ "$identifier" =~ ^[0-9]+$ && ${#identifier} -gt 1 && "$identifier" == 0* ]]; then
      return 1
    fi
  done
}

expected_names() {
  local tag=$1 version os arch
  valid_tag "$tag" || fail "invalid semantic version tag"
  version=${tag#v}
  for os in linux darwin windows; do
    for arch in amd64 arm64; do
      printf 'mikrotik-fleet-autopilot_%s_%s_%s' "$version" "$os" "$arch"
      [[ "$os" != windows ]] || printf '.exe'
      printf '\n'
    done
  done
  printf 'checksums.txt\nchecksums.txt.sig\n'
}

regular_file() {
  local path=$1 current='' part
  if [[ "$path" == /* ]]; then
    current=/
    path=${path#/}
  else
    current=.
  fi
  IFS=/ read -r -a parts <<< "$path"
  for part in "${parts[@]}"; do
    [[ -n "$part" && "$part" != . && "$part" != .. ]] || fail "invalid artifact path"
    current=${current%/}/$part
    [[ ! -L "$current" ]] || fail "symlink not allowed: $current"
  done
  [[ -f "$current" ]] || fail "not a regular file: $current"
}

file_digest() {
  local output
  regular_file "$1"
  output=$(sha256sum -- "$1") || fail "cannot hash file: $1"
  printf '%s\n' "${output%% *}"
}

create_manifest() {
  local tag=$1 artifacts=$2 name path kind internal identity digest
  local metadata_seen=false
  local -A asset_files=()
  local -A raw_files=()
  local -A seen_names=()
  asset_temp_dir=$(mktemp -d)
  expected_names "$tag" | LC_ALL=C sort > "$asset_temp_dir/expected"
  [[ -f "$artifacts" && ! -L "$artifacts" ]] || fail "missing artifacts file"
  jq -e '
    type == "array" and length > 0 and
    all(.[]; type == "object" and
      (.name | type == "string" and length > 0) and
      (.path | type == "string" and length > 0) and
      (.type | type == "string" and length > 0) and
      (.internal_type | type == "number" and floor == .) and
      ([.name, .path, .type] | all(test("[\\t\\r\\n]") | not)))
  ' "$artifacts" >/dev/null || fail "malformed GoReleaser artifacts file"
  jq -r '.[] | [.name, .path, .type, (.internal_type | tostring)] | @tsv' "$artifacts" > "$asset_temp_dir/artifacts"
  : > "$asset_temp_dir/found"
  : > "$asset_temp_dir/raw"
  while IFS=$'\t' read -r name path kind internal; do
    regular_file "$path"
    identity=$(stat -c '%d:%i' -- "$path")
    case "$internal:$kind" in
      4:Binary)
        [[ -z "${raw_files[$identity]:-}" ]] || fail "duplicate raw binary: $path"
        raw_files[$identity]=1
        printf '%s\n' "$identity" >> "$asset_temp_dir/raw"
        ;;
      36:Metadata)
        [[ "$name" == metadata.json && "$metadata_seen" == false ]] || fail "unexpected or duplicate metadata: $name"
        metadata_seen=true
        ;;
      2:Binary|12:Checksum|13:Signature)
        case "$internal:$name" in
          2:checksums.txt|2:checksums.txt.sig|12:checksums.txt.sig|13:checksums.txt) fail "wrong artifact type for $name" ;;
          2:*) ;;
          12:checksums.txt|13:checksums.txt.sig) ;;
          *) fail "wrong artifact type for $name" ;;
        esac
        grep -Fxq -- "$name" "$asset_temp_dir/expected" || fail "unexpected asset: $name"
        [[ -z "${seen_names[$name]:-}" ]] || fail "duplicate release asset: $name"
        [[ -z "${asset_files[$identity]:-}" ]] || fail "duplicate asset file: $path"
        seen_names[$name]=1
        asset_files[$identity]=1
        [[ "$internal" != 2 ]] || printf '%s\n' "$identity" >> "$asset_temp_dir/binaries"
        digest=$(file_digest "$path")
        printf '%s %s\n' "$name" "$digest" >> "$asset_temp_dir/found"
        ;;
      *) fail "unexpected artifact type: $kind ($internal)" ;;
    esac
  done < "$asset_temp_dir/artifacts"
  LC_ALL=C sort "$asset_temp_dir/found" > "$asset_temp_dir/found.sorted"
  cut -d ' ' -f 1 "$asset_temp_dir/found.sorted" > "$asset_temp_dir/names"
  cmp -s "$asset_temp_dir/expected" "$asset_temp_dir/names" || fail "release assets do not match expected names"
  if [[ -f "$asset_temp_dir/raw" ]]; then
    [[ -f "$asset_temp_dir/binaries" ]] || fail "missing uploadable binaries"
    LC_ALL=C sort "$asset_temp_dir/raw" > "$asset_temp_dir/raw.sorted"
    LC_ALL=C sort "$asset_temp_dir/binaries" > "$asset_temp_dir/binaries.sorted"
    cmp -s "$asset_temp_dir/raw.sorted" "$asset_temp_dir/binaries.sorted" || fail "raw binary entries do not match uploadable binaries"
  fi
  awk '{ printf "%s  %s\n", $2, $1 }' "$asset_temp_dir/found.sorted"
}

check_assets() {
  local tag=$1 directory=$2 assets_json=$3 mode=$4 line digest name actual
  local manifest_count=0
  local -A digests=()
  asset_temp_dir=$(mktemp -d)
  expected_names "$tag" | LC_ALL=C sort > "$asset_temp_dir/expected"
  case "$mode" in
    attest) ;;
    verify)
      printf 'release-%s.provenance.intoto.jsonl\nrelease-%s.vsa.intoto.jsonl\n' "$tag" "$tag" >> "$asset_temp_dir/expected"
      LC_ALL=C sort -o "$asset_temp_dir/expected" "$asset_temp_dir/expected"
      ;;
    *) fail "invalid check mode" ;;
  esac

  while IFS= read -r line || [[ -n "$line" ]]; do
    [[ "$line" =~ ^([0-9a-f]{64})\ \ ([^[:space:]]+)$ ]] || fail "malformed or empty manifest line"
    digest=${BASH_REMATCH[1]}
    name=${BASH_REMATCH[2]}
    grep -Fxq -- "$name" <(expected_names "$tag") || fail "unexpected manifest asset: $name"
    [[ -z "${digests[$name]:-}" ]] || fail "duplicate manifest asset: $name"
    digests[$name]=$digest
    printf '%s\n' "$name" >> "$asset_temp_dir/manifest-names"
    manifest_count=$((manifest_count + 1))
  done
  [[ "$manifest_count" -eq 8 ]] || fail "manifest must contain exactly eight build assets"
  LC_ALL=C sort "$asset_temp_dir/manifest-names" > "$asset_temp_dir/manifest-names.sorted"
  expected_names "$tag" | LC_ALL=C sort > "$asset_temp_dir/build-expected"
  cmp -s "$asset_temp_dir/build-expected" "$asset_temp_dir/manifest-names.sorted" || fail "manifest asset set mismatch"

  [[ -f "$assets_json" && ! -L "$assets_json" ]] || fail "missing release asset listing"
  jq -e '
    type == "array" and length > 0 and all(.[]; type == "array") and
    all(.[][]; type == "object" and (.name | type == "string") and .state == "uploaded")
  ' "$assets_json" >/dev/null || fail "malformed or unuploaded release asset listing"
  jq -r '.[][] | .name' "$assets_json" > "$asset_temp_dir/remote"
  LC_ALL=C sort "$asset_temp_dir/remote" > "$asset_temp_dir/remote.sorted"
  cmp -s "$asset_temp_dir/expected" "$asset_temp_dir/remote.sorted" || fail "release asset listing does not match expected set"

  [[ -d "$directory" && ! -L "$directory" ]] || fail "asset directory must be a real directory"
  find "$directory" -mindepth 1 -maxdepth 1 -printf '%f\n' | LC_ALL=C sort > "$asset_temp_dir/local"
  cmp -s "$asset_temp_dir/expected" "$asset_temp_dir/local" || fail "downloaded asset set does not match expected set"
  while IFS= read -r name; do
    regular_file "$directory/$name"
    if [[ -n "${digests[$name]:-}" ]]; then
      actual=$(file_digest "$directory/$name")
      [[ "$actual" == "${digests[$name]}" ]] || fail "digest mismatch: $name"
    fi
  done < "$asset_temp_dir/expected"
}

usage() {
  echo "usage: $0 create TAG ARTIFACTS_JSON | check TAG DIRECTORY ASSETS_JSON attest|verify" >&2
  exit 2
}

case "${1:-}" in
  create)
    [[ $# -eq 3 ]] || usage
    create_manifest "$2" "$3"
    ;;
  check)
    [[ $# -eq 5 ]] || usage
    check_assets "$2" "$3" "$4" "$5"
    ;;
  *) usage ;;
esac
