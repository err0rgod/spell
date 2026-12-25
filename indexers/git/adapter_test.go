package git

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"spell/internal/spellbook"
)

// requiredCommands are representative git commands that the spellbook must
// always cover.
var requiredCommands = []string{
	"add", "am", "apply", "archive", "bisect", "blame", "branch", "bundle",
	"cat-file", "checkout", "cherry-pick", "clean", "clone", "commit",
	"config", "describe", "diff", "fetch", "format-patch", "gc", "grep",
	"hash-object", "init", "log", "ls-files", "ls-remote", "merge", "mv",
	"notes", "pull", "push", "range-diff", "rebase", "reflog", "remote",
	"reset", "restore", "revert", "rev-parse", "rm", "shortlog", "show",
	"stash", "status", "submodule", "switch", "tag", "worktree",
}

func indexFixtures(t *testing.T) spellbook.Result {
	t.Helper()
	res, err := New().Index(context.Background(), "fixtures")
	if err != nil {
		t.Fatalf("Index: %v", err)
	}
	return res
}

func findEntry(t *testing.T, res spellbook.Result, id string) spellbook.Entry {
	t.Helper()
	for _, e := range res.Entries {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("entry %q not found", id)
	return spellbook.Entry{}
}

func findFlag(e spellbook.Entry, name string) (spellbook.Flag, bool) {
	for _, f := range e.Flags {
		if f.Name == name {
			return f, true
		}
	}
	return spellbook.Flag{}, false
}

func TestIndexCommittedFixtures(t *testing.T) {
	res := indexFixtures(t)

	tool := res.Tool
	if tool.ID != "git" {
		t.Errorf("tool id = %q, want git", tool.ID)
	}
	if tool.Name != "git" {
		t.Errorf("tool name = %q, want git", tool.Name)
	}
	if tool.Version == "" {
		t.Error("tool version is empty")
	}
	if tool.SourceKind != "help" {
		t.Errorf("source kind = %q, want help", tool.SourceKind)
	}
	if tool.SourceRef != "fixture:git" {
		t.Errorf("source ref = %q, want fixture:git", tool.SourceRef)
	}
	if tool.AdapterVersion == "" {
		t.Error("adapter version is empty")
	}
	if tool.Summary == "" {
		t.Error("tool summary is empty")
	}
	if len(res.Entries) < 100 {
		t.Errorf("entry count = %d, want at least 100", len(res.Entries))
	}

	ids := make(map[string]bool, len(res.Entries))
	flags := 0
	for _, e := range res.Entries {
		if err := e.Validate(); err != nil {
			t.Errorf("entry %s: validate: %v", e.ID, err)
			continue
		}
		if ids[e.ID] {
			t.Errorf("duplicate entry id %q", e.ID)
		}
		ids[e.ID] = true
		if strings.TrimSpace(e.Summary) == "" {
			t.Errorf("entry %s has empty summary", e.ID)
		}
		if e.SourceRef != "fixture:git" {
			t.Errorf("entry %s source ref = %q, want fixture:git", e.ID, e.SourceRef)
		}
		if strings.TrimSpace(e.Explanation) == "" {
			t.Errorf("entry %s has empty explanation", e.ID)
		}
		if strings.TrimSpace(e.Intent) == "" {
			t.Errorf("entry %s has empty intent", e.ID)
		}
		flags += len(e.Flags)
	}
	if flags < 300 {
		t.Errorf("total flag count = %d, want at least 300", flags)
	}

	root := findEntry(t, res, "git")
	if len(root.Path) != 0 {
		t.Errorf("root path = %v, want empty", root.Path)
	}
	if root.Summary != "Distributed version control system" {
		t.Errorf("root summary = %q", root.Summary)
	}
	if len(root.Usage) == 0 {
		t.Error("root entry has no usage lines")
	}

	for _, cmd := range requiredCommands {
		id := spellbook.NewID("git", cmd)
		e := findEntry(t, res, id)
		if e.Tool != "git" {
			t.Errorf("entry %s tool = %q", id, e.Tool)
		}
		if len(e.Path) != 1 || e.Path[0] != cmd {
			t.Errorf("entry %s path = %v, want [%s]", id, e.Path, cmd)
		}
	}

	commit := findEntry(t, res, "git:commit")
	if len(commit.Usage) == 0 {
		t.Error("git:commit has no usage lines")
	}
	if commit.Synopsis == "" || !strings.HasPrefix(commit.Synopsis, "git commit") {
		t.Errorf("git:commit synopsis = %q, want a usage line starting with git commit", commit.Synopsis)
	}
	for _, name := range []string{"amend", "message", "signoff", "gpg-sign"} {
		if _, ok := findFlag(commit, name); !ok {
			t.Errorf("git:commit missing flag %q", name)
		}
	}
	if f, ok := findFlag(commit, "message"); ok {
		if f.Short != "m" {
			t.Errorf("git:commit flag message short = %q, want m", f.Short)
		}
		if f.Type != "message" {
			t.Errorf("git:commit flag message type = %q, want message", f.Type)
		}
	}
	if f, ok := findFlag(commit, "quiet"); ok {
		if f.Short != "q" {
			t.Errorf("git:commit flag quiet short = %q, want q", f.Short)
		}
		if f.Type != "" {
			t.Errorf("git:commit flag quiet type = %q, want empty for a boolean flag", f.Type)
		}
	}
	if f, ok := findFlag(commit, "fixup"); ok {
		if f.Type != "commit" {
			t.Errorf("git:commit flag fixup type = %q, want commit", f.Type)
		}
	}

	reset := findEntry(t, res, "git:reset")
	if _, ok := findFlag(reset, "hard"); !ok {
		t.Error("git:reset missing flag hard")
	}
	if !hasHint(reset, "destructive") {
		t.Error("git:reset missing destructive risk hint")
	}
	if len(reset.Examples) == 0 || reset.Examples[0].Command != "git reset --soft HEAD~1" {
		t.Errorf("git:reset examples = %+v, want canonical soft reset example", reset.Examples)
	}
	if !strings.Contains(reset.Intent, "commit") {
		t.Errorf("git:reset intent = %q, want commit synonym", reset.Intent)
	}
	if _, ok := findFlag(commit, "force"); ok {
		t.Error("git:commit must not document a force flag")
	}
	if hasHint(commit, "destructive") {
		t.Error("git:commit must not carry the destructive hint")
	}

	push := findEntry(t, res, "git:push")
	if _, ok := findFlag(push, "force"); !ok {
		t.Error("git:push missing flag force")
	}
	if !hasHint(push, "destructive") {
		t.Error("git:push missing destructive risk hint")
	}

	clean := findEntry(t, res, "git:clean")
	if !hasHint(clean, "destructive") {
		t.Error("git:clean missing destructive risk hint")
	}

	if want := "Apply the changes introduced by some existing commits"; findEntry(t, res, "git:cherry-pick").Summary != want {
		t.Errorf("git:cherry-pick summary = %q, want %q", findEntry(t, res, "git:cherry-pick").Summary, want)
	}
	if intent := findEntry(t, res, "git:commit").Intent; !strings.Contains(intent, "save") {
		t.Errorf("git:commit intent = %q, want it to contain save", intent)
	}
}

func hasHint(e spellbook.Entry, hint string) bool {
	for _, h := range e.RiskHints {
		if h == hint {
			return true
		}
	}
	return false
}

func TestIndexIsDeterministic(t *testing.T) {
	first, err := New().Index(context.Background(), "fixtures")
	if err != nil {
		t.Fatalf("first Index: %v", err)
	}
	second, err := New().Index(context.Background(), "fixtures")
	if err != nil {
		t.Fatalf("second Index: %v", err)
	}
	a, err := json.Marshal(first)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	b, err := json.Marshal(second)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(a) != string(b) {
		t.Error("Index produced different results across runs")
	}
}

func TestIndexMissingFixtures(t *testing.T) {
	_, err := New().Index(context.Background(), t.TempDir())
	if err == nil {
		t.Fatal("Index on an empty fixture directory must fail")
	}
}

func TestIndexSyntheticFixtures(t *testing.T) {
	dir := t.TempDir()
	meta := `{
  "tool": "git",
  "version": "9.9.9.test",
  "source_kind": "help",
  "source_ref": "fixture:git",
  "adapter_version": "1",
  "descriptions": {"fancy": "Do a fancy thing"}
}`
	help := `{
  "": "usage: git [-h] <command>",
  "fancy": "usage: git fancy [--all]\n\n    --[no-]all           do all things\n",
  "plain": "usage: git plain <arg>"
}`
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(meta), 0o644); err != nil {
		t.Fatalf("write meta: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "help.json"), []byte(help), 0o644); err != nil {
		t.Fatalf("write help: %v", err)
	}
	res, err := New().Index(context.Background(), dir)
	if err != nil {
		t.Fatalf("Index: %v", err)
	}
	if res.Tool.Version != "9.9.9.test" {
		t.Errorf("version = %q, want 9.9.9.test", res.Tool.Version)
	}
	if got := len(res.Entries); got != 3 {
		t.Fatalf("entry count = %d, want 3", got)
	}
	plain := findEntry(t, res, "git:plain")
	if plain.Summary != "plain" {
		t.Errorf("git:plain summary = %q, want the humanized command name", plain.Summary)
	}
	fancy := findEntry(t, res, "git:fancy")
	if fancy.Summary != "Do a fancy thing" {
		t.Errorf("git:fancy summary = %q, want the captured description", fancy.Summary)
	}
	if f, ok := findFlag(fancy, "all"); !ok {
		t.Error("git:fancy missing flag all")
	} else if f.Type != "" {
		t.Errorf("git:fancy flag all type = %q, want empty", f.Type)
	}
}

func TestParseFlagSpec(t *testing.T) {
	cases := []struct {
		spec  string
		name  string
		short string
		typ   string
	}{
		{"-q, --[no-]quiet", "quiet", "q", ""},
		{"--[no-]author <author>", "author", "", "author"},
		{"--[no-]fixup [(amend|reword):]commit", "fixup", "", "commit"},
		{"-S, --[no-]gpg-sign[=<key-id>]", "gpg-sign", "S", "key-id"},
		{"-S[<keyid>]", "gpg-sign", "S", "keyid"},
		{"--no-post-rewrite", "no-post-rewrite", "", ""},
		{"-n", "n", "n", ""},
		{"-U, --unified <n>", "unified", "U", "n"},
		{"--[no-]recurse-submodules[=<reset>]", "recurse-submodules", "", "reset"},
		{"--mode (stats|all)", "mode", "", "stats|all"},
		{"--[no-]log[=<n>]", "log", "", "n"},
		{"-?, -h, --help", "help", "h", ""},
		{"--[no-]cleanup <mode> how to strip spaces", "cleanup", "", "mode"},
		{"--exclude=<path> pass it through git-apply", "exclude", "", "path"},
		{"-w[<w>[,<i1>[,<i2>]]] linewrap output", "w", "w", "w,i1,i2"},
		{"--revision=<rev> clone single revision <rev>", "revision", "", "rev"},
		{"--prune[=<date>] prune unreferenced objects", "prune", "", "date"},
	}
	for _, tc := range cases {
		f, ok := parseFlagSpec(tc.spec)
		if !ok {
			t.Errorf("parseFlagSpec(%q) failed", tc.spec)
			continue
		}
		if f.Name != tc.name {
			t.Errorf("parseFlagSpec(%q) name = %q, want %q", tc.spec, f.Name, tc.name)
		}
		if f.Short != tc.short {
			t.Errorf("parseFlagSpec(%q) short = %q, want %q", tc.spec, f.Short, tc.short)
		}
		if f.Type != tc.typ {
			t.Errorf("parseFlagSpec(%q) type = %q, want %q", tc.spec, f.Type, tc.typ)
		}
	}
}

func TestParseHelpCommitStyle(t *testing.T) {
	const text = `usage: git commit [-a | --interactive | --patch] [-s] [-v] [--amend]
                  [--dry-run] [(-c | -C | --squash) <commit> | --fixup [(amend|reword):]<commit>]
                  [--] [<pathspec>...]

    -q, --[no-]quiet      suppress summary after successful commit
    -v, --[no-]verbose    show diff in commit message template

Commit message options
    -F, --[no-]file <file>
                          read message from file
    --[no-]author <author>
                          override author for commit
    -m, --[no-]message <message>
                          commit message
    -S, --[no-]gpg-sign[=<key-id>]
                          GPG sign commit
`
	p := parseHelp(text)
	wantUsage := "git commit [-a | --interactive | --patch] [-s] [-v] [--amend] [--dry-run] [(-c | -C | --squash) <commit> | --fixup [(amend|reword):]<commit>] [--] [<pathspec>...]"
	if len(p.Usage) != 1 || p.Usage[0] != wantUsage {
		t.Errorf("usage = %q, want %q", p.Usage, wantUsage)
	}
	if p.Synopsis != wantUsage {
		t.Errorf("synopsis = %q, want the first usage line", p.Synopsis)
	}
	names := make([]string, 0, len(p.Flags))
	for _, f := range p.Flags {
		names = append(names, f.Name)
	}
	wantNames := "quiet verbose file author message gpg-sign"
	if got := strings.Join(names, " "); got != wantNames {
		t.Errorf("flags = [%s], want [%s]", got, wantNames)
	}
	if f, ok := findFlag(spellbook.Entry{Flags: p.Flags}, "file"); !ok {
		t.Error("missing flag file")
	} else if f.Description != "read message from file" {
		t.Errorf("flag file description = %q", f.Description)
	}
	if f, ok := findFlag(spellbook.Entry{Flags: p.Flags}, "gpg-sign"); !ok {
		t.Error("missing flag gpg-sign")
	} else if f.Description != "GPG sign commit" {
		t.Errorf("flag gpg-sign description = %q", f.Description)
	}
}

func TestParseHelpMultiAlternative(t *testing.T) {
	const text = `usage: git reset [--mixed | --soft | --hard | --merge | --keep] [-q] [<commit>]
   or: git reset [-q] [<tree-ish>] [--] <pathspec>...
   or: DEPRECATED: git reset [-q] [--stdin [-z]] [<tree-ish>]

    -q, --[no-]quiet      be quiet, only report errors
    --mixed               reset HEAD and index
    --hard                reset HEAD, index and working tree
`
	p := parseHelp(text)
	if len(p.Usage) != 3 {
		t.Fatalf("usage = %d lines, want 3", len(p.Usage))
	}
	if p.Usage[1] != "git reset [-q] [<tree-ish>] [--] <pathspec>..." {
		t.Errorf("usage[1] = %q", p.Usage[1])
	}
	if p.Usage[2] != "DEPRECATED: git reset [-q] [--stdin [-z]] [<tree-ish>]" {
		t.Errorf("usage[2] = %q", p.Usage[2])
	}
	if len(p.Flags) != 3 {
		t.Fatalf("flags = %d, want 3", len(p.Flags))
	}
	if p.Flags[0].Name != "quiet" || p.Flags[1].Name != "mixed" || p.Flags[2].Name != "hard" {
		t.Errorf("flags = %+v", p.Flags)
	}
}

func TestParseHelpNonstandardStyles(t *testing.T) {
	const sendEmail = `git send-email [<options>] <file|directory>
git send-email --dump-aliases

  Composing:
    --from                  <str>  * Email From:
    --[no-]xmailer          * Add "X-Mailer:" header (default).
`
	p := parseHelp(sendEmail)
	if len(p.Usage) != 2 || p.Usage[0] != "git send-email [<options>] <file|directory>" {
		t.Errorf("usage = %q, want the two leading synopsis lines", p.Usage)
	}
	if len(p.Flags) != 2 {
		t.Fatalf("flags = %d, want 2", len(p.Flags))
	}
	if p.Flags[0].Name != "from" || !strings.Contains(p.Flags[0].Description, "Email From") {
		t.Errorf("flag from = %+v", p.Flags[0])
	}
	if p.Flags[1].Name != "xmailer" || !strings.Contains(p.Flags[1].Description, "X-Mailer") {
		t.Errorf("flag xmailer = %+v", p.Flags[1])
	}

	const credentialManager = `Description:

Usage:
  git-credential-manager [command] [options]

Options:
  --no-ui         Do not use graphical user interface prompts
  -?, -h, --help  Show help and usage information
`
	p = parseHelp(credentialManager)
	if len(p.Usage) != 1 || p.Usage[0] != "git-credential-manager [command] [options]" {
		t.Errorf("usage = %q, want the indented usage line", p.Usage)
	}
	if len(p.Flags) != 2 || p.Flags[0].Name != "no-ui" || p.Flags[1].Name != "help" {
		t.Errorf("flags = %+v, want no-ui and help", p.Flags)
	}
}

func TestProseSummary(t *testing.T) {
	const lfs = `git lfs <command> [<args>]


Git LFS is a system for managing and versioning large files in
association with a Git repository. Instead of storing the large files
within the Git repository as blobs, Git LFS stores special "pointer"
files in the repository, while storing the actual file contents on a
Git LFS server.

Commands
--------
  clean    Clean a repository of unneeded large files
`
	want := "Git LFS is a system for managing and versioning large files in association with a Git repository."
	if got := proseSummary(lfs); got != want {
		t.Errorf("proseSummary = %q, want %q", got, want)
	}
	if got := proseSummary("usage: git commit [x]\n\n    -q quiet\n"); got != "" {
		t.Errorf("proseSummary on structured help = %q, want empty", got)
	}
}

func TestIntentAndRisk(t *testing.T) {
	if got := intentFor("format-patch"); got != "format patch email export" {
		t.Errorf("intentFor(format-patch) = %q", got)
	}
	if got := intentFor("commit"); got != "commit save changes message amend" {
		t.Errorf("intentFor(commit) = %q", got)
	}
	if got := intentFor("rev-parse"); got != "rev parse revision hash query" {
		t.Errorf("intentFor(rev-parse) = %q", got)
	}
	if got := riskHints("status", nil); got != nil {
		t.Errorf("riskHints(status) = %v, want none", got)
	}
	if got := riskHints("clean", nil); !reflect.DeepEqual(got, []string{"destructive"}) {
		t.Errorf("riskHints(clean) = %v, want destructive", got)
	}
	if got := riskHints("branch", []spellbook.Flag{{Name: "delete", Short: "D"}}); !reflect.DeepEqual(got, []string{"destructive"}) {
		t.Errorf("riskHints(branch with -D) = %v, want destructive", got)
	}
	if got := riskHints("log", []spellbook.Flag{{Name: "all"}}); got != nil {
		t.Errorf("riskHints(log with --all) = %v, want none", got)
	}
}

func TestHumanize(t *testing.T) {
	cases := map[string]string{
		"format-patch":           "format patch",
		"rev-parse":              "rev parse",
		"web--browse":            "web browse",
		"update-git-for-windows": "update git for windows",
	}
	for in, want := range cases {
		if got := humanize(in); got != want {
			t.Errorf("humanize(%q) = %q, want %q", in, got, want)
		}
	}
}
