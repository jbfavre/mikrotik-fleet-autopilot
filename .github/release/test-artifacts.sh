#!/usr/bin/env bash
set -euo pipefail

script="$(dirname "$0")/artifacts.sh"
directory=$(mktemp -d)
trap 'rm -rf -- "$directory"' EXIT
assets="$directory/assets"
mkdir "$assets"

for os in linux darwin windows; do
  for arch in amd64 arm64; do
    name="mikrotik-fleet-autopilot_1.2.3-rc.1_${os}_${arch}"
    [[ $os != windows ]] || name+=.exe
    printf '%s\n' "$name" > "$assets/$name"
  done
done
(cd "$assets" && sha256sum mikrotik-fleet-autopilot_* > checksums.txt)
bash "$script" verify "$assets" 1.2.3-rc.1

cp "$assets/checksums.txt" "$directory/valid-checksums.txt"
printf 'extra\n' > "$assets/extra"
if bash "$script" verify "$assets" 1.2.3-rc.1; then
  echo "accepted an unexpected file" >&2
  exit 1
fi
rm "$assets/extra"

head -n 5 "$directory/valid-checksums.txt" > "$assets/checksums.txt"
if bash "$script" verify "$assets" 1.2.3-rc.1; then
  echo "accepted missing checksum entries" >&2
  exit 1
fi
cat "$directory/valid-checksums.txt" "$directory/valid-checksums.txt" > "$assets/checksums.txt"
if bash "$script" verify "$assets" 1.2.3-rc.1; then
  echo "accepted duplicate checksum entries" >&2
  exit 1
fi
sed '1s/^[0-9a-f]/z/' "$directory/valid-checksums.txt" > "$assets/checksums.txt"
if bash "$script" verify "$assets" 1.2.3-rc.1; then
  echo "accepted a malformed checksum" >&2
  exit 1
fi
cp "$directory/valid-checksums.txt" "$assets/checksums.txt"

binary="$assets/mikrotik-fleet-autopilot_1.2.3-rc.1_linux_amd64"
printf 'changed\n' > "$binary"
if bash "$script" verify "$assets" 1.2.3-rc.1; then
  echo "accepted a changed binary" >&2
  exit 1
fi
cp "$directory/valid-checksums.txt" "$assets/checksums.txt"
rm "$assets/mikrotik-fleet-autopilot_1.2.3-rc.1_linux_arm64"
if bash "$script" verify "$assets" 1.2.3-rc.1; then
  echo "accepted a missing binary" >&2
  exit 1
fi
if bash "$script" verify "$assets" invalid; then
  echo "accepted an invalid version" >&2
  exit 1
fi
