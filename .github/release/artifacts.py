#!/usr/bin/env python3
import hashlib
import json
import re
import shutil
import sys
from pathlib import Path


def names(version):
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?", version):
        raise ValueError("invalid release version")
    return {
        f"mikrotik-fleet-autopilot_{version}_{os}_{arch}" + (".exe" if os == "windows" else "")
        for os in ("linux", "darwin", "windows")
        for arch in ("amd64", "arm64")
    }


def verify(directory, version):
    expected = names(version)
    if {p.name for p in directory.iterdir()} != expected | {"checksums.txt"}:
        raise ValueError("unexpected or missing release files")
    if any(not p.is_file() or p.is_symlink() for p in directory.iterdir()):
        raise ValueError("release files must be regular files")
    entries = {}
    for line in (directory / "checksums.txt").read_text(encoding="ascii").splitlines():
        match = re.fullmatch(r"([0-9a-f]{64})  ([A-Za-z0-9_.+-]+)", line)
        if not match or match[2] not in expected or match[2] in entries:
            raise ValueError("invalid or duplicate checksum entry")
        entries[match[2]] = match[1]
    if set(entries) != expected:
        raise ValueError("missing checksum entries")
    for name, digest in entries.items():
        with (directory / name).open("rb") as binary:
            actual = hashlib.file_digest(binary, "sha256").hexdigest()
        if actual != digest:
            raise ValueError(f"checksum mismatch: {name}")


def prepare(dist, target, version):
    expected = names(version)
    assets = target / "assets"
    assets.mkdir(parents=True)
    mapping = {}
    for item in json.loads((dist / "artifacts.json").read_text()):
        if item.get("type") != "Binary" or item.get("internal_type") != 2:
            continue
        name = item["name"]
        if name not in expected or name in mapping:
            raise ValueError("unexpected or duplicate uploadable binary")
        path = Path(item["path"])
        if path.is_symlink() or not path.is_file() or not path.resolve().is_relative_to(dist.resolve()):
            raise ValueError("unsafe binary path")
        mapping[name] = path
    if set(mapping) != expected:
        raise ValueError("missing uploadable binary")
    for name, path in mapping.items():
        shutil.copyfile(path, assets / name)
    shutil.copyfile(dist / "checksums.txt", assets / "checksums.txt")
    verify(assets, version)
    shutil.copyfile(dist / "CHANGELOG.md", target / "CHANGELOG.md")


if __name__ == "__main__":
    try:
        if len(sys.argv) == 5 and sys.argv[1] == "prepare":
            prepare(Path(sys.argv[2]), Path(sys.argv[3]), sys.argv[4])
        elif len(sys.argv) == 4 and sys.argv[1] == "verify":
            verify(Path(sys.argv[2]), sys.argv[3])
        else:
            raise ValueError("usage: artifacts.py prepare DIST TARGET VERSION | verify DIRECTORY VERSION")
    except (ValueError, OSError, KeyError) as error:
        sys.exit(str(error))
