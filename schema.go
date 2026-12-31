package pluginsdk

import (
	"encoding/json"
	"fmt"
	"math"
	"path"
	"reflect"
	"regexp"
	"strings"
)

var identifier = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
var semver = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

func parseSemver(version string) []string {
	parts := semver.FindStringSubmatch(version)
	if parts == nil {
		return nil
	}
	metadata := ""
	if _, after, ok := strings.Cut(version, "+"); ok {
		metadata = after
	}
	if !validIdentifiers(parts[4], true) || !validIdentifiers(metadata, false) {
		return nil
	}
	return parts
}

func validIdentifiers(section string, prerelease bool) bool {
	if section == "" {
		return true
	}
	for id := range strings.SplitSeq(section, ".") {
		if id == "" || prerelease && numericIdentifier(id) && len(id) > 1 && id[0] == '0' {
			return false
		}
	}
	return true
}

func numericIdentifier(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func compareNumericIdentifiers(a, b string) int {
	if len(a) < len(b) || len(a) == len(b) && a < b {
		return -1
	}
	if len(a) > len(b) || a > b {
		return 1
	}
	return 0
}

func compareVersions(a, b string) (int, error) {
	am, bm := parseSemver(a), parseSemver(b)
	if am == nil || bm == nil {
		return 0, fmt.Errorf("invalid semantic version")
	}
	for i := 1; i <= 3; i++ {
		if cmp := compareNumericIdentifiers(am[i], bm[i]); cmp != 0 {
			return cmp, nil
		}
	}
	return comparePrerelease(am[4], bm[4]), nil
}

func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] == bs[i] {
			continue
		}
		return comparePrereleasePart(as[i], bs[i])
	}
	if len(as) < len(bs) {
		return -1
	}
	return 1
}

func comparePrereleasePart(a, b string) int {
	an, bn := numericIdentifier(a), numericIdentifier(b)
	if an && bn {
		return compareNumericIdentifiers(a, b)
	}
	if an {
		return -1
	}
	if bn || a > b {
		return 1
	}
	return -1
}

func parseVersionComparator(term string) (string, string) {
	for _, prefix := range []string{">=", "<=", ">", "<", "="} {
		if after, ok := strings.CutPrefix(term, prefix); ok {
			return prefix, after
		}
	}
	return "=", term
}

// VersionMatches accepts exact, wildcard and whitespace-separated comparators (AND), with || alternatives.
func VersionMatches(version, constraint string) bool {
	if parseSemver(version) == nil || ValidateVersionConstraint(constraint) != nil {
		return false
	}
	for alt := range strings.SplitSeq(constraint, "||") {
		if alternativeMatches(version, alt) {
			return true
		}
	}
	return false
}

func alternativeMatches(version, alt string) bool {
	fields := strings.Fields(strings.TrimSpace(alt))
	for _, term := range fields {
		if !comparatorMatches(version, term) {
			return false
		}
	}
	return true
}

func comparatorMatches(version, term string) bool {
	if term == "*" {
		return true
	}
	op, target := parseVersionComparator(term)
	cmp, err := compareVersions(version, target)
	if err != nil {
		return false
	}
	switch op {
	case ">=":
		return cmp >= 0
	case "<=":
		return cmp <= 0
	case ">":
		return cmp > 0
	case "<":
		return cmp < 0
	default:
		return cmp == 0
	}
}

// ValidateVersionConstraint accepts the same bounded comparator grammar as VersionMatches.
func ValidateVersionConstraint(constraint string) error {
	if len(constraint) == 0 || len(constraint) > 256 {
		return fmt.Errorf("invalid version constraint")
	}
	for alternative := range strings.SplitSeq(constraint, "||") {
		fields := strings.Fields(strings.TrimSpace(alternative))
		if len(fields) == 0 || len(fields) > 16 {
			return fmt.Errorf("invalid version constraint")
		}
		for _, term := range fields {
			if term == "*" {
				continue
			}
			_, target := parseVersionComparator(term)
			if parseSemver(target) == nil {
				return fmt.Errorf("invalid version constraint")
			}
		}
	}
	return nil
}

func SupportsPlatform(m Manifest, os, arch string) bool {
	for _, p := range m.Platforms {
		if p.OS == os && p.Arch == arch {
			return true
		}
	}
	return false
}

func ValidateManifest(m Manifest) error {
	if err := validateManifestHeader(m); err != nil {
		return err
	}
	typesByID, err := validateServerTypes(m)
	if err != nil {
		return err
	}
	bindings, err := validateProviderBindings(m.ProviderBindings)
	if err != nil {
		return err
	}
	operations, err := validateOperations(m.Operations)
	if err != nil {
		return err
	}
	return validateUIContributions(m, typesByID, bindings, operations)
}

func validateManifestHeader(m Manifest) error {
	if m.SchemaVersion != SchemaVersion || m.ProtocolMajor != ProtocolMajor {
		return fmt.Errorf("unsupported manifest/protocol version")
	}
	if !identifier.MatchString(m.ID) || m.Name == "" || parseSemver(m.Version) == nil {
		return fmt.Errorf("invalid plugin identity/version")
	}
	if err := ValidateVersionConstraint(m.NaviServerRange); err != nil {
		return fmt.Errorf("invalid daemon compatibility range: %w", err)
	}
	if !safeRelativePath(m.EntryPoint) {
		return fmt.Errorf("invalid entrypoint")
	}
	if m.Icon != "" && (!safeIconPath(m.Icon) || m.Icon == m.EntryPoint) {
		return fmt.Errorf("invalid manifest icon path")
	}
	if err := validatePlatforms(m.Platforms); err != nil {
		return err
	}
	if len(m.Types) == 0 && len(m.ProviderBindings) == 0 {
		return fmt.Errorf("missing server types or provider bindings")
	}
	if m.PluginConfiguration != nil {
		if m.PluginConfiguration.Type != "object" {
			return fmt.Errorf("plugin configuration must be an object schema")
		}
		if err := ValidateSchema(*m.PluginConfiguration); err != nil {
			return fmt.Errorf("plugin configuration: %w", err)
		}
	}
	return nil
}

func validatePlatforms(platforms []Platform) error {
	if len(platforms) == 0 {
		return fmt.Errorf("missing platforms")
	}
	for _, p := range platforms {
		if !identifier.MatchString(p.OS) || !identifier.MatchString(p.Arch) {
			return fmt.Errorf("invalid platform os/arch")
		}
	}
	return nil
}

func validateServerTypes(m Manifest) (map[string]ServerType, error) {
	typesByID := make(map[string]ServerType, len(m.Types))
	for _, t := range m.Types {
		if !identifier.MatchString(t.ID) || t.Name == "" {
			return nil, fmt.Errorf("invalid server type")
		}
		if _, dup := typesByID[t.ID]; dup {
			return nil, fmt.Errorf("duplicate server type")
		}
		if t.Icon != "" && (!safeIconPath(t.Icon) || t.Icon == m.EntryPoint) {
			return nil, fmt.Errorf("invalid server type icon path")
		}
		typesByID[t.ID] = t
		if err := ValidateSchema(t.Configuration); err != nil {
			return nil, fmt.Errorf("type %s: %w", t.ID, err)
		}
		if err := ValidatePortAllocations(t); err != nil {
			return nil, fmt.Errorf("type %s: %w", t.ID, err)
		}
		if err := ValidateMetricDescriptors(t.Capabilities.Metrics); err != nil {
			return nil, fmt.Errorf("type %s: %w", t.ID, err)
		}
	}
	return typesByID, nil
}

func validateProviderBindings(providerBindings []TypeBinding) (map[string]TypeBinding, error) {
	bindings := make(map[string]TypeBinding, len(providerBindings))
	for _, binding := range providerBindings {
		if err := validateProviderBinding(binding); err != nil {
			return nil, err
		}
		if _, duplicate := bindings[binding.TypeID]; duplicate {
			return nil, fmt.Errorf("duplicate recipe provider binding")
		}
		bindings[binding.TypeID] = binding
	}
	return bindings, nil
}

func validateProviderBinding(binding TypeBinding) error {
	if !strings.HasPrefix(binding.TypeID, "recipe.") || !identifier.MatchString(binding.TypeID) || len(binding.TypeID) <= len("recipe.") {
		return fmt.Errorf("invalid recipe provider binding")
	}
	if ValidateVersionConstraint(binding.RecipeVersionRange) != nil {
		return fmt.Errorf("invalid recipe provider binding")
	}
	if binding.Capabilities.Console || binding.Capabilities.Files || binding.Capabilities.Backups {
		return fmt.Errorf("invalid recipe provider binding")
	}
	return ValidateMetricDescriptors(binding.Capabilities.Metrics)
}

func validateOperations(ops []OperationDescriptor) (map[string]OperationDescriptor, error) {
	operations := make(map[string]OperationDescriptor, len(ops))
	for _, op := range ops {
		if !identifier.MatchString(op.Method) {
			return nil, fmt.Errorf("invalid operation method")
		}
		if _, duplicate := operations[op.Method]; duplicate {
			return nil, fmt.Errorf("duplicate operation method")
		}
		if err := validateOperationPermission(op); err != nil {
			return nil, err
		}
		operations[op.Method] = op
	}
	return operations, nil
}

func validateOperationPermission(op OperationDescriptor) error {
	switch op.Scope {
	case "global", "create":
		if op.Permission != "admin" {
			return fmt.Errorf("global operations require admin permission")
		}
	case "server":
		if op.Permission != "console" && op.Permission != "power" {
			return fmt.Errorf("invalid server operation permission")
		}
	default:
		return fmt.Errorf("invalid operation scope")
	}
	return nil
}

func validateUIContributions(m Manifest, typesByID map[string]ServerType, bindings map[string]TypeBinding, operations map[string]OperationDescriptor) error {
	contributions := make(map[string]bool, len(m.UI))
	creationTypes := map[string]bool{}
	for _, ui := range m.UI {
		if !identifier.MatchString(ui.ID) || ui.Title == "" || contributions[ui.ID] {
			return fmt.Errorf("invalid/duplicate contribution")
		}
		for locale, label := range ui.Titles {
			if strings.TrimSpace(locale) == "" || strings.TrimSpace(label) == "" {
				return fmt.Errorf("invalid contribution localized title")
			}
		}
		contributions[ui.ID] = true
		if err := validateUIContribution(ui, m.EntryPoint, typesByID, bindings, operations, creationTypes); err != nil {
			return err
		}
	}
	return nil
}

func validateUIContribution(ui UIContribution, entryPoint string, typesByID map[string]ServerType, bindings map[string]TypeBinding, operations map[string]OperationDescriptor, creationTypes map[string]bool) error {
	if ui.Scope != "global" && ui.Scope != "server" && ui.Scope != "create" {
		return fmt.Errorf("invalid contribution scope")
	}
	switch ui.Placement {
	case "", "after:overview", "after:console", "after:files", "after:addons", "end":
	default:
		return fmt.Errorf("invalid contribution placement")
	}
	if ui.Icon != "" && !identifier.MatchString(ui.Icon) {
		return fmt.Errorf("invalid contribution icon")
	}
	if err := validateUIServerTypeAndCapabilities(ui, typesByID, bindings); err != nil {
		return err
	}
	if ui.Scope == "create" {
		if ui.TypeID == "" {
			return fmt.Errorf("creation contribution requires server type")
		}
		if creationTypes[ui.TypeID] {
			return fmt.Errorf("duplicate creation contribution for server type")
		}
		creationTypes[ui.TypeID] = true
	}
	if err := validateUIResources(ui, entryPoint); err != nil {
		return err
	}
	return validateUIOperations(ui, operations)
}

func validateUIServerTypeAndCapabilities(ui UIContribution, typesByID map[string]ServerType, bindings map[string]TypeBinding) error {
	if ui.TypeID == "" {
		if len(ui.RequiresCapabilities) != 0 {
			return fmt.Errorf("capability-bound contribution requires a server type")
		}
		return nil
	}
	if ui.Scope != "server" && ui.Scope != "create" {
		return fmt.Errorf("unknown contribution server type")
	}
	capabilities, ok := resolveContributionCapabilities(ui.TypeID, typesByID, bindings)
	if !ok {
		return fmt.Errorf("unknown contribution server type")
	}
	required := map[string]bool{}
	for _, capability := range ui.RequiresCapabilities {
		if required[capability] || !SupportsCapability(capabilities, capability) {
			return fmt.Errorf("invalid or unavailable UI capability requirement")
		}
		required[capability] = true
	}
	return nil
}

func resolveContributionCapabilities(typeID string, typesByID map[string]ServerType, bindings map[string]TypeBinding) (Capabilities, bool) {
	if binding, ok := bindings[typeID]; ok {
		return binding.Capabilities, true
	}
	if serverType, ok := typesByID[typeID]; ok {
		return serverType.Capabilities, true
	}
	return Capabilities{}, false
}

func validateUIResources(ui UIContribution, entryPoint string) error {
	resources := append([]string{ui.Path}, ui.Resources...)
	for _, resource := range resources {
		if !safeRelativePath(resource) || resource == entryPoint || resource == "manifest.json" {
			return fmt.Errorf("invalid/private UI resource")
		}
		if hasDotPathSegment(resource) {
			return fmt.Errorf("private UI resource forbidden")
		}
	}
	return nil
}

func validateUIOperations(ui UIContribution, operations map[string]OperationDescriptor) error {
	listed := map[string]bool{}
	for _, method := range ui.Operations {
		op, ok := operations[method]
		if !ok || op.Scope != ui.Scope || listed[method] {
			return fmt.Errorf("undeclared/duplicate/mismatched contribution operation")
		}
		listed[method] = true
	}
	return nil
}

// ValidatePortAllocations checks the manifest-owned mapping from core-allocated
// endpoints to server configuration. A nil declaration remains valid for
// legacy manifests; new server creation rejects it at the core boundary.
func ValidatePortAllocations(t ServerType) error {
	seen := map[string]bool{}
	mappedKeys := map[string]bool{}
	allocationsByConfigKey := map[string][]PortAllocation{}
	controlKeys := map[string]bool{}

	for _, allocation := range t.PortAllocations {
		if err := validatePortAllocation(t, allocation, seen, mappedKeys, allocationsByConfigKey, controlKeys); err != nil {
			return err
		}
	}
	return validatePortAllocationConflicts(mappedKeys, controlKeys, allocationsByConfigKey)
}

func validatePortAllocation(t ServerType, allocation PortAllocation, seen, mappedKeys map[string]bool, allocationsByConfigKey map[string][]PortAllocation, controlKeys map[string]bool) error {
	if !identifier.MatchString(allocation.Name) || seen[allocation.Name] || (allocation.Protocol != "tcp" && allocation.Protocol != "udp") {
		return fmt.Errorf("invalid or duplicate port allocation")
	}
	seen[allocation.Name] = true
	dynamic := allocation.ConfigKey != ""
	if dynamic == (allocation.Port != 0) {
		return fmt.Errorf("port allocation must map one config key or one fixed port")
	}
	if !dynamic {
		if err := validateFixedPortAllocation(allocation); err != nil {
			return err
		}
	} else {
		if err := validateDynamicPortAllocation(t, allocation, mappedKeys, allocationsByConfigKey, controlKeys); err != nil {
			return err
		}
	}
	return validateAllocationHostAndWhen(t, allocation, controlKeys)
}

func validateFixedPortAllocation(allocation PortAllocation) error {
	if allocation.CountConfigKey != "" {
		return fmt.Errorf("port allocation must map one config key or one fixed port")
	}
	if allocation.Count < 0 || allocation.Count > 65535 {
		return fmt.Errorf("port allocation count must be 1..65535")
	}
	count := allocation.Count
	if count == 0 {
		count = 1
	}
	if allocation.Port < 1 || allocation.Port > 65535 || allocation.Port+count-1 > 65535 {
		return fmt.Errorf("fixed endpoint port must be 1..65535")
	}
	return nil
}

func validateDynamicPortAllocation(t ServerType, allocation PortAllocation, mappedKeys map[string]bool, allocationsByConfigKey map[string][]PortAllocation, controlKeys map[string]bool) error {
	property, ok := t.Configuration.Properties[allocation.ConfigKey]
	if !ok || (property.Type != "integer" && property.Type != "string") {
		return fmt.Errorf("port allocation config key must be a declared integer or string")
	}
	if property.Secret || len(property.Enum) != 0 {
		return fmt.Errorf("port allocation config key must be a non-secret, non-enum property")
	}
	mappedKeys[allocation.ConfigKey] = true
	allocationsByConfigKey[allocation.ConfigKey] = append(allocationsByConfigKey[allocation.ConfigKey], allocation)
	if allocation.CountConfigKey != "" {
		countProperty, ok := t.Configuration.Properties[allocation.CountConfigKey]
		if allocation.Count != 0 || !ok || countProperty.Type != "integer" || countProperty.Secret || allocation.CountConfigKey == allocation.ConfigKey {
			return fmt.Errorf("port allocation count key must be a declared integer")
		}
		controlKeys[allocation.CountConfigKey] = true
	} else if allocation.Count < 0 || allocation.Count > 65535 {
		return fmt.Errorf("port allocation count must be 1..65535")
	}
	if property.Type == "integer" && (allocation.Count > 1 || allocation.CountConfigKey != "") {
		return fmt.Errorf("integer port config keys can only allocate one port")
	}
	return nil
}

func validateAllocationHostAndWhen(t ServerType, allocation PortAllocation, controlKeys map[string]bool) error {
	if allocation.Host != "" && allocation.HostConfigKey != "" {
		return fmt.Errorf("port allocation cannot specify both host and host config key")
	}
	if allocation.HostConfigKey != "" {
		hostProperty, ok := t.Configuration.Properties[allocation.HostConfigKey]
		if !ok || hostProperty.Type != "string" || hostProperty.Secret || allocation.HostConfigKey == allocation.ConfigKey {
			return fmt.Errorf("port allocation host key must be a declared string")
		}
		controlKeys[allocation.HostConfigKey] = true
	}
	for key, value := range allocation.When {
		property, ok := t.Configuration.Properties[key]
		if !ok || !conditionMatchesSchema(property, value) || key == allocation.ConfigKey {
			return fmt.Errorf("port allocation condition must match a declared config property")
		}
		controlKeys[key] = true
	}
	return nil
}

func validatePortAllocationConflicts(mappedKeys, controlKeys map[string]bool, allocationsByConfigKey map[string][]PortAllocation) error {
	for key := range mappedKeys {
		if controlKeys[key] {
			return fmt.Errorf("port allocation config key %q cannot also control another allocation", key)
		}
		allocations := allocationsByConfigKey[key]
		for i := range allocations {
			for j := range i {
				if !portAllocationConditionsDisjoint(allocations[i].When, allocations[j].When) {
					return fmt.Errorf("port allocation config key %q is mapped by simultaneously active endpoints", key)
				}
			}
		}
	}
	return nil
}

func portAllocationConditionsDisjoint(left, right map[string]any) bool {
	for key, expected := range left {
		if other, ok := right[key]; ok && fmt.Sprint(expected) != fmt.Sprint(other) {
			return true
		}
	}
	return false
}

func conditionMatchesSchema(schema Schema, value any) bool {
	valid := false
	switch schema.Type {
	case "string":
		_, valid = value.(string)
	case "boolean":
		_, valid = value.(bool)
	case "integer":
		if n, ok := toFiniteFloat64(value); ok {
			valid = n == math.Trunc(n)
		}
	}
	if !valid {
		return false
	}
	if len(schema.Enum) == 0 {
		return true
	}
	for _, allowed := range schema.Enum {
		if fmt.Sprint(allowed) == fmt.Sprint(value) {
			return true
		}
	}
	return false
}

func safeRelativePath(p string) bool {
	return p != "" && p != "." && !path.IsAbs(p) && !strings.ContainsAny(p, "\\:") && path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../")
}

func hasDotPathSegment(p string) bool {
	for part := range strings.SplitSeq(p, "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

func safeIconPath(p string) bool {
	return safeRelativePath(p) && strings.HasSuffix(p, ".png") && p != "manifest.json" && !hasDotPathSegment(p)
}

func ValidateSchema(s Schema) error {
	if s.Secret && s.Default != nil {
		return fmt.Errorf("secret schema values cannot declare defaults")
	}
	if err := validateSchemaStructure(s); err != nil {
		return err
	}
	if err := validateSchemaBounds(s); err != nil {
		return err
	}
	return validateSchemaEnumAndDefault(s)
}

func validateSchemaStructure(s Schema) error {
	switch s.Section {
	case "", "gameplay", "performance":
	default:
		return fmt.Errorf("unsupported schema section %q", s.Section)
	}
	switch s.Type {
	case "object":
		for _, p := range s.Properties {
			if err := ValidateSchema(p); err != nil {
				return err
			}
		}
		for _, key := range s.Required {
			if _, ok := s.Properties[key]; !ok {
				return fmt.Errorf("required field %s not declared", key)
			}
		}
	case "array":
		if s.Items == nil {
			return fmt.Errorf("array items required")
		}
		return ValidateSchema(*s.Items)
	case "string", "number", "integer", "boolean":
	default:
		return fmt.Errorf("unsupported schema type %q", s.Type)
	}
	return nil
}

func validateSchemaBounds(s Schema) error {
	if s.MinLength != nil && *s.MinLength < 0 {
		return fmt.Errorf("minLength must be >= 0")
	}
	if s.MaxLength != nil && *s.MaxLength < 0 {
		return fmt.Errorf("maxLength must be >= 0")
	}
	if s.MinLength != nil && s.MaxLength != nil && *s.MinLength > *s.MaxLength {
		return fmt.Errorf("minLength cannot exceed maxLength")
	}
	if s.Minimum != nil && (math.IsNaN(*s.Minimum) || math.IsInf(*s.Minimum, 0)) {
		return fmt.Errorf("minimum must be finite")
	}
	if s.Maximum != nil && (math.IsNaN(*s.Maximum) || math.IsInf(*s.Maximum, 0)) {
		return fmt.Errorf("maximum must be finite")
	}
	if s.Minimum != nil && s.Maximum != nil && *s.Minimum > *s.Maximum {
		return fmt.Errorf("minimum cannot exceed maximum")
	}
	return nil
}

func validateSchemaEnumAndDefault(s Schema) error {
	if len(s.Enum) > 0 {
		enumSchema := s
		enumSchema.Enum = nil
		for i, item := range s.Enum {
			if err := validateValue(enumSchema, item, fmt.Sprintf("enum[%d]", i)); err != nil {
				return err
			}
		}
	}
	if s.Default != nil {
		if err := validateValue(s, s.Default, "default"); err != nil {
			return err
		}
	}
	return nil
}

func ValidateMetricDescriptors(metrics []MetricDescriptor) error {
	if len(metrics) > 64 {
		return fmt.Errorf("too many metric descriptors")
	}
	seen := map[string]bool{}
	for _, metric := range metrics {
		if !identifier.MatchString(metric.ID) || seen[metric.ID] || strings.TrimSpace(metric.Name) == "" || len(metric.Name) > 120 || len(metric.Unit) > 32 {
			return fmt.Errorf("invalid or duplicate metric descriptor")
		}
		switch metric.Type {
		case "number", "integer", "string", "boolean":
		default:
			return fmt.Errorf("invalid metric type")
		}
		seen[metric.ID] = true
	}
	return nil
}

func SupportsCapability(capabilities Capabilities, requirement string) bool {
	switch requirement {
	case "players":
		return capabilities.Players
	case "addons":
		return capabilities.Addons
	default:
		metricID, ok := strings.CutPrefix(requirement, "metric:")
		if !ok || !identifier.MatchString(metricID) {
			return false
		}
		for _, metric := range capabilities.Metrics {
			if metric.ID == metricID {
				return true
			}
		}
		return false
	}
}

func clone(v any) any { b, _ := json.Marshal(v); var out any; _ = json.Unmarshal(b, &out); return out }

func ApplyDefaults(s Schema, value map[string]any) map[string]any {
	v, _ := clone(value).(map[string]any)
	if v == nil {
		v = map[string]any{}
	}
	for k, p := range s.Properties {
		x, ok := v[k]
		if !ok && p.Default != nil {
			x = clone(p.Default)
			v[k] = x
		}
		if p.Type == "object" {
			if obj, ok := x.(map[string]any); ok {
				v[k] = ApplyDefaults(p, obj)
			}
		}
	}
	return v
}

func ValidateConfiguration(s Schema, v any) error { return validateValue(s, v, "configuration") }

func validateValue(s Schema, v any, path string) error {
	var err error
	switch s.Type {
	case "object":
		err = validateObjectValue(s, v, path)
	case "array":
		err = validateArrayValue(s, v, path)
	case "string":
		err = validateStringValue(s, v, path)
	case "boolean":
		if _, ok := v.(bool); !ok {
			err = invalidValueErr(path, s.Type)
		}
	case "number", "integer":
		err = validateNumericValue(s, v, path)
	default:
		err = invalidValueErr(path, s.Type)
	}
	if err != nil {
		return err
	}
	return validateEnumValue(s, v, path)
}

func invalidValueErr(path, schemaType string) error {
	return fmt.Errorf("%s: invalid %s value", path, schemaType)
}

func validateObjectValue(s Schema, v any, path string) error {
	obj, ok := v.(map[string]any)
	if !ok {
		return invalidValueErr(path, s.Type)
	}
	for _, key := range s.Required {
		if _, ok := obj[key]; !ok {
			return fmt.Errorf("%s.%s: required", path, key)
		}
	}
	for k, x := range obj {
		p, ok := s.Properties[k]
		if !ok {
			return fmt.Errorf("%s.%s: unknown field", path, k)
		}
		if err := validateValue(p, x, path+"."+k); err != nil {
			return err
		}
	}
	return nil
}

func validateArrayValue(s Schema, v any, path string) error {
	xs, ok := v.([]any)
	if !ok || s.Items == nil {
		return invalidValueErr(path, s.Type)
	}
	for i, x := range xs {
		if err := validateValue(*s.Items, x, fmt.Sprintf("%s[%d]", path, i)); err != nil {
			return err
		}
	}
	return nil
}

func validateStringValue(s Schema, v any, path string) error {
	x, ok := v.(string)
	if !ok {
		return invalidValueErr(path, s.Type)
	}
	n := len([]rune(x))
	if s.MinLength != nil && n < *s.MinLength || s.MaxLength != nil && n > *s.MaxLength {
		return invalidValueErr(path, s.Type)
	}
	return nil
}

func validateNumericValue(s Schema, v any, path string) error {
	n, ok := toFiniteFloat64(v)
	if !ok {
		return invalidValueErr(path, s.Type)
	}
	if s.Type == "integer" && n != math.Trunc(n) {
		return invalidValueErr(path, s.Type)
	}
	if s.Minimum != nil && n < *s.Minimum || s.Maximum != nil && n > *s.Maximum {
		return invalidValueErr(path, s.Type)
	}
	return nil
}

func validateEnumValue(s Schema, v any, path string) error {
	if len(s.Enum) == 0 {
		return nil
	}
	for _, allowed := range s.Enum {
		if valuesEqual(allowed, v) {
			return nil
		}
	}
	return invalidValueErr(path, s.Type)
}

func toFiniteFloat64(v any) (float64, bool) {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case float32:
		f = float64(n)
	case int:
		f = float64(n)
	case int8:
		f = float64(n)
	case int16:
		f = float64(n)
	case int32:
		f = float64(n)
	case int64:
		f = float64(n)
	case uint:
		f = float64(n)
	case uint8:
		f = float64(n)
	case uint16:
		f = float64(n)
	case uint32:
		f = float64(n)
	case uint64:
		f = float64(n)
	case json.Number:
		parsed, err := n.Float64()
		if err != nil {
			return 0, false
		}
		f = parsed
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func valuesEqual(left, right any) bool {
	if lf, lok := toFiniteFloat64(left); lok {
		if rf, rok := toFiniteFloat64(right); rok {
			return lf == rf
		}
		return false
	}
	return reflect.DeepEqual(left, right)
}

func RedactConfiguration(s Schema, value map[string]any) map[string]any {
	v, _ := redact(s, value).(map[string]any)
	return v
}

func redact(s Schema, v any) any {
	if s.Secret {
		return "[REDACTED]"
	}
	if obj, ok := v.(map[string]any); ok {
		out := map[string]any{}
		for k, x := range obj {
			if property, known := s.Properties[k]; known {
				out[k] = redact(property, x)
			}
		}
		return out
	}
	if arr, ok := v.([]any); ok && s.Items != nil {
		out := make([]any, len(arr))
		for i, x := range arr {
			out[i] = redact(*s.Items, x)
		}
		return out
	}
	return clone(v)
}
