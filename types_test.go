package pluginsdk

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPortAllocationNilAndEmptyRemainDistinctOnWire(t *testing.T) {
	legacy, err := json.Marshal(ServerType{ID: "legacy", Name: "Legacy"})
	if err != nil || !strings.Contains(string(legacy), `"portAllocations":null`) {
		t.Fatalf("nil legacy declaration was not retained: %s %v", legacy, err)
	}
	intentionalEmpty, err := json.Marshal(ServerType{ID: "networkless", Name: "Networkless", PortAllocations: []PortAllocation{}})
	if err != nil || !strings.Contains(string(intentionalEmpty), `"portAllocations":[]`) {
		t.Fatalf("explicit empty declaration was not retained: %s %v", intentionalEmpty, err)
	}
	var decoded ServerType
	if err := json.Unmarshal(legacy, &decoded); err != nil || decoded.PortAllocations != nil {
		t.Fatalf("legacy declaration did not decode as nil: %#v %v", decoded.PortAllocations, err)
	}
	if err := json.Unmarshal(intentionalEmpty, &decoded); err != nil || decoded.PortAllocations == nil {
		t.Fatalf("explicit empty declaration did not remain non-nil: %#v %v", decoded.PortAllocations, err)
	}
}

func TestEndpointsOverlapRespectsProtocolRangeAndHost(t *testing.T) {
	tests := []struct {
		name string
		a, b Endpoint
		want bool
	}{
		{"tcp and udp use separate port spaces", Endpoint{Protocol: "tcp", Port: 21000}, Endpoint{Protocol: "udp", Port: 21000}, false},
		{"overlapping ranges", Endpoint{Protocol: "tcp", Port: 21000, PortEnd: 21010}, Endpoint{Protocol: "tcp", Port: 21010}, true},
		{"disjoint ranges", Endpoint{Protocol: "tcp", Port: 21000, PortEnd: 21010}, Endpoint{Protocol: "tcp", Port: 21011}, false},
		{"wildcard overlaps literal IPv4", Endpoint{Protocol: "udp", Host: "0.0.0.0", Port: 21000}, Endpoint{Protocol: "udp", Host: "192.0.2.10", Port: 21000}, true},
		{"distinct literal IPv4 addresses", Endpoint{Protocol: "udp", Host: "192.0.2.10", Port: 21000}, Endpoint{Protocol: "udp", Host: "192.0.2.11", Port: 21000}, false},
		{"specific IPv6 and IPv4 are disjoint", Endpoint{Protocol: "udp", Host: "2001:db8::1", Port: 21000}, Endpoint{Protocol: "udp", Host: "192.0.2.10", Port: 21000}, false},
		{"unspecified IPv6 may be dual-stack", Endpoint{Protocol: "tcp", Host: "::", Port: 21000}, Endpoint{Protocol: "tcp", Host: "192.0.2.10", Port: 21000}, true},
		{"specific loopback families are disjoint", Endpoint{Protocol: "tcp", Host: "::1", Port: 21000}, Endpoint{Protocol: "tcp", Host: "127.0.0.1", Port: 21000}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := EndpointsOverlap(test.a, test.b); got != test.want {
				t.Fatalf("EndpointsOverlap(%+v, %+v) = %v, want %v", test.a, test.b, got, test.want)
			}
		})
	}
}

func TestSupportsPlatform(t *testing.T) {
	m := Manifest{Platforms: []Platform{{OS: "linux", Arch: "amd64"}, {OS: "windows", Arch: "amd64"}}}
	if !SupportsPlatform(m, "linux", "amd64") || !SupportsPlatform(m, "windows", "amd64") {
		t.Fatal("expected declared platforms to be supported")
	}
	if SupportsPlatform(m, "darwin", "amd64") || SupportsPlatform(m, "linux", "arm64") {
		t.Fatal("expected undeclared platforms not to be supported")
	}
}

func TestValidatePortAllocations(t *testing.T) {
	baseCfg := Schema{
		Type: "object",
		Properties: map[string]Schema{
			"port":      {Type: "integer"},
			"ports":     {Type: "string"},
			"count":     {Type: "integer"},
			"host":      {Type: "string"},
			"transport": {Type: "string", Enum: []any{"tcp", "udp"}},
			"secret":    {Type: "string", Secret: true},
		},
	}

	valid := []ServerType{
		{
			ID: "dynamic-int", Configuration: baseCfg,
			PortAllocations: []PortAllocation{{Name: "game", Protocol: "tcp", ConfigKey: "port", HostConfigKey: "host", Primary: true}},
		},
		{
			ID: "dynamic-range", Configuration: baseCfg,
			PortAllocations: []PortAllocation{{Name: "gameplay", Protocol: "udp", ConfigKey: "ports", CountConfigKey: "count", Host: "0.0.0.0"}},
		},
		{
			ID: "fixed-and-disjoint", Configuration: baseCfg,
			PortAllocations: []PortAllocation{
				{Name: "fixed", Protocol: "udp", Port: 19132},
				{Name: "mode-a", Protocol: "tcp", ConfigKey: "port", When: map[string]any{"transport": "tcp"}},
				{Name: "mode-b", Protocol: "udp", ConfigKey: "port", When: map[string]any{"transport": "udp"}},
			},
		},
		{
			ID: "fixed-range-upper-bound", Configuration: baseCfg,
			PortAllocations: []PortAllocation{{Name: "fixed", Protocol: "tcp", Port: 65530, Count: 6}},
		},
	}
	for _, st := range valid {
		if err := ValidatePortAllocations(st); err != nil {
			t.Fatalf("valid ServerType %q rejected: %v", st.ID, err)
		}
	}

	invalid := []struct {
		name string
		st   ServerType
	}{
		{"invalid protocol", ServerType{Configuration: baseCfg, PortAllocations: []PortAllocation{{Name: "p", Protocol: "sctp", Port: 80}}}},
		{"duplicate name", ServerType{Configuration: baseCfg, PortAllocations: []PortAllocation{{Name: "p", Protocol: "tcp", Port: 80}, {Name: "p", Protocol: "udp", Port: 81}}}},
		{"both configKey and port", ServerType{Configuration: baseCfg, PortAllocations: []PortAllocation{{Name: "p", Protocol: "tcp", ConfigKey: "port", Port: 80}}}},
		{"fixed port overflow with count", ServerType{Configuration: baseCfg, PortAllocations: []PortAllocation{{Name: "p", Protocol: "tcp", Port: 65535, Count: 2}}}},
		{"negative count", ServerType{Configuration: baseCfg, PortAllocations: []PortAllocation{{Name: "p", Protocol: "udp", ConfigKey: "ports", Count: -1}}}},
		{"integer configKey with count > 1", ServerType{Configuration: baseCfg, PortAllocations: []PortAllocation{{Name: "p", Protocol: "tcp", ConfigKey: "port", Count: 2}}}},
		{"secret configKey", ServerType{Configuration: baseCfg, PortAllocations: []PortAllocation{{Name: "p", Protocol: "tcp", ConfigKey: "secret"}}}},
		{"both host and hostConfigKey", ServerType{Configuration: baseCfg, PortAllocations: []PortAllocation{{Name: "p", Protocol: "tcp", Port: 80, Host: "127.0.0.1", HostConfigKey: "host"}}}},
		{"control key conflict", ServerType{Configuration: baseCfg, PortAllocations: []PortAllocation{{Name: "a", Protocol: "tcp", ConfigKey: "count"}, {Name: "b", Protocol: "udp", ConfigKey: "ports", CountConfigKey: "count"}}}},
		{"non-disjoint when conditions", ServerType{Configuration: baseCfg, PortAllocations: []PortAllocation{{Name: "a", Protocol: "tcp", ConfigKey: "port"}, {Name: "b", Protocol: "udp", ConfigKey: "port"}}}},
	}
	for _, tc := range invalid {
		if err := ValidatePortAllocations(tc.st); err == nil {
			t.Fatalf("invalid ServerType (%s) accepted", tc.name)
		}
	}
}

func TestValidateManifestAndSchemaValidation(t *testing.T) {
	base := Manifest{
		SchemaVersion: SchemaVersion, ProtocolMajor: ProtocolMajor,
		ID: "fixture", Name: "Fixture", Version: "1.0.0", NaviServerRange: ">=1.0.0 <2.0.0",
		EntryPoint: "plugin", Platforms: []Platform{{OS: "linux", Arch: "amd64"}},
		Types: []ServerType{{ID: "game", Name: "Game", Configuration: Schema{Type: "object"}}},
	}
	if err := ValidateManifest(base); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}

	badRange := base
	badRange.NaviServerRange = "not-a-range"
	if ValidateManifest(badRange) == nil {
		t.Fatal("invalid NaviServerRange accepted")
	}

	badPlatform := base
	badPlatform.Platforms = []Platform{{OS: "", Arch: "amd64"}}
	if ValidateManifest(badPlatform) == nil {
		t.Fatal("empty Platform.OS accepted")
	}

	neg := -1
	small, large := 5, 3
	minF, maxF := 10.0, 5.0
	for _, badSchema := range []Schema{
		{Type: "string", MinLength: &neg},
		{Type: "string", MinLength: &small, MaxLength: &large},
		{Type: "integer", Minimum: &minF, Maximum: &maxF},
		{Type: "string", Enum: []any{123}},
		{Type: "integer", Default: 1.5},
		{Type: "string", Enum: []any{"a", "b"}, Default: "c"},
	} {
		if err := ValidateSchema(badSchema); err == nil {
			t.Fatalf("invalid schema accepted: %+v", badSchema)
		}
	}
}
