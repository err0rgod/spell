package search_test

import (
	"context"
	"testing"

	"spell/internal/search"
	"spell/internal/spellbook"
)

func pathRecallFixture() spellbook.Result {
	return spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "awscli", Name: "aws", Summary: "Amazon Web Services CLI", Version: "1.0.0",
			SourceKind: "help", SourceRef: "fixture:awscli", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{ID: "awscli:ec2:run-instances", Tool: "awscli", Path: []string{"ec2", "run-instances"},
				Summary: "Launches the specified number of instances using an AMI for which you have permissions.",
				Intent:  "run instances elastic compute cloud vm servers ec2"},
			{ID: "awscli:ec2:create-instance-event-window", Tool: "awscli", Path: []string{"ec2", "create-instance-event-window"},
				Summary: "Creates an event window for instance events.",
				Intent:  "create instance event window elastic compute cloud instances vm servers ec2"},
			{ID: "awscli:ec2:create-route-server", Tool: "awscli", Path: []string{"ec2", "create-route-server"},
				Summary: "Creates a new route server to manage dynamic routing in a VPC.",
				Intent:  "create route server elastic compute cloud instances vm servers ec2"},
			{ID: "awscli:ec2:create-volume", Tool: "awscli", Path: []string{"ec2", "create-volume"},
				Summary: "Creates an EBS volume that can be attached to an instance in the same Availability Zone.",
				Intent:  "create volume new add elastic compute cloud instances vm servers ec2"},
			{ID: "awscli:ec2:allocate-address", Tool: "awscli", Path: []string{"ec2", "allocate-address"},
				Summary: "Allocates an Elastic IP address to your Amazon Web Services account.",
				Intent:  "allocate address elastic compute cloud instances vm servers ec2"},
			{ID: "awscli:ec2:associate-address", Tool: "awscli", Path: []string{"ec2", "associate-address"},
				Summary: "Associates an Elastic IP address with an instance or a network interface.",
				Intent:  "associate address elastic compute cloud instances vm servers ec2"},
		},
	}
}

func TestPathRecallNaturalGoalClauses(t *testing.T) {
	ctx := context.Background()
	eng, _ := buildPacks(t, []spellbook.Result{pathRecallFixture()})
	cases := []struct {
		query string
		want  []string
	}{
		{"i want to create a ec2 instance", []string{"awscli:ec2:run-instances"}},
		{"attach a elastic ip to it", []string{"awscli:ec2:allocate-address", "awscli:ec2:associate-address"}},
		{"allocate 1000 gb of disk storage", []string{"awscli:ec2:create-volume"}},
	}
	for _, tc := range cases {
		hits, err := eng.Search(ctx, tc.query, search.Options{Limit: 5, PathRecall: true})
		if err != nil {
			t.Fatalf("Search(%q): %v", tc.query, err)
		}
		if len(hits) == 0 {
			t.Fatalf("Search(%q): no hits", tc.query)
		}
		if len(tc.want) == 1 && hits[0].EntryID != tc.want[0] {
			t.Fatalf("Search(%q) top = %s, want %s (top: %v)", tc.query, hits[0].EntryID, tc.want[0], topIDs(hits, 5))
		}
		if len(tc.want) > 1 {
			for _, want := range tc.want {
				found := false
				for _, h := range hits {
					if h.EntryID == want {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("Search(%q) missing %s (top: %v)", tc.query, want, topIDs(hits, 5))
				}
			}
		}
	}
}

func TestPathRecallIncludesAllocateAddressForElasticIP(t *testing.T) {
	ctx := context.Background()
	eng, _ := buildPacks(t, []spellbook.Result{pathRecallFixture()})
	hits, err := eng.Search(ctx, "attach a elastic ip to it", search.Options{Limit: 5, PathRecall: true})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	found := false
	for _, h := range hits {
		if h.EntryID == "awscli:ec2:allocate-address" {
			found = true
		}
	}
	if !found {
		t.Fatalf("allocate-address not in top hits: %v", topIDs(hits, 5))
	}
}
