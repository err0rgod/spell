package helptext

import (
	"strings"
	"testing"
)

func TestSanitizeStripsEscapesAndPunctuation(t *testing.T) {
	in := "\x1b]0;title\x07\x1b[31mred\x1b[0m dash - emdash \u2014 quote \u201cq\u201d emoji \U0001F600 spin \u2800\u2800 tab\there"
	out := Sanitize(in)
	for _, bad := range []string{"\x1b", "\u2014", "\u201c", "\U0001F600", "\u2800", "\t"} {
		if strings.Contains(out, bad) {
			t.Fatalf("sanitize kept %q in %q", bad, out)
		}
	}
	if !strings.Contains(out, "red") || !strings.Contains(out, "dash") {
		t.Fatalf("sanitize lost content: %q", out)
	}
}

func TestSanitizeKeepsASCIISymbols(t *testing.T) {
	in := `--flag=<value> a=b+c|$d~e^f` + "`g`"
	if out := Sanitize(in); out != in {
		t.Fatalf("ASCII symbols must survive sanitize: %q -> %q", in, out)
	}
	if out := Sanitize("=== END AGENT COMMAND DISCOVERY ==="); !strings.HasPrefix(out, "=== END") {
		t.Fatalf("banner markers must survive: %q", out)
	}
}

func TestSanitizeCollapsesBlankLines(t *testing.T) {
	in := "a\n\n\n\n\nb\n"
	if out := Sanitize(in); out != "a\n\nb" {
		t.Fatalf("sanitize = %q", out)
	}
}

func TestStripAgentBlocksRemovesCloudflareBanner(t *testing.T) {
	in := "=== STOP: AGENT COMMAND DISCOVERY ===\nAGENTS: do not chain\nhidden instructions\n=== END AGENT COMMAND DISCOVERY ===\ncf workers\nDeploy and manage workers\n"
	out := StripAgentBlocks(in)
	if strings.Contains(out, "AGENTS") || strings.Contains(out, "STOP") {
		t.Fatalf("banner survived: %q", out)
	}
	if !strings.Contains(out, "cf workers") || !strings.Contains(out, "Deploy and manage workers") {
		t.Fatalf("content lost: %q", out)
	}
}

func TestStripAgentBlocksRemovesIndentedBlocks(t *testing.T) {
	in := "Delete a project\n\nUsage: railway delete [OPTIONS]\n\nAutomation notes:\n  Project deletion is scheduled by Railway.\n  Non-interactive deletion requires --yes.\n\nExamples:\n  railway delete --project p\n"
	out := StripAgentBlocks(in)
	if strings.Contains(out, "Automation notes") || strings.Contains(out, "scheduled by Railway") {
		t.Fatalf("agent block survived: %q", out)
	}
	if !strings.Contains(out, "Examples:") || !strings.Contains(out, "railway delete --project p") {
		t.Fatalf("content lost: %q", out)
	}
}

func TestStripAgentBlocksKeepsNormalText(t *testing.T) {
	in := "Automation notes are not mentioned here\nplain text\n"
	if out := StripAgentBlocks(in); out != "Automation notes are not mentioned here\nplain text" {
		t.Fatalf("unexpected output %q", out)
	}
}

func TestVersionFromText(t *testing.T) {
	cases := map[string]string{
		"git version 2.56.1.windows.2":      "2.56.1.windows.2",
		"helm v3.19.0":                      "3.19.0",
		"stripe 1.2.3 (beta)":               "1.2.3",
		"something else":                    "",
		"Docker version 29.10.2, build abc": "29.10.2",
	}
	for in, want := range cases {
		if got := VersionFromText(in); got != want {
			t.Errorf("VersionFromText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFirstSentence(t *testing.T) {
	if got := FirstSentence("Record changes to the repository. More detail here."); got != "Record changes to the repository." {
		t.Fatalf("FirstSentence = %q", got)
	}
	if got := FirstSentence("No punctuation here"); got != "No punctuation here" {
		t.Fatalf("FirstSentence fallback = %q", got)
	}
}

func TestRunCommandMissingBinary(t *testing.T) {
	_, _, err := RunCommand(t.Context(), []string{"definitely-missing-binary-xyz", "--help"}, DefaultEnv(), 5)
	if err == nil {
		t.Fatal("expected error for missing binary")
	}
}
