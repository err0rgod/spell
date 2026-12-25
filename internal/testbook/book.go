// Package testbook provides a small deterministic spellbook fixture used by
// unit tests across packages. It is only imported from tests.
package testbook

import (
	"context"
	"path/filepath"
	"testing"

	"spell/internal/spellbook"
)

// Results returns a compact multi-tool spellbook covering search, completion,
// and validation scenarios.
func Results() []spellbook.Result {
	git := spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "git", Name: "git", Summary: "Distributed version control system", Version: "2.56.1",
			SourceKind: "help", SourceRef: "fixture:git", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{
				ID: "git:commit", Tool: "git", Path: []string{"commit"},
				Summary:  "Record changes to the repository",
				Intent:   "commit save changes message amend",
				Synopsis: "git commit [<options>] [--] <pathspec>...",
				Args:     []spellbook.Arg{{Name: "pathspec", Variadic: true, Description: "Files to commit"}},
				Flags: []spellbook.Flag{
					{Name: "amend", Description: "Replace the tip of the current branch by creating a new commit"},
					{Name: "message", Short: "m", Type: "string", Description: "Use the given message as the commit message"},
					{Name: "all", Short: "a", Type: "bool", Description: "Automatically stage modified and deleted files"},
					{Name: "no-verify", Type: "bool", Description: "Bypass the pre-commit and commit-msg hooks"},
				},
				Examples: []spellbook.Example{{Command: "git commit --amend", Description: "Replace the last commit"}},
				Related:  []string{"git:reset", "git:revert"},
			},
			{
				ID: "git:reset", Tool: "git", Path: []string{"reset"},
				Summary:  "Reset current HEAD to the specified state",
				Intent:   "undo unstage reset revert discard commit file pathspec",
				Synopsis: "git reset [--soft | --mixed | --hard] [<commit>]",
				Flags: []spellbook.Flag{
					{Name: "soft", Type: "bool", Description: "Do not touch the index file or the working tree"},
					{Name: "mixed", Type: "bool", Description: "Reset the index but not the working tree"},
					{Name: "hard", Type: "bool", Description: "Reset index and working tree and discard changes"},
				},
				RiskHints: []string{"destructive"},
			},
			{
				ID: "git:revert", Tool: "git", Path: []string{"revert"},
				Summary: "Revert some existing commits",
				Intent:  "undo revert commit rollback",
				Flags: []spellbook.Flag{
					{Name: "no-edit", Type: "bool", Description: "Do not edit the commit message"},
					{Name: "no-commit", Type: "bool", Description: "Apply the inverse changes without committing"},
				},
			},
			{
				ID: "git:push", Tool: "git", Path: []string{"push"},
				Summary: "Update remote refs along with associated objects",
				Intent:  "push upload remote publish force",
				Flags: []spellbook.Flag{
					{Name: "force", Short: "f", Type: "bool", Description: "Force update the remote branch"},
					{Name: "set-upstream", Short: "u", Type: "bool", Description: "Set upstream for the branch"},
					{Name: "tags", Type: "bool", Description: "Push tags"},
				},
				RiskHints: []string{"destructive"},
			},
			{
				ID: "git:status", Tool: "git", Path: []string{"status"},
				Summary: "Show the working tree status",
				Intent:  "status list show changes state",
			},
			{
				ID: "git:log", Tool: "git", Path: []string{"log"},
				Summary: "Show commit logs",
				Intent:  "history log commits list show",
			},
			{
				ID: "git:clean", Tool: "git", Path: []string{"clean"},
				Summary:   "Remove untracked files from the working tree",
				Intent:    "delete remove clean untracked",
				Flags:     []spellbook.Flag{{Name: "force", Short: "f", Type: "bool", Description: "Force deletion"}, {Name: "dry-run", Short: "n", Type: "bool", Description: "Show what would be done"}},
				RiskHints: []string{"destructive"},
			},
		},
	}

	aws := spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "awscli", Name: "aws", Summary: "Amazon Web Services command line interface", Version: "2.43.2",
			SourceKind: "model", SourceRef: "botocore 1.44.18", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{
				ID: "awscli:s3api", Tool: "awscli", Path: []string{"s3api"},
				Summary: "Amazon S3 API operations", Intent: "s3 storage buckets objects",
				Flags: []spellbook.Flag{{Name: "region", Type: "string", Description: "AWS region", Global: true}},
			},
			{
				ID: "awscli:s3api:list-buckets", Tool: "awscli", Path: []string{"s3api", "list-buckets"},
				Summary: "List all buckets owned by the sender", Intent: "list show buckets storage s3",
				Flags: []spellbook.Flag{{Name: "region", Type: "string", Description: "AWS region", Global: true}},
			},
			{
				ID: "awscli:s3api:put-object", Tool: "awscli", Path: []string{"s3api", "put-object"},
				Summary: "Add an object to a bucket", Intent: "upload put object bucket storage s3",
				Flags: []spellbook.Flag{
					{Name: "bucket", Type: "string", Required: true, Description: "The bucket name"},
					{Name: "key", Type: "string", Required: true, Description: "The object key"},
					{Name: "body", Type: "streaming", Description: "Object data"},
					{Name: "region", Type: "string", Description: "AWS region", Global: true},
				},
			},
			{
				ID: "awscli:ec2:describe-instances", Tool: "awscli", Path: []string{"ec2", "describe-instances"},
				Summary: "Describe EC2 instances", Intent: "list show instances vm servers",
				Flags: []spellbook.Flag{
					{Name: "instance-ids", Type: "list", Description: "Instance IDs"},
					{Name: "region", Type: "string", Description: "AWS region", Global: true},
				},
			},
			{
				ID: "awscli:ec2:terminate-instances", Tool: "awscli", Path: []string{"ec2", "terminate-instances"},
				Summary: "Shut down EC2 instances", Intent: "delete terminate destroy instances vm",
				Flags: []spellbook.Flag{
					{Name: "instance-ids", Type: "list", Required: true, Description: "Instance IDs"},
					{Name: "region", Type: "string", Description: "AWS region", Global: true},
				},
				RiskHints: []string{"destructive"},
			},
		},
	}

	cloudflare := spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "cloudflare", Name: "cloudflare", Aliases: []string{"cf"},
			Summary: "Cloudflare CLI for managing Cloudflare resources", Version: "1.0.0-rc.7",
			SourceKind: "help", SourceRef: "fixture:cloudflare", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{
				ID: "cloudflare:pages", Tool: "cloudflare", Path: []string{"pages"},
				Summary: "Manage Cloudflare Pages projects", Intent: "pages sites websites deploy static",
			},
			{
				ID: "cloudflare:pages:deploy", Tool: "cloudflare", Path: []string{"pages", "deploy"},
				Summary: "Deploy a directory to Cloudflare Pages", Intent: "deploy publish pages sites websites",
				Flags: []spellbook.Flag{
					{Name: "project-name", Type: "string", Description: "Project name"},
					{Name: "branch", Type: "string", Description: "Branch name"},
				},
			},
			{
				ID: "cloudflare:dns:records:list", Tool: "cloudflare", Path: []string{"dns", "records", "list"},
				Summary: "List DNS records", Intent: "list show dns records zone",
				Flags: []spellbook.Flag{{Name: "zone", Short: "z", Type: "string", Description: "Zone ID or domain name", Global: true}},
			},
		},
	}

	render := spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "render", Name: "render", Summary: "Render CLI for services and deploys", Version: "2.44.0",
			SourceKind: "help", SourceRef: "fixture:render", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{
				ID: "render:deploys", Tool: "render", Path: []string{"deploys"},
				Summary: "List, create, and cancel deploys", Intent: "deploy releases list",
			},
			{
				ID: "render:deploys:create", Tool: "render", Path: []string{"deploys", "create"},
				Summary: "Trigger a new deploy", Intent: "deploy publish release create",
				Flags: []spellbook.Flag{{Name: "service", Type: "string", Description: "Service ID"}, {Name: "clear-cache", Type: "bool", Description: "Clear build cache"}},
			},
			{
				ID: "render:services:delete", Tool: "render", Path: []string{"services", "delete"},
				Summary: "Delete a service", Intent: "delete remove destroy service",
				RiskHints: []string{"destructive"},
			},
		},
	}

	curl := spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "curl", Name: "curl", Summary: "Transfer data from or to a server", Version: "8.23.0",
			SourceKind: "help", SourceRef: "fixture:curl", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{
				ID: "curl", Tool: "curl", Summary: "Transfer data from or to a server",
				Intent: "http request api rest download upload json header auth",
				Flags: []spellbook.Flag{
					{Name: "request", Short: "X", Type: "method", Description: "Specify request method to use"},
					{Name: "data", Short: "d", Type: "data", Description: "HTTP POST data"},
					{Name: "location", Short: "L", Type: "bool", Description: "Follow redirects"},
					{Name: "header", Short: "H", Type: "header", Description: "Pass custom header(s) to server"},
				},
			},
		},
	}

	gh := spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "gh", Name: "gh", Summary: "GitHub CLI", Version: "2.106.0",
			SourceKind: "help", SourceRef: "fixture:gh", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{ID: "gh:pr", Tool: "gh", Path: []string{"pr"}, Summary: "Work with GitHub pull requests", Intent: "pull requests pr"},
			{ID: "gh:pr:create", Tool: "gh", Path: []string{"pr", "create"}, Summary: "Create a pull request", Intent: "create new pull request pr", Flags: []spellbook.Flag{{Name: "title", Short: "t", Type: "string", Description: "Title for the pull request"}, {Name: "fill", Type: "bool", Description: "Fill title and body from commits"}}},
			{ID: "gh:pr:list", Tool: "gh", Path: []string{"pr", "list"}, Summary: "List pull requests in a repository", Intent: "list show pull requests pr"},
			{ID: "gh:pr:merge", Tool: "gh", Path: []string{"pr", "merge"}, Summary: "Merge a pull request", Intent: "merge pull request pr", Flags: []spellbook.Flag{{Name: "squash", Short: "s", Type: "bool", Description: "Squash commits"}, {Name: "delete-branch", Short: "d", Type: "bool", Description: "Delete local and remote branch"}}, RiskHints: []string{"destructive"}},
		},
	}

	kubectl := spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "kubectl", Name: "kubectl", Summary: "Kubernetes command line tool", Version: "v1.36.1",
			SourceKind: "help", SourceRef: "fixture:kubectl", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{ID: "kubectl:get", Tool: "kubectl", Path: []string{"get"}, Summary: "Display one or many resources", Intent: "list show get pods deployments resources", Flags: []spellbook.Flag{{Name: "output", Short: "o", Type: "string", Description: "Output format"}, {Name: "namespace", Short: "n", Type: "string", Description: "Kubernetes namespace"}}},
			{ID: "kubectl:apply", Tool: "kubectl", Path: []string{"apply"}, Summary: "Apply a configuration to a resource by file name or stdin", Intent: "apply deploy create update resources", Flags: []spellbook.Flag{{Name: "filename", Short: "f", Type: "string", Description: "File that contains configuration"}}},
			{ID: "kubectl:delete", Tool: "kubectl", Path: []string{"delete"}, Summary: "Delete resources by file names, stdin, resources and names, or by resources and label selector", Intent: "delete remove destroy resources pods", Flags: []spellbook.Flag{{Name: "filename", Short: "f", Type: "string", Description: "File that contains configuration"}, {Name: "namespace", Short: "n", Type: "string", Description: "Kubernetes namespace"}}, RiskHints: []string{"destructive"}},
			{ID: "kubectl:logs", Tool: "kubectl", Path: []string{"logs"}, Summary: "Print the logs for a container in a pod", Intent: "logs log tail pod container", Flags: []spellbook.Flag{{Name: "follow", Short: "f", Type: "bool", Description: "Follow log output"}}},
		},
	}

	docker := spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "docker", Name: "docker", Summary: "Docker CLI", Version: "29.10.2",
			SourceKind: "help", SourceRef: "fixture:docker", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{ID: "docker:run", Tool: "docker", Path: []string{"run"}, Summary: "Create and run a new container from an image", Intent: "run start execute container image", Flags: []spellbook.Flag{{Name: "publish", Short: "p", Type: "list", Description: "Publish a container port to the host"}, {Name: "detach", Short: "d", Type: "bool", Description: "Run container in background"}}},
			{ID: "docker:ps", Tool: "docker", Path: []string{"ps"}, Summary: "List containers", Intent: "list show containers", Flags: []spellbook.Flag{{Name: "all", Short: "a", Type: "bool", Description: "Show all containers"}}},
			{ID: "docker:build", Tool: "docker", Path: []string{"build"}, Summary: "Build an image from a Dockerfile", Intent: "build image container", Flags: []spellbook.Flag{{Name: "tag", Short: "t", Type: "string", Description: "Name and optionally a tag"}}},
		},
	}

	terraform := spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "terraform", Name: "terraform", Summary: "Infrastructure as code tool", Version: "1.13.0",
			SourceKind: "help", SourceRef: "fixture:terraform", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{ID: "terraform:plan", Tool: "terraform", Path: []string{"plan"}, Summary: "Show changes required by the current configuration", Intent: "plan preview dry run changes", Flags: []spellbook.Flag{{Name: "var", Type: "string", Description: "Set a variable", Repeatable: true, SingleDash: true}, {Name: "auto-approve", Type: "bool", Description: "Skip interactive approval", SingleDash: true}}},
			{ID: "terraform:apply", Tool: "terraform", Path: []string{"apply"}, Summary: "Create or update infrastructure", Intent: "apply deploy provision infrastructure", Flags: []spellbook.Flag{{Name: "auto-approve", Type: "bool", Description: "Skip interactive approval", SingleDash: true}}},
		},
	}

	return []spellbook.Result{git, aws, cloudflare, render, curl, gh, kubectl, docker, terraform}
}

// BuildStore writes a temporary spellbook database from Results and returns
// an open store. The database is removed when the test finishes.
func BuildStore(t testing.TB) *spellbook.Store {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "spellbook.db")
	prepared, err := spellbook.PrepareResults(Results())
	if err != nil {
		t.Fatalf("prepare sample results: %v", err)
	}
	if _, err := spellbook.BuildDB(ctx, path, prepared); err != nil {
		t.Fatalf("build sample database: %v", err)
	}
	store, err := spellbook.Open(ctx, path)
	if err != nil {
		t.Fatalf("open sample database: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}
