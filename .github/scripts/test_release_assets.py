import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import unittest


ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / ".github/scripts/release-assets.py"
TAG = "v1.2.3-rc.1"
VERSION = "1.2.3-rc.1"
NAMES = {
    f"mikrotik-fleet-autopilot_{VERSION}_{os_name}_{arch}"
    + (".exe" if os_name == "windows" else "")
    for os_name in ("darwin", "linux", "windows")
    for arch in ("amd64", "arm64")
} | {"checksums.txt", "checksums.txt.sig"}
BUNDLES = {
    f"release-{TAG}.provenance.intoto.jsonl",
    f"release-{TAG}.vsa.intoto.jsonl",
}


class ReleaseAssetsTest(unittest.TestCase):
    def setUp(self):
        self.root = ROOT / ".github/scripts" / f".fixture-{os.getpid()}"
        self.root.mkdir()
        self.downloads = self.root / "downloads"
        self.downloads.mkdir()
        self.artifacts = self.root / "artifacts.json"
        self.manifest = self.root / "manifest.json"
        self.api = self.root / "assets.json"
        self.entries = []
        self.digests = {}
        for i, name in enumerate(sorted(NAMES)):
            # GoReleaser's uploadable binary name differs from its build path.
            path = self.root / f"build-{i}" / "mikrotik-fleet-autopilot"
            path.parent.mkdir()
            contents = f"fixture {name}".encode()
            path.write_bytes(contents)
            (self.downloads / name).write_bytes(contents)
            self.digests[name] = hashlib.sha256(contents).hexdigest()
            kind, internal = (
                ("Checksum", 12) if name == "checksums.txt"
                else ("Signature", 13) if name == "checksums.txt.sig"
                else ("Binary", 2)
            )
            self.entries.append({"name": name, "path": str(path.relative_to(ROOT)),
                                 "type": kind, "internal_type": internal})
            if internal == 2:
                self.entries.append({"name": path.name, "path": str(path.relative_to(ROOT)),
                                     "type": "Binary", "internal_type": 4})
        metadata = self.root / "metadata.json"
        metadata.write_text("{}")
        self.entries.append({"name": "metadata.json", "path": str(metadata.relative_to(ROOT)),
                             "type": "Metadata", "internal_type": 36})
        self.write_json(self.artifacts, self.entries)
        self.write_json(self.manifest, self.digests)
        self.api_names(NAMES)

    def tearDown(self):
        shutil.rmtree(self.root)

    @staticmethod
    def write_json(path, value):
        path.write_text(json.dumps(value), encoding="utf-8")

    def api_names(self, names):
        entries = [{"name": name, "state": "uploaded"} for name in sorted(names)]
        self.write_json(self.api, [entries[:3], entries[3:]])

    def run_cli(self, *args, success=True):
        result = subprocess.run([sys.executable, str(SCRIPT), *map(str, args)],
                                cwd=ROOT, text=True, capture_output=True)
        if success:
            self.assertEqual(result.returncode, 0, result.stderr)
        else:
            self.assertNotEqual(result.returncode, 0, result.stdout)
            self.assertTrue(result.stderr)
        return result.stdout

    def create(self, success=True, tag=TAG):
        return self.run_cli("create", tag, self.artifacts, success=success)

    def check(self, mode="attest", success=True, tag=TAG):
        return self.run_cli("check", tag, self.manifest.read_text(), self.downloads,
                            self.api, mode, success=success)

    def test_create_and_check_expected(self):
        output = self.create()
        self.assertEqual(output, json.dumps(self.digests, sort_keys=True,
                                            separators=(",", ":")) + "\n")
        self.check()
        self.run_cli("check", TAG, self.manifest, self.downloads, self.api,
                     "attest", success=False)
        for bundle in BUNDLES:
            (self.downloads / bundle).write_text("bundle", encoding="utf-8")
        self.api_names(NAMES | BUNDLES)
        self.check("verify")
        self.check("attest", success=False)

    def test_create_rejects_missing_extra_duplicate_and_bad_type(self):
        original = self.entries[:]
        for entries in (
            original[1:], original + [original[0]],
            original + [{"name": "extra", "path": "extra", "type": "Binary",
                         "internal_type": 2}],
            [{**original[0], "type": "Signature"}] + original[1:],
            original + [{}],
            [],
        ):
            with self.subTest(entries=entries):
                self.write_json(self.artifacts, entries)
                self.create(success=False)

    def test_create_rejects_missing_and_symlinked_build(self):
        path = ROOT / self.entries[0]["path"]
        path.unlink()
        self.create(success=False)
        path.symlink_to(self.downloads / self.entries[0]["name"])
        self.create(success=False)

    def test_create_rejects_duplicate_file_paths_and_hardlinks(self):
        first, second = self.entries[:2]
        second_path = ROOT / second["path"]
        second_path.unlink()
        os.link(ROOT / first["path"], second_path)
        self.create(success=False)
        second["path"] = first["path"]
        self.write_json(self.artifacts, self.entries)
        self.create(success=False)

    def test_create_rejects_duplicate_or_symlinked_internal_metadata(self):
        raw = next(item for item in self.entries if item["internal_type"] == 4)
        metadata = self.entries[-1]
        for entry in (raw, metadata):
            with self.subTest(entry=entry):
                self.write_json(self.artifacts, self.entries + [entry])
                self.create(success=False)
        self.write_json(self.artifacts, self.entries)
        path = ROOT / metadata["path"]
        path.unlink()
        path.symlink_to(self.manifest)
        self.create(success=False)

    def test_create_rejects_unmatched_raw_binary(self):
        raw = next(item for item in self.entries if item["internal_type"] == 4)
        raw["path"] = str(self.manifest.relative_to(ROOT))
        self.write_json(self.artifacts, self.entries)
        self.create(success=False)

    def test_create_rejects_symlinked_artifact_parent(self):
        entry = self.entries[0]
        original = ROOT / entry["path"]
        link = self.root / "linked-directory"
        link.symlink_to(original.parent, target_is_directory=True)
        entry["path"] = str((link / original.name).relative_to(ROOT))
        self.write_json(self.artifacts, self.entries)
        self.create(success=False)

    def test_check_rejects_missing_extra_duplicate_and_unuploaded_api(self):
        records = [{"name": name, "state": "uploaded"} for name in sorted(NAMES)]
        for pages in (
            [records[:-1]], [records + [records[0]]],
            [records + [{"name": "extra", "state": "uploaded"}]],
            [[{**records[0], "state": "new"}] + records[1:]],
            records, [], [[]], [None],
        ):
            with self.subTest(pages=pages):
                self.write_json(self.api, pages)
                self.check(success=False)

    def test_check_rejects_changed_missing_extra_and_symlinked_files(self):
        path = self.downloads / sorted(NAMES)[0]
        original = path.read_bytes()
        path.write_bytes(b"changed")
        self.check(success=False)
        path.unlink()
        self.check(success=False)
        path.write_bytes(original)
        extra = self.downloads / "extra"
        extra.write_text("extra")
        self.check(success=False)
        extra.unlink()
        path.unlink()
        path.symlink_to(ROOT / self.entries[0]["path"])
        self.check(success=False)

    def test_verify_rejects_stale_or_missing_bundles(self):
        self.check("verify", success=False)
        for bundle in BUNDLES:
            (self.downloads / bundle).write_text("bundle")
        self.api_names(NAMES | BUNDLES)
        self.check("verify")
        stale = f"release-v1.2.2.provenance.intoto.jsonl"
        (self.downloads / stale).write_text("stale")
        self.api_names(NAMES | BUNDLES | {stale})
        self.check("verify", success=False)

    def test_verify_rejects_nonregular_bundle(self):
        for bundle in BUNDLES:
            (self.downloads / bundle).write_text("bundle")
        self.api_names(NAMES | BUNDLES)
        path = self.downloads / sorted(BUNDLES)[0]
        path.unlink()
        path.mkdir()
        self.check("verify", success=False)

    def test_manifest_and_json_validation(self):
        for manifest in ({}, {**self.digests, "extra": "0" * 64},
                         {**self.digests, sorted(NAMES)[0]: "A" * 64},
                         {**self.digests, sorted(NAMES)[0]: "short"}, []):
            with self.subTest(manifest=manifest):
                self.write_json(self.manifest, manifest)
                self.check(success=False)
        self.manifest.write_text('{"duplicate": 1, "duplicate": 2}')
        self.check(success=False)
        self.manifest.write_text("")
        self.check(success=False)
        self.artifacts.write_text("not json")
        self.create(success=False)
        self.artifacts.write_text('[{"name":"a","name":"b"}]')
        self.create(success=False)

    def test_invalid_tags_and_mode(self):
        for tag in ("", "v1.2", "../v1.2.3", "v1.2.3-01", "v01.2.3",
                    "v1.2.3\n", "v1.2.3-"):
            with self.subTest(tag=tag):
                self.create(success=False, tag=tag)
        self.check("other", success=False)


if __name__ == "__main__":
    unittest.main()
