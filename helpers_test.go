package pluginsdk

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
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
		"s":      "hello",
		"i":      float64(42),
		"i32":    int32(17),
		"u32":    uint32(23),
		"u64big": uint64(math.MaxUint64),
		"f32":    float32(2.0),
		"jnum":   json.Number("77"),
		"jfloat": json.Number("77.5"),
		"nonint": 3.5,
		"istr":   "99",
		"b":      true,
		"bstr":   "true",
		"f":      3.5,
		"empty":  "",
		"nan":    math.NaN(),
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
	if got := ConfigInt(cfg, "i32", 0); got != 17 {
		t.Fatalf("ConfigInt int32 got %d", got)
	}
	if got := ConfigInt(cfg, "u32", 0); got != 23 {
		t.Fatalf("ConfigInt uint32 got %d", got)
	}
	if got := ConfigInt(cfg, "u64big", -1); got != -1 {
		t.Fatalf("ConfigInt overflowing uint64 should return default, got %d", got)
	}
	if got := ConfigInt(cfg, "f32", 0); got != 2 {
		t.Fatalf("ConfigInt float32 got %d", got)
	}
	if got := ConfigInt(cfg, "jnum", 0); got != 77 {
		t.Fatalf("ConfigInt json.Number got %d", got)
	}
	if got := ConfigInt(cfg, "jfloat", -1); got != -1 {
		t.Fatalf("ConfigInt non-integer json.Number should return default, got %d", got)
	}
	if got := ConfigInt(cfg, "nonint", -1); got != -1 {
		t.Fatalf("ConfigInt non-integer float should return default, got %d", got)
	}
	if got := ConfigInt(cfg, "istr", 0); got != 99 {
		t.Fatalf("ConfigInt str got %d", got)
	}
	if !ConfigBool(cfg, "b", false) {
		t.Fatal("ConfigBool expected true")
	}
	if !ConfigBool(cfg, "bstr", false) {
		t.Fatal("ConfigBool str expected true")
	}
	if got := ConfigFloat(cfg, "f", 0); got != 3.5 {
		t.Fatalf("ConfigFloat got %v", got)
	}
	if got := ConfigFloat(cfg, "jfloat", 0); got != 77.5 {
		t.Fatalf("ConfigFloat json.Number got %v", got)
	}
	if got := ConfigFloat(cfg, "f32", 0); got != 2.0 {
		t.Fatalf("ConfigFloat float32 got %v", got)
	}
	if got := ConfigFloat(cfg, "u32", 0); got != 23 {
		t.Fatalf("ConfigFloat uint32 got %v", got)
	}
	if got := ConfigFloat(cfg, "nan", 1.5); got != 1.5 {
		t.Fatalf("ConfigFloat NaN should return default, got %v", got)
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

	var calledAssetsDir string
	opts.WriteAssets = func(dir string) error {
		calledAssetsDir = dir
		return nil
	}
	if err := RunCLIWithIO(context.Background(), []string{"--write-assets", filepath.Join(tmp, "out-assets")}, strings.NewReader(""), &stdout, opts); err != nil || calledAssetsDir == "" {
		t.Fatalf("--write-assets failed: dir=%q err=%v", calledAssetsDir, err)
	}

	for _, badArgs := range [][]string{
		{"--manifest", "extra"},
		{"--write-ui"},
		{"--write-ui", uiDir, "extra"},
		{"--write-assets"},
		{"--write-assets", uiDir, "extra"},
		{"--unknown"},
	} {
		if err := RunCLIWithIO(context.Background(), badArgs, strings.NewReader(""), &stdout, opts); err == nil {
			t.Fatalf("expected error for invalid args %v", badArgs)
		}
	}

	for _, unsafePath := range []string{"../escape.html", "/abs.html", `sub\file.html`, "C:bad.html", "./dot.html"} {
		badOpts := CLIOptions{UIFiles: map[string][]byte{unsafePath: []byte("x")}}
		if err := RunCLIWithIO(context.Background(), []string{"--write-ui", filepath.Join(tmp, "unsafe-ui")}, strings.NewReader(""), &stdout, badOpts); err == nil {
			t.Fatalf("accepted unsafe UIFiles key %q", unsafePath)
		}
	}
}

func TestEntryPointPrepareRestoreAndReportServerProgress(t *testing.T) {
	want := "my-plugin"
	if runtime.GOOS == "windows" {
		want += ".exe"
	}
	if got := EntryPoint("my-plugin"); got != want {
		t.Fatalf("EntryPoint = %q, want %q", got, want)
	}

	invoked := false
	_, err := PrepareRestore(RestoreContext{ServerContext: ServerContext{Status: "RUNNING"}}, func(RestoreContext) (ProvisionResult, error) {
		invoked = true
		return ProvisionResult{}, nil
	})
	if err == nil || invoked {
		t.Fatalf("PrepareRestore should reject running server without invoking callback (err=%v invoked=%v)", err, invoked)
	}

	res, err := PrepareRestore(RestoreContext{ServerContext: ServerContext{Status: "STOPPED"}}, func(r RestoreContext) (ProvisionResult, error) {
		return ProvisionResult{Version: "1.2.3"}, nil
	})
	if err != nil || res.Version != "1.2.3" {
		t.Fatalf("PrepareRestore failed for STOPPED server: %+v %v", res, err)
	}

	var reported []Progress
	ctx := context.WithValue(context.Background(), progressKey{}, func(p Progress) error {
		reported = append(reported, p)
		return nil
	})
	ReportServerProgress(ctx, ServerContext{}, 10, "ignored")
	if len(reported) != 0 {
		t.Fatalf("expected no progress when OperationID is empty, got %+v", reported)
	}
	ReportServerProgress(ctx, ServerContext{OperationID: "op-1"}, 50, "halfway")
	if len(reported) != 1 || reported[0].OperationID != "op-1" || reported[0].Percent != 50 || reported[0].Message != "halfway" {
		t.Fatalf("unexpected progress report: %+v", reported)
	}
}

func TestSwapDirectoryRollbackAndExtractZipEdgeCases(t *testing.T) {
	tmp := t.TempDir()
	target := filepath.Join(tmp, "target")
	if err := os.MkdirAll(target, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "keep.txt"), []byte("original"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := SwapDirectory(target, filepath.Join(tmp, "missing-staged")); err == nil {
		t.Fatal("expected SwapDirectory error when staged dir is missing")
	}
	data, err := os.ReadFile(filepath.Join(target, "keep.txt"))
	if err != nil || string(data) != "original" {
		t.Fatalf("SwapDirectory rollback did not restore target: %q %v", data, err)
	}

	for _, badName := range []string{`sub\evil.txt`, "C:evil.txt", "/abs.txt"} {
		badZip := filepath.Join(tmp, "bad-"+filepath.Base(strings.ReplaceAll(badName, `\`, "_"))+".zip")
		createZip(t, badZip, map[string]string{badName: "x"})
		if err := ExtractZip(context.Background(), badZip, filepath.Join(tmp, "extract-bad"), ExtractZipOptions{}); err == nil {
			t.Fatalf("ExtractZip accepted unsafe entry %q", badName)
		}
	}

	manyZip := filepath.Join(tmp, "many.zip")
	createZip(t, manyZip, map[string]string{"a.txt": "a", "b.txt": "b"})
	if err := ExtractZip(context.Background(), manyZip, filepath.Join(tmp, "extract-many"), ExtractZipOptions{MaxFiles: 1}); err == nil {
		t.Fatal("expected error when exceeding MaxFiles")
	}

	pr, pw := io.Pipe()
	_ = pw.Close()
	if err := RunCLIWithIO(context.Background(), nil, pr, io.Discard, CLIOptions{
		Handle: func(context.Context, string, json.RawMessage) (any, error) { return nil, nil },
	}); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("RunCLIWithIO RPC server failed: %v", err)
	}
}
