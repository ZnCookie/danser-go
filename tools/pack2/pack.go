package main

import (
	"archive/zip"
	"io"
	"log"
	"os"
	"path/filepath"
)

func packDir(dstFile, srcDir string) error {
	dstAbs, err := filepath.Abs(dstFile)
	if err != nil {
		return err
	}

	srcAbs, err := filepath.Abs(srcDir)
	if err != nil {
		return err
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

		if info.IsDir() {
			return nil
		}

		rel, err := filepath.Rel(srcAbs, osFilePath)
		if err != nil {
			return err
		}

		trunc := filepath.ToSlash(rel)
		log.Println("Packing:", osFilePath)

		header, err := zip.FileInfoHeader(info)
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
