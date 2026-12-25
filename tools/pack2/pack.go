package main

import (
	"archive/zip"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

func isWithinOrEqual(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func resolvePathWithSymlinks(p string) (string, bool) {
	p = filepath.Clean(p)
	var tail []string
	for {
		resolved, err := filepath.EvalSymlinks(p)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, true
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", false
		}
		tail = append(tail, filepath.Base(p))
		p = parent
	}
}

func packDir(dstFile, srcDir string) error {
	dstAbs, err := filepath.Abs(dstFile)
	if err != nil {
		return err
	}

	srcAbs, err := filepath.Abs(srcDir)
	if err != nil {
		return err
	}

	if isWithinOrEqual(srcAbs, dstAbs) {
		return fmt.Errorf("output archive %q cannot be inside source directory %q", dstAbs, srcAbs)
	}
	if srcReal, ok := resolvePathWithSymlinks(srcAbs); ok {
		if dstReal, ok := resolvePathWithSymlinks(dstAbs); ok && isWithinOrEqual(srcReal, dstReal) {
			return fmt.Errorf("output archive %q resolves inside source directory %q", dstAbs, srcAbs)
		}
	}

	file, err := os.Create(dstAbs)
	if err != nil {
		return err
	}

	writer := zip.NewWriter(file)

	walkErr := filepath.Walk(srcAbs, func(osFilePath string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if osFilePath == dstAbs {
			return nil
		}

		if info.IsDir() {
			return nil
		}

		headerInfo := info
		if info.Mode()&os.ModeSymlink != 0 {
			targetInfo, statErr := os.Stat(osFilePath)
			if statErr != nil {
				return fmt.Errorf("dereferencing symlink %q: %w", osFilePath, statErr)
			}
			if targetInfo.IsDir() {
				return fmt.Errorf("symlink %q points to a directory", osFilePath)
			}
			if !targetInfo.Mode().IsRegular() {
				return fmt.Errorf("symlink %q does not point to a regular file (mode %v)", osFilePath, targetInfo.Mode())
			}
			headerInfo = targetInfo
		} else if !info.Mode().IsRegular() {
			return fmt.Errorf("entry %q is not a regular file (mode %v)", osFilePath, info.Mode())
		}

		rel, err := filepath.Rel(srcAbs, osFilePath)
		if err != nil {
			return err
		}

		trunc := filepath.ToSlash(rel)
		log.Println("Packing:", osFilePath)

		header, err := zip.FileInfoHeader(headerInfo)
		if err != nil {
			return err
		}

		header.Name = trunc
		header.Method = zip.Deflate

		fileWriter, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}

		fileReader, err := os.Open(osFilePath)
		if err != nil {
			return err
		}
		defer fileReader.Close()

		_, err = io.Copy(fileWriter, fileReader)
		return err
	})

	closeWriterErr := writer.Close()
	closeFileErr := file.Close()

	if walkErr != nil {
		_ = os.Remove(dstAbs)
		return walkErr
	}
	if closeWriterErr != nil {
		_ = os.Remove(dstAbs)
		return closeWriterErr
	}
	if closeFileErr != nil {
		_ = os.Remove(dstAbs)
		return closeFileErr
	}

	return nil
}

func main() {
	if len(os.Args) < 3 {
		log.Fatalf("Usage: %s <dst.zip> <src-dir>", os.Args[0])
	}

	if err := packDir(os.Args[1], os.Args[2]); err != nil {
		panic(err)
	}

	log.Println("Finished")
}
