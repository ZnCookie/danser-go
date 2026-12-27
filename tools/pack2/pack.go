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

const maxSymlinkResolveHops = 40

func resolvePathWithSymlinks(p string) (string, bool) {
	p = filepath.Clean(p)
	for hops := 0; hops < maxSymlinkResolveHops; hops++ {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			return resolved, true
		}

		// Follow dangling symlinks so non-existent targets inside srcDir are still caught.
		var tail []string
		cur := p
		followed := false
		for {
			if resolved, err := filepath.EvalSymlinks(cur); err == nil {
				for i := len(tail) - 1; i >= 0; i-- {
					resolved = filepath.Join(resolved, tail[i])
				}
				return resolved, true
			}
			if fi, lerr := os.Lstat(cur); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
				target, rerr := os.Readlink(cur)
				if rerr != nil {
					return "", false
				}
				if !filepath.IsAbs(target) {
					dir := filepath.Dir(cur)
					if resolvedDir, derr := filepath.EvalSymlinks(dir); derr == nil {
						dir = resolvedDir
					}
					target = filepath.Join(dir, target)
				}
				for i := len(tail) - 1; i >= 0; i-- {
					target = filepath.Join(target, tail[i])
				}
				p = filepath.Clean(target)
				followed = true
				break
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				return "", false
			}
			tail = append(tail, filepath.Base(cur))
			cur = parent
		}
		if !followed {
			return "", false
		}
	}
	return "", false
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

	srcInfo, err := os.Stat(srcAbs)
	if err != nil {
		return err
	}
	if !srcInfo.IsDir() {
		return fmt.Errorf("source path %q is not a directory", srcAbs)
	}

	srcWalkRoot := srcAbs
	if resolved, err := filepath.EvalSymlinks(srcAbs); err == nil {
		srcWalkRoot = resolved
	}

	if isWithinOrEqual(srcAbs, dstAbs) || isWithinOrEqual(srcWalkRoot, dstAbs) {
		return fmt.Errorf("output archive %q cannot be inside source directory %q", dstAbs, srcAbs)
	}
	if dstReal, ok := resolvePathWithSymlinks(dstAbs); ok && (isWithinOrEqual(srcAbs, dstReal) || isWithinOrEqual(srcWalkRoot, dstReal)) {
		return fmt.Errorf("output archive %q resolves inside source directory %q", dstAbs, srcAbs)
	}

	file, err := os.Create(dstAbs)
	if err != nil {
		return err
	}

	dstInfo, err := file.Stat()
	if err != nil {
		_ = file.Close()
		_ = os.Remove(dstAbs)
		return err
	}

	writer := zip.NewWriter(file)

	walkErr := filepath.Walk(srcWalkRoot, func(osFilePath string, info os.FileInfo, err error) error {
		if err != nil {
			return err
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
			resolved, ok := resolvePathWithSymlinks(osFilePath)
			if !ok {
				return fmt.Errorf("could not resolve symlink %q", osFilePath)
			}
			if !isWithinOrEqual(srcWalkRoot, resolved) {
				return fmt.Errorf("symlink %q resolves outside source directory %q", osFilePath, srcWalkRoot)
			}
			headerInfo = targetInfo
		} else if !info.Mode().IsRegular() {
			return fmt.Errorf("entry %q is not a regular file (mode %v)", osFilePath, info.Mode())
		}

		if os.SameFile(headerInfo, dstInfo) {
			return fmt.Errorf("entry %q resolves to output archive %q", osFilePath, dstAbs)
		}

		rel, err := filepath.Rel(srcWalkRoot, osFilePath)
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
