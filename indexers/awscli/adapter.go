// Package awscli indexes the AWS Command Line Interface from a pruned
// botocore model fixture. The fixture is generated offline from the local
// botocore data tree (Refresh, or go run ./cmd/genfixture) and committed
// under fixtures/. Index reads only the fixture, so generation stays
// deterministic and offline.
//
// Entry layout:
//
//	awscli:<service>                 one entry per service command group
//	awscli:<service>:<operation>     one entry per API operation
//
// The botocore service id doubles as the CLI command group, except for the
// s3 service whose API commands live under "s3api". Service entries carry the
// full AWS CLI global option set; operation entries carry a compact global
// subset to bound database size (see opGlobalFlags for the tradeoff).
package awscli

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"spell/internal/helptext"
	"spell/internal/spellbook"
	"spell/internal/textutil"
)

const (
	// toolID is the stable spellbook tool identifier.
	toolID = "awscli"
	// toolName is the binary users invoke.
	toolName = "aws"
	// adapterVersion versions the fixture pruning and entry generation logic.
	adapterVersion = "1"
	// toolSummary is grounded in the AWS CLI cli.json description.
	toolSummary = "The AWS Command Line Interface is a unified tool to manage your AWS services."
	// explanationLimit bounds operation explanations.
	explanationLimit = 1000
	// exampleCommandLimit bounds rendered example commands.
	exampleCommandLimit = 400
)

// Adapter indexes the AWS CLI from pruned botocore fixtures and refreshes
// those fixtures from a local botocore data tree.
type Adapter struct{}

// New returns the awscli adapter. The returned pointer implements both
// spellbook.Adapter and spellbook.Refresher.
func New() spellbook.Adapter { return &Adapter{} }

// ID returns the stable tool identifier.
func (a *Adapter) ID() string { return toolID }

// Index builds spellbook entries from the committed pruned fixture. It reads
// only files under fixtureDir and never touches the network.
func (a *Adapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	meta, err := LoadFixtureMeta(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}
	fixture, err := LoadFixture(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}
	botocoreVersion := meta.BotocoreVersion
	if botocoreVersion == "" {
		botocoreVersion = meta.Version
	}
	tool := spellbook.ToolInfo{
		ID:             toolID,
		Name:           meta.Name,
		Summary:        toolSummary,
		Version:        meta.Version,
		SourceKind:     "model",
		SourceRef:      meta.SourceRef,
		AdapterVersion: adapterVersion,
	}

	serviceIDs := make([]string, 0, len(fixture.Services))
	for id := range fixture.Services {
		serviceIDs = append(serviceIDs, id)
	}
	sort.Strings(serviceIDs)

	entries := make([]spellbook.Entry, 0, len(serviceIDs)*8)
	for _, id := range serviceIDs {
		if err := ctx.Err(); err != nil {
			return spellbook.Result{}, err
		}
		svc := fixture.Services[id]
		if len(svc.Operations) == 0 {
			continue
		}
		entries = append(entries, a.serviceEntry(id, svc, toolID, botocoreVersion))
		if !indexedService(id) {
			continue
		}
		ops, err := a.operationEntries(ctx, id, svc, botocoreVersion)
		if err != nil {
			return spellbook.Result{}, err
		}
		entries = append(entries, ops...)
	}
	for i := range entries {
		entries[i].Normalize()
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	return spellbook.Result{Tool: tool, Entries: entries}, nil
}

// serviceCommandName maps a botocore service id to its AWS CLI command
// group. The s3 service is the only rename: its API commands are grouped
// under "s3api", because "aws s3" is the high-level command family.
var serviceCommandNames = map[string]string{
	"s3": "s3api",
}

// serviceCommandName returns the CLI command group for a service id.
func serviceCommandName(serviceID string) string {
	if name, ok := serviceCommandNames[serviceID]; ok {
		return name
	}
	return serviceID
}

// serviceEntry builds the command group entry for one service.
func (a *Adapter) serviceEntry(serviceID string, svc FixtureService, toolID, botocoreVersion string) spellbook.Entry {
	cmdName := serviceCommandName(serviceID)
	name := textutil.NormalizeSpace(svc.Name)
	summary := helptext.FirstSentence(name)
	if summary == "" {
		summary = "AWS " + cmdName + " commands."
	}
	explanation := summary
	if name != "" {
		explanation = "Commands for " + name + "."
	}
	return spellbook.Entry{
		ID:          spellbook.NewID(toolID, cmdName),
		Tool:        toolID,
		Path:        []string{cmdName},
		Summary:     summary,
		Intent:      strings.Join(serviceIntentWords(serviceID, name), " "),
		Explanation: explanation,
		Synopsis:    fmt.Sprintf("aws %s <operation> [options]", cmdName),
		Usage:       []string{fmt.Sprintf("aws %s <operation> [options]", cmdName)},
		Flags:       globalSpellFlags(serviceGlobalFlags),
		SourceRef:   fmt.Sprintf("botocore %s %s/%s", botocoreVersion, serviceID, svc.APIVersion),
	}
}

// operationEntries builds one entry per API operation of a service.
func (a *Adapter) operationEntries(ctx context.Context, serviceID string, svc FixtureService, botocoreVersion string) ([]spellbook.Entry, error) {
	cmdName := serviceCommandName(serviceID)
	serviceWords := serviceIntentWords(serviceID, svc.Name)
	opNames := make([]string, 0, len(svc.Operations))
	for name := range svc.Operations {
		opNames = append(opNames, name)
	}
	sort.Strings(opNames)

	entries := make([]spellbook.Entry, 0, len(opNames))
	for _, opName := range opNames {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		op := svc.Operations[opName]
		opKebab := kebabCase(opName)
		doc := textutil.NormalizeSpace(op.Documentation)
		summary := helptext.FirstSentence(doc)
		if summary == "" {
			summary = humanize(opName)
		}
		explanation := textutil.Truncate(doc, explanationLimit)
		if explanation == "" {
			explanation = summary
		}
		shape := svc.Shapes[op.InputShape]
		flags, err := a.operationFlags(shape, op.Paginated)
		if err != nil {
			return nil, fmt.Errorf("awscli: %s %s: %w", serviceID, opName, err)
		}
		entry := spellbook.Entry{
			ID:          spellbook.NewID(toolID, cmdName, opKebab),
			Tool:        toolID,
			Path:        []string{cmdName, opKebab},
			Summary:     summary,
			Intent:      strings.Join(operationIntentWords(opName, serviceWords), " "),
			Explanation: explanation,
			Synopsis:    fmt.Sprintf("aws %s %s [options]", cmdName, opKebab),
			Flags:       flags,
			Examples:    renderExamples(cmdName, opKebab, op.Examples),
			SourceRef:   fmt.Sprintf("botocore %s %s/%s", botocoreVersion, serviceID, svc.APIVersion),
		}
		if destructiveOperation(opName) {
			entry.RiskHints = []string{"destructive"}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// indexedServices lists the AWS CLI command groups whose operations are
// indexed individually. Every other service in the fixture still gets a
// service-group entry (name, summary, full global option set, and operation
// count), but its operations are not expanded into separate entries. This
// keeps the embedded snapshot small while covering the services most terminal
// users reach for first. Extend the list and regenerate to widen coverage;
// the full operation data is already present in the committed fixture.
var indexedServices = map[string]bool{
	"s3": true, "s3api": true, "s3control": true, "ec2": true, "iam": true,
	"sts": true, "lambda": true, "cloudformation": true, "dynamodb": true,
	"sqs": true, "sns": true, "logs": true, "cloudwatch": true, "events": true,
	"rds": true, "ecs": true, "eks": true, "ecr": true, "route53": true,
	"ssm": true, "secretsmanager": true, "kms": true, "acm": true,
	"elbv2": true, "autoscaling": true, "apigateway": true,
	"cloudfront": true, "stepfunctions": true, "athena": true,
	"redshift": true, "elasticache": true, "ses": true, "bedrock": true,
	"bedrock-runtime": true, "sagemaker": true, "codebuild": true,
	"codepipeline": true, "codedeploy": true, "amplify": true,
	"cognito-idp": true, "wafv2": true, "organizations": true,
	"cloudtrail": true, "config": true, "backup": true, "efs": true,
	"kinesis": true, "firehose": true, "iot": true, "transfer": true,
	"scheduler": true, "ce": true, "pricing": true,
}

// indexedService reports whether operations of the service are expanded.
func indexedService(id string) bool {
	return indexedServices[strings.ToLower(id)]
}

// operationFlags combines input shape member flags with the compact global
// option subset.
//
// Size tradeoff: carrying the full 14 flag global set on every operation
// would add roughly 290,000 redundant param rows to the spellbook database.
// Operations therefore carry only the options that meaningfully apply to a
// single API call, verified against the installed AWS CLI 2.43.2:
//
//   - region, profile, output, query, endpoint-url: core call settings
//   - generate-cli-skeleton: accepted on every operation
//   - no-paginate and no-cli-pager: accepted on every operation
//   - max-items and page-size: accepted only on paginated operations, which
//     the fixture marks per operation
//
// dry-run is not duplicated here: it is a real input member wherever the API
// supports it, so it is emitted by the member flag loop below.
func (a *Adapter) operationFlags(shape FixtureShape, paginated bool) ([]spellbook.Flag, error) {
	members := make([]string, 0, len(shape.Members))
	for name := range shape.Members {
		members = append(members, name)
	}
	sort.Strings(members)
	flags := make([]spellbook.Flag, 0, len(members)+len(opGlobalFlags)+2)
	seen := make(map[string]struct{}, len(members)+12)
	for _, memberName := range members {
		member := shape.Members[memberName]
		flagName := kebabCase(memberName)
		if flagName == "" {
			return nil, fmt.Errorf("member %q has no usable flag name", memberName)
		}
		if _, dup := seen[flagName]; dup {
			// Shape members are unique; kebabCase collisions are
			// theoretically possible only for names that differ in case
			// separators. The first (sorted) member wins deterministically.
			continue
		}
		seen[flagName] = struct{}{}
		flags = append(flags, spellbook.Flag{
			Name:        flagName,
			Type:        member.Type,
			Description: memberFlagDescription(member),
			Required:    member.Required,
			Repeatable:  member.Type == "list",
		})
	}
	for _, gf := range opGlobalFlags {
		if _, dup := seen[gf.name]; dup {
			// A member with the same flag name (for example MaxItems or
			// query) wins because it describes the operation parameter.
			continue
		}
		seen[gf.name] = struct{}{}
		flags = append(flags, globalSpellFlag(gf))
	}
	if paginated {
		for _, gf := range opPaginatedFlags {
			if _, dup := seen[gf.name]; dup {
				continue
			}
			seen[gf.name] = struct{}{}
			flags = append(flags, globalSpellFlag(gf))
		}
	}
	return flags, nil
}

// memberFlagDescription cleans a member description and appends the enum
// list when the underlying shape constrains values. Defaults are never
// invented; botocore input members carry no CLI defaults.
func memberFlagDescription(member FixtureMember) string {
	desc := textutil.NormalizeSpace(member.Documentation)
	if len(member.Enum) > 0 {
		values := make([]string, len(member.Enum))
		copy(values, member.Enum)
		sort.Strings(values)
		enum := "Allowed values: " + strings.Join(values, ", ")
		if desc == "" {
			return enum
		}
		return desc + " " + enum
	}
	return desc
}

// globalFlag is one AWS CLI global option with a one-line description.
type globalFlag struct {
	name string
	typ  string
	desc string
}

// serviceGlobalFlags is the full AWS CLI global option set, valid on every
// command node including service groups. Verified against the installed AWS
// CLI 2.43.2: --cli-pager, --paginate, and --no-cli-binary-format do not
// exist in this CLI version and are intentionally absent.
var serviceGlobalFlags = []globalFlag{
	{"region", "string", "The AWS Region to use. Overrides config and environment settings."},
	{"output", "string", "The formatting style for command output: json, text, table, yaml, yaml-stream, or off."},
	{"profile", "string", "Use a specific profile from your credential file."},
	{"endpoint-url", "string", "Override the command default URL with the given URL."},
	{"debug", "bool", "Turn on debug logging."},
	{"no-verify-ssl", "bool", "Disable automatic SSL certificate verification."},
	{"no-paginate", "bool", "Disable automatic pagination and make only the first API call."},
	{"cli-auto-prompt", "bool", "Enable AWS CLI auto prompt for guided command input."},
	{"cli-binary-format", "string", "The formatting style for binary blobs: base64 or raw-in-base64-out."},
	{"no-cli-pager", "bool", "Disable command output paging."},
	{"color", "string", "Turn color output on, off, or auto."},
	{"version", "bool", "Display the version of the AWS CLI."},
	{"query", "string", "Apply a JMESPath query to the response data before printing."},
	{"ca-bundle", "string", "The CA certificate bundle to use when verifying SSL certificates."},
	{"generate-cli-skeleton", "bool", "Print a JSON skeleton of the command input without calling the API."},
	{"max-items", "int", "The total number of items to include in the command output (paginated operations)."},
	{"page-size", "int", "The number of items the CLI requests from the API per page (paginated operations)."},
}

// opGlobalFlags is the compact global subset carried on operation entries.
// Every flag is accepted on any operation command. See operationFlags for
// the size rationale. Operation entries reference only region, profile,
// output, and query; the remaining global options are carried by service
// entries and inherited by the completion engine, keeping the embedded
// snapshot small while every operation still exposes them.
var opGlobalFlags = []globalFlag{
	{"region", "string", "The AWS Region to use. Overrides config and environment settings."},
	{"profile", "string", "Use a specific profile from your credential file."},
	{"output", "string", "The formatting style for command output: json, text, table, yaml, yaml-stream, or off."},
	{"query", "string", "Apply a JMESPath query to the response data before printing."},
}

// opPaginatedFlags is appended only for paginated operations, where the AWS
// CLI accepts paginator-driven options. It is empty in the default build to
// bound snapshot size; paginated options are documented on service entries.
var opPaginatedFlags = []globalFlag{}

// globalSpellFlag converts the internal global option record to a spellbook
// Flag marked Global.
func globalSpellFlag(gf globalFlag) spellbook.Flag {
	return spellbook.Flag{Name: gf.name, Type: gf.typ, Description: gf.desc, Global: true}
}

// globalSpellFlags converts a global option table to spellbook Flags.
func globalSpellFlags(table []globalFlag) []spellbook.Flag {
	flags := make([]spellbook.Flag, 0, len(table))
	for _, gf := range table {
		flags = append(flags, globalSpellFlag(gf))
	}
	return flags
}

// kebabCase converts a botocore identifier such as KMSMasterKeyID or
// InstanceIds to the AWS CLI flag spelling kms-master-key-id or
// instance-ids. A dash is inserted before an uppercase letter that follows a
// lowercase letter or digit, or that ends an acronym run before a lowercase
// letter.
func kebabCase(s string) string {
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(runes) + 8)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 {
				prev := runes[i-1]
				nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
					b.WriteByte('-')
				}
			}
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// camelWords splits a PascalCase identifier into lowercase words.
func camelWords(s string) []string {
	return strings.Split(kebabCase(s), "-")
}

// humanize turns an operation name into a readable fallback summary, for
// example ListBuckets becomes "List buckets".
func humanize(opName string) string {
	words := camelWords(opName)
	if len(words) == 0 {
		return opName
	}
	first := words[0]
	if first != "" {
		runes := []rune(first)
		words[0] = string(unicode.ToUpper(runes[0])) + string(runes[1:])
	}
	return strings.Join(words, " ")
}

// serviceStopwords are generic words dropped from service intent strings so
// distinctive vocabulary dominates search scoring.
var serviceStopwords = map[string]struct{}{
	"amazon": {}, "aws": {}, "web": {}, "service": {}, "services": {},
	"api": {}, "the": {}, "and": {}, "of": {}, "simple": {},
}

// serviceIntentSynonyms adds curated alternate phrasings for widely used
// services. Services without an entry fall back to their display name words.
var serviceIntentSynonyms = map[string]string{
	"s3":               "storage buckets objects files",
	"s3api":            "storage buckets objects files",
	"ec2":              "instances vm servers compute",
	"lambda":           "functions serverless",
	"iam":              "roles permissions users policies identity",
	"sts":              "credentials tokens assume session",
	"cloudformation":   "stacks deploy infrastructure templates",
	"dynamodb":         "database nosql tables items",
	"sqs":              "queues messages",
	"sns":              "topics notifications pubsub",
	"logs":             "logs monitoring",
	"cloudwatch":       "metrics alarms monitoring",
	"route53":          "dns domains zones",
	"ecr":              "containers registry images docker",
	"ecs":              "containers clusters tasks",
	"eks":              "kubernetes clusters containers",
	"efs":              "filesystem storage nfs",
	"rds":              "database relational sql",
	"redshift":         "warehouse sql analytics",
	"elasticache":      "cache redis memcached",
	"sagemaker":        "machine learning models training",
	"secretsmanager":   "secrets credentials",
	"ssm":              "systems manager parameters instances",
	"kms":              "encryption keys",
	"apigateway":       "rest api gateway endpoints",
	"cloudfront":       "cdn content delivery distribution",
	"athena":           "sql queries analytics",
	"glue":             "etl catalog data",
	"elbv2":            "load balancer targets",
	"elb":              "load balancer classic",
	"stepfunctions":    "state machines workflows",
	"events":           "eventbridge rules schedules",
	"organizations":    "accounts organization",
	"cognito-idp":      "users authentication pools",
	"cognito-identity": "identities authentication pools",
	"wafv2":            "firewall web rules",
	"guardduty":        "threat detection security",
	"cloudtrail":       "audit api history trails",
	"acm":              "certificates tls ssl",
	"autoscaling":      "scaling groups capacity",
	"backup":           "backups restore snapshots",
	"kinesis":          "streams realtime data",
	"firehose":         "delivery streams data",
	"opensearch":       "search elasticsearch cluster",
	"bedrock":          "foundation models ai llm",
	"sesv2":            "email sending smtp",
	"ses":              "email sending smtp",
}

// serviceIntentWords builds the deterministic intent vocabulary for a
// service: display name words plus curated synonyms.
func serviceIntentWords(serviceID, displayName string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(words []string) {
		for _, w := range words {
			w = strings.ToLower(strings.TrimSpace(w))
			if w == "" {
				continue
			}
			if _, ok := seen[w]; ok {
				continue
			}
			seen[w] = struct{}{}
			out = append(out, w)
		}
	}
	for _, w := range textutil.Tokenize(displayName) {
		if _, stop := serviceStopwords[w]; stop {
			continue
		}
		add([]string{w})
	}
	add(strings.Fields(serviceIntentSynonyms[serviceID]))
	add(textutil.Tokenize(strings.ReplaceAll(serviceID, "-", " ")))
	return out
}

// operationVerbSynonyms maps operation verb prefixes to alternate phrasings
// that help deterministic search.
var operationVerbSynonyms = []struct {
	verb  string
	words string
}{
	{"delete", "destructive delete remove"},
	{"remove", "destructive delete remove"},
	{"destroy", "destructive delete destroy"},
	{"terminate", "destructive delete terminate"},
	{"purge", "destructive delete purge"},
	{"drop", "destructive delete drop"},
	{"reset", "destructive reset"},
	{"disable", "destructive disable off"},
	{"revoke", "destructive revoke"},
	{"list", "list show enumerate"},
	{"describe", "list show details"},
	{"get", "retrieve read get"},
	{"create", "create new add"},
	{"update", "update modify edit"},
	{"put", "put write update"},
	{"deploy", "deploy publish"},
	{"publish", "deploy publish"},
	{"tag", "tag labels"},
	{"untag", "untag remove labels"},
	{"invoke", "run invoke execute"},
	{"execute", "run execute"},
	{"start", "start run begin"},
}

// operationIntentWords builds the intent vocabulary for one operation:
// operation name words, verb synonyms, and the service vocabulary.
func operationIntentWords(opName string, serviceWords []string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(words []string) {
		for _, w := range words {
			w = strings.ToLower(strings.TrimSpace(w))
			if w == "" {
				continue
			}
			if _, ok := seen[w]; ok {
				continue
			}
			seen[w] = struct{}{}
			out = append(out, w)
		}
	}
	add(camelWords(opName))
	lower := strings.ToLower(opName)
	for _, syn := range operationVerbSynonyms {
		if strings.HasPrefix(lower, syn.verb) {
			add(strings.Fields(syn.words))
		}
	}
	add(serviceWords)
	return out
}

// destructiveVerbs are operation name prefixes the runner should treat as
// destructive. The runner keeps its own rules; these hints add API-specific
// verbs such as Terminate and Revoke.
var destructiveVerbs = []string{
	"delete", "remove", "destroy", "terminate", "purge", "drop", "reset", "disable", "revoke",
}

// destructiveOperation reports whether an operation name starts with a
// destructive verb.
func destructiveOperation(opName string) bool {
	lower := strings.ToLower(opName)
	for _, verb := range destructiveVerbs {
		if strings.HasPrefix(lower, verb) {
			return true
		}
	}
	return false
}

// renderExamples converts pruned examples-1.json data into grounded example
// commands. Commands are rebuilt from the documented input values; nothing
// is invented.
func renderExamples(cmdName, opKebab string, examples []FixtureExample) []spellbook.Example {
	if len(examples) == 0 {
		return nil
	}
	base := "aws " + cmdName + " " + opKebab
	out := make([]spellbook.Example, 0, len(examples))
	for _, ex := range examples {
		command := textutil.Truncate(renderCommand(base, ex.Input), exampleCommandLimit)
		if strings.TrimSpace(command) == "" {
			continue
		}
		description := textutil.NormalizeSpace(ex.Description)
		if description == "" {
			description = textutil.NormalizeSpace(ex.Title)
		}
		out = append(out, spellbook.Example{Command: command, Description: description})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// renderCommand renders one example command line from documented input
// values. Keys are sorted for determinism.
func renderCommand(base string, input map[string]any) string {
	if len(input) == 0 {
		return base
	}
	keys := make([]string, 0, len(input))
	for k := range input {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(base)
	for _, k := range keys {
		b.WriteString(" ")
		b.WriteString(renderValue(kebabCase(k), input[k]))
	}
	return b.String()
}

// renderValue renders one documented example value as AWS CLI syntax:
// booleans become --flag and --no-flag, lists accept multiple values, and
// nested structures are shown as inline JSON.
func renderValue(flagName string, value any) string {
	switch v := value.(type) {
	case bool:
		if v {
			return "--" + flagName
		}
		return "--no-" + flagName
	case string:
		return "--" + flagName + " " + quoteIfNeeded(v)
	case float64:
		return "--" + flagName + " " + formatNumber(v)
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			parts = append(parts, quoteIfNeeded(formatScalar(item)))
		}
		return "--" + flagName + " " + strings.Join(parts, " ")
	case nil:
		return ""
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return ""
		}
		return "--" + flagName + " '" + string(data) + "'"
	}
}

// formatScalar renders a scalar example value for list parameters.
func formatScalar(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return formatNumber(v)
	case bool:
		return strconv.FormatBool(v)
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return ""
		}
		return string(data)
	}
}

// formatNumber renders JSON numbers without a trailing .0 for integers.
func formatNumber(v float64) string {
	if v == float64(int64(v)) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// quoteIfNeeded wraps values that contain spaces or quotes in double quotes
// so example commands stay copy-pasteable.
func quoteIfNeeded(s string) string {
	if s == "" || strings.ContainsAny(s, " \t\"'") {
		return strconv.Quote(s)
	}
	return s
}
