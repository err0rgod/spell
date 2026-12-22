package kubectl

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"spell/internal/spellbook"
)

// indexFixtures runs Index once and fails the test on any error.
func indexFixtures(t *testing.T) spellbook.Result {
	t.Helper()
	result, err := New().Index(context.Background(), "fixtures")
	if err != nil {
		t.Fatalf("Index: %v", err)
	}
	if len(result.Entries) == 0 {
		t.Fatal("Index returned no entries")
	}
	return result
}

// findEntry returns the entry with the given space separated path.
func findEntry(t *testing.T, result spellbook.Result, path string) spellbook.Entry {
	t.Helper()
	for _, entry := range result.Entries {
		if entry.PathString() == path {
			return entry
		}
	}
	t.Fatalf("entry %q not found", path)
	return spellbook.Entry{}
}

// hasFlag reports whether the entry defines the named flag.
func hasFlag(entry spellbook.Entry, name string) (spellbook.Flag, bool) {
	for _, flag := range entry.Flags {
		if flag.Name == name {
			return flag, true
		}
	}
	return spellbook.Flag{}, false
}

// assertASCII fails the test when text contains non printable or non ASCII
// runes, which sanitized spellbook data must never contain.
func assertASCII(t *testing.T, what, text string) {
	t.Helper()
	for _, r := range text {
		if r > 127 || (r < 32 && r != '\n') {
			t.Fatalf("%s contains non ASCII rune %q in %q", what, r, text)
		}
	}
}

func TestIndexValidAndDeterministic(t *testing.T) {
	result := indexFixtures(t)
	if result.Tool.ID != "kubectl" || result.Tool.Name != "kubectl" {
		t.Fatalf("unexpected tool metadata: %+v", result.Tool)
	}
	if result.Tool.Version == "" {
		t.Fatal("tool version is empty")
	}
	if result.Tool.SourceKind != "help" {
		t.Fatalf("source kind = %q, want help", result.Tool.SourceKind)
	}
	if result.Tool.SourceRef == "" || result.Tool.AdapterVersion == "" || result.Tool.Summary == "" {
		t.Fatalf("incomplete tool metadata: %+v", result.Tool)
	}
	if len(result.Entries) < 30 {
		t.Fatalf("entry count = %d, want a full kubectl command tree", len(result.Entries))
	}
	ids := map[string]bool{}
	paths := map[string]bool{}
	totalFlags := 0
	totalExamples := 0
	for _, entry := range result.Entries {
		if err := entry.Validate(); err != nil {
			t.Fatalf("entry %q: %v", entry.ID, err)
		}
		if ids[entry.ID] {
			t.Fatalf("duplicate id %q", entry.ID)
		}
		ids[entry.ID] = true
		key := entry.PathString()
		if paths[key] {
			t.Fatalf("duplicate path %q", key)
		}
		paths[key] = true
		if entry.Summary == "" {
			t.Fatalf("entry %q has an empty summary", entry.ID)
		}
		if entry.Tool != "kubectl" {
			t.Fatalf("entry %q has tool %q", entry.ID, entry.Tool)
		}
		if len(entry.Examples) > 12 {
			t.Fatalf("entry %q has %d examples, want at most 12", entry.ID, len(entry.Examples))
		}
		totalFlags += len(entry.Flags)
		totalExamples += len(entry.Examples)
		assertASCII(t, "summary "+entry.ID, entry.Summary)
		assertASCII(t, "explanation "+entry.ID, entry.Explanation)
		for _, flag := range entry.Flags {
			assertASCII(t, "flag "+entry.ID+" "+flag.Name, flag.Description)
		}
	}
	if totalFlags < 200 {
		t.Fatalf("total flag count = %d, want a populated flag set", totalFlags)
	}
	if totalExamples == 0 {
		t.Fatal("no examples captured across the tree")
	}
	again := indexFixtures(t)
	first, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(again)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("Index output is not deterministic")
	}
}

func TestRepresentativeEntries(t *testing.T) {
	result := indexFixtures(t)

	root := findEntry(t, result, "")
	if root.Summary == "" || root.Synopsis == "" {
		t.Fatalf("root entry incomplete: %+v", root)
	}

	get := findEntry(t, result, "get")
	flag, ok := hasFlag(get, "all-namespaces")
	if !ok || flag.Short != "A" || flag.Type != "bool" || flag.Default != "false" {
		t.Fatalf("kubectl get all-namespaces flag wrong: %+v", flag)
	}
	if _, ok := hasFlag(get, "output"); !ok {
		t.Fatal("kubectl get is missing the output flag")
	}
	if len(get.Examples) == 0 {
		t.Fatal("kubectl get has no examples")
	}

	apply := findEntry(t, result, "apply")
	if _, ok := hasFlag(apply, "prune"); !ok {
		t.Fatal("kubectl apply is missing the prune flag")
	}
	if _, ok := hasFlag(apply, "server-side"); !ok {
		t.Fatal("kubectl apply is missing the server-side flag")
	}

	deleteEntry := findEntry(t, result, "delete")
	if _, ok := hasFlag(deleteEntry, "force"); !ok {
		t.Fatal("kubectl delete is missing the force flag")
	}

	configContext := findEntry(t, result, "config set-context")
	if configContext.Summary == "" {
		t.Fatal("kubectl config set-context has an empty summary")
	}
}

func TestIntentAndRiskHints(t *testing.T) {
	result := indexFixtures(t)

	deleted := findEntry(t, result, "delete")
	if len(deleted.RiskHints) == 0 || deleted.RiskHints[0] != "destructive" {
		t.Fatalf("kubectl delete risk hints = %v, want destructive", deleted.RiskHints)
	}
	for _, want := range []string{"delete", "remove", "destroy"} {
		if !containsWord(deleted.Intent, want) {
			t.Fatalf("kubectl delete intent %q missing %q", deleted.Intent, want)
		}
	}

	drain := findEntry(t, result, "drain")
	if len(drain.RiskHints) == 0 || drain.RiskHints[0] != "destructive" {
		t.Fatalf("kubectl drain risk hints = %v, want destructive", drain.RiskHints)
	}

	scale := findEntry(t, result, "scale")
	if !containsWord(scale.Intent, "scale") {
		t.Fatalf("kubectl scale intent = %q, want scale keyword", scale.Intent)
	}
	if len(scale.RiskHints) != 0 {
		t.Fatalf("kubectl scale risk hints = %v, want none", scale.RiskHints)
	}
}

// containsWord reports whether the space separated keyword string contains
// the given word.
func containsWord(s, word string) bool {
	for _, field := range bytes.Fields([]byte(s)) {
		if string(field) == word {
			return true
		}
	}
	return false
}

func TestParseFlagShapes(t *testing.T) {
	text := "Display things.\n\n" +
		"Examples:\n" +
		"  # List pods\n" +
		"  kubectl get pods\n" +
		"  \n" +
		"  # Second example\n" +
		"  kubectl get pods -o wide\n" +
		"\n" +
		"Options:\n" +
		"    -A, --all-namespaces=false:\n" +
		" \tIf present, list the requested object(s) across all namespaces.\n" +
		"\n" +
		"    --chunk-size=500:\n" +
		" \tReturn large lists in chunks rather than all at once.\n" +
		"\n" +
		"    -f, --filename=[]:\n" +
		" \tFilename, directory, or URL to files.\n" +
		"\n" +
		"    --cascade='background':\n" +
		" \tSelects the deletion cascading strategy.\n" +
		"\n" +
		"    --timeout=0s:\n" +
		" \tThe length of time to wait.\n" +
		"\n" +
		"Usage:\n" +
		"  kubectl get [options]\n" +
		"\n" +
		"Use \"kubectl options\" for a list of global command-line options (applies to all commands).\n"
	d := parseHelp(text)
	if d.synopsis != "kubectl get [options]" {
		t.Fatalf("synopsis = %q", d.synopsis)
	}
	if len(d.flags) != 5 {
		t.Fatalf("parsed %d flags, want 5", len(d.flags))
	}
	if d.flags[0].Name != "all-namespaces" || d.flags[0].Short != "A" || d.flags[0].Type != "bool" || d.flags[0].Default != "false" {
		t.Fatalf("all-namespaces flag wrong: %+v", d.flags[0])
	}
	if d.flags[0].Description != "If present, list the requested object(s) across all namespaces." {
		t.Fatalf("all-namespaces description = %q", d.flags[0].Description)
	}
	if d.flags[1].Type != "int" || d.flags[1].Default != "500" {
		t.Fatalf("chunk-size flag wrong: %+v", d.flags[1])
	}
	if d.flags[2].Type != "stringSlice" {
		t.Fatalf("filename flag type = %q, want stringSlice", d.flags[2].Type)
	}
	if d.flags[3].Type != "string" || d.flags[3].Default != "background" {
		t.Fatalf("cascade flag wrong: %+v", d.flags[3])
	}
	if d.flags[4].Type != "duration" || d.flags[4].Default != "0s" {
		t.Fatalf("timeout flag wrong: %+v", d.flags[4])
	}
	if len(d.examples) != 2 {
		t.Fatalf("examples = %d, want 2", len(d.examples))
	}
	if d.examples[0].Description != "# List pods" || d.examples[0].Command != "kubectl get pods" {
		t.Fatalf("first example wrong: %+v", d.examples[0])
	}
	args := usageArgs(d.usage)
	if len(args) != 0 {
		t.Fatalf("usage args = %+v, want none", args)
	}
}

func TestParseCommandList(t *testing.T) {
	text := "kubectl controls the cluster.\n\n" +
		"Basic Commands (Beginner):\n" +
		"  create          Create a resource from a file or from stdin\n" +
		"  cluster-info    Display cluster information\n" +
		"\n" +
		"Available Commands:\n" +
		"  edit-last-applied   Edit latest last-applied-configuration\n" +
		"\n" +
		"Usage:\n" +
		"  kubectl [flags] [options]\n"
	d := parseHelp(text)
	if len(d.children) != 3 {
		t.Fatalf("children = %d, want 3", len(d.children))
	}
	if d.children[0].name != "create" || d.children[0].summary != "Create a resource from a file or from stdin" {
		t.Fatalf("create child wrong: %+v", d.children[0])
	}
	if d.children[1].name != "cluster-info" {
		t.Fatalf("cluster-info child wrong: %+v", d.children[1])
	}
	if d.children[2].name != "edit-last-applied" {
		t.Fatalf("edit-last-applied child wrong: %+v", d.children[2])
	}
}
