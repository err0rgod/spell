package awscli

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Fixture file names inside the fixture directory.
const (
	metaFileName   = "meta.json"
	modelFileName  = "models.json.gz"
	botocoreSubdir = "service-2.json.gz"
	examplesFile   = "examples-1.json"
	paginatorsFile = "paginators-1.json"
)

// Documentation bounds applied while pruning botocore models. Operation
// documentation feeds the entry explanation and summaries; member
// documentation feeds flag descriptions, so it is bounded tighter.
const (
	opDocLimit      = 1200
	memberDocLimit  = 400
	exampleDocLimit = 300
)

// FixtureMeta is the content of fixtures/meta.json. It records the tool
// identity, the pinned upstream source, and the versions that produced the
// pruned model fixture.
type FixtureMeta struct {
	Tool            string `json:"tool"`
	Name            string `json:"name"`
	Version         string `json:"version"`
	BotocoreVersion string `json:"botocore_version"`
	AWSCliVersion   string `json:"aws_cli_version"`
	SourceRef       string `json:"source_ref"`
	Notes           string `json:"notes,omitempty"`
}

// FixtureExample is one example from examples-1.json. Input preserves the
// documented parameter values so Index can render grounded command lines.
type FixtureExample struct {
	Description string         `json:"description,omitempty"`
	Title       string         `json:"title,omitempty"`
	Input       map[string]any `json:"input,omitempty"`
}

// FixtureOperation is one pruned operation. InputShape names a structure in
// the service shape table; Paginated marks operations that accept the
// paginator-driven global options --max-items, --page-size, and --no-paginate.
type FixtureOperation struct {
	Documentation string           `json:"documentation,omitempty"`
	InputShape    string           `json:"input_shape,omitempty"`
	Paginated     bool             `json:"paginated,omitempty"`
	Examples      []FixtureExample `json:"examples,omitempty"`
}

// FixtureMember is one member of an input structure shape. Required is
// resolved against the shape required list at fixture build time so Index
// stays simple. Enum, when present, comes from the referenced shape.
type FixtureMember struct {
	Type          string   `json:"type"`
	Required      bool     `json:"required,omitempty"`
	Documentation string   `json:"documentation,omitempty"`
	Enum          []string `json:"enum,omitempty"`
}

// FixtureShape is an input structure shape with its pruned members.
type FixtureShape struct {
	Members map[string]FixtureMember `json:"members"`
}

// FixtureService is one pruned botocore service model.
type FixtureService struct {
	Name       string                      `json:"name"`
	APIVersion string                      `json:"api_version"`
	Operations map[string]FixtureOperation `json:"operations"`
	Shapes     map[string]FixtureShape     `json:"shapes,omitempty"`
}

// Fixture is the pruned fixture document stored as models.json.gz. Maps are
// marshaled by encoding/json with sorted keys, so the compressed bytes are
// deterministic for a given botocore data tree.
type Fixture struct {
	Services map[string]FixtureService `json:"services"`
}

// botocoreTypeMap maps botocore shape types to flag type names used in the
// spellbook. Unknown types fall back to "structure", which is the only
// remaining botocore category with members.
var botocoreTypeMap = map[string]string{
	"string":    "string",
	"integer":   "int",
	"long":      "int",
	"double":    "float",
	"float":     "float",
	"boolean":   "bool",
	"timestamp": "timestamp",
	"blob":      "blob",
	"list":      "list",
	"map":       "map",
	"structure": "structure",
}

// LoadFixtureMeta reads and validates fixtures/meta.json.
func LoadFixtureMeta(fixtureDir string) (FixtureMeta, error) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, metaFileName))
	if err != nil {
		return FixtureMeta{}, fmt.Errorf("awscli: read fixture meta: %w", err)
	}
	var meta FixtureMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return FixtureMeta{}, fmt.Errorf("awscli: parse fixture meta: %w", err)
	}
	if meta.Tool == "" || meta.Name == "" {
		return FixtureMeta{}, fmt.Errorf("awscli: fixture meta missing tool or name")
	}
	return meta, nil
}

// LoadFixture reads and decodes the pruned models.json.gz fixture.
func LoadFixture(fixtureDir string) (*Fixture, error) {
	f, err := os.Open(filepath.Join(fixtureDir, modelFileName))
	if err != nil {
		return nil, fmt.Errorf("awscli: open fixture models: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("awscli: read fixture gzip stream: %w", err)
	}
	defer gz.Close()
	var fixture Fixture
	if err := json.NewDecoder(gz).Decode(&fixture); err != nil {
		return nil, fmt.Errorf("awscli: decode fixture models: %w", err)
	}
	return &fixture, nil
}

// buildFixture prunes a botocore data directory into a Fixture. It keeps, per
// service, the newest API version that ships service-2.json.gz, the service
// display name, every operation with cleaned documentation, its input shape
// members (type, required, cleaned documentation, enum), pagination
// information, and pruned examples. Output shapes, waiters, retry, endpoint
// rules, and paginator configuration are dropped. The paginated flag is kept
// because the AWS CLI only accepts --max-items and --page-size on paginated
// operations, and flag data must stay accurate.
func buildFixture(ctx context.Context, botocoreDir string, logf func(format string, args ...any)) (*Fixture, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	entries, err := os.ReadDir(botocoreDir)
	if err != nil {
		return nil, fmt.Errorf("awscli: scan botocore data dir: %w", err)
	}
	fixture := &Fixture{Services: map[string]FixtureService{}}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() {
			continue
		}
		serviceID := entry.Name()
		apiVersion, err := newestAPIVersion(filepath.Join(botocoreDir, serviceID))
		if err != nil {
			return nil, err
		}
		if apiVersion == "" {
			continue
		}
		svc, err := pruneService(ctx, botocoreDir, serviceID, apiVersion)
		if err != nil {
			return nil, err
		}
		if svc == nil {
			logf("awscli: skipping %s: no operations", serviceID)
			continue
		}
		fixture.Services[serviceID] = *svc
	}
	if len(fixture.Services) == 0 {
		return nil, fmt.Errorf("awscli: no botocore services found under %s", botocoreDir)
	}
	return fixture, nil
}

// newestAPIVersion returns the newest API version directory under serviceDir
// that contains service-2.json.gz. Botocore API versions are date strings
// such as 2006-03-01, so lexicographic order matches chronological order.
// It returns an empty string when the service ships no models.
func newestAPIVersion(serviceDir string) (string, error) {
	versions, err := os.ReadDir(serviceDir)
	if err != nil {
		return "", fmt.Errorf("awscli: scan service dir %s: %w", serviceDir, err)
	}
	names := make([]string, 0, len(versions))
	for _, v := range versions {
		if v.IsDir() {
			names = append(names, v.Name())
		}
	}
	// Sort descending so the first match is the newest version.
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, v := range names {
		if _, err := os.Stat(filepath.Join(serviceDir, v, botocoreSubdir)); err == nil {
			return v, nil
		}
	}
	return "", nil
}

// pruneService reads one service model and prunes it to what Index needs.
// It returns nil when the service exposes no operations.
func pruneService(ctx context.Context, botocoreDir, serviceID, apiVersion string) (*FixtureService, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	versionDir := filepath.Join(botocoreDir, serviceID, apiVersion)
	model, err := readServiceModel(filepath.Join(versionDir, botocoreSubdir))
	if err != nil {
		return nil, err
	}
	rawOps, ok := model["operations"].(map[string]any)
	if !ok || len(rawOps) == 0 {
		return nil, nil
	}
	meta, _ := model["metadata"].(map[string]any)
	rawShapes, _ := model["shapes"].(map[string]any)

	svc := &FixtureService{
		Name:       serviceName(meta),
		APIVersion: apiVersion,
		Operations: make(map[string]FixtureOperation, len(rawOps)),
		Shapes:     map[string]FixtureShape{},
	}

	// Resolve the set of input shapes referenced by operations, so the
	// service shape table only carries structures Index will read.
	inputShapes := make(map[string]struct{}, len(rawOps))
	for _, raw := range rawOps {
		op, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		input, _ := op["input"].(map[string]any)
		shapeName, _ := input["shape"].(string)
		if shapeName != "" {
			inputShapes[shapeName] = struct{}{}
		}
	}

	for shapeName := range inputShapes {
		shape, err := pruneShape(rawShapes, shapeName)
		if err != nil {
			return nil, fmt.Errorf("awscli: %s %s: %w", serviceID, apiVersion, err)
		}
		if shape != nil {
			svc.Shapes[shapeName] = *shape
		}
	}

	paginated := readPaginatedOperations(versionDir)
	for opName, raw := range rawOps {
		op, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		input, _ := op["input"].(map[string]any)
		shapeName, _ := input["shape"].(string)
		fo := FixtureOperation{
			Documentation: cleanDoc(stringField(op, "documentation"), opDocLimit),
			InputShape:    shapeName,
			Paginated:     paginated[opName],
		}
		svc.Operations[opName] = fo
	}
	if len(svc.Operations) == 0 {
		return nil, nil
	}

	examples, err := pruneExamples(ctx, versionDir, svc.Operations)
	if err != nil {
		return nil, err
	}
	for opName, exs := range examples {
		fo := svc.Operations[opName]
		fo.Examples = exs
		svc.Operations[opName] = fo
	}
	return svc, nil
}

// readServiceModel loads one gzipped botocore service-2.json model.
func readServiceModel(path string) (map[string]any, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("awscli: open %s: %w", path, err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("awscli: gunzip %s: %w", path, err)
	}
	defer gz.Close()
	var model map[string]any
	if err := json.NewDecoder(gz).Decode(&model); err != nil {
		return nil, fmt.Errorf("awscli: decode %s: %w", path, err)
	}
	return model, nil
}

// serviceName picks the best display name from service metadata. The long
// description is preferred, with the full service name as fallback.
func serviceName(meta map[string]any) string {
	if meta == nil {
		return ""
	}
	if s := stringField(meta, "description"); s != "" {
		return s
	}
	return stringField(meta, "serviceFullName")
}

// pruneShape converts one botocore shape into pruned members. Only structure
// shapes yield member tables; other input shapes (rare) yield nil.
func pruneShape(rawShapes map[string]any, shapeName string) (*FixtureShape, error) {
	raw, ok := rawShapes[shapeName].(map[string]any)
	if !ok {
		return nil, nil
	}
	if stringField(raw, "type") != "structure" {
		return nil, nil
	}
	rawMembers, _ := raw["members"].(map[string]any)
	shape := &FixtureShape{Members: make(map[string]FixtureMember, len(rawMembers))}
	required := requiredSet(raw)
	for memberName, rawMember := range rawMembers {
		member, _ := rawMember.(map[string]any)
		refName, _ := member["shape"].(string)
		ref, _ := rawShapes[refName].(map[string]any)
		refType := ""
		if ref != nil {
			refType = stringField(ref, "type")
		}
		_, isRequired := required[memberName]
		fm := FixtureMember{
			Type:          mapType(refType),
			Required:      isRequired,
			Documentation: cleanDoc(memberDoc(member, ref), memberDocLimit),
			Enum:          enumValues(ref),
		}
		shape.Members[memberName] = fm
	}
	if len(shape.Members) == 0 {
		return nil, nil
	}
	return shape, nil
}

// memberDoc prefers the member documentation and falls back to the
// documentation of the referenced shape, which botocore uses when the member
// carries no text of its own.
func memberDoc(member, ref map[string]any) string {
	if s := stringField(member, "documentation"); s != "" {
		return s
	}
	if ref != nil {
		return stringField(ref, "documentation")
	}
	return ""
}

// requiredSet reads the required member list of a structure shape.
func requiredSet(shape map[string]any) map[string]struct{} {
	out := map[string]struct{}{}
	list, _ := shape["required"].([]any)
	for _, v := range list {
		if s, ok := v.(string); ok {
			out[s] = struct{}{}
		}
	}
	return out
}

// enumValues returns the enum list of a referenced shape.
func enumValues(ref map[string]any) []string {
	if ref == nil {
		return nil
	}
	list, _ := ref["enum"].([]any)
	if len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// mapType maps a botocore shape type to a spellbook flag type name.
func mapType(botocoreType string) string {
	if t, ok := botocoreTypeMap[botocoreType]; ok {
		return t
	}
	return "structure"
}

// stringField reads a string field from a decoded JSON object.
func stringField(obj map[string]any, key string) string {
	v, _ := obj[key].(string)
	return v
}

// readPaginatedOperations returns the operation names listed in the service
// paginators-1.json file. Only the names are used; the paginator document
// itself is not kept in the fixture.
func readPaginatedOperations(versionDir string) map[string]bool {
	out := map[string]bool{}
	data, err := os.ReadFile(filepath.Join(versionDir, paginatorsFile))
	if err != nil {
		return out
	}
	var doc struct {
		Pagination map[string]json.RawMessage `json:"pagination"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return out
	}
	for name := range doc.Pagination {
		out[name] = true
	}
	return out
}

// pruneExamples reads examples-1.json for a service and returns cleaned
// examples for known operations, bounded to a small number per operation.
func pruneExamples(ctx context.Context, versionDir string, ops map[string]FixtureOperation) (map[string][]FixtureExample, error) {
	data, err := os.ReadFile(filepath.Join(versionDir, examplesFile))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("awscli: read %s: %w", examplesFile, err)
	}
	var doc struct {
		Examples map[string][]struct {
			Input       map[string]any `json:"input"`
			Description string         `json:"description"`
			Title       string         `json:"title"`
		} `json:"examples"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		// Examples are supplementary; a malformed file must not fail the
		// whole fixture build.
		return nil, nil
	}
	out := make(map[string][]FixtureExample, len(doc.Examples))
	for opName, items := range doc.Examples {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, ok := ops[opName]; !ok {
			continue
		}
		for _, item := range items {
			out[opName] = append(out[opName], FixtureExample{
				Description: cleanDoc(item.Description, exampleDocLimit),
				Title:       cleanDoc(item.Title, exampleDocLimit),
				Input:       item.Input,
			})
		}
	}
	return out, nil
}

// WriteFixtures atomically writes meta.json and models.json.gz under
// fixtureDir. The model document is marshaled with sorted keys and no
// timestamps, and gzip metadata fields are left empty, so repeated builds
// over identical botocore data produce identical bytes.
func WriteFixtures(fixtureDir string, meta FixtureMeta, fixture *Fixture) error {
	if fixture == nil || len(fixture.Services) == 0 {
		return fmt.Errorf("awscli: refusing to write an empty fixture")
	}
	if meta.Tool == "" || meta.Name == "" {
		return fmt.Errorf("awscli: fixture meta missing tool or name")
	}
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		return fmt.Errorf("awscli: create fixture dir: %w", err)
	}
	modelJSON, err := json.Marshal(fixture)
	if err != nil {
		return fmt.Errorf("awscli: marshal fixture: %w", err)
	}
	if err := writeGzipAtomic(filepath.Join(fixtureDir, modelFileName), modelJSON); err != nil {
		return err
	}
	metaJSON, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("awscli: marshal meta: %w", err)
	}
	return writeFileAtomic(filepath.Join(fixtureDir, metaFileName), append(metaJSON, '\n'))
}

// writeGzipAtomic gzips data at best compression and installs it atomically.
func writeGzipAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".awscli-fixture-*.gz")
	if err != nil {
		return fmt.Errorf("awscli: create temp fixture: %w", err)
	}
	tmpPath := tmp.Name()
	gz, err := gzip.NewWriterLevel(tmp, gzip.BestCompression)
	if err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("awscli: gzip writer: %w", err)
	}
	// Name and ModTime stay zero so the archive bytes are deterministic.
	if _, err := gz.Write(data); err != nil {
		gz.Close()
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("awscli: gzip fixture: %w", err)
	}
	if err := gz.Close(); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("awscli: finish gzip: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("awscli: close temp fixture: %w", err)
	}
	return installFile(tmpPath, path)
}

// writeFileAtomic writes data to path via a temp file and rename.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".awscli-meta-*.json")
	if err != nil {
		return fmt.Errorf("awscli: create temp meta: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("awscli: write temp meta: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("awscli: close temp meta: %w", err)
	}
	return installFile(tmpPath, path)
}

// installFile moves tmpPath onto path, tolerating Windows rename semantics.
func installFile(tmpPath, path string) error {
	if err := os.Rename(tmpPath, path); err == nil {
		return nil
	}
	// Windows cannot rename over an existing file; remove and retry once.
	os.Remove(path)
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("awscli: install %s: %w", filepath.Base(path), err)
	}
	return nil
}

// botocoreSiteRoot returns the site-packages root above a botocore data
// directory, where the dist-info metadata used for version probing lives.
// It returns an empty string when the layout does not match.
func botocoreSiteRoot(botocoreDir string) string {
	pkgDir := filepath.Dir(botocoreDir) // <site-packages>/botocore
	if !strings.EqualFold(filepath.Base(pkgDir), "botocore") {
		return ""
	}
	return filepath.Dir(pkgDir)
}
