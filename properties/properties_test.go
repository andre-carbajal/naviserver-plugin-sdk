package properties

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSetManyAndWriteAtomic(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "server.properties")
	initial := strings.Join([]string{
		"# Header comment",
		"server-port=25565",
		"motd=Hello",
		"server-port=25566",
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}

	f, err := ParseFile(path)
	if err != nil {
		t.Fatalf("ParseFile failed: %v", err)
	}
	if v, ok := f.Get("server-port"); !ok || v != "25566" {
		t.Fatalf("expected last server-port=25566, got %q %v", v, ok)
	}
	if all := f.GetAll("server-port"); len(all) != 2 || all[0] != "25565" || all[1] != "25566" {
		t.Fatalf("unexpected GetAll: %#v", all)
	}

	f.SetMany(map[string]string{
		"server-port": "19132",
		"difficulty":  "hard",
	})
	if err := f.WriteAtomic(path); err != nil {
		t.Fatalf("WriteAtomic failed: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "# Header comment") {
		t.Fatalf("comment lost:\n%s", text)
	}
	if !strings.Contains(text, "server-port=19132") {
		t.Fatalf("server-port not updated:\n%s", text)
	}
	if !strings.Contains(text, "# NaviServer consolidated duplicate server-port") {
		t.Fatalf("duplicate not consolidated:\n%s", text)
	}
	if !strings.Contains(text, "difficulty=hard") {
		t.Fatalf("missing key not appended:\n%s", text)
	}
}

func TestParseMissingFileReturnsEmpty(t *testing.T) {
	f, err := ParseFile(filepath.Join(t.TempDir(), "missing.properties"))
	if err != nil {
		t.Fatalf("expected nil error for missing file, got %v", err)
	}
	if _, ok := f.Get("foo"); ok {
		t.Fatal("expected empty file")
	}
}
