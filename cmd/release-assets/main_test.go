package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jb.favre/mikrotik-fleet-autopilot/internal/releaseassets"
)

func TestRunCreateWritesBuildManifest(t *testing.T) {
	temp := t.TempDir()
	names, err := releaseassets.ExpectedNames("v1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	artifacts := make([]releaseassets.Artifact, 0, len(names))
	for _, name := range names {
		path := filepath.Join(temp, name)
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
		artifacts = append(artifacts, releaseassets.Artifact{
			Name: name, Path: path, Type: kind, InternalType: internal,
		})
		if internal == 2 {
			artifacts = append(artifacts, releaseassets.Artifact{
				Name: "raw-" + name, Path: path, Type: "Binary", InternalType: 4,
			})
		}
	}
	data, err := json.Marshal(artifacts)
	if err != nil {
		t.Fatal(err)
	}
	artifactPath := filepath.Join(temp, "artifacts.json")
	if err := os.WriteFile(artifactPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := run([]string{"create", "v1.2.3", artifactPath}, strings.NewReader(""), &output); err != nil {
		t.Fatal(err)
	}
	if strings.Count(output.String(), "\n") != 8 {
		t.Fatalf("unexpected manifest output: %q", output.String())
	}
}

func TestRunCheckReadsManifestFromStdin(t *testing.T) {
	temp := t.TempDir()
	names, err := releaseassets.ExpectedNames("v1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	downloads := filepath.Join(temp, "downloads")
	if err := os.Mkdir(downloads, 0o700); err != nil {
		t.Fatal(err)
	}
	assets := make([]map[string]string, 0, len(names))
	var manifest strings.Builder
	for _, name := range names {
		data := []byte(name)
		path := filepath.Join(downloads, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(data)
		manifest.WriteString(hex.EncodeToString(digest[:]) + "  " + name + "\n")
		assets = append(assets, map[string]string{"name": name, "state": "uploaded"})
	}
	assetJSON, err := json.Marshal([][]map[string]string{assets})
	if err != nil {
		t.Fatal(err)
	}
	assetPath := filepath.Join(temp, "assets.json")
	if err := os.WriteFile(assetPath, assetJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := run(
		[]string{"check", "v1.2.3", downloads, assetPath, "attest"},
		strings.NewReader(manifest.String()),
		&output,
	); err != nil {
		t.Fatal(err)
	}
}

func TestRunRejectsInvalidArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"unknown"}, {"create"}, {"check", "v1.2.3"}} {
		if err := run(args, strings.NewReader(""), &bytes.Buffer{}); err == nil {
			t.Errorf("accepted invalid arguments: %v", args)
		}
	}
}
