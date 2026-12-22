package search_test

import (
	"context"
	"database/sql"
	"reflect"
	"strconv"
	"testing"

	"spell/internal/search"
	"spell/internal/spellbook"
	"spell/internal/testbook"
)

// opsResult returns one additional test pack for concepts that the shared
// testbook fixture does not cover (secrets and environment variables, scaling,
// snapshots and backups, IAM permissions, SSH, issues, downloads, and
// infrastructure teardown). It is combined with testbook.Results() in ranking
// tests and benchmarks.
func opsResult() spellbook.Result {
	return spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "ops", Name: "ops", Summary: "Operations CLI", Version: "1.0.0",
			SourceKind: "help", SourceRef: "fixture:ops", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{ID: "ops:secrets:create", Tool: "ops", Path: []string{"secrets", "create"}, Summary: "Store a secret environment variable", Intent: "secrets secret env variables create"},
			{ID: "ops:secrets:list", Tool: "ops", Path: []string{"secrets", "list"}, Summary: "List secret environment variables", Intent: "secrets secret env variables list show"},
			{ID: "ops:scale:deployment", Tool: "ops", Path: []string{"scale", "deployment"}, Summary: "Scale deployment replicas", Intent: "scale replicas deployment autoscale update"},
			{ID: "ops:snapshot:create", Tool: "ops", Path: []string{"snapshot", "create"}, Summary: "Create a disk snapshot backup", Intent: "snapshot backup create volume disk"},
			{ID: "ops:snapshot:restore", Tool: "ops", Path: []string{"snapshot", "restore"}, Summary: "Restore from a snapshot backup", Intent: "snapshot backup restore volume disk"},
			{ID: "ops:iam:role:create", Tool: "ops", Path: []string{"iam", "role", "create"}, Summary: "Create an IAM role with permissions", Intent: "role permission policy iam create access"},
			{ID: "ops:iam:policy:list", Tool: "ops", Path: []string{"iam", "policy", "list"}, Summary: "List IAM permission policies", Intent: "role permission policy iam list show"},
			{ID: "ops:ssh:connect", Tool: "ops", Path: []string{"ssh", "connect"}, Summary: "SSH into a server instance", Intent: "ssh connect server instance exec"},
			{ID: "ops:issues:create", Tool: "ops", Path: []string{"issues", "create"}, Summary: "Create a new issue", Intent: "issue issues create new bug ticket"},
			{ID: "ops:issues:list", Tool: "ops", Path: []string{"issues", "list"}, Summary: "List issues", Intent: "issue issues list show bug ticket"},
			{ID: "ops:services:update", Tool: "ops", Path: []string{"services", "update"}, Summary: "Update a service configuration", Intent: "update edit modify service configuration"},
			{ID: "ops:objects:get", Tool: "ops", Path: []string{"objects", "get"}, Summary: "Download an object from a bucket", Intent: "download object bucket storage get pull"},
			{ID: "ops:infra:destroy", Tool: "ops", Path: []string{"infra", "destroy"}, Summary: "Destroy infrastructure resources", Intent: "destroy infrastructure teardown remove"},
		},
	}
}

// rankingResults returns testbook results plus the supplementary ops pack.
func rankingResults() []spellbook.Result {
	results := testbook.Results()
	return append(results, opsResult())
}

// buildPacks builds one SQLite pack per tool result and returns a multi-pack
// search engine over every pack. Each pack is removed when the test finishes.
func buildPacks(tb testing.TB, results []spellbook.Result) (*search.Engine, int) {
	tb.Helper()
	ctx := context.Background()
	dbs := make([]*sql.DB, 0, len(results))
	for i, r := range results {
		prepared, err := spellbook.PrepareResults([]spellbook.Result{r})
		if err != nil {
			tb.Fatalf("PrepareResults: %v", err)
		}
		path := tb.TempDir() + "/pack-" + strconv.Itoa(i) + ".db"
		if _, err := spellbook.BuildDB(ctx, path, prepared); err != nil {
			tb.Fatalf("BuildDB: %v", err)
		}
		store, err := spellbook.Open(ctx, path)
		if err != nil {
			tb.Fatalf("Open: %v", err)
		}
		tb.Cleanup(func() { store.Close() })
		dbs = append(dbs, store.DB())
	}
	return search.NewMulti(dbs...), len(dbs)
}

func topIDs(hits []search.Hit, n int) []string {
	if len(hits) < n {
		n = len(hits)
	}
	out := make([]string, 0, n)
	for _, h := range hits[:n] {
		out = append(out, h.EntryID)
	}
	return out
}

func TestMultiPackRankingNaturalQueries(t *testing.T) {
	ctx := context.Background()
	eng, packs := buildPacks(t, rankingResults())
	if packs < 9 {
		t.Fatalf("expected at least 9 packs, got %d", packs)
	}

	cases := []struct {
		query string
		// want lists entry IDs accepted as the top hit. A single ID means the
		// top hit is unambiguous; several IDs allow near-tied plausible
		// matches in top positions.
		want []string
	}{
		// Undo, unstage, discard changes.
		{"undo last commit", []string{"git:commit", "git:reset", "git:revert"}},
		{"unstage a file", []string{"git:reset"}},
		{"discard changes", []string{"git:reset"}},
		{"discard local changes", []string{"git:reset"}},
		// Deploy, publish, release.
		{"deploy to cloudflare pages", []string{"cloudflare:pages:deploy"}},
		{"publish site", []string{"cloudflare:pages:deploy"}},
		{"release a deploy to render", []string{"render:deploys:create"}},
		{"new deploy on render", []string{"render:deploys:create"}},
		// Delete, remove, terminate, destroy.
		{"delete a service", []string{"render:services:delete"}},
		{"remove untracked files", []string{"git:clean"}},
		{"terminate ec2 instances", []string{"awscli:ec2:terminate-instances"}},
		{"destroy pods", []string{"kubectl:delete"}},
		{"delete pod in namespace", []string{"kubectl:delete"}},
		// List, show, get, describe.
		{"list s3 buckets", []string{"awscli:s3api:list-buckets"}},
		{"list buckets", []string{"awscli:s3api:list-buckets"}},
		{"get pods", []string{"kubectl:get"}},
		{"list pods", []string{"kubectl:get"}},
		{"list pods in namespace", []string{"kubectl:get"}},
		{"describe ec2 instances", []string{"awscli:ec2:describe-instances"}},
		{"list docker images", []string{"docker:ps"}},
		{"list containers", []string{"docker:ps"}},
		// Logs, tail.
		{"show logs for pod", []string{"kubectl:logs"}},
		{"tail container logs", []string{"kubectl:logs"}},
		{"follow logs", []string{"kubectl:logs"}},
		{"show pod logs", []string{"kubectl:logs"}},
		// Create, new.
		{"create pull request", []string{"gh:pr:create"}},
		{"add object to bucket", []string{"awscli:s3api:put-object"}},
		{"create bucket", []string{"awscli:s3api:put-object"}},
		// Update, edit.
		{"edit commit message", []string{"git:commit"}},
		{"update service configuration", []string{"ops:services:update"}},
		// Secrets, env, variables.
		{"secrets env variables", []string{"ops:secrets:create", "ops:secrets:list"}},
		{"list secrets", []string{"ops:secrets:list"}},
		{"store secret variable", []string{"ops:secrets:create"}},
		// DNS, records.
		{"show dns records", []string{"cloudflare:dns:records:list"}},
		{"list dns records", []string{"cloudflare:dns:records:list"}},
		// Buckets, objects, upload, download.
		{"upload object to bucket", []string{"awscli:s3api:put-object"}},
		{"put object in bucket", []string{"awscli:s3api:put-object"}},
		{"download object from bucket", []string{"ops:objects:get"}},
		// Containers, images, pods, namespaces.
		{"build docker image", []string{"docker:build"}},
		{"run container from image", []string{"docker:run"}},
		{"list images", []string{"docker:ps", "kubectl:get"}},
		// Plan, apply, destroy infrastructure.
		{"plan infrastructure changes", []string{"terraform:plan"}},
		{"apply terraform changes", []string{"terraform:apply"}},
		{"destroy infrastructure", []string{"ops:infra:destroy", "kubectl:delete", "terraform:apply"}},
		// Rollback.
		{"rollback commit", []string{"git:revert"}},
		{"rollback a deploy", []string{"git:revert", "cloudflare:pages:deploy", "render:deploys"}},
		// Scale.
		{"scale deployment", []string{"ops:scale:deployment"}},
		{"scale replicas", []string{"ops:scale:deployment"}},
		{"scale pods to 3 replicas", []string{"ops:scale:deployment"}},
		// Exec, ssh.
		{"exec into container", []string{"docker:run"}},
		{"ssh to server", []string{"ops:ssh:connect"}},
		{"ssh into instance", []string{"ops:ssh:connect"}},
		// HTTP request, header, auth.
		{"http request with header", []string{"curl"}},
		{"curl with auth header", []string{"curl"}},
		{"follow redirects", []string{"curl"}},
		// Tags, releases.
		{"push tags", []string{"git:push"}},
		{"release tags", []string{"git:push"}},
		// Pull request, issue, merge.
		{"merge pull request", []string{"gh:pr:merge"}},
		{"list pull requests", []string{"gh:pr:list"}},
		{"create issue", []string{"ops:issues:create"}},
		{"list issues", []string{"ops:issues:list"}},
		// Role, permission, policy.
		{"role permission policy", []string{"ops:iam:role:create", "ops:iam:policy:list"}},
		{"create iam role", []string{"ops:iam:role:create"}},
		{"list permission policies", []string{"ops:iam:policy:list"}},
		// Snapshot, backup.
		{"create snapshot backup", []string{"ops:snapshot:create"}},
		{"restore backup", []string{"ops:snapshot:restore"}},
		{"snapshot volume", []string{"ops:snapshot:restore", "ops:snapshot:create"}},
	}

	for _, tc := range cases {
		hits, err := eng.Search(ctx, tc.query, search.Options{Limit: 5})
		if err != nil {
			t.Fatalf("Search(%q): %v", tc.query, err)
		}
		if len(hits) == 0 {
			t.Errorf("Search(%q): no hits", tc.query)
			continue
		}
		ok := false
		for _, w := range tc.want {
			if hits[0].EntryID == w {
				ok = true
				break
			}
		}
		if !ok {
			t.Errorf("Search(%q) top = %s, want one of %v (top 3: %v)", tc.query, hits[0].EntryID, tc.want, topIDs(hits, 3))
		}
	}
}

func TestRankingDeterministicAcrossRuns(t *testing.T) {
	ctx := context.Background()
	eng, _ := buildPacks(t, rankingResults())
	queries := []string{
		"create pull request",
		"list images",
		"release tags",
		"download file",
		"rollback a deploy",
	}
	for _, q := range queries {
		first, err := eng.Search(ctx, q, search.Options{Limit: 5})
		if err != nil {
			t.Fatalf("Search(%q): %v", q, err)
		}
		second, err := eng.Search(ctx, q, search.Options{Limit: 5})
		if err != nil {
			t.Fatalf("second Search(%q): %v", q, err)
		}
		if !reflect.DeepEqual(first, second) {
			t.Errorf("Search(%q) is not deterministic:\n first: %+v\nsecond: %+v", q, first, second)
		}
	}
}
