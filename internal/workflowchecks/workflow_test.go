// Package workflowchecks tests workflow behavior without a production Go package.
// It extracts and executes selected workflow run blocks with fixtures and mocked
// external commands, and checks workflow policy. From the repository root, run
// `go test ./internal/workflowchecks` with Go, Bash, jq, and sha256sum installed.
// These tests do not replace an end-to-end GitHub Actions run.
package workflowchecks

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	return runWorkflowStepDir(t, workflow, step, "", env)
}

func runWorkflowStepDir(t *testing.T, workflow, step, dir string, env []string) error {
	t.Helper()
	script, err := workflowStep(filepath.Join(repositoryRoot(t), ".github", "workflows", workflow), step)
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("bash", "-eo", "pipefail", "-c", script)
	command.Env = append(os.Environ(), env...)
	command.Dir = dir
	command.Stdout = new(bytes.Buffer)
	command.Stderr = new(bytes.Buffer)
	return command.Run()
}

func TestDownloadSelectedDraftAssets(t *testing.T) {
	tests := []struct {
		name, releases, assets, failID string
		fail                           bool
	}{
		{"valid paginated assets", `[[{"id":42,"tag_name":"v1.2.3","draft":true}]]`,
			`[[{"id":101,"name":"checksums.txt"}],[{"id":102,"name":"release-v1.2.3.provenance.intoto.jsonl"}]]`, "", false},
		{"published release", `[[{"id":42,"tag_name":"v1.2.3","draft":false}]]`, `[]`, "", true},
		{"ambiguous release", `[[{"id":42,"tag_name":"v1.2.3","draft":true},{"id":43,"tag_name":"v1.2.3","draft":false}]]`, `[]`, "", true},
		{"unsafe filename", `[[{"id":42,"tag_name":"v1.2.3","draft":true}]]`, `[[{"id":101,"name":"../escape"}]]`, "", true},
		{"duplicate name", `[[{"id":42,"tag_name":"v1.2.3","draft":true}]]`, `[[{"id":101,"name":"file"},{"id":102,"name":"file"}]]`, "", true},
		{"duplicate id", `[[{"id":42,"tag_name":"v1.2.3","draft":true}]]`, `[[{"id":101,"name":"file"},{"id":101,"name":"other"}]]`, "", true},
		{"invalid id", `[[{"id":42,"tag_name":"v1.2.3","draft":true}]]`, `[[{"id":"101","name":"file"}]]`, "", true},
		{"empty assets", `[[{"id":42,"tag_name":"v1.2.3","draft":true}]]`, `[[]]`, "", true},
		{"download failure", `[[{"id":42,"tag_name":"v1.2.3","draft":true}]]`, `[[{"id":101,"name":"file"},{"id":102,"name":"other"}]]`, "101", true},
	}
	workflows := []struct{ file, step, output string }{
		{"release-attest.yml", "Download draft release artifacts", "dist"},
		{"release-verify.yml", "Download release artifacts", "release-assets"},
	}
	for _, workflow := range workflows {
		for _, tt := range tests {
			t.Run(workflow.file+"/"+tt.name, func(t *testing.T) {
				dir := t.TempDir()
				mock := `#!/bin/sh
printf '%s\n' "$*" >> "$CALLS"
case "$*" in
  'api --paginate --slurp repos/owner/repo/releases') printf '%s' "$RELEASES" ;;
  'api --paginate --slurp repos/owner/repo/releases/42/assets') printf '%s' "$ASSETS" ;;
  'api -H Accept: application/octet-stream repos/owner/repo/releases/assets/'*)
    id="${4##*/}"
    [ "$id" != "$FAIL_ID" ] || exit 1
    printf 'asset-%s' "$id" ;;
  *) exit 1 ;;
esac
`
				if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(mock), 0o700); err != nil {
					t.Fatal(err)
				}
				calls := filepath.Join(dir, "calls")
				env := []string{
					"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"),
					"GH_REPO=owner/repo", "RELEASE_TAG=v1.2.3", "RUNNER_TEMP=" + dir, "GITHUB_OUTPUT=" + filepath.Join(dir, "output"),
					"CALLS=" + calls, "RELEASES=" + tt.releases, "ASSETS=" + tt.assets, "FAIL_ID=" + tt.failID,
				}
				err := runWorkflowStepDir(t, workflow.file, workflow.step, dir, env)
				if (err != nil) != tt.fail {
					t.Fatalf("download returned %v, want failure %v", err, tt.fail)
				}
				data, err := os.ReadFile(calls)
				if err != nil {
					t.Fatal(err)
				}
				if !tt.fail {
					want := "api --paginate --slurp repos/owner/repo/releases\n" +
						"api --paginate --slurp repos/owner/repo/releases/42/assets\n" +
						"api -H Accept: application/octet-stream repos/owner/repo/releases/assets/101\n" +
						"api -H Accept: application/octet-stream repos/owner/repo/releases/assets/102\n"
					if string(data) != want {
						t.Fatalf("unexpected API calls: %s", data)
					}
					if workflow.file == "release-attest.yml" {
						output, err := os.ReadFile(filepath.Join(dir, "output"))
						if err != nil || string(output) != "release_id=42\n" {
							t.Fatalf("selected release output = %q, %v", output, err)
						}
					}
					for name, content := range map[string]string{
						"checksums.txt": "asset-101", "release-v1.2.3.provenance.intoto.jsonl": "asset-102",
					} {
						got, err := os.ReadFile(filepath.Join(dir, workflow.output, name))
						if err != nil || string(got) != content {
							t.Fatalf("downloaded %s = %q, %v", name, got, err)
						}
					}
				} else if tt.failID == "" && strings.Contains(string(data), "releases/assets/") {
					t.Fatalf("downloaded assets with invalid metadata: %s", data)
				} else if tt.failID != "" && strings.Contains(string(data), "releases/assets/102") {
					t.Fatalf("continued after download failure: %s", data)
				}
			})
		}
	}
}

func TestUploadBundlesToSelectedDraft(t *testing.T) {
	dir := t.TempDir()
	mock := `#!/bin/sh
printf '%s\n' "$*" >> "$CALLS"
case "$*" in *"$FAIL_NAME"*) [ -z "$FAIL_NAME" ] || exit 1 ;; esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(mock), 0o700); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(dir, "calls")
	env := []string{
		"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"CALLS=" + calls, "GH_REPO=owner/repo", "RELEASE_TAG=v1.2.3+build",
		"RELEASE_ID=42", "PROVENANCE_PATH=provenance.jsonl", "VSA_PATH=vsa.jsonl",
	}
	if err := runWorkflowStepDir(t, "release-attest.yml", "Upload provenance to release", dir, env); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	want := "api --method POST -H Content-Type: application/octet-stream " +
		"https://uploads.github.com/repos/owner/repo/releases/42/assets?name=release-v1.2.3%2Bbuild.provenance.intoto.jsonl --input provenance.jsonl\n" +
		"api --method POST -H Content-Type: application/octet-stream " +
		"https://uploads.github.com/repos/owner/repo/releases/42/assets?name=release-v1.2.3%2Bbuild.vsa.intoto.jsonl --input vsa.jsonl\n"
	if string(data) != want {
		t.Fatalf("unexpected upload calls: %s", data)
	}
	if err := os.Remove(calls); err != nil {
		t.Fatal(err)
	}
	if err := runWorkflowStepDir(t, "release-attest.yml", "Upload provenance to release", dir, append(env, "FAIL_NAME=provenance")); err == nil {
		t.Fatal("upload ignored failure")
	}
	data, err = os.ReadFile(calls)
	if err != nil || strings.Count(string(data), "\n") != 1 {
		t.Fatalf("continued after upload failure: %q, %v", data, err)
	}
	if err := os.Remove(calls); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "0", "42/../43"} {
		if err := runWorkflowStepDir(t, "release-attest.yml", "Upload provenance to release", dir, append(env, "RELEASE_ID="+id)); err == nil {
			t.Errorf("accepted invalid release ID %q", id)
		}
	}
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Fatal("called API with invalid release ID")
	}
	workflow, err := os.ReadFile(filepath.Join(repositoryRoot(t), ".github", "workflows", "release-attest.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(workflow), "id: draft") || !strings.Contains(string(workflow), "RELEASE_ID: ${{ steps.draft.outputs.release_id }}") {
		t.Fatal("upload is not wired to the selected draft output")
	}
}

func TestReleaseAssetSteps(t *testing.T) {
	const tag = "v1.2.3-rc1"
	type asset struct {
		Name  string `json:"name"`
		State string `json:"state"`
	}
	type artifact struct {
		Name         string `json:"name"`
		Path         string `json:"path"`
		Type         string `json:"type"`
		InternalType int    `json:"internal_type"`
	}

	tests := []struct {
		name        string
		change      func(t *testing.T, dir string, assets *[]asset, manifest *string)
		buildChange func([]artifact) []artifact
		mode        string
		fail        bool
		buildFail   bool
	}{
		{name: "attestation valid", mode: "attest"},
		{name: "verification valid", mode: "verify"},
		{name: "missing build asset", buildFail: true, buildChange: func(a []artifact) []artifact { return a[1:] }},
		{name: "duplicate build asset", buildFail: true, buildChange: func(a []artifact) []artifact { return append(a, a[0]) }},
		{name: "incorrect build type", buildFail: true, buildChange: func(a []artifact) []artifact {
			a[0].Type = "Binary"
			return a
		}},
		{name: "empty manifest", mode: "attest", fail: true, change: func(t *testing.T, _ string, _ *[]asset, manifest *string) { *manifest = "" }},
		{name: "malformed manifest", mode: "verify", fail: true, change: func(t *testing.T, _ string, _ *[]asset, manifest *string) { *manifest = "{}" }},
		{name: "duplicate manifest key", mode: "attest", fail: true, change: func(t *testing.T, _ string, _ *[]asset, manifest *string) {
			*manifest = `{"checksums.txt":"` + strings.Repeat("a", 64) + `",` + (*manifest)[1:]
		}},
		{name: "invalid digest", mode: "verify", fail: true, change: func(t *testing.T, _ string, _ *[]asset, manifest *string) {
			var values map[string]string
			if err := json.Unmarshal([]byte(*manifest), &values); err != nil {
				t.Fatal(err)
			}
			values["checksums.txt"] = "invalid"
			data, err := json.Marshal(values)
			if err != nil {
				t.Fatal(err)
			}
			*manifest = string(data)
		}},
		{name: "missing remote", mode: "attest", fail: true, change: func(t *testing.T, _ string, assets *[]asset, _ *string) { *assets = (*assets)[1:] }},
		{name: "duplicate remote", mode: "attest", fail: true, change: func(t *testing.T, _ string, assets *[]asset, _ *string) { *assets = append(*assets, (*assets)[0]) }},
		{name: "extra remote", mode: "attest", fail: true, change: func(t *testing.T, _ string, assets *[]asset, _ *string) {
			*assets = append(*assets, asset{"extra", "uploaded"})
		}},
		{name: "unuploaded remote", mode: "attest", fail: true, change: func(t *testing.T, _ string, assets *[]asset, _ *string) { (*assets)[0].State = "new" }},
		{name: "changed bytes", mode: "attest", fail: true, change: func(t *testing.T, dir string, _ *[]asset, _ *string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, "dist", "checksums.txt"), []byte("changed"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "missing file", mode: "attest", fail: true, change: func(t *testing.T, dir string, _ *[]asset, _ *string) {
			t.Helper()
			if err := os.Remove(filepath.Join(dir, "dist", "checksums.txt")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "symlinked file", mode: "attest", fail: true, change: func(t *testing.T, dir string, _ *[]asset, _ *string) {
			path := filepath.Join(dir, "dist", "checksums.txt")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("checksums.txt.sig", path); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "extra downloaded file", mode: "verify", fail: true, change: func(t *testing.T, dir string, _ *[]asset, _ *string) {
			if err := os.WriteFile(filepath.Join(dir, "release-assets", "extra"), []byte("extra"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "stale bundle", mode: "attest", fail: true, change: func(t *testing.T, dir string, assets *[]asset, _ *string) {
			t.Helper()
			name := "release-" + tag + ".provenance.intoto.jsonl"
			*assets = append(*assets, asset{name, "uploaded"})
			if err := os.WriteFile(filepath.Join(dir, "dist", name), []byte("stale"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "missing verification bundle", mode: "verify", fail: true, change: func(t *testing.T, dir string, _ *[]asset, _ *string) {
			t.Helper()
			if err := os.Remove(filepath.Join(dir, "release-assets", "release-"+tag+".vsa.intoto.jsonl")); err != nil {
				t.Fatal(err)
			}
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			dist := filepath.Join(dir, "dist")
			if err := os.Mkdir(dist, 0o700); err != nil {
				t.Fatal(err)
			}
			names := []string{"checksums.txt", "checksums.txt.sig"}
			for _, osName := range []string{"linux", "darwin", "windows"} {
				for _, arch := range []string{"amd64", "arm64"} {
					name := fmt.Sprintf("mikrotik-fleet-autopilot_1.2.3-rc1_%s_%s", osName, arch)
					if osName == "windows" {
						name += ".exe"
					}
					names = append(names, name)
				}
			}
			artifacts := make([]artifact, 0, len(names))
			assets := make([]asset, 0, len(names)+2)
			for _, name := range names {
				path := filepath.Join(dist, name)
				if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
					t.Fatal(err)
				}
				kind, internal := "Binary", 2
				switch name {
				case "checksums.txt":
					kind, internal = "Checksum", 12
				case "checksums.txt.sig":
					kind, internal = "Signature", 13
				}
				artifacts = append(artifacts, artifact{name, path, kind, internal})
				assets = append(assets, asset{name, "uploaded"})
			}
			if tt.buildChange != nil {
				artifacts = tt.buildChange(artifacts)
			}
			data, err := json.Marshal(artifacts)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dist, "artifacts.json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			output := filepath.Join(dir, "output")
			env := []string{"RELEASE_TAG=" + tag, "RUNNER_TEMP=" + dir, "GITHUB_OUTPUT=" + output}
			err = runWorkflowStepDir(t, "release.yml", "Record build asset manifest", dir, env)
			if (err != nil) != tt.buildFail {
				t.Fatalf("build manifest step returned %v, want failure %v", err, tt.buildFail)
			}
			if tt.buildFail {
				return
			}
			data, err = os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			manifest := strings.TrimSpace(strings.TrimPrefix(string(data), "manifest="))
			if !json.Valid([]byte(manifest)) {
				t.Fatalf("manifest is not JSON: %q", manifest)
			}
			if err := os.Remove(filepath.Join(dist, "artifacts.json")); err != nil {
				t.Fatal(err)
			}
			workflow := "release-attest.yml"
			if tt.mode == "verify" {
				workflow = "release-verify.yml"
				verifyDir := filepath.Join(dir, "release-assets")
				if err := os.Rename(dist, verifyDir); err != nil {
					t.Fatal(err)
				}
				for _, suffix := range []string{"provenance", "vsa"} {
					name := "release-" + tag + "." + suffix + ".intoto.jsonl"
					if err := os.WriteFile(filepath.Join(verifyDir, name), []byte(suffix), 0o600); err != nil {
						t.Fatal(err)
					}
					assets = append(assets, asset{name, "uploaded"})
				}
			}
			if tt.change != nil {
				tt.change(t, dir, &assets, &manifest)
			}
			data, err = json.Marshal([][]asset{assets})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "release-assets.json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			env = append(env, "ASSET_MANIFEST="+manifest)
			err = runWorkflowStepDir(t, workflow, "Check draft assets against build", dir, env)
			if (err != nil) != tt.fail {
				t.Fatalf("check returned %v, want failure %v", err, tt.fail)
			}
		})
	}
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

func TestSourceProvenanceReleaseGate(t *testing.T) {
	for workflow, required := range map[string][]string{
		"compute_slsa_source.yml": {
			"  workflow_call:",
			`    tags: ['**', '!v*']`,
			"uses: slsa-framework/actions/.github/workflows/compute_slsa_source.yml@",
		},
		"release.yml": {
			"    uses: ./.github/workflows/compute_slsa_source.yml",
			"  build:\n    needs: source",
		},
	} {
		data, err := os.ReadFile(filepath.Join(repositoryRoot(t), ".github", "workflows", workflow))
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range required {
			if !strings.Contains(string(data), text) {
				t.Errorf("%s missing %q", workflow, text)
			}
		}
	}
}
