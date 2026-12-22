package awscli

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"spell/internal/spellbook"
)

// indexOnce caches the fixture index across tests so the suite runs one
// Index pass instead of one per test case.
var (
	indexOnce   sync.Once
	indexResult spellbook.Result
	indexErr    error
)

// indexFixtures runs Index over the committed fixtures once and shares the
// result with every test that needs the full entry set.
func indexFixtures(t *testing.T) spellbook.Result {
	t.Helper()
	indexOnce.Do(func() {
		a := New()
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		start := time.Now()
		indexResult, indexErr = a.Index(ctx, "fixtures")
		if indexErr == nil {
			t.Logf("indexed %d entries in %s", len(indexResult.Entries), time.Since(start).Round(time.Millisecond))
		}
	})
	if indexErr != nil {
		t.Fatalf("Index failed: %v", indexErr)
	}
	return indexResult
}

// entryByID indexes entries by ID.
func entryByID(entries []spellbook.Entry) map[string]spellbook.Entry {
	m := make(map[string]spellbook.Entry, len(entries))
	for _, e := range entries {
		m[e.ID] = e
	}
	return m
}

// hasFlag reports whether an entry declares the named flag.
func hasFlag(e spellbook.Entry, name string) bool {
	for _, f := range e.Flags {
		if f.Name == name {
			return true
		}
	}
	return false
}

// flagOf returns the named flag of an entry, or nil.
func flagOf(e spellbook.Entry, name string) *spellbook.Flag {
	for i := range e.Flags {
		if e.Flags[i].Name == name {
			return &e.Flags[i]
		}
	}
	return nil
}

// TestIndexValidates checks that Index succeeds on the committed fixture,
// every entry validates, IDs are unique and sorted, all 455 botocore services
// have a service-group entry, and the curated operation set is indexed.
func TestIndexValidates(t *testing.T) {
	res := indexFixtures(t)
	if len(res.Entries) < 5000 {
		t.Fatalf("expected at least 5000 entries (455 services plus curated operations), got %d", len(res.Entries))
	}
	services, operations := 0, 0
	seen := make(map[string]struct{}, len(res.Entries))
	for i, e := range res.Entries {
		if err := e.Validate(); err != nil {
			t.Fatalf("entry %d (%s) failed validation: %v", i, e.ID, err)
		}
		if i > 0 && res.Entries[i-1].ID >= e.ID {
			t.Fatalf("entries not sorted by ID at %d: %s then %s", i, res.Entries[i-1].ID, e.ID)
		}
		if _, dup := seen[e.ID]; dup {
			t.Fatalf("duplicate entry id %q", e.ID)
		}
		seen[e.ID] = struct{}{}
		if len(e.Path) == 1 {
			services++
		} else {
			operations++
		}
	}
	if services < 455 {
		t.Errorf("expected a service entry for every botocore service, got %d", services)
	}
	if operations < 3000 {
		t.Errorf("expected the curated operation set to be indexed, got %d operations", operations)
	}
	if len(indexedServices) > 70 {
		t.Errorf("indexedServices should stay curated for snapshot size, got %d services", len(indexedServices))
	}
	// A service outside the curated list keeps its group entry but has no
	// expanded operations.
	for _, unindexed := range []string{"awscli:accessanalyzer", "awscli:workmail"} {
		if _, ok := seen[unindexed]; !ok {
			t.Errorf("expected service entry %s", unindexed)
		}
		for _, e := range res.Entries {
			if strings.HasPrefix(e.ID, unindexed+":") {
				t.Errorf("unindexed service %s should not expand operations, found %s", unindexed, e.ID)
			}
		}
	}
}

// TestToolMetadata checks tool provenance populated from fixture meta.
func TestToolMetadata(t *testing.T) {
	res := indexFixtures(t)
	tool := res.Tool
	if tool.ID != "awscli" {
		t.Errorf("tool id = %q, want awscli", tool.ID)
	}
	if tool.Name != "aws" {
		t.Errorf("tool name = %q, want aws", tool.Name)
	}
	if tool.Summary == "" || tool.Version == "" || tool.SourceRef == "" {
		t.Errorf("tool metadata not populated: summary=%q version=%q source_ref=%q", tool.Summary, tool.Version, tool.SourceRef)
	}
	if tool.SourceKind != "model" {
		t.Errorf("source kind = %q, want model", tool.SourceKind)
	}
	if tool.AdapterVersion != "1" {
		t.Errorf("adapter version = %q, want 1", tool.AdapterVersion)
	}
	if !strings.Contains(tool.Version, "1.44") {
		t.Errorf("tool version %q should record the botocore version", tool.Version)
	}
}

// TestGlobalFlagLayout documents the deliberate flag layout: the full global
// option set lives on service entries, operation entries carry the compact
// subset that fits the embedded snapshot budget, and completion inherits the
// service globals for operations.
func TestGlobalFlagLayout(t *testing.T) {
	res := indexFixtures(t)
	if len(serviceGlobalFlags) != 17 {
		t.Errorf("service global flag table changed: %d entries", len(serviceGlobalFlags))
	}
	if len(opGlobalFlags) == 0 || len(opGlobalFlags) > 4 {
		t.Errorf("operation global subset should stay compact, got %d", len(opGlobalFlags))
	}
	_ = res
}

// TestRepresentativeEntries checks well-known commands exist with their
// documented flags.
func TestRepresentativeEntries(t *testing.T) {
	res := indexFixtures(t)
	byID := entryByID(res.Entries)

	cases := []struct {
		id        string
		wantFlags []string
	}{
		{"awscli:s3api:list-buckets", []string{"prefix", "region", "profile"}},
		{"awscli:s3api:put-object", []string{"bucket", "key", "acl", "region"}},
		{"awscli:ec2:describe-instances", []string{"instance-ids", "dry-run", "region", "profile"}},
		{"awscli:lambda:invoke", []string{"function-name", "payload", "region"}},
		{"awscli:iam:create-user", []string{"user-name", "region"}},
		{"awscli:cloudformation:create-stack", []string{"stack-name", "template-body"}},
		{"awscli:sqs:send-message", []string{"queue-url", "message-body"}},
		{"awscli:sts:get-caller-identity", nil},
		{"awscli:logs:filter-log-events", []string{"log-group-name"}},
	}
	for _, tc := range cases {
		e, ok := byID[tc.id]
		if !ok {
			t.Fatalf("representative entry %s not found", tc.id)
		}
		for _, want := range tc.wantFlags {
			if !hasFlag(e, want) {
				t.Errorf("%s missing expected flag --%s", tc.id, want)
			}
		}
	}

	// Required flags resolved from botocore shape data.
	putObject := byID["awscli:s3api:put-object"]
	for _, required := range []string{"bucket", "key"} {
		f := flagOf(putObject, required)
		if f == nil || !f.Required {
			t.Errorf("put-object --%s should be marked required", required)
		}
	}
	// Member documentation carries enum lists where botocore defines them.
	if f := flagOf(putObject, "acl"); f != nil && !strings.Contains(f.Description, "Allowed values:") {
		t.Errorf("put-object --acl description should list allowed values, got %q", f.Description)
	}
	// Operation entries carry the compact global subset (region, profile,
	// output, query); the full global option set lives on service entries and
	// is inherited by completion.
	service, ok := byID["awscli:s3api"]
	if !ok {
		t.Fatal("awscli:s3api service entry not found")
	}
	for _, want := range []string{"region", "profile", "output", "query", "endpoint-url", "no-paginate", "max-items", "page-size", "generate-cli-skeleton", "no-cli-pager", "debug", "color"} {
		if !hasFlag(service, want) {
			t.Errorf("service entry missing global flag --%s", want)
		}
	}
	for _, e := range res.Entries {
		if strings.Count(e.ID, ":") == 2 {
			if flagOf(e, "region") == nil {
				t.Errorf("%s missing compact global flag --region", e.ID)
			}
			if flagOf(e, "profile") == nil {
				t.Errorf("%s missing compact global flag --profile", e.ID)
			}
		}
	}
}

// TestServiceEntries checks command group entries and the s3 to s3api
// command mapping.
func TestServiceEntries(t *testing.T) {
	res := indexFixtures(t)
	byID := entryByID(res.Entries)

	s3api, ok := byID["awscli:s3api"]
	if !ok {
		t.Fatalf("service entry awscli:s3api not found")
	}
	if len(s3api.Path) != 1 || s3api.Path[0] != "s3api" {
		t.Errorf("s3api path = %v, want [s3api]", s3api.Path)
	}
	if len(s3api.Flags) != len(serviceGlobalFlags) {
		t.Errorf("service entry carries %d flags, want the %d entry global set", len(s3api.Flags), len(serviceGlobalFlags))
	}
	for _, f := range s3api.Flags {
		if !f.Global {
			t.Errorf("service flag --%s must be marked global", f.Name)
		}
	}
	if !strings.Contains(s3api.Intent, "storage") || !strings.Contains(s3api.Intent, "buckets") {
		t.Errorf("s3api intent = %q, want storage and buckets synonyms", s3api.Intent)
	}
	for _, id := range []string{"awscli:ec2", "awscli:lambda", "awscli:iam", "awscli:sts", "awscli:logs", "awscli:sqs"} {
		if _, ok := byID[id]; !ok {
			t.Errorf("service entry %s not found", id)
		}
	}
}

// TestRiskHintsAndIntent checks destructive hints and intent vocabulary.
func TestRiskHintsAndIntent(t *testing.T) {
	res := indexFixtures(t)
	byID := entryByID(res.Entries)

	terminate, ok := byID["awscli:ec2:terminate-instances"]
	if !ok {
		t.Fatalf("awscli:ec2:terminate-instances not found")
	}
	if len(terminate.RiskHints) != 1 || terminate.RiskHints[0] != "destructive" {
		t.Errorf("terminate-instances risk hints = %v, want [destructive]", terminate.RiskHints)
	}
	if !strings.Contains(terminate.Intent, "instances") || !strings.Contains(terminate.Intent, "destructive") {
		t.Errorf("terminate-instances intent = %q, want operation words and destructive synonym", terminate.Intent)
	}
	describe, ok := byID["awscli:ec2:describe-instances"]
	if !ok {
		t.Fatalf("awscli:ec2:describe-instances not found")
	}
	if len(describe.RiskHints) != 0 {
		t.Errorf("describe-instances should carry no risk hints, got %v", describe.RiskHints)
	}
	if !strings.Contains(describe.Intent, "list") {
		t.Errorf("describe-instances intent = %q, want list synonym", describe.Intent)
	}
}

// TestExamplesGrounded checks examples exist for documented operations and
// commands are built from the documented input values.
func TestExamplesGrounded(t *testing.T) {
	res := indexFixtures(t)
	byID := entryByID(res.Entries)

	abort, ok := byID["awscli:s3api:abort-multipart-upload"]
	if !ok {
		t.Fatalf("awscli:s3api:abort-multipart-upload not found")
	}
	if len(abort.Examples) == 0 {
		t.Fatalf("abort-multipart-upload should carry botocore examples")
	}
	ex := abort.Examples[0]
	if !strings.HasPrefix(ex.Command, "aws s3api abort-multipart-upload ") {
		t.Errorf("example command = %q, want the aws s3api abort-multipart-upload prefix", ex.Command)
	}
	if !strings.Contains(ex.Command, "--bucket") {
		t.Errorf("example command = %q, want documented parameters", ex.Command)
	}
	if ex.Description == "" {
		t.Errorf("example description should come from the botocore example description")
	}
	for _, e := range res.Entries {
		for _, ex := range e.Examples {
			if !strings.HasPrefix(ex.Command, "aws ") {
				t.Errorf("%s: example command %q is not an aws command line", e.ID, ex.Command)
			}
			if strings.ContainsAny(ex.Command, "\n\t") {
				t.Errorf("%s: example command %q contains line breaks", e.ID, ex.Command)
			}
		}
	}
}

// TestEntryBounds checks explanations and flag descriptions stay bounded and
// ASCII clean.
func TestEntryBounds(t *testing.T) {
	res := indexFixtures(t)
	for _, e := range res.Entries {
		if len(e.Explanation) > explanationLimit+3 {
			t.Errorf("%s explanation is %d bytes, over the limit", e.ID, len(e.Explanation))
		}
		for _, f := range e.Flags {
			if strings.ContainsAny(f.Description, "\n\t") {
				t.Errorf("%s flag --%s description contains line breaks", e.ID, f.Name)
			}
			for _, r := range f.Description {
				if r > 0x7E {
					t.Errorf("%s flag --%s description contains non-ASCII rune %q", e.ID, f.Name, r)
					break
				}
			}
		}
	}
}

// TestRefreshMissingDir checks Refresh reports a clear error when the
// botocore data directory does not exist.
func TestRefreshMissingDir(t *testing.T) {
	t.Setenv("SPELL_BOTOCORE_DATA", filepath.Join(t.TempDir(), "missing-botocore"))
	refresher, ok := New().(spellbook.Refresher)
	if !ok {
		t.Fatal("adapter must implement spellbook.Refresher")
	}
	err := refresher.Refresh(context.Background(), t.TempDir(), func(string, ...any) {})
	if err == nil {
		t.Fatal("Refresh should fail when the botocore data dir is missing")
	}
	if !strings.Contains(err.Error(), "SPELL_BOTOCORE_DATA") {
		t.Errorf("error should mention the override variable, got %v", err)
	}
}

// TestKebabCase checks botocore identifiers map to AWS CLI flag spellings.
func TestKebabCase(t *testing.T) {
	cases := map[string]string{
		"Bucket":         "bucket",
		"InstanceIds":    "instance-ids",
		"KMSMasterKeyID": "kms-master-key-id",
		"ACL":            "acl",
		"MaxItems":       "max-items",
		"DryRun":         "dry-run",
		"NextToken":      "next-token",
		"VpcId":          "vpc-id",
		"Version":        "version",
	}
	for in, want := range cases {
		if got := kebabCase(in); got != want {
			t.Errorf("kebabCase(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestHumanize checks the fallback summary wording.
func TestHumanize(t *testing.T) {
	if got := humanize("ListBuckets"); got != "List buckets" {
		t.Errorf("humanize(ListBuckets) = %q, want %q", got, "List buckets")
	}
	if got := humanize("GetCallerIdentity"); got != "Get caller identity" {
		t.Errorf("humanize(GetCallerIdentity) = %q, want %q", got, "Get caller identity")
	}
}

// TestDestructiveOperation checks the verb prefixes that trigger the hint.
func TestDestructiveOperation(t *testing.T) {
	for _, name := range []string{"DeleteBucket", "TerminateInstances", "RevokeSecurityGroupIngress", "ResetDBParameterGroup"} {
		if !destructiveOperation(name) {
			t.Errorf("%s should be destructive", name)
		}
	}
	for _, name := range []string{"ListBuckets", "CreateUser", "DescribeInstances"} {
		if destructiveOperation(name) {
			t.Errorf("%s should not be destructive", name)
		}
	}
}

// TestRenderValue checks example value rendering.
func TestRenderValue(t *testing.T) {
	if got := renderValue("bucket", "examplebucket"); got != "--bucket examplebucket" {
		t.Errorf("renderValue bucket = %q", got)
	}
	if got := renderValue("dry-run", true); got != "--dry-run" {
		t.Errorf("renderValue bool true = %q", got)
	}
	if got := renderValue("dry-run", false); got != "--no-dry-run" {
		t.Errorf("renderValue bool false = %q", got)
	}
	if got := renderValue("key", "my file.txt"); got != `--key "my file.txt"` {
		t.Errorf("renderValue spaced string = %q", got)
	}
	if got := renderValue("instance-ids", []any{"i-1", "i-2"}); got != "--instance-ids i-1 i-2" {
		t.Errorf("renderValue list = %q", got)
	}
	if got := renderCommand("aws s3api put-object", map[string]any{"Key": "k", "Bucket": "b"}); got != "aws s3api put-object --bucket b --key k" {
		t.Errorf("renderCommand = %q", got)
	}
}
