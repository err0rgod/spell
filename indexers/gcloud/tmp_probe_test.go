package gcloud

import (
	"os"
	"testing"
)

func TestTmpProbe(t *testing.T) {
	for _, name := range []string{"storage", "storage_buckets", "iam", "iam_service-accounts", "run_services", "sql_instances", "auth", "config", "auth_print-access-token"} {
		raw, err := os.ReadFile(`C:\Users\ndgam\AppData\Local\Temp\opencode\gcloudtest\` + name + `.html`)
		if err != nil {
			t.Fatal(err)
		}
		text, err := extractPage(string(raw))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		doc := parseDocsText(text)
		t.Logf("=== %s: summary=%q synopsis=%q args=%d flags=%d global=%d examples=%d children=%d wide=%d", name, doc.Summary, doc.Synopsis, len(doc.Args), len(doc.Flags), len(doc.GlobalDefs), len(doc.Examples), len(doc.Children), len(doc.WideFlagNames))
		for _, a := range doc.Args {
			t.Logf("  arg %s req=%v var=%v desc=%q", a.Name, a.Required, a.Variadic, a.Description)
		}
		for _, f := range doc.Flags {
			t.Logf("  flag %s short=%q type=%q desc=%q", f.Name, f.Short, f.Type, f.Description[:min(len(f.Description), 80)])
		}
		for _, ex := range doc.Examples {
			t.Logf("  example %q desc=%q", ex.Command, ex.Description)
		}
		for i, c := range doc.Children {
			if i < 6 {
				t.Logf("  child %s: %q", c.name, c.Summary)
			}
		}
	}
}
