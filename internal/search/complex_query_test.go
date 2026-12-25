package search_test

import (
	"context"
	"testing"

	"spell/internal/search"
	"spell/internal/spellbook"
)

// complexQueryFixture models the noisy multi-tool request that used to rank
// huge AWS help pages above the commands the user actually described. The
// transfer and RDS entries deliberately carry long flag descriptions with
// incidental query words, matching the real AWS CLI help pages.
func complexQueryFixture() spellbook.Result {
	return spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "awscli", Name: "aws", Summary: "Amazon Web Services command line interface",
			Version: "1.44.18", SourceKind: "help", SourceRef: "fixture:awscli", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{
				ID: "awscli:transfer:create-server", Tool: "awscli", Path: []string{"transfer", "create-server"},
				Summary: "Instantiates an auto-scaling virtual server based on the selected file transfer protocol.",
				Intent:  "create server new add transfer family",
				Flags: []spellbook.Flag{
					{Name: "identity-provider-details", Description: "Required when IdentityProviderType is set to AWS_DIRECTORY_SERVICE, Amazon Web Services_LAMBDA or API_GATEWAY."},
					{Name: "endpoint-details", Description: "You can attach Elastic IP addresses and make your endpoint accessible to clients over the internet, or host it inside your VPC."},
					{Name: "domain", Description: "The domain of the storage system that is used for file transfers."},
					{Name: "protocol", Description: "The default value is SERVICE_MANAGED, which allows you to control access."},
				},
			},
			{
				ID: "awscli:rds:create-db-instance", Tool: "awscli", Path: []string{"rds", "create-db-instance"},
				Summary: "Creates a new DB instance.",
				Intent:  "create instance db database sql rds",
				Flags: []spellbook.Flag{
					{Name: "domain", Description: "The Active Directory directory ID to create the DB instance in."},
					{Name: "domain-dns-ips", Description: "The IPv4 DNS IP addresses of your primary and secondary Active Directory domain controllers."},
					{Name: "backup-retention-period", Description: "The number of days for which automated backups are retained."},
				},
			},
			{
				ID: "awscli:lambda:create-function", Tool: "awscli", Path: []string{"lambda", "create-function"},
				Summary: "Creates a Lambda Event Function.",
				Intent:  "create function new add lambda functions serverless",
				Flags: []spellbook.Flag{
					{Name: "function-name", Description: "The name of the Lambda function."},
					{Name: "runtime", Description: "The identifier of the function's runtime."},
					{Name: "role", Description: "The Amazon Resource Name of the function's execution role."},
				},
			},
			{
				ID: "awscli:lambda:create-alias", Tool: "awscli", Path: []string{"lambda", "create-alias"},
				Summary: "Creates an alias for a Lambda function version.",
				Intent:  "create alias lambda function",
			},
		},
	}
}

func cloudflareComplexQueryFixture() spellbook.Result {
	return spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "cloudflare", Name: "cloudflare", Aliases: []string{"cf"},
			Summary: "The Cloudflare CLI - manage your Cloudflare resources",
			Version: "1.0.0-rc.7", SourceKind: "help", SourceRef: "fixture:cloudflare", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{
				ID: "cloudflare:dns:records:create", Tool: "cloudflare", Path: []string{"dns", "records", "create"},
				Summary: "Create DNS Record",
				Intent:  "dns create new add records zone domain",
			},
			{
				ID: "cloudflare:dns:records:list", Tool: "cloudflare", Path: []string{"dns", "records", "list"},
				Summary: "List DNS Records",
				Intent:  "dns zone domain records list show get describe",
			},
			{
				ID: "cloudflare:dns-firewall:create", Tool: "cloudflare", Path: []string{"dns-firewall", "create"},
				Summary: "Create DNS Firewall Cluster",
				Intent:  "dns-firewall create new add",
				Flags: []spellbook.Flag{
					{Name: "attack-mitigation-enabled", Description: "Automatically mitigate random-prefix attacks to protect upstream DNS servers."},
				},
			},
			{
				ID: "cloudflare:zones:create", Tool: "cloudflare", Path: []string{"zones", "create"},
				Summary: "Create Zone",
				Intent:  "create zone new add",
				Flags: []spellbook.Flag{
					{Name: "name", Description: "The domain name. A full zone implies that DNS is hosted with Cloudflare."},
				},
			},
		},
	}
}

func TestNestedNaturalLanguageQueryRanksLambdaAndDNSRecord(t *testing.T) {
	ctx := context.Background()
	eng, _ := buildPacks(t, []spellbook.Result{complexQueryFixture(), cloudflareComplexQueryFixture()})
	query := "create a aws lambda instance and attaching a domain to it which is inside cloudflare dns"
	hits, err := eng.Search(ctx, query, search.Options{Limit: 10})
	if err != nil {
		t.Fatalf("Search(%q): %v", query, err)
	}
	if len(hits) < 2 {
		t.Fatalf("Search(%q): got %d hits, want at least 2", query, len(hits))
	}
	top := map[string]bool{hits[0].EntryID: true, hits[1].EntryID: true}
	for _, want := range []string{"awscli:lambda:create-function", "cloudflare:dns:records:create"} {
		if !top[want] {
			t.Fatalf("Search(%q) top 2 = %v, want both %s and awscli:lambda:create-function", query, topIDs(hits, 2), want)
		}
	}
	// The noisy transfer and RDS entries must not occupy the top two slots.
	for _, unwanted := range []string{"awscli:transfer:create-server", "awscli:rds:create-db-instance"} {
		if top[unwanted] {
			t.Fatalf("Search(%q) top 2 contains unrelated %s: %v", query, unwanted, topIDs(hits, 3))
		}
	}
}

func TestDNSRecordQueryFindsCreateBeforeList(t *testing.T) {
	ctx := context.Background()
	eng, _ := buildPacks(t, []spellbook.Result{complexQueryFixture(), cloudflareComplexQueryFixture()})
	for _, query := range []string{"create cloudflare dns record", "create a dns record", "attach a domain in cloudflare dns"} {
		hits, err := eng.Search(ctx, query, search.Options{Limit: 5})
		if err != nil {
			t.Fatalf("Search(%q): %v", query, err)
		}
		if len(hits) == 0 {
			t.Fatalf("Search(%q): no hits", query)
		}
		if hits[0].EntryID != "cloudflare:dns:records:create" {
			t.Fatalf("Search(%q) top = %s, want cloudflare:dns:records:create (top: %v)", query, hits[0].EntryID, topIDs(hits, 3))
		}
	}
}
