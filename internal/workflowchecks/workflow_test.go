package workflowchecks

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func repositoryRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func runWorkflowStep(t *testing.T, workflow, step string, env []string) error {
	t.Helper()
	script, err := workflowStep(filepath.Join(repositoryRoot(t), ".github", "workflows", workflow), step)
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("bash", "-eo", "pipefail", "-c", script)
	command.Env = append(os.Environ(), env...)
	command.Stdout = new(bytes.Buffer)
	command.Stderr = new(bytes.Buffer)
	return command.Run()
}

func workflowStep(path, stepName string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(data), "\n")
	needle := `      - name: "` + stepName + `"`
	step := -1
	for index, line := range lines {
		if line == needle {
			step = index + 1
			break
		}
	}
	if step < 0 {
		return "", os.ErrNotExist
	}
	for step < len(lines) && lines[step] != "        run: |" {
		step++
	}
	if step == len(lines) {
		return "", os.ErrNotExist
	}
	var script strings.Builder
	for _, line := range lines[step+1:] {
		if line != "" && !strings.HasPrefix(line, "          ") {
			break
		}
		if line == "" {
			script.WriteByte('\n')
		} else {
			script.WriteString(strings.TrimPrefix(line, "          "))
			script.WriteByte('\n')
		}
	}
	return script.String(), nil
}

func TestReusableWorkflowsValidateReleaseInputs(t *testing.T) {
	commit := strings.Repeat("a", 40)
	valid := []string{
		"RELEASE_TAG=v1.2.3-rc1",
		"RELEASE_COMMIT=" + commit,
		"ASSET_MANIFEST={}",
		"GITHUB_REF=refs/tags/v1.2.3-rc1",
		"GITHUB_SHA=" + commit,
	}
	for _, workflow := range []string{"release-attest.yml", "release-verify.yml"} {
		if err := runWorkflowStep(t, workflow, "Validate release inputs", valid); err != nil {
			t.Errorf("%s rejected valid input: %v", workflow, err)
		}
		for _, invalid := range [][]string{
			{"RELEASE_TAG=../bad"},
			{"GITHUB_REF=refs/heads/main"},
			{"RELEASE_COMMIT=" + strings.Repeat("b", 40)},
			{"ASSET_MANIFEST="},
		} {
			env := append(append([]string(nil), valid...), invalid...)
			if err := runWorkflowStep(t, workflow, "Validate release inputs", env); err == nil {
				t.Errorf("%s accepted invalid input %v", workflow, invalid)
			}
		}
	}
}

func TestGPGCleanupIsScopedAndHandlesEarlyFailure(t *testing.T) {
	temp := t.TempDir()
	bin := filepath.Join(temp, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(temp, "killed")
	mock := filepath.Join(bin, "gpgconf")
	if err := os.WriteFile(mock, []byte("#!/bin/sh\nprintf '%s' \"$GNUPGHOME\" > \"$MARKER\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(temp, "release-signing-gnupg")
	unrelated := filepath.Join(temp, ".gnupg")
	if err := os.Mkdir(unrelated, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unrelated, "key"), []byte("unrelated"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"GNUPGHOME=" + home,
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"MARKER=" + marker,
	}
	if err := runWorkflowStep(t, "release.yml", "Remove signing key", env); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("cleanup ran gpgconf for a missing keyring")
	}
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "key"), []byte("temporary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runWorkflowStep(t, "release.yml", "Remove signing key", env); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("temporary keyring was not removed")
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != home {
		t.Fatalf("gpgconf was not scoped to temporary keyring: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(unrelated, "key")); err != nil {
		t.Fatal("unrelated keyring was modified")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(unrelated, home); err != nil {
		t.Fatal(err)
	}
	if err := runWorkflowStep(t, "release.yml", "Remove signing key", env); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("cleanup followed a symlinked keyring")
	}
}

func TestVerificationStopsAfterCommandFailure(t *testing.T) {
	temp := t.TempDir()
	mock := filepath.Join(temp, "gh")
	if err := os.WriteFile(mock, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$CALLS\"\nexit \"${MOCK_STATUS:-0}\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(temp, "calls")
	env := []string{
		"PATH=" + temp + string(os.PathListSeparator) + os.Getenv("PATH"),
		"CALLS=" + calls,
		"GH_REPO=owner/repo",
		"RELEASE_TAG=v1.2.3",
		"RELEASE_COMMIT=" + strings.Repeat("a", 40),
		`ASSET_MANIFEST={"a":"x","b":"y"}`,
	}
	if err := runWorkflowStep(t, "release-verify.yml", "Verify release artifacts attestation", env); err != nil {
		t.Fatalf("verification unexpectedly failed: %v", err)
	}
	data, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(data), "\n"); lines != 2 {
		t.Fatalf("got %d verification calls, want 2", lines)
	}
	if err := os.Remove(calls); err != nil {
		t.Fatal(err)
	}
	env = append(env, "MOCK_STATUS=1")
	if err := runWorkflowStep(t, "release-verify.yml", "Verify release artifacts attestation", env); err == nil {
		t.Fatal("verification ignored gh failure")
	}
	data, err = os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(data), "\n"); lines != 1 {
		t.Fatalf("made %d verification calls after failure, want 1", lines)
	}
}

func TestDependabotWorkflowPolicy(t *testing.T) {
	path := filepath.Join(repositoryRoot(t), ".github", "workflows", "auto-merge.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(data)
	for _, required := range []string{
		"pull_request_target:",
		"github.event.pull_request.user.login == 'dependabot[bot]'",
		"needs.fetch-metadata.outputs.package-ecosystem == 'github_actions'",
		"needs.fetch-metadata.outputs.update-type == 'version-update:semver-patch'",
		"needs.fetch-metadata.outputs.update-type == 'version-update:semver-minor'",
		"gh pr review --approve \"$PR_NUMBER\"",
		"gh pr merge --auto --delete-branch --squash \"$PR_NUMBER\"",
	} {
		if !strings.Contains(workflow, required) {
			t.Errorf("Dependabot workflow missing expected policy: %s", required)
		}
	}
	for _, forbidden := range []string{
		"\n  pull_request:\n",
		"version-update:semver-major",
		"actions/checkout",
		"github.event.pull_request.head.ref",
	} {
		if strings.Contains(workflow, forbidden) {
			t.Errorf("Dependabot workflow contains forbidden behavior: %s", forbidden)
		}
	}
}
