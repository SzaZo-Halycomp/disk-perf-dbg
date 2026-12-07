package report

import (
	"archive/zip"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// WriteZip streams the report directory as a ZIP under the folder name
// base. The local client map is never included.
func WriteZip(w io.Writer, dir, base string) error {
	zw := zip.NewWriter(w)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == ClientMapFile {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		hdr.Name, hdr.Method = filepath.ToSlash(filepath.Join(base, rel)), zip.Deflate
		out, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		fh, err := os.Open(path)
		if err != nil {
			return err
		}
		defer fh.Close()
		_, err = io.Copy(out, fh)
		return err
	})
	if err != nil {
		return err
	}
	return zw.Close()
}
