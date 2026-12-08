#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "usage: artifacts.sh prepare DIST TARGET VERSION | verify DIRECTORY VERSION" >&2
  exit 2
}

release_names() {
  local version=$1 os arch name
  [[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$ ]] || {
    echo "invalid release version: $version" >&2
    return 1
  }
  for os in linux darwin windows; do
    for arch in amd64 arm64; do
      name="mikrotik-fleet-autopilot_${version}_${os}_${arch}"
      [[ $os != windows ]] || name+=.exe
      printf '%s\n' "$name"
    done
  done
}

verify() {
  local directory=$1 version=$2 name line
  local -a expected actual
  declare -A seen=()
  release_names "$version" >/dev/null
  mapfile -t expected < <(release_names "$version")
  expected+=(checksums.txt)
  mapfile -t actual < <(find "$directory" -mindepth 1 -maxdepth 1 -printf '%f\n' | sort)
  mapfile -t expected < <(printf '%s\n' "${expected[@]}" | sort)
  [[ ${actual[*]} == "${expected[*]}" ]] || {
    echo "release directory has unexpected or missing entries" >&2
    return 1
  }
  for name in "${expected[@]}"; do
    [[ ! -L "$directory/$name" && -f "$directory/$name" ]] || {
      echo "release entry is not a regular file: $name" >&2
      return 1
    }
  done
  while IFS= read -r line; do
    [[ ${line:0:64} =~ ^[0-9a-f]{64}$ && ${line:64:2} == "  " ]] || {
      echo "malformed checksum entry" >&2
      return 1
    }
    name=${line:66}
    [[ " ${expected[*]} " == *" $name "* && $name != checksums.txt && -z ${seen[$name]+present} ]] || {
      echo "unexpected or duplicate checksum entry: $name" >&2
      return 1
    }
    seen[$name]=present
  done < "$directory/checksums.txt"
  [[ ${#seen[@]} == 6 ]] || {
    echo "checksum manifest must contain exactly six binaries" >&2
    return 1
  }
  (cd "$directory" && sha256sum --strict --check checksums.txt)
}

prepare() {
  local dist=$1 target=$2 version=$3 name path source root
  local -a expected
  declare -A seen=()
  release_names "$version" >/dev/null
  mapfile -t expected < <(release_names "$version")
  root=$(realpath -e "$dist")
  mkdir -p "$target/assets"
  while IFS=$'\t' read -r name path; do
    [[ " ${expected[*]} " == *" $name "* && -z ${seen[$name]+present} ]] || {
      echo "unexpected or duplicate GoReleaser asset: $name" >&2
      return 1
    }
    [[ ! -L "$path" && -f "$path" ]] || {
      echo "GoReleaser asset is not a regular file: $path" >&2
      return 1
    }
    source=$(realpath -e "$path")
    [[ $source == "$root/"* ]] || {
      echo "GoReleaser asset is outside dist: $path" >&2
      return 1
    }
    cp -- "$source" "$target/assets/$name"
    seen[$name]=present
  done < <(jq -er '.[] | select(.type == "Binary" and .internal_type == 2) | [.name, .path] | @tsv' "$dist/artifacts.json")
  [[ ${#seen[@]} == 6 ]] || {
    echo "expected exactly six GoReleaser binary assets" >&2
    return 1
  }
  cp -- "$dist/checksums.txt" "$target/assets/checksums.txt"
  cp -- "$dist/CHANGELOG.md" "$target/CHANGELOG.md"
  verify "$target/assets" "$version"
}

[[ $# -ge 1 ]] || usage
case $1 in
  prepare)
    [[ $# == 4 ]] || usage
    prepare "$2" "$3" "$4"
    ;;
  verify)
    [[ $# == 3 ]] || usage
    verify "$2" "$3"
    ;;
  *) usage ;;
esac
