package docker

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
	if result.Tool.ID != "docker" || result.Tool.Name != "docker" {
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
	if len(result.Entries) < 60 {
		t.Fatalf("entry count = %d, want a full docker command tree", len(result.Entries))
	}
	ids := map[string]bool{}
	paths := map[string]bool{}
	totalFlags := 0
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
		if entry.Tool != "docker" {
			t.Fatalf("entry %q has tool %q", entry.ID, entry.Tool)
		}
		totalFlags += len(entry.Flags)
		assertASCII(t, "summary "+entry.ID, entry.Summary)
		assertASCII(t, "explanation "+entry.ID, entry.Explanation)
		for _, flag := range entry.Flags {
			assertASCII(t, "flag "+entry.ID+" "+flag.Name, flag.Description)
		}
	}
	if totalFlags < 200 {
		t.Fatalf("total flag count = %d, want a populated flag set", totalFlags)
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
	if len(root.Flags) == 0 {
		t.Fatal("root entry has no global options")
	}
	if !root.Flags[0].Global {
		t.Fatal("root entry flags should be marked global")
	}

	run := findEntry(t, result, "run")
	if _, ok := hasFlag(run, "detach"); !ok {
		t.Fatal("docker run is missing the detach flag")
	}
	if _, ok := hasFlag(run, "publish"); !ok {
		t.Fatal("docker run is missing the publish flag")
	}
	foundImage := false
	for _, arg := range run.Args {
		if arg.Name == "IMAGE" && arg.Required {
			foundImage = true
		}
	}
	if !foundImage {
		t.Fatalf("docker run args %v missing required IMAGE", run.Args)
	}

	build := findEntry(t, result, "build")
	if _, ok := hasFlag(build, "tag"); !ok {
		t.Fatal("docker build is missing the tag flag")
	}

	ps := findEntry(t, result, "ps")
	if ps.Summary == "" || len(ps.Flags) == 0 {
		t.Fatalf("docker ps incomplete: %+v", ps)
	}
}

func TestPluginAndComposeTrees(t *testing.T) {
	result := indexFixtures(t)

	up := findEntry(t, result, "compose up")
	if up.Summary == "" {
		t.Fatal("docker compose up has an empty summary")
	}
	if _, ok := hasFlag(up, "build"); !ok {
		t.Fatal("docker compose up is missing the build flag")
	}

	bake := findEntry(t, result, "buildx bake")
	if bake.Summary == "" {
		t.Fatal("docker buildx bake has an empty summary")
	}

	agent := findEntry(t, result, "agent")
	if agent.Summary == "" {
		t.Fatal("docker agent has an empty summary from the parent listing")
	}
	if !containsWord(agent.Intent, "plugin") {
		t.Fatalf("docker agent intent %q should mention plugin", agent.Intent)
	}
}

func TestIntentAndRiskHints(t *testing.T) {
	result := indexFixtures(t)

	rmi := findEntry(t, result, "rmi")
	if len(rmi.RiskHints) == 0 || rmi.RiskHints[0] != "destructive" {
		t.Fatalf("docker rmi risk hints = %v, want destructive", rmi.RiskHints)
	}
	for _, want := range []string{"delete", "remove"} {
		if !containsWord(rmi.Intent, want) {
			t.Fatalf("docker rmi intent %q missing %q", rmi.Intent, want)
		}
	}

	images := findEntry(t, result, "images")
	if !containsWord(images.Intent, "list") || !containsWord(images.Intent, "images") {
		t.Fatalf("docker images intent = %q, want list and images keywords", images.Intent)
	}
	if len(images.RiskHints) != 0 {
		t.Fatalf("docker images risk hints = %v, want none", images.RiskHints)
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
	text := "Usage:  docker run [OPTIONS] IMAGE [COMMAND] [ARG...]\n\n" +
		"Create and run a new container from an image\n\n" +
		"Aliases:\n  docker container run, docker run\n\n" +
		"Options:\n" +
		"      --add-host list                    Add a custom host-to-IP mapping\n" +
		"                                         (host:ip)\n" +
		"      --blkio-weight uint16              Block IO weight (default 0)\n" +
		"  -t, --tty                              Allocate a pseudo-TTY\n" +
		"      --log-level string                 Set the logging level (default \"info\")\n"
	d := parseHelp(text)
	if d.synopsis != "docker run [OPTIONS] IMAGE [COMMAND] [ARG...]" {
		t.Fatalf("synopsis = %q", d.synopsis)
	}
	if len(d.aliases) != 2 || d.aliases[0] != "container run" || d.aliases[1] != "run" {
		t.Fatalf("aliases = %v", d.aliases)
	}
	if len(d.flags) != 4 {
		t.Fatalf("parsed %d flags, want 4", len(d.flags))
	}
	addHost := d.flags[0]
	if addHost.Name != "add-host" || addHost.Type != "list" || !addHost.Repeatable {
		t.Fatalf("add-host parsed wrong: %+v", addHost)
	}
	if addHost.Description != "Add a custom host-to-IP mapping (host:ip)" {
		t.Fatalf("add-host description joined wrong: %q", addHost.Description)
	}
	blkio := d.flags[1]
	if blkio.Type != "uint16" || blkio.Default != "0" {
		t.Fatalf("blkio-weight parsed wrong: %+v", blkio)
	}
	if d.flags[2].Type != "bool" {
		t.Fatalf("tty flag type = %q, want bool", d.flags[2].Type)
	}
	if d.flags[3].Default != "info" {
		t.Fatalf("log-level default = %q, want info", d.flags[3].Default)
	}
	args := usageArgs(d.usage)
	if len(args) != 3 {
		t.Fatalf("usage args = %v, want 3", args)
	}
	if args[0].Name != "IMAGE" || !args[0].Required {
		t.Fatalf("IMAGE arg wrong: %+v", args[0])
	}
	if args[1].Name != "COMMAND" || args[1].Required {
		t.Fatalf("COMMAND arg wrong: %+v", args[1])
	}
	if args[2].Name != "ARG" || !args[2].Variadic {
		t.Fatalf("ARG arg wrong: %+v", args[2])
	}
}

func TestUsageArgsAlternatives(t *testing.T) {
	args := usageArgs([]string{"docker buildx build [OPTIONS] PATH | URL | -"})
	if len(args) != 1 || args[0].Name != "PATH | URL | -" {
		t.Fatalf("alternative args = %+v", args)
	}
	args = usageArgs([]string{"kubectl get [(-o|--output=)json|yaml] (TYPE | NAME) [flags] [options]"})
	if len(args) != 0 {
		t.Fatalf("grouped alternatives should yield no args, got %+v", args)
	}
}
