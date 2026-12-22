import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


WORKFLOWS = Path(__file__).resolve().parents[1] / "workflows"


def step_script(workflow, name):
    text = (WORKFLOWS / workflow).read_text()
    step = text.split(f'      - name: "{name}"\n', 1)[1]
    script = step.split("        run: |\n", 1)[1]
    lines = []
    for line in script.splitlines():
        if line and not line.startswith("          "):
            break
        lines.append(line[10:])
    return "\n".join(lines)


class ReleaseWorkflowScriptsTest(unittest.TestCase):
    def run_script(self, workflow, step, env):
        return subprocess.run(
            ["bash", "-eo", "pipefail", "-c", step_script(workflow, step)],
            env={**os.environ, **env},
            text=True,
            capture_output=True,
        )

    def test_release_input_validation(self):
        commit = "a" * 40
        env = {
            "RELEASE_TAG": "v1.2.3-rc1",
            "RELEASE_COMMIT": commit,
            "ASSET_MANIFEST": "{}",
            "GITHUB_REF": "refs/tags/v1.2.3-rc1",
            "GITHUB_SHA": commit,
        }
        for workflow in ("release-attest.yml", "release-verify.yml"):
            self.assertEqual(self.run_script(workflow, "Validate release inputs", env).returncode, 0)
            for change in (
                {"RELEASE_TAG": "../bad"},
                {"GITHUB_REF": "refs/heads/main"},
                {"RELEASE_COMMIT": "b" * 40},
                {"ASSET_MANIFEST": ""},
            ):
                with self.subTest(workflow=workflow, change=change):
                    self.assertNotEqual(
                        self.run_script(workflow, "Validate release inputs", {**env, **change}).returncode, 0
                    )

    def test_gpg_cleanup_is_scoped_and_handles_early_failure(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            bindir = root / "bin"
            bindir.mkdir()
            marker = root / "killed"
            mock = bindir / "gpgconf"
            mock.write_text('#!/bin/sh\nprintf "%s" "$GNUPGHOME" > "$MARKER"\n')
            mock.chmod(0o755)
            home = root / "release-signing-gnupg"
            unrelated = root / ".gnupg"
            unrelated.mkdir()
            (unrelated / "key").write_text("unrelated")
            env = {"GNUPGHOME": str(home), "PATH": f"{bindir}:{os.environ['PATH']}", "MARKER": str(marker)}

            self.assertEqual(self.run_script("release.yml", "Remove signing key", env).returncode, 0)
            self.assertFalse(marker.exists())
            home.mkdir()
            (home / "key").write_text("temporary")
            self.assertEqual(self.run_script("release.yml", "Remove signing key", env).returncode, 0)
            self.assertFalse(home.exists())
            self.assertEqual(marker.read_text(), str(home))
            self.assertTrue((unrelated / "key").exists())

            marker.unlink()
            home.symlink_to(unrelated, target_is_directory=True)
            self.assertEqual(self.run_script("release.yml", "Remove signing key", env).returncode, 0)
            self.assertFalse(marker.exists())
            self.assertTrue((unrelated / "key").exists())

    def test_verification_stops_on_command_failure(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            mock = root / "gh"
            mock.write_text('#!/bin/sh\nprintf "%s\\n" "$*" >> "$CALLS"\nexit "${MOCK_STATUS:-0}"\n')
            mock.chmod(0o755)
            calls = root / "calls"
            env = {
                "PATH": f"{root}:{os.environ['PATH']}",
                "CALLS": str(calls),
                "GH_REPO": "owner/repo",
                "RELEASE_TAG": "v1.2.3",
                "RELEASE_COMMIT": "a" * 40,
                "ASSET_MANIFEST": json.dumps({"a": "x", "b": "y"}),
            }
            result = self.run_script("release-verify.yml", "Verify release artifacts attestation", env)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(len(calls.read_text().splitlines()), 2)
            calls.unlink()
            result = self.run_script(
                "release-verify.yml", "Verify release artifacts attestation", {**env, "MOCK_STATUS": "1"}
            )
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(len(calls.read_text().splitlines()), 1)


if __name__ == "__main__":
    unittest.main()
