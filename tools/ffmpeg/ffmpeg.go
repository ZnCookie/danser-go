package main

import (
	"archive/zip"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const ffmpegVersion = "8.1"

func archiveNameForOS(goos string) string {
	if goos == "windows" {
		return fmt.Sprintf("ffmpeg-n%s-latest-win64-gpl-shared-%s", ffmpegVersion, ffmpegVersion)
	}
	return fmt.Sprintf("ffmpeg-n%s-latest-linux64-gpl-shared-%s", ffmpegVersion, ffmpegVersion)
}

func stripTopDir(name string) string {
	idx := strings.IndexByte(name, '/')
	if idx < 0 {
		return name
	}
	return name[idx+1:]
}

func isSafeFlatName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`)
}

func unpackArchive(zipFile *zip.Reader, targetDir, goos string) error {
	if err := os.MkdirAll(filepath.Join(targetDir, "ffmpeg"), 0755); err != nil {
		return err
	}

	if goos == "linux" {
		if err := os.MkdirAll(filepath.Join(targetDir, "ffmpeg", "bin"), 0755); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(targetDir, "ffmpeg", "lib"), 0755); err != nil {
			return err
		}
	}

	log.Println("Starting unpacking...")

	unpackedBins := 0

	for _, f := range zipFile.File {
		if f.FileInfo().IsDir() {
			continue
		}

		strName := stripTopDir(strings.ReplaceAll(f.Name, "\\", "/"))

		if strings.HasPrefix(strName, "bin/") {
			base := strings.TrimPrefix(strName, "bin/")
			if !isSafeFlatName(base) {
				continue
			}

			dst := filepath.Join(targetDir, "ffmpeg", base)
			if goos == "linux" {
				dst = filepath.Join(targetDir, "ffmpeg", "bin", base)
			}

			if err := unpack(f, dst); err != nil {
				return err
			}
			unpackedBins++
		}

		if goos == "linux" && strings.HasPrefix(strName, "lib/lib") {
			base := strings.TrimPrefix(strName, "lib/")
			if !isSafeFlatName(base) {
				continue
			}

			matches := len(strings.Split(strName, ".")) == 3 // matching lib***.so.version
			if matches {
				if err := unpack(f, filepath.Join(targetDir, "ffmpeg", "lib", base)); err != nil {
					return err
				}
			}
		}
	}

	if unpackedBins == 0 {
		return fmt.Errorf("no ffmpeg binaries unpacked from archive")
	}

	return nil
}

func main() {
	if len(os.Args) < 2 {
		log.Fatalf("Usage: %s <target-dir>", os.Args[0])
	}

	targetDir, err := filepath.Abs(os.Args[1])
	if err != nil {
		panic(err)
	}

	archiveName := archiveNameForOS(runtime.GOOS)
	downloadUrl := "https://github.com/Wieku/FFmpeg-Builds/releases/download/latest/" + archiveName + ".zip"

	file, err := download(downloadUrl)
	if err != nil {
		panic(err)
	}
	defer func() {
		file.Close()
		os.Remove(file.Name())
	}()

	info, err := file.Stat()
	if err != nil {
		panic(err)
	}

	zipFile, err := zip.NewReader(file, info.Size())
	if err != nil {
		panic(err)
	}

	if err := unpackArchive(zipFile, targetDir, runtime.GOOS); err != nil {
		panic(err)
	}

	log.Println("Finished.")
}

func unpack(f *zip.File, s string) error {
	log.Printf("Unpacking \"%s\" to \"%s\"...", f.Name, s)
	out, err := os.OpenFile(s, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0755)
	if err != nil {
		return err
	}

	zEntry, err := f.Open()
	if err != nil {
		out.Close()
		return err
	}

	_, copyErr := io.Copy(out, zEntry)
	closeEntryErr := zEntry.Close()
	closeOutErr := out.Close()

	if copyErr != nil {
		return copyErr
	}
	if closeEntryErr != nil {
		return closeEntryErr
	}
	return closeOutErr
}

func download(url string) (*os.File, error) {
	log.Println("Downloading ffmpeg:", url)

	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s failed: HTTP %s", url, resp.Status)
	}

	out, err := os.CreateTemp("", "ffmpeg-dist")
	if err != nil {
		return nil, err
	}

	if _, err = io.Copy(out, resp.Body); err != nil {
		out.Close()
		os.Remove(out.Name())
		return nil, err
	}

	if _, err = out.Seek(0, 0); err != nil {
		out.Close()
		os.Remove(out.Name())
		return nil, err
	}

	log.Println("Download complete.")

	return out, nil
}
