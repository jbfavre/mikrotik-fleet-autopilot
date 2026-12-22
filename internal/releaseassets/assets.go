package releaseassets

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	tagPattern    = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`)
	digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type Artifact struct {
	Name         string `json:"name"`
	Path         string `json:"path"`
	Type         string `json:"type"`
	InternalType int    `json:"internal_type"`
}

type releaseAsset struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

func ExpectedNames(tag string) ([]string, error) {
	match := tagPattern.FindStringSubmatch(tag)
	if match == nil {
		return nil, errors.New("invalid semantic version tag")
	}
	for _, identifier := range strings.Split(match[4], ".") {
		if len(identifier) > 1 && identifier[0] == '0' && allDigits(identifier) {
			return nil, errors.New("numeric prerelease identifiers cannot have leading zeroes")
		}
	}

	version := strings.TrimPrefix(tag, "v")
	names := make([]string, 0, 10)
	for _, operatingSystem := range []string{"linux", "darwin", "windows"} {
		for _, architecture := range []string{"amd64", "arm64"} {
			name := fmt.Sprintf("mikrotik-fleet-autopilot_%s_%s_%s", version, operatingSystem, architecture)
			if operatingSystem == "windows" {
				name += ".exe"
			}
			names = append(names, name)
		}
	}
	names = append(names, "checksums.txt", "checksums.txt.sig")
	sort.Strings(names)
	return names, nil
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func Create(tag, artifactsPath string) (string, error) {
	expected, err := ExpectedNames(tag)
	if err != nil {
		return "", err
	}
	data, err := readRegularFile(artifactsPath)
	if err != nil {
		return "", fmt.Errorf("read GoReleaser artifacts: %w", err)
	}
	if err := rejectDuplicateJSONKeys(data); err != nil {
		return "", fmt.Errorf("malformed GoReleaser artifacts: %w", err)
	}
	var artifacts []Artifact
	if err := json.Unmarshal(data, &artifacts); err != nil || len(artifacts) == 0 {
		return "", errors.New("GoReleaser artifacts must be a nonempty array")
	}

	found := make(map[string]string, len(expected))
	assetFiles := make([]os.FileInfo, 0, len(expected))
	rawFiles := make([]os.FileInfo, 0, 6)
	binaryFiles := make([]os.FileInfo, 0, 6)
	metadataSeen := false
	for _, artifact := range artifacts {
		if artifact.Name == "" || artifact.Path == "" || artifact.Type == "" {
			return "", errors.New("artifact name, path and type must be nonempty")
		}
		fileInfo, err := regularFileInfo(artifact.Path)
		if err != nil {
			return "", fmt.Errorf("artifact %q: %w", artifact.Name, err)
		}

		switch {
		case artifact.InternalType == 4 && artifact.Type == "Binary":
			if containsSameFile(rawFiles, fileInfo) {
				return "", fmt.Errorf("duplicate raw binary: %s", artifact.Path)
			}
			rawFiles = append(rawFiles, fileInfo)
			continue
		case artifact.InternalType == 36 && artifact.Type == "Metadata":
			if artifact.Name != "metadata.json" || metadataSeen {
				return "", fmt.Errorf("unexpected or duplicate metadata: %s", artifact.Name)
			}
			metadataSeen = true
			continue
		case artifact.InternalType == 2 && artifact.Type == "Binary":
		case artifact.InternalType == 12 && artifact.Type == "Checksum":
		case artifact.InternalType == 13 && artifact.Type == "Signature":
		default:
			return "", fmt.Errorf("unexpected artifact type: %s (%d)", artifact.Type, artifact.InternalType)
		}

		if !contains(expected, artifact.Name) {
			return "", fmt.Errorf("unexpected release asset: %s", artifact.Name)
		}
		if _, exists := found[artifact.Name]; exists {
			return "", fmt.Errorf("duplicate release asset: %s", artifact.Name)
		}
		expectedType := "Binary"
		switch artifact.Name {
		case "checksums.txt":
			expectedType = "Checksum"
		case "checksums.txt.sig":
			expectedType = "Signature"
		}
		if artifact.Type != expectedType {
			return "", fmt.Errorf("wrong artifact type for %s", artifact.Name)
		}
		if containsSameFile(assetFiles, fileInfo) {
			return "", fmt.Errorf("duplicate asset file: %s", artifact.Path)
		}
		assetFiles = append(assetFiles, fileInfo)
		if artifact.InternalType == 2 {
			binaryFiles = append(binaryFiles, fileInfo)
		}
		digest, err := fileDigest(artifact.Path)
		if err != nil {
			return "", err
		}
		found[artifact.Name] = digest
	}

	if len(found) != len(expected) {
		return "", fmt.Errorf("expected %d release assets, found %d", len(expected), len(found))
	}
	if len(rawFiles) > 0 && !sameFileSet(rawFiles, binaryFiles) {
		return "", errors.New("raw binary entries do not match uploadable binaries")
	}

	var manifest strings.Builder
	for _, name := range expected {
		fmt.Fprintf(&manifest, "%s  %s\n", found[name], name)
	}
	return manifest.String(), nil
}

func Check(tag, directory string, assetListing io.Reader, manifest io.Reader, mode string) error {
	expected, err := ExpectedNames(tag)
	if err != nil {
		return err
	}
	buildNames := append([]string(nil), expected...)
	if mode != "attest" && mode != "verify" {
		return errors.New("invalid check mode")
	}
	expectedSet := make(map[string]bool, len(expected)+2)
	for _, name := range expected {
		expectedSet[name] = true
	}
	if mode == "verify" {
		expected = append(expected,
			fmt.Sprintf("release-%s.provenance.intoto.jsonl", tag),
			fmt.Sprintf("release-%s.vsa.intoto.jsonl", tag),
		)
	}
	sort.Strings(expected)
	for _, name := range expected {
		expectedSet[name] = true
	}

	digests, err := readManifest(manifest, buildNames)
	if err != nil {
		return err
	}
	remoteNames, err := readRemoteAssets(assetListing, expectedSet)
	if err != nil {
		return err
	}
	if !equalStrings(expected, remoteNames) {
		return errors.New("release asset listing does not match expected set")
	}

	directoryInfo, err := os.Lstat(directory)
	if err != nil {
		return fmt.Errorf("read downloaded assets: %w", err)
	}
	if directoryInfo.Mode()&os.ModeSymlink != 0 || !directoryInfo.IsDir() {
		return errors.New("asset directory must be a real directory")
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("read downloaded assets: %w", err)
	}
	if len(entries) != len(expected) {
		return errors.New("downloaded asset set does not match expected set")
	}
	localNames := make([]string, 0, len(entries))
	for _, entry := range entries {
		localNames = append(localNames, entry.Name())
	}
	sort.Strings(localNames)
	if !equalStrings(expected, localNames) {
		return errors.New("downloaded asset names do not match expected set")
	}
	for _, name := range expected {
		path := filepath.Join(directory, name)
		_, err := regularFileInfo(path)
		if err != nil {
			return fmt.Errorf("downloaded asset %q: %w", name, err)
		}
		if expectedDigest, isBuildAsset := digests[name]; isBuildAsset {
			actualDigest, err := fileDigest(path)
			if err != nil {
				return err
			}
			if actualDigest != expectedDigest {
				return fmt.Errorf("digest mismatch: %s", name)
			}
		}
	}
	return nil
}

func readManifest(reader io.Reader, expected []string) (map[string]string, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 1024), 4096)
	expectedSet := make(map[string]bool, len(expected))
	for _, name := range expected {
		expectedSet[name] = true
	}
	digests := make(map[string]string, len(expected))
	for scanner.Scan() {
		line := scanner.Text()
		if len(line) < 68 || line[64:66] != "  " || !digestPattern.MatchString(line[:64]) {
			return nil, errors.New("malformed manifest line")
		}
		name := line[66:]
		if !expectedSet[name] {
			return nil, fmt.Errorf("unexpected manifest asset: %s", name)
		}
		if _, exists := digests[name]; exists {
			return nil, fmt.Errorf("duplicate manifest asset: %s", name)
		}
		digests[name] = line[:64]
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(digests) != len(expected) {
		return nil, fmt.Errorf("manifest must contain exactly %d build assets", len(expected))
	}
	return digests, nil
}

func readRemoteAssets(reader io.Reader, expected map[string]bool) ([]string, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if err := rejectDuplicateJSONKeys(data); err != nil {
		return nil, fmt.Errorf("malformed release asset listing: %w", err)
	}
	var pages [][]releaseAsset
	if err := json.Unmarshal(data, &pages); err != nil || len(pages) == 0 {
		return nil, errors.New("release asset listing must be a nonempty array of pages")
	}
	names := make([]string, 0)
	seen := make(map[string]bool)
	for _, page := range pages {
		if len(page) == 0 {
			return nil, errors.New("release asset listing contains an empty page")
		}
		for _, asset := range page {
			if asset.Name == "" || asset.State != "uploaded" || !expected[asset.Name] || seen[asset.Name] {
				return nil, fmt.Errorf("unexpected, duplicate or unuploaded release asset: %s", asset.Name)
			}
			seen[asset.Name] = true
			names = append(names, asset.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func regularFileInfo(path string) (os.FileInfo, error) {
	if path == "" {
		return nil, errors.New("empty path")
	}
	for _, component := range strings.Split(path, string(os.PathSeparator)) {
		if component == ".." {
			return nil, errors.New("parent traversal is not allowed in artifact paths")
		}
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	volume := filepath.VolumeName(absolute)
	current := volume + string(os.PathSeparator)
	for _, component := range strings.Split(strings.TrimPrefix(absolute, current), string(os.PathSeparator)) {
		if component == "" {
			continue
		}
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("symlink not allowed: %s", current)
		}
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %s", path)
	}
	return info, nil
}

func readRegularFile(path string) ([]byte, error) {
	if _, err := regularFileInfo(path); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func fileDigest(path string) (string, error) {
	if _, err := regularFileInfo(path); err != nil {
		return "", err
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func containsSameFile(values []os.FileInfo, wanted os.FileInfo) bool {
	for _, value := range values {
		if os.SameFile(value, wanted) {
			return true
		}
	}
	return false
}

func sameFileSet(left, right []os.FileInfo) bool {
	if len(left) != len(right) {
		return false
	}
	for _, file := range left {
		if !containsSameFile(right, file) {
			return false
		}
	}
	return true
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func rejectDuplicateJSONKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := consumeJSONValue(decoder); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return errors.New("trailing JSON data")
		}
		return err
	}
	return nil
}

func consumeJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, isDelim := token.(json.Delim)
	if !isDelim {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]bool)
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return errors.New("invalid JSON object key")
			}
			if seen[key] {
				return fmt.Errorf("duplicate JSON key: %s", key)
			}
			seen[key] = true
			if err := consumeJSONValue(decoder); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	case '[':
		for decoder.More() {
			if err := consumeJSONValue(decoder); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	default:
		return errors.New("invalid JSON delimiter")
	}
}
