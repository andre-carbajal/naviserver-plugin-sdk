package pluginsdk

import (
	"runtime"
	"strings"
	"testing"
)

func TestCreationContributionManifest(t *testing.T) {
	m := Manifest{SchemaVersion: 1, ID: "fixture", Name: "Fixture", Version: "1.0.0", NaviServerRange: "*", ProtocolMajor: 1, EntryPoint: "plugin", Platforms: []Platform{{OS: runtime.GOOS, Arch: runtime.GOARCH}}, Types: []ServerType{{ID: "game", Name: "Game", Configuration: Schema{Type: "object"}}}, Operations: []OperationDescriptor{{Method: "create.options", Scope: "create", Permission: "admin"}}, UI: []UIContribution{{ID: "create", Title: "Create", Scope: "create", TypeID: "game", Path: "create.html", Operations: []string{"create.options"}}}}
	if err := ValidateManifest(m); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Manifest){func(m *Manifest) { m.UI[0].TypeID = "" }, func(m *Manifest) { m.Operations[0].Permission = "console" }, func(m *Manifest) {
		m.UI = append(m.UI, UIContribution{ID: "second", Title: "Second", Scope: "create", TypeID: "game", Path: "other.html"})
	}} {
		cloned := m
		cloned.UI = append([]UIContribution(nil), m.UI...)
		cloned.Operations = append([]OperationDescriptor(nil), m.Operations...)
		mutate(&cloned)
		if ValidateManifest(cloned) == nil {
			t.Fatal("invalid creation declaration accepted")
		}
	}
}

func TestRenderCreateHTMLEscapesClosingTagsAndBridgeSafety(t *testing.T) {
	rendered := string(RenderCreateHTML(CreatePageSpec{
		Title:    "<Create>",
		ExtraCSS: "body{} </STYLE><script>alert(1)</script>",
		BodyHTML: "<form></form>",
		ScriptJS: "const s = '</SCRIPT><img onerror=alert(1)>';",
	}))
	if !strings.Contains(rendered, "&lt;Create&gt;") {
		t.Fatalf("title not escaped: %s", rendered)
	}
	if strings.Contains(strings.ToLower(rendered), "</style><script>alert(1)") {
		t.Fatalf("closing style tag not escaped: %s", rendered)
	}
	if strings.Contains(strings.ToLower(rendered), "'</script>") {
		t.Fatalf("closing script tag not escaped: %s", rendered)
	}
	for _, snippet := range []string{"if(!channel)return Promise.reject", "clearTimeout", "data?.type"} {
		if !strings.Contains(rendered, snippet) {
			t.Fatalf("expected CreateBridgeJS to contain %q", snippet)
		}
	}
}

func TestValidateManifestAcceptsNestedUIResourcesAndRejectsUnsafePaths(t *testing.T) {
	manifest := Manifest{
		SchemaVersion: SchemaVersion, ProtocolMajor: ProtocolMajor,
		ID: "fixture", Name: "Fixture", Version: "1.0.0",
		NaviServerRange: "*", EntryPoint: "bin/plugin.exe",
		Platforms: []Platform{{OS: runtime.GOOS, Arch: runtime.GOARCH}},
		Types:     []ServerType{{ID: "game", Name: "Game", Configuration: Schema{Type: "object"}}},
		UI: []UIContribution{{
			ID: "create", Title: "Create", Scope: "create", TypeID: "game",
			Path:      "ui/create.html",
			Resources: []string{"assets/loaders/vanilla.webp", "assets/loaders/paper.webp"},
		}},
	}
	if err := ValidateManifest(manifest); err != nil {
		t.Fatalf("manifest with nested POSIX UI resources rejected: %v", err)
	}
	for _, invalid := range []string{`assets\loaders\vanilla.webp`, `C:/bad.webp`, `/absolute.webp`, `../escape.webp`, `.hidden.webp`} {
		bad := manifest
		bad.UI = []UIContribution{{
			ID: "create", Title: "Create", Scope: "create", TypeID: "game",
			Path: "ui/create.html", Resources: []string{invalid},
		}}
		if ValidateManifest(bad) == nil {
			t.Fatalf("unsafe UI resource %q accepted", invalid)
		}
	}
}
