package releaseassets

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const fixtureTag = "v1.2.3-rc.1"

type fixture struct {
	root      string
	downloads string
	artifacts string
	manifest  string
	assets    string
	digests   map[string]string
	names     []string
	bundles   []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	buildDir := filepath.Join(root, "build")
	downloads := filepath.Join(root, "downloads")
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	names, err := ExpectedNames(fixtureTag)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &fixture{
		root:      root,
		downloads: downloads,
		artifacts: filepath.Join(root, "artifacts.json"),
		manifest:  filepath.Join(root, "manifest.txt"),
		assets:    filepath.Join(root, "assets.json"),
		digests:   make(map[string]string),
		names:     names,
		bundles: []string{
			"release-" + fixtureTag + ".provenance.intoto.jsonl",
			"release-" + fixtureTag + ".vsa.intoto.jsonl",
		},
	}
	var artifacts []Artifact
	remote := make([]releaseAsset, 0, len(names)+2)
	for index, name := range names {
		path := filepath.Join(buildDir, fmt.Sprintf("asset-%d", index))
		contents := []byte("fixture bytes for " + name)
		if err := os.WriteFile(path, contents, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(downloads, name), contents, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(contents)
		fixture.digests[name] = hex.EncodeToString(sum[:])
		kind, internal := "Binary", 2
		switch name {
		case "checksums.txt":
			kind, internal = "Checksum", 12
		case "checksums.txt.sig":
			kind, internal = "Signature", 13
		}
		artifacts = append(artifacts, Artifact{Name: name, Path: path, Type: kind, InternalType: internal})
		if internal == 2 {
			artifacts = append(artifacts, Artifact{Name: "mikrotik-fleet-autopilot", Path: path, Type: "Binary", InternalType: 4})
		}
		remote = append(remote, releaseAsset{Name: name, State: "uploaded"})
	}
	metadataPath := filepath.Join(buildDir, "metadata.json")
	if err := os.WriteFile(metadataPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	artifacts = append(artifacts, Artifact{Name: "metadata.json", Path: metadataPath, Type: "Metadata", InternalType: 36})
	writeJSON(t, fixture.artifacts, artifacts)
	writeJSON(t, fixture.assets, [][]releaseAsset{remote})
	manifest, err := Create(fixtureTag, fixture.artifacts)
	if err != nil {
		t.Fatal(err)
	}
	fixture.manifest = manifest
	return fixture
}

func writeJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) check(t *testing.T, mode, manifest string, wantErr bool) {
	t.Helper()
	assets, err := os.Open(f.assets)
	if err != nil {
		t.Fatal(err)
	}
	defer assets.Close()
	err = Check(fixtureTag, f.downloads, assets, strings.NewReader(manifest), mode)
	if wantErr && err == nil {
		t.Fatal("expected check to fail")
	}
	if !wantErr && err != nil {
		t.Fatalf("check failed: %v", err)
	}
}

func (f *fixture) remoteNames(t *testing.T, names []string) {
	t.Helper()
	remote := make([]releaseAsset, 0, len(names))
	for _, name := range names {
		remote = append(remote, releaseAsset{Name: name, State: "uploaded"})
	}
	writeJSON(t, f.assets, [][]releaseAsset{remote})
}

func TestExpectedNames(t *testing.T) {
	names, err := ExpectedNames(fixtureTag)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 8 || !sort.StringsAreSorted(names) {
		t.Fatalf("unexpected expected asset set: %#v", names)
	}
	if _, err := ExpectedNames("v1.2.3-01"); err == nil {
		t.Fatal("numeric prerelease leading zero accepted")
	}
	if _, err := ExpectedNames("../v1.2.3"); err == nil {
		t.Fatal("invalid tag accepted")
	}
}

func TestCreateManifestDeterministicAndExact(t *testing.T) {
	fixture := newFixture(t)
	first, err := Create(fixtureTag, fixture.artifacts)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Create(fixtureTag, fixture.artifacts)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("manifest is not deterministic")
	}
	if got := strings.Count(first, "\n"); got != 8 {
		t.Fatalf("manifest has %d lines, want 8", got)
	}
	fixture.check(t, "attest", first, false)
}

func TestCreateRejectsMissingExtraDuplicateAndWrongType(t *testing.T) {
	fixture := newFixture(t)
	data, err := os.ReadFile(fixture.artifacts)
	if err != nil {
		t.Fatal(err)
	}
	var original []Artifact
	if err := json.Unmarshal(data, &original); err != nil {
		t.Fatal(err)
	}
	testCases := map[string][]Artifact{
		"missing": original[1:],
		"duplicate": append(append([]Artifact(nil), original...),
			original[0]),
		"extra": append(append([]Artifact(nil), original...),
			Artifact{Name: "extra", Path: original[0].Path, Type: "Binary", InternalType: 2}),
		"wrong type": append([]Artifact{{Name: original[0].Name, Path: original[0].Path, Type: "Signature", InternalType: 13}}, original[1:]...),
	}
	for name, artifacts := range testCases {
		t.Run(name, func(t *testing.T) {
			writeJSON(t, fixture.artifacts, artifacts)
			if _, err := Create(fixtureTag, fixture.artifacts); err == nil {
				t.Fatal("invalid artifact set accepted")
			}
		})
	}
}

func TestCreateRejectsSymlinkAndMalformedJSON(t *testing.T) {
	fixture := newFixture(t)
	data, err := os.ReadFile(fixture.artifacts)
	if err != nil {
		t.Fatal(err)
	}
	var artifacts []Artifact
	if err := json.Unmarshal(data, &artifacts); err != nil {
		t.Fatal(err)
	}
	target := artifacts[0].Path
	link := filepath.Join(fixture.root, "linked")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	artifacts[0].Path = link
	writeJSON(t, fixture.artifacts, artifacts)
	if _, err := Create(fixtureTag, fixture.artifacts); err == nil {
		t.Fatal("symlinked artifact accepted")
	}
	if err := os.WriteFile(fixture.artifacts, []byte(`[{"name":"a","name":"b"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(fixtureTag, fixture.artifacts); err == nil {
		t.Fatal("duplicate JSON key accepted")
	}
}

func TestCheckRejectsChangedMissingExtraAndSymlinkAssets(t *testing.T) {
	fixture := newFixture(t)
	manifest, err := Create(fixtureTag, fixture.artifacts)
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(fixture.downloads, fixture.names[0])
	original, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture.check(t, "attest", manifest, true)
	if err := os.WriteFile(first, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	fixture.check(t, "attest", manifest, true)
	if err := os.WriteFile(first, original, 0o600); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(fixture.downloads, "unexpected")
	if err := os.WriteFile(extra, []byte("extra"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture.check(t, "attest", manifest, true)
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(fixture.root, "missing"), first); err != nil {
		t.Fatal(err)
	}
	fixture.check(t, "attest", manifest, true)
}

func TestCheckRequiresExactRemoteAssetsAndUploadedState(t *testing.T) {
	fixture := newFixture(t)
	manifest, err := Create(fixtureTag, fixture.artifacts)
	if err != nil {
		t.Fatal(err)
	}
	names := append([]string(nil), fixture.names...)
	fixture.remoteNames(t, names[:len(names)-1])
	fixture.check(t, "attest", manifest, true)
	names = append(names, names[0])
	fixture.remoteNames(t, names)
	fixture.check(t, "attest", manifest, true)
	names = append([]string(nil), fixture.names...)
	remote := make([]releaseAsset, 0, len(names))
	for i, name := range names {
		state := "uploaded"
		if i == 0 {
			state = "new"
		}
		remote = append(remote, releaseAsset{Name: name, State: state})
	}
	writeJSON(t, fixture.assets, [][]releaseAsset{remote})
	fixture.check(t, "attest", manifest, true)
}

func TestVerifyIncludesExactlyTwoBundlesButDoesNotHashThem(t *testing.T) {
	fixture := newFixture(t)
	manifest, err := Create(fixtureTag, fixture.artifacts)
	if err != nil {
		t.Fatal(err)
	}
	fixture.check(t, "verify", manifest, true)
	names := append([]string(nil), fixture.names...)
	for _, bundle := range fixture.bundles {
		names = append(names, bundle)
		if err := os.WriteFile(filepath.Join(fixture.downloads, bundle), []byte("bundle bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fixture.remoteNames(t, names)
	fixture.check(t, "verify", manifest, false)
	fixture.check(t, "attest", manifest, true)
	stale := "release-v1.2.2.provenance.intoto.jsonl"
	if err := os.WriteFile(filepath.Join(fixture.downloads, stale), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture.remoteNames(t, append(names, stale))
	fixture.check(t, "verify", manifest, true)
}

func TestCheckRejectsEmptyMalformedAndDuplicateManifest(t *testing.T) {
	fixture := newFixture(t)
	valid, err := Create(fixtureTag, fixture.artifacts)
	if err != nil {
		t.Fatal(err)
	}
	fixture.check(t, "attest", "", true)
	fixture.check(t, "attest", "{}\n", true)
	fixture.check(t, "attest", valid+valid, true)
	lines := strings.Split(strings.TrimSpace(valid), "\n")
	fixture.check(t, "attest", strings.Join(lines[:len(lines)-1], "\n")+"\n", true)
}

func TestRejectDuplicateJSONKeysAtAnyDepth(t *testing.T) {
	for _, value := range []string{
		`{"a":1,"a":2}`,
		`{"a":{"b":1,"b":2}}`,
		`[{"name":"x","name":"y"}]`,
	} {
		if err := rejectDuplicateJSONKeys([]byte(value)); err == nil {
			t.Errorf("duplicate JSON keys accepted: %s", value)
		}
	}
	if err := rejectDuplicateJSONKeys([]byte(`{"a":[1,{"b":2}]}`)); err != nil {
		t.Fatal(err)
	}
}

func TestCreateRejectsDuplicateAssetFile(t *testing.T) {
	fixture := newFixture(t)
	data, err := os.ReadFile(fixture.artifacts)
	if err != nil {
		t.Fatal(err)
	}
	var artifacts []Artifact
	if err := json.Unmarshal(data, &artifacts); err != nil {
		t.Fatal(err)
	}
	artifacts[1].Path = artifacts[0].Path
	writeJSON(t, fixture.artifacts, artifacts)
	if _, err := Create(fixtureTag, fixture.artifacts); err == nil {
		t.Fatal("duplicate asset file accepted")
	}
}

func TestRemoteListingMustBeArrayOfPages(t *testing.T) {
	for _, input := range []string{"", "{}", "[]", `[null]`, `[{}]`} {
		_, err := readRemoteAssets(strings.NewReader(input), map[string]bool{})
		if err == nil {
			t.Errorf("malformed remote listing accepted: %q", input)
		}
	}
}

func TestCheckRejectsSymlinkDirectory(t *testing.T) {
	fixture := newFixture(t)
	manifest, err := Create(fixtureTag, fixture.artifacts)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(fixture.root, "downloads-link")
	if err := os.Symlink(fixture.downloads, link); err != nil {
		t.Fatal(err)
	}
	assets, err := os.Open(fixture.assets)
	if err != nil {
		t.Fatal(err)
	}
	defer assets.Close()
	if err := Check(fixtureTag, link, assets, strings.NewReader(manifest), "attest"); err == nil {
		t.Fatal("symlinked download directory accepted")
	}
}

func TestManifestCannotAddUnexpectedName(t *testing.T) {
	fixture := newFixture(t)
	manifest, err := Create(fixtureTag, fixture.artifacts)
	if err != nil {
		t.Fatal(err)
	}
	manifest = strings.Replace(manifest, fixture.names[0], "extra", 1)
	fixture.check(t, "attest", manifest, true)
}
