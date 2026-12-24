package utils

import (
	"encoding/json"
	"fmt"
	"github.com/wieku/danser-go/build"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// GetLatestVersionFromGitHub makes a request to GitHub and returns url and tag of the latest version found
func GetLatestVersionFromGitHub() (url string, tag string, err error) {
	request, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/ZnCookie/danser-go/releases/latest", nil)
	if err != nil {
		return "", "", err
	}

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

	err = json.NewDecoder(response.Body).Decode(&data)
	if err != nil {
		return "", "", err
	}

	return data.URL, data.Tag, nil
}

type parsedVersion struct {
	parts    [4]uint16 // major, minor, patch, revision (missing trailing segments default to 0)
	snapshot uint16    // 9999 for non-snapshot release, or parsed snapshot number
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

	if v.snapshot < other.snapshot {
		return -1
	}
	if v.snapshot > other.snapshot {
		return 1
	}

	return 0
}

// parseVersion parses a 1-to-4-part version string (e.g. 0.12.0, 0.12.0.1, 0.12.0-s12)
// into a comparable parsedVersion without panicking.
func parseVersion(version string) (parsedVersion, error) {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if v == "" {
		return parsedVersion{}, fmt.Errorf("empty version string")
	}

	currentSplit := strings.Split(v, "-")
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
		parsed.parts[i] = uint16(n)
	}

	parsed.snapshot = 9999
	if len(currentSplit) > 1 && !strings.HasPrefix(currentSplit[1], "dev") {
		snapStr := strings.TrimPrefix(strings.TrimPrefix(currentSplit[1], "s"), "napshot")
		if snapStr != "" {
			if n, err := strconv.ParseUint(snapStr, 10, 16); err == nil && n < 9999 {
				parsed.snapshot = uint16(n)
			}
		}
	}

	return parsed, nil
}

// TransformVersion converts a version string into a comparable uint64 (0 on error).
func TransformVersion(version string) uint64 {
	v, err := parseVersion(version)
	if err != nil {
		return 0
	}

	return (((uint64(v.parts[0])*1000+uint64(v.parts[1]))*1000+uint64(v.parts[2]))*1000+uint64(v.parts[3]))*10000 + uint64(v.snapshot)
}

type UpdateStatus int

const (
	Failed = UpdateStatus(iota)
	Ignored
	UpToDate
	Snapshot
	UpdateAvailable
)

func CheckForUpdate() (UpdateStatus, string, error) {
	if build.Stream != "Release" || strings.Contains(build.VERSION, "dev") { // false positive, those are changed during compile
		return Ignored, "", nil
	}

	log.Println("Checking Github for a new version of danser...")

	url, tag, err := GetLatestVersionFromGitHub()
	if err != nil {
		return Failed, "", err
	}

	githubVersion, err := parseVersion(tag)
	if err != nil {
		return Failed, "", err
	}

	exeVersion, err := parseVersion(build.VERSION)
	if err != nil {
		return Failed, "", err
	}

	if exeVersion.compare(githubVersion) >= 0 {
		if strings.Contains(build.VERSION, "snapshot") {
			return Snapshot, "https://github.com/ZnCookie/danser-go/releases", nil
		} else {
			return UpToDate, "", nil
		}
	} else {
		return UpdateAvailable, url, nil
	}
}
