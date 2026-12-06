package web

import (
	"io/fs"
	"strings"
	"testing"
)

func TestDistFSEmbedsPlaceholderIndex(t *testing.T) {
	data, err := fs.ReadFile(DistFS, "dist/index.html")
	if err != nil {
		t.Fatalf("read embedded dist/index.html: %v", err)
	}
	if !strings.Contains(string(data), "<html") {
		t.Fatalf("expected valid html placeholder, got %q", string(data))
	}
}
