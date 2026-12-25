package search_test

import (
	"context"
	"testing"

	"spell/internal/search"
	"spell/internal/spellbook"
)

func issueToolsResult() []spellbook.Result {
	return []spellbook.Result{
		{
			Tool: spellbook.ToolInfo{
				ID: "curl", Name: "curl", Summary: "Transfer data from or to a server",
				Version: "8.23.0", SourceKind: "help", SourceRef: "fixture:curl", AdapterVersion: "1",
			},
			Entries: []spellbook.Entry{{
				ID: "curl", Tool: "curl", Summary: "Transfer data from or to a server",
				Explanation: "Download or upload a file over HTTP, with options to follow redirects.",
				Intent:      "http request download upload api rest json header auth",
				Flags: []spellbook.Flag{
					{Name: "location", Short: "L", Type: "bool", Description: "Follow redirects"},
					{Name: "output", Short: "o", Type: "string", Description: "Write to a file instead of stdout"},
				},
				Examples: []spellbook.Example{{Command: "curl -L https://example.com", Description: "Follow redirects"}},
			}},
		},
		{
			Tool: spellbook.ToolInfo{
				ID: "az", Name: "az", Summary: "Azure CLI",
				Version: "2.94.1", SourceKind: "help", SourceRef: "fixture:az", AdapterVersion: "1",
			},
			Entries: []spellbook.Entry{
				{
					ID: "az:storage:blob:download", Tool: "az", Path: []string{"storage", "blob", "download"},
					Summary: "Download a blob to a file path.",
					Intent:  "storage blob download account",
				},
				{
					ID: "az:storage:blob:download-batch", Tool: "az", Path: []string{"storage", "blob", "download-batch"},
					Summary: "Download blobs from a blob container recursively.",
					Intent:  "storage blob download batch",
				},
			},
		},
		{
			Tool: spellbook.ToolInfo{
				ID: "docker", Name: "docker", Summary: "Docker CLI",
				Version: "29.10.2", SourceKind: "help", SourceRef: "fixture:docker", AdapterVersion: "1",
			},
			Entries: []spellbook.Entry{
				{
					ID: "docker:container:prune", Tool: "docker", Path: []string{"container", "prune"},
					Summary: "Remove all stopped containers",
					Intent:  "container prune images containers delete remove destroy terminate purge",
				},
				{
					ID: "docker:compose:rm", Tool: "docker", Path: []string{"compose", "rm"},
					Summary: "Removes stopped service containers By default, anonymous volumes attached to containers will not be removed.",
					Intent:  "compose rm delete remove destroy terminate purge",
				},
				{
					ID: "docker:container:kill", Tool: "docker", Path: []string{"container", "kill"},
					Summary: "Kill one or more running containers",
					Intent:  "container kill images containers delete remove destroy terminate purge",
				},
				{
					ID: "docker:kill", Tool: "docker", Path: []string{"kill"},
					Summary: "Kill one or more running containers",
					Intent:  "kill delete remove destroy terminate purge container",
				},
			},
		},
		{
			Tool: spellbook.ToolInfo{
				ID: "flyctl", Name: "flyctl", Summary: "Fly.io CLI",
				Version: "0.5.39", SourceKind: "help", SourceRef: "fixture:flyctl", AdapterVersion: "1",
			},
			Entries: []spellbook.Entry{{
				ID: "flyctl:machine:kill", Tool: "flyctl", Path: []string{"machine", "kill"},
				Summary: "Send SIGKILL to a Fly Machine, ending its processes immediately without a graceful shutdown.",
				Intent:  "machine kill",
				Flags:   []spellbook.Flag{{Name: "app", Short: "a", Type: "string", Description: "Application name"}},
			}},
		},
	}
}

func TestDownloadFollowRedirectsPrefersCurl(t *testing.T) {
	ctx := context.Background()
	eng, _ := buildPacks(t, issueToolsResult())
	hits, err := eng.Search(ctx, "Download a file and follow redirects", search.Options{Limit: 5})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) == 0 || hits[0].EntryID != "curl" {
		t.Fatalf("top hits = %v, want curl first", topIDs(hits, 5))
	}
	if hits[0].Example != "curl -L https://example.com" {
		t.Fatalf("example = %q, want curl example", hits[0].Example)
	}
}

func TestDeleteStoppedContainersPrefersPrune(t *testing.T) {
	ctx := context.Background()
	eng, _ := buildPacks(t, issueToolsResult())
	hits, err := eng.Search(ctx, "Delete all stopped containers", search.Options{Limit: 5})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) == 0 || hits[0].EntryID != "docker:container:prune" {
		t.Fatalf("top hits = %v, want docker:container:prune first", topIDs(hits, 5))
	}
}

func TestUnsupportedPortQueryReturnsNoMatch(t *testing.T) {
	ctx := context.Background()
	eng, _ := buildPacks(t, issueToolsResult())
	hits, err := eng.Search(ctx, "Kill a process on port 3000", search.Options{Limit: 5})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("unsupported query returned junk hits: %v", topIDs(hits, 5))
	}
}
