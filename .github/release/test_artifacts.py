import hashlib
import json
import tempfile
import unittest
from pathlib import Path

import artifacts


class ReleaseArtifactsTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.assets = self.root / "assets"
        self.assets.mkdir()
        self.version = "1.2.3-rc.1"
        self.lines = []
        for name in sorted(artifacts.names(self.version)):
            data = name.encode()
            (self.assets / name).write_bytes(data)
            self.lines.append(f"{hashlib.sha256(data).hexdigest()}  {name}")
        self.manifest = self.assets / "checksums.txt"
        self.write_lines(self.lines)

    def write_lines(self, lines):
        self.manifest.write_text("\n".join(lines) + "\n")

    def test_valid(self):
        artifacts.verify(self.assets, self.version)

    def test_rejects_bad_manifests(self):
        for lines in (self.lines[:-1], self.lines + [self.lines[0]],
                      self.lines + ["0" * 64 + "  ../unsafe"],
                      ["x" + self.lines[0][1:]] + self.lines[1:]):
            with self.subTest(lines=lines), self.assertRaises(ValueError):
                self.write_lines(lines)
                artifacts.verify(self.assets, self.version)

    def test_rejects_missing_extra_and_changed_files(self):
        binary = self.assets / sorted(artifacts.names(self.version))[0]
        binary.write_bytes(b"changed")
        with self.assertRaises(ValueError):
            artifacts.verify(self.assets, self.version)
        binary.unlink()
        with self.assertRaises(ValueError):
            artifacts.verify(self.assets, self.version)
        binary.write_bytes(binary.name.encode())
        (self.assets / "extra").write_text("extra")
        with self.assertRaises(ValueError):
            artifacts.verify(self.assets, self.version)

    def test_mapping_and_unsafe_paths(self):
        dist = self.root / "dist"
        dist.mkdir()
        mapping = []
        for name in sorted(artifacts.names(self.version)):
            path = dist / name
            path.write_bytes(name.encode())
            mapping.append({"name": name, "path": str(path), "type": "Binary", "internal_type": 2})
        (dist / "checksums.txt").write_text(self.manifest.read_text())
        (dist / "CHANGELOG.md").write_text("notes")
        (dist / "artifacts.json").write_text(json.dumps(mapping))
        artifacts.prepare(dist, self.root / "output", self.version)
        mapping[0]["path"] = str(self.assets / mapping[0]["name"])
        (dist / "artifacts.json").write_text(json.dumps(mapping))
        with self.assertRaises(ValueError):
            artifacts.prepare(dist, self.root / "unsafe", self.version)

    def test_rejects_symlink_and_invalid_version(self):
        binary = self.assets / sorted(artifacts.names(self.version))[0]
        binary.unlink()
        binary.symlink_to(self.manifest)
        with self.assertRaises(ValueError):
            artifacts.verify(self.assets, self.version)
        with self.assertRaises(ValueError):
            artifacts.names("../1.2.3")


if __name__ == "__main__":
    unittest.main()
