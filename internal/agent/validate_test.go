package agent

import (
	"context"
	"strings"
	"testing"

	"spell/internal/testbook"
)

func TestResolveArgv(t *testing.T) {
	ctx := context.Background()
	store := testbook.BuildStore(t)

	t.Run("alias canonicalized", func(t *testing.T) {
		res, err := resolveArgv(ctx, store, toolCache{}, []string{"cf", "dns", "records", "list", "-z", "example.com"}, nil)
		if err != nil {
			t.Fatalf("resolveArgv: %v", err)
		}
		if got := strings.Join(res.Argv, " "); got != "cloudflare dns records list -z example.com" {
			t.Fatalf("canonical argv = %q", got)
		}
		if res.Entry.ID != "cloudflare:dns:records:list" || res.Tool.ID != "cloudflare" {
			t.Fatalf("unexpected resolution: %+v", res)
		}
		if len(res.Flags) != 1 || res.Flags[0] != "zone" {
			t.Fatalf("unexpected flags: %v", res.Flags)
		}
	})

	t.Run("case insensitive path canonicalized", func(t *testing.T) {
		res, err := resolveArgv(ctx, store, toolCache{}, []string{"Git", "COMMIT", "--amend"}, nil)
		if err != nil {
			t.Fatalf("resolveArgv: %v", err)
		}
		if got := strings.Join(res.Argv, " "); got != "git commit --amend" {
			t.Fatalf("canonical argv = %q", got)
		}
	})

	t.Run("short flag cluster with trailing value", func(t *testing.T) {
		res, err := resolveArgv(ctx, store, toolCache{}, []string{"git", "commit", "-am", "fix bug"}, nil)
		if err != nil {
			t.Fatalf("resolveArgv: %v", err)
		}
		if len(res.Flags) != 2 || res.Flags[0] != "all" || res.Flags[1] != "message" {
			t.Fatalf("unexpected flags: %v", res.Flags)
		}
		if got := strings.Join(res.Argv, " "); got != "git commit -am fix bug" {
			t.Fatalf("argv = %q", got)
		}
	})

	t.Run("short flag attached value", func(t *testing.T) {
		for _, argv := range [][]string{
			{"git", "commit", "-mfix bug"},
			{"git", "commit", "-m=fix bug"},
			{"git", "commit", "--message=fix bug"},
		} {
			res, err := resolveArgv(ctx, store, toolCache{}, argv, nil)
			if err != nil {
				t.Fatalf("resolveArgv(%v): %v", argv, err)
			}
			if len(res.Flags) != 1 || res.Flags[0] != "message" {
				t.Fatalf("resolveArgv(%v): flags = %v", argv, res.Flags)
			}
		}
	})

	t.Run("single dash long flags", func(t *testing.T) {
		res, err := resolveArgv(ctx, store, toolCache{}, []string{"terraform", "plan", "-var", "region=us-east-1", "-auto-approve=true"}, nil)
		if err != nil {
			t.Fatalf("resolveArgv: %v", err)
		}
		if len(res.Flags) != 2 || res.Flags[0] != "var" || res.Flags[1] != "auto-approve" {
			t.Fatalf("unexpected flags: %v", res.Flags)
		}
		if _, err := resolveArgv(ctx, store, toolCache{}, []string{"terraform", "plan", "--var", "x=1"}, nil); err == nil {
			t.Fatal("expected double-dash --var to be rejected for terraform")
		}
	})

	t.Run("operands and value flags", func(t *testing.T) {
		res, err := resolveArgv(ctx, store, toolCache{}, []string{"curl", "-X", "POST", "-d", `{"a":1}`, "https://example.com"}, nil)
		if err != nil {
			t.Fatalf("resolveArgv: %v", err)
		}
		if len(res.Flags) != 2 || res.Flags[0] != "request" || res.Flags[1] != "data" {
			t.Fatalf("unexpected flags: %v", res.Flags)
		}
		if len(res.Operands) != 1 || res.Operands[0] != "https://example.com" {
			t.Fatalf("unexpected operands: %v", res.Operands)
		}
	})

	t.Run("unknown flags and missing values", func(t *testing.T) {
		cases := []struct {
			argv []string
			want string
		}{
			{[]string{"git", "commit", "--allow-empty-message"}, "unknown flag --allow-empty-message for git commit"},
			{[]string{"git", "commit", "-x"}, "unknown flag -x for git commit"},
			{[]string{"git", "commit", "--message"}, "requires a value"},
			{[]string{"git", "commit", "-m"}, "requires a value"},
			{[]string{"terraform", "plan", "-nope"}, "unknown flag -nope for terraform plan"},
			{[]string{"nope", "run"}, `unknown tool "nope"`},
			{[]string{"git", "frobnicate"}, `unknown command "frobnicate" for tool "git"`},
			{[]string{"git"}, "no command path given"},
		}
		for _, tc := range cases {
			_, err := resolveArgv(ctx, store, toolCache{}, tc.argv, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("resolveArgv(%v) error = %v, want substring %q", tc.argv, err, tc.want)
			}
		}
	})

	t.Run("allowed entries enforced", func(t *testing.T) {
		allowed := map[string]struct{}{"git:commit": {}}
		if _, err := resolveArgv(ctx, store, toolCache{}, []string{"git", "commit", "--amend"}, allowed); err != nil {
			t.Fatalf("expected allowed entry to pass: %v", err)
		}
		_, err := resolveArgv(ctx, store, toolCache{}, []string{"git", "reset", "--hard"}, allowed)
		if err == nil || !strings.Contains(err.Error(), "not in the retrieved spellbook entries") {
			t.Fatalf("expected unretrieved entry rejection, got %v", err)
		}
	})

	t.Run("flag value that looks like a flag is consumed", func(t *testing.T) {
		res, err := resolveArgv(ctx, store, toolCache{}, []string{"git", "commit", "-m", "--weird"}, nil)
		if err != nil {
			t.Fatalf("resolveArgv: %v", err)
		}
		if len(res.Flags) != 1 || res.Flags[0] != "message" {
			t.Fatalf("unexpected flags: %v", res.Flags)
		}
	})
}

func TestHasPlaceholder(t *testing.T) {
	cases := []struct {
		argv []string
		want bool
	}{
		{[]string{"git", "commit", "-m", "hello"}, false},
		{[]string{"aws", "s3api", "put-object", "--bucket", "<bucket-name>"}, true},
		{[]string{"cmd", "a<b", "c>d"}, false},
		{[]string{"cmd", "<>"}, false},
		{[]string{"cmd", "prefix-<id>-suffix"}, true},
	}
	for _, tc := range cases {
		if got := HasPlaceholder(tc.argv); got != tc.want {
			t.Errorf("HasPlaceholder(%v) = %v, want %v", tc.argv, got, tc.want)
		}
	}
}

