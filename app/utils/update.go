package utils

import (
	"encoding/json"
	"fmt"
	"github.com/wieku/danser-go/build"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxUpdateResponseBytes = 1 << 20

// GetLatestVersionFromGitHub makes a request to GitHub and returns url and tag of the latest version found
func GetLatestVersionFromGitHub() (url string, tag string, err error) {
	request, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/ZnCookie/danser-go/releases/latest", nil)
	if err != nil {
		return "", "", err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "danser-go")

	client := &http.Client{Timeout: 10 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return "", "", err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("HTTP %d", response.StatusCode)
	}

	var data struct {
		URL string `json:"html_url"`
		Tag string `json:"tag_name"`
	}

	err = json.NewDecoder(io.LimitReader(response.Body, maxUpdateResponseBytes)).Decode(&data)
	if err != nil {
		return "", "", err
	}

	if !strings.HasPrefix(data.URL, "https://") {
		return "", "", fmt.Errorf("unexpected release URL %q", data.URL)
	}

	return data.URL, data.Tag, nil
}

// The version bounds are build.MaxVersionPart and build.MaxSnapshot, enforced
// by parseVersion; scripts/releasebounds checks the release scripts against them.
const releaseSnapKey = 1 << 15

type parsedVersion struct {
	parts      [4]uint16 // major, minor, patch, revision (each 0..build.MaxVersionPart)
	isSnapshot bool
	snapshot   uint16 // 0..build.MaxSnapshot when isSnapshot == true
}

func (v parsedVersion) snapSortKey() uint64 {
	if v.isSnapshot {
		return uint64(v.snapshot) + 1
	}
	return releaseSnapKey
}

func (v parsedVersion) compare(other parsedVersion) int {
	for i := range v.parts {
		if v.parts[i] < other.parts[i] {
			return -1
		}
		if v.parts[i] > other.parts[i] {
			return 1
		}
	}

	vs, os := v.snapSortKey(), other.snapSortKey()
	if vs < os {
		return -1
	}
	if vs > os {
		return 1
	}

	return 0
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseVersion parses a 1-to-4-part version string (e.g. 0.12.0, 0.12.0.1, 0.12.0-s12)
// into a comparable parsedVersion without panicking.
func parseVersion(version string) (parsedVersion, error) {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if v == "" {
		return parsedVersion{}, fmt.Errorf("empty version string")
	}

	currentSplit := strings.SplitN(v, "-", 2)
	splitDots := strings.Split(strings.TrimSuffix(currentSplit[0], "b"), ".")
	if len(splitDots) > 4 {
		return parsedVersion{}, fmt.Errorf("too many version segments in %q", version)
	}

	var parsed parsedVersion
	for i, s := range splitDots {
		n, err := strconv.ParseUint(s, 10, 16)
		if err != nil {
			return parsedVersion{}, fmt.Errorf("invalid version segment %q in %q: %w", s, version, err)
		}
		if n > build.MaxVersionPart {
			return parsedVersion{}, fmt.Errorf("version segment %q in %q exceeds maximum %d", s, version, build.MaxVersionPart)
		}
		parsed.parts[i] = uint16(n)
	}

	if len(currentSplit) > 1 {
		suf := currentSplit[1]
		if suf != "dev" && !strings.HasPrefix(suf, "dev-") {
			var snapStr string
			if rest, ok := strings.CutPrefix(suf, "snapshot"); ok {
				snapStr = rest
			} else if rest, ok := strings.CutPrefix(suf, "s"); ok {
				snapStr = rest
			} else {
				return parsedVersion{}, fmt.Errorf("unsupported version suffix %q in %q", suf, version)
			}

			if !isAllASCIIDigits(snapStr) {
				return parsedVersion{}, fmt.Errorf("invalid snapshot number %q in %q", snapStr, version)
			}

			n, err := strconv.ParseUint(snapStr, 10, 16)
			if err != nil {
				return parsedVersion{}, fmt.Errorf("invalid snapshot number %q in %q: %w", snapStr, version, err)
			}
			if n > build.MaxSnapshot {
				return parsedVersion{}, fmt.Errorf("snapshot number %d in %q exceeds maximum %d", n, version, build.MaxSnapshot)
			}
			parsed.isSnapshot = true
			parsed.snapshot = uint16(n)
		}
	}

	return parsed, nil
}

// TransformVersion converts a version string into a comparable uint64 (0 on error).
// Encoding: 4 x 12-bit version parts (bits 16..63) | 16-bit snapshot/release key (bits 0..15).
// Snapshot n encodes as n+1 (1..32767); release encodes as 32768 (1<<15), so valid versions are never 0
// and ordering matches parsedVersion.compare exactly.
func TransformVersion(version string) uint64 {
	v, err := parseVersion(version)
	if err != nil {
		return 0
	}

	return (uint64(v.parts[0]) << 52) |
		(uint64(v.parts[1]) << 40) |
		(uint64(v.parts[2]) << 28) |
		(uint64(v.parts[3]) << 16) |
		v.snapSortKey()
}

type UpdateStatus int

const (
	Failed = UpdateStatus(iota)
	Ignored
	UpToDate
	Snapshot
	UpdateAvailable
)

func classifyUpdate(currentVersion, latestTag, latestURL string) (UpdateStatus, string, error) {
	githubVersion, err := parseVersion(latestTag)
	if err != nil {
		return Failed, "", err
	}

	exeVersion, err := parseVersion(currentVersion)
	if err != nil {
		return Failed, "", err
	}

	if exeVersion.compare(githubVersion) >= 0 {
		if exeVersion.isSnapshot {
			return Snapshot, "https://github.com/ZnCookie/danser-go/releases", nil
		}
		return UpToDate, "", nil
	}

	return UpdateAvailable, latestURL, nil
}

func CheckForUpdate() (UpdateStatus, string, error) {
	if build.Stream != "Release" || strings.Contains(build.VERSION, "dev") { // false positive, those are changed during compile
		return Ignored, "", nil
	}

	log.Println("Checking Github for a new version of danser...")

	url, tag, err := GetLatestVersionFromGitHub()
	if err != nil {
		return Failed, "", err
	}

	return classifyUpdate(build.VERSION, tag, url)
}
