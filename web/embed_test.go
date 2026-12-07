package web

import (
	"io/fs"
	"regexp"
	"testing"
)

// Every script and stylesheet a page loads must be embedded.
func TestPagesReferenceEmbeddedFiles(t *testing.T) {
	ref := regexp.MustCompile(`(?:src|href)="([^"#?:]+)"`)
	for _, page := range []string{"index.html", "mark.html"} {
		data, err := fs.ReadFile(Files, page)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ref.FindAllStringSubmatch(string(data), -1) {
			if _, err := fs.Stat(Files, m[1]); err != nil {
				t.Errorf("%s loads %s, which is not embedded", page, m[1])
			}
		}
	}
	for _, f := range []string{"vendor/uplot/LICENSE", "vendor/tabulator/LICENSE"} {
		if _, err := fs.Stat(Files, f); err != nil {
			t.Errorf("license missing: %s", f)
		}
	}
}
