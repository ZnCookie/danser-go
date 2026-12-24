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

// parseVersion converts a version string into a comparable uint64 without panicking.
//   - 0.6.7 becomes 600079999
//   - 0.6.7-s(napshot)12 becomes 600070012
//   - 1.0.0 becomes 1000000009999
func parseVersion(version string) (uint64, error) {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if v == "" {
		return 0, fmt.Errorf("empty version string")
	}

	currentSplit := strings.Split(v, "-")
	splitDots := strings.Split(strings.TrimSuffix(currentSplit[0], "b"), ".")

	for i, s := range splitDots {
		if _, err := strconv.ParseUint(s, 10, 16); err != nil {
			return 0, fmt.Errorf("invalid version segment %q in %q: %w", s, version, err)
		}
		splitDots[i] = fmt.Sprintf("%04s", s)
	}

	snapshot := "9999"
	if len(currentSplit) > 1 && !strings.HasPrefix(currentSplit[1], "dev") {
		snapStr := strings.TrimPrefix(strings.TrimPrefix(currentSplit[1], "s"), "napshot")
		if snapStr != "" {
			if _, err := strconv.ParseUint(snapStr, 10, 16); err == nil {
				snapshot = fmt.Sprintf("%04s", snapStr)
			}
		}
	}

	versionInt, err := strconv.ParseUint(strings.Join(splitDots, "")+snapshot, 10, 64)
	if err != nil {
		return 0, err
	}

	return versionInt, nil
}

func TransformVersion(version string) uint64 {
	v, err := parseVersion(version)
	if err != nil {
		return 0
	}

	return v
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

	if exeVersion >= githubVersion {
		if strings.Contains(build.VERSION, "snapshot") {
			return Snapshot, "https://github.com/ZnCookie/danser-go/releases", nil
		} else {
			return UpToDate, "", nil
		}
	} else {
		return UpdateAvailable, url, nil
	}
}
