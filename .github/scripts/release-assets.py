#!/usr/bin/env python3
"""Create and check the release asset digest manifest."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import sys


TAG = re.compile(
    r"v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)"
    r"(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?"
    r"(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?\Z",
    re.ASCII,
)
DIGEST = re.compile(r"[0-9a-f]{64}\Z", re.ASCII)


def names_for(tag):
    match = TAG.fullmatch(tag)
    if not match or any(
        len(part) > 1 and part.startswith("0") and part.isdigit()
        for part in (match.group(4) or "").split(".")
    ):
        raise ValueError("invalid semver tag")
    version = tag.removeprefix("v")
    names = {
        f"mikrotik-fleet-autopilot_{version}_{os_name}_{arch}"
        + (".exe" if os_name == "windows" else "")
        for os_name in ("linux", "darwin", "windows")
        for arch in ("amd64", "arm64")
    }
    return names | {"checksums.txt", "checksums.txt.sig"}


def regular_file(path):
    path = Path(path)
    # Check every path component rather than following symlinks to an asset.
    current = Path(path.anchor or ".")
    for part in path.parts[1:] if path.is_absolute() else path.parts:
        current = current / part
        if stat.S_ISLNK(current.lstat().st_mode):
            raise ValueError(f"symlink not allowed: {current}")
    if not stat.S_ISREG(path.stat().st_mode):
        raise ValueError(f"not a regular file: {path}")
    return path


def unique_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError(f"duplicate JSON key: {key}")
        result[key] = value
    return result


def read_json(path):
    with regular_file(path).open("r", encoding="utf-8") as file:
        return json.load(file, object_pairs_hook=unique_object)


def digest(path):
    h = hashlib.sha256()
    with regular_file(path).open("rb") as file:
        for chunk in iter(lambda: file.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def create(tag, artifact_path):
    expected = names_for(tag)
    artifacts = read_json(artifact_path)
    if not isinstance(artifacts, list) or not artifacts:
        raise ValueError("artifacts must be a nonempty array")
    found = {}
    files = set()
    binaries = set()
    raw_binaries = set()
    metadata_seen = False
    for item in artifacts:
        if not isinstance(item, dict):
            raise ValueError("invalid artifact entry")
        name, path, kind, internal = (
            item.get("name"), item.get("path"), item.get("type"),
            item.get("internal_type"),
        )
        if not all(isinstance(value, str) and value for value in (name, path, kind)):
            raise ValueError("artifact name, path and type must be nonempty strings")
        if type(internal) is not int:
            raise ValueError("artifact internal_type must be an integer")
        # GoReleaser 2.20.5 records both raw build outputs (4) and the
        # uploadable binaries (2); their public type string is "Binary".
        if (internal, kind) == (4, "Binary"):
            file_stat = regular_file(path).stat()
            identity = (file_stat.st_dev, file_stat.st_ino)
            if identity in raw_binaries:
                raise ValueError(f"duplicate raw binary: {path}")
            raw_binaries.add(identity)
            continue
        if (internal, kind) == (36, "Metadata"):
            if name != "metadata.json" or metadata_seen:
                raise ValueError(f"unexpected or duplicate metadata: {name}")
            regular_file(path)
            metadata_seen = True
            continue
        if (internal, kind) not in ((2, "Binary"), (12, "Checksum"), (13, "Signature")):
            raise ValueError(f"unexpected artifact type: {kind} ({internal})")
        if name not in expected or name in found:
            raise ValueError(f"unexpected or duplicate release asset: {name}")
        expected_kind = (
            "Checksum" if name == "checksums.txt"
            else "Signature" if name == "checksums.txt.sig" else "Binary"
        )
        if kind != expected_kind:
            raise ValueError(f"wrong artifact type for {name}")
        file_stat = regular_file(path).stat()
        identity = (file_stat.st_dev, file_stat.st_ino)
        if identity in files:
            raise ValueError(f"duplicate artifact file: {path}")
        files.add(identity)
        if kind == "Binary":
            binaries.add(identity)
        found[name] = digest(path)
    if found.keys() != expected:
        raise ValueError(f"missing release assets: {sorted(expected - found.keys())}")
    if raw_binaries and raw_binaries != binaries:
        raise ValueError("raw binary entries do not match uploadable binaries")
    return found


def check(tag, manifest_json, directory, assets_path, mode):
    expected = names_for(tag)
    manifest = json.loads(manifest_json, object_pairs_hook=unique_object)
    if not isinstance(manifest, dict) or manifest.keys() != expected:
        raise ValueError("manifest must contain exactly the eight release assets")
    if any(not isinstance(value, str) or not DIGEST.fullmatch(value)
           for value in manifest.values()):
        raise ValueError("invalid manifest digest")
    if mode == "verify":
        expected = expected | {
            f"release-{tag}.provenance.intoto.jsonl",
            f"release-{tag}.vsa.intoto.jsonl",
        }
    pages = read_json(assets_path)
    if not isinstance(pages, list) or not pages:
        raise ValueError("assets must be a nonempty array of pages")
    remote = set()
    for page in pages:
        if not isinstance(page, list):
            raise ValueError("asset page must be an array")
        for item in page:
            if not isinstance(item, dict) or not isinstance(item.get("name"), str):
                raise ValueError("invalid asset entry")
            name = item["name"]
            if name not in expected or name in remote or item.get("state") != "uploaded":
                raise ValueError(f"unexpected, duplicate or unuploaded asset: {name}")
            remote.add(name)
    if remote != expected:
        raise ValueError(f"missing remote assets: {sorted(expected - remote)}")
    directory = Path(directory)
    if directory.is_symlink() or not directory.is_dir():
        raise ValueError("asset directory must be a real directory")
    local = {item.name for item in directory.iterdir()}
    if local != expected:
        raise ValueError("downloaded asset names do not match expected set")
    for name in sorted(expected):
        path = directory / name
        if name in manifest:
            if digest(path) != manifest[name]:
                raise ValueError(f"digest mismatch: {name}")
        else:
            regular_file(path)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    create_parser = commands.add_parser("create")
    create_parser.add_argument("tag")
    create_parser.add_argument("artifacts_json")
    check_parser = commands.add_parser("check")
    check_parser.add_argument("tag")
    check_parser.add_argument("manifest")
    check_parser.add_argument("directory")
    check_parser.add_argument("assets_json")
    check_parser.add_argument("mode", choices=("attest", "verify"))
    args = parser.parse_args()
    try:
        if args.command == "create":
            result = create(args.tag, args.artifacts_json)
            print(json.dumps(result, sort_keys=True, separators=(",", ":")))
        else:
            check(args.tag, args.manifest, args.directory, args.assets_json, args.mode)
    except (OSError, ValueError, UnicodeError) as error:
        print(f"release-assets: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
