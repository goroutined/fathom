package index

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func touch(t *testing.T, root, rel string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, rel), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

var cands = []Candidate{
	{Lang: "go", Match: func(root string) bool { _, err := os.Stat(filepath.Join(root, "go.mod")); return err == nil }},
	{Lang: "ts", Match: func(root string) bool { _, err := os.Stat(filepath.Join(root, "package.json")); return err == nil }},
}

func TestDetectOne(t *testing.T) {
	root := t.TempDir()
	touch(t, root, "go.mod")
	lang, err := Detect(root, cands)
	if err != nil || lang != "go" {
		t.Fatalf("应该认出 go，拿到 %q, %v", lang, err)
	}
}

func TestDetectNone(t *testing.T) {
	_, err := Detect(t.TempDir(), cands)
	if err == nil || !strings.Contains(err.Error(), "认不出") {
		t.Fatalf("应该报认不出，拿到 %v", err)
	}
}

func TestDetectMany(t *testing.T) {
	root := t.TempDir()
	touch(t, root, "go.mod")
	touch(t, root, "package.json")
	_, err := Detect(root, cands)
	if err == nil || !strings.Contains(err.Error(), "多个语言") {
		t.Fatalf("应该报多个语言，拿到 %v", err)
	}
}
