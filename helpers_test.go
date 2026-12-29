package pluginsdk

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHasAllConsents(t *testing.T) {
	reqs := []ConsentRequirement{
		{ID: "eula", Version: "1"},
		{ID: "privacy", Version: "2"},
	}
	if HasAllConsents(nil, reqs) {
		t.Fatal("expected false with empty receipts")
	}
	receipts := []ConsentReceipt{
		{ID: "eula", Version: "1", UserID: "u1", AcceptedAt: "2026-01-01T00:00:00Z"},
		{ID: "privacy", Version: "2", UserID: "u1", AcceptedAt: "2026-01-01T00:00:00Z"},
	}
	if !HasAllConsents(receipts, reqs) {
		t.Fatal("expected true when all consents match")
	}
	receipts[1].UserID = ""
	if HasAllConsents(receipts, reqs) {
		t.Fatal("expected false when UserID is empty")
	}
}

func TestConfigHelpersAndSchemaDefaults(t *testing.T) {
	cfg := map[string]any{
		"s":     "hello",
		"i":     float64(42),
		"istr":  "99",
		"b":     true,
		"bstr":  "true",
		"f":     3.5,
		"empty": "",
	}
	if got := ConfigString(cfg, "s", "def"); got != "hello" {
		t.Fatalf("ConfigString got %q", got)
	}
	if got := ConfigString(cfg, "empty", "def"); got != "def" {
		t.Fatalf("ConfigString empty got %q", got)
	}
	if got := ConfigInt(cfg, "i", 0); got != 42 {
		t.Fatalf("ConfigInt got %d", got)
	}
	if got := ConfigInt(cfg, "istr", 0); got != 99 {
		t.Fatalf("ConfigInt str got %d", got)
	}
	if got := ConfigBool(cfg, "b", false); !got {
		t.Fatal("ConfigBool expected true")
	}
	if got := ConfigBool(cfg, "bstr", false); !got {
		t.Fatal("ConfigBool str expected true")
	}
	if got := ConfigFloat(cfg, "f", 0); got != 3.5 {
		t.Fatalf("ConfigFloat got %v", got)
	}

	schema := Schema{
		Type: "object",
		Properties: map[string]Schema{
			"a": {Type: "string", Default: "alpha"},
			"b": {Type: "integer", Default: 10},
		},
	}
	merged := ApplySchemaDefaults(schema, map[string]any{"b": 20})
	if merged["a"] != "alpha" || merged["b"] != 20 {
		t.Fatalf("unexpected merged defaults: %#v", merged)
	}
}

func TestSwapDirectoryAndCopyDir(t *testing.T) {
	tmp := t.TempDir()
	target := filepath.Join(tmp, "target")
	staged := filepath.Join(tmp, "staged")
	if err := os.MkdirAll(target, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(staged, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "a.txt"), []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staged, "a.txt"), []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}

	copied := filepath.Join(tmp, "copied")
	if err := CopyDir(context.Background(), staged, copied, CopyDirOptions{EnsureParentDir: true}); err != nil {
		t.Fatalf("CopyDir failed: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(copied, "a.txt"))
	if err != nil || string(data) != "new" {
		t.Fatalf("copied data=%q err=%v", data, err)
	}

	if err := SwapDirectory(target, staged); err != nil {
		t.Fatalf("SwapDirectory failed: %v", err)
	}
	data, err = os.ReadFile(filepath.Join(target, "a.txt"))
	if err != nil || string(data) != "new" {
		t.Fatalf("swapped data=%q err=%v", data, err)
	}
}

func TestExtractZipAndZipSlip(t *testing.T) {
	tmp := t.TempDir()
	goodZip := filepath.Join(tmp, "good.zip")
	createZip(t, goodZip, map[string]string{"dir/hello.txt": "world"})
	dst := filepath.Join(tmp, "out")
	if err := ExtractZip(context.Background(), goodZip, dst, ExtractZipOptions{MaxTotalBytes: 1024, MaxFiles: 10}); err != nil {
		t.Fatalf("ExtractZip failed: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dst, "dir", "hello.txt"))
	if err != nil || string(data) != "world" {
		t.Fatalf("unexpected extracted content: %q %v", data, err)
	}

	badZip := filepath.Join(tmp, "bad.zip")
	createZip(t, badZip, map[string]string{"../escape.txt": "nope"})
	if err := ExtractZip(context.Background(), badZip, filepath.Join(tmp, "out2"), ExtractZipOptions{}); err == nil {
		t.Fatal("expected error for zip slip entry")
	}

	bigZip := filepath.Join(tmp, "big.zip")
	createZip(t, bigZip, map[string]string{"a.txt": "0123456789"})
	if err := ExtractZip(context.Background(), bigZip, filepath.Join(tmp, "out3"), ExtractZipOptions{MaxTotalBytes: 5}); err == nil {
		t.Fatal("expected error when exceeding MaxTotalBytes")
	}
}

func createZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRunCLIWithIOAndWriteEmbeddedFS(t *testing.T) {
	tmp := t.TempDir()
	fsys := fstest.MapFS{
		"icon.png":        {Data: []byte("png")},
		"sub/loader.webp": {Data: []byte("webp")},
	}
	if err := WriteEmbeddedFS(fsys, filepath.Join(tmp, "assets")); err != nil {
		t.Fatalf("WriteEmbeddedFS failed: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(tmp, "assets", "sub", "loader.webp")); err != nil || string(b) != "webp" {
		t.Fatalf("unexpected asset: %q %v", b, err)
	}

	var stdout bytes.Buffer
	opts := CLIOptions{
		Manifest: func() Manifest { return Manifest{ID: "demo", Version: "1.0.0"} },
		UIFiles:  map[string][]byte{"create.html": RenderCreateHTML(CreatePageSpec{Title: "Demo", BodyHTML: "<form></form>"})},
	}
	if err := RunCLIWithIO(context.Background(), []string{"--manifest"}, strings.NewReader(""), &stdout, opts); err != nil {
		t.Fatalf("--manifest failed: %v", err)
	}
	var m Manifest
	if err := json.Unmarshal(stdout.Bytes(), &m); err != nil || m.ID != "demo" {
		t.Fatalf("unexpected manifest output: %q %v", stdout.String(), err)
	}

	uiDir := filepath.Join(tmp, "ui")
	if err := RunCLIWithIO(context.Background(), []string{"--write-ui", uiDir}, strings.NewReader(""), &stdout, opts); err != nil {
		t.Fatalf("--write-ui failed: %v", err)
	}
	htmlBytes, err := os.ReadFile(filepath.Join(uiDir, "create.html"))
	if err != nil || !strings.Contains(string(htmlBytes), "NaviCreateBridge") {
		t.Fatalf("expected create.html with NaviCreateBridge: %v", err)
	}
}
