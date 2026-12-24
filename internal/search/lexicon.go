package search

// lexiconGroups maps tool-agnostic concepts to words that commonly express
// them in command names and documentation. The lexicon is deterministic and
// local; it lets natural intent queries such as "undo last commit" reach
// entries that use words like amend, reset, or revert.
var lexiconGroups = [][]string{
	{"undo", "revert", "reset", "amend", "restore", "rollback", "discard", "unstage"},
	{"delete", "remove", "rm", "destroy", "terminate", "purge", "drop", "erase", "wipe", "prune", "uninstall", "teardown", "deprovision"},
	{"deploy", "publish", "release", "ship", "rollout", "promote", "up"},
	{"list", "ls", "show", "display", "enumerate", "describe", "get", "index", "ps", "print"},
	{"create", "new", "add", "init", "initialize", "make", "generate", "provision", "allocate", "launch", "run"},
	{"update", "edit", "modify", "set", "change", "patch", "upgrade"},
	{"run", "execute", "exec", "start", "invoke", "launch", "serve"},
	{"stop", "kill", "halt", "cancel", "abort", "shutdown", "pause"},
	{"logs", "log", "tail", "watch", "follow", "stream"},
	{"config", "configure", "configuration", "settings", "setting", "preferences", "env", "environment", "variables", "variable"},
	{"secret", "secrets", "credential", "credentials", "token", "tokens", "key", "keys", "password"},
	{"bucket", "buckets", "storage", "object", "objects", "blob", "blobs", "file", "files"},
	{"database", "db", "sql", "postgres", "postgresql", "mysql", "migration", "migrations", "schema"},
	{"site", "sites", "website", "websites", "page", "pages", "static", "web"},
	{"container", "containers", "image", "images", "docker", "pod", "pods", "podman"},
	{"cluster", "clusters", "node", "nodes", "namespace", "namespaces", "workload", "workloads"},
	{"user", "users", "member", "members", "account", "accounts", "team", "teams", "organization", "organizations", "org", "orgs"},
	{"permission", "permissions", "role", "roles", "access", "policy", "policies", "iam", "authorize", "authorization"},
	{"network", "dns", "domain", "domains", "record", "records", "zone", "zones", "hostname", "hostnames"},
	{"build", "compile", "bundle", "package"},
	{"test", "tests", "check", "verify", "validate", "lint"},
	{"push", "upload", "put", "sync", "transfer", "commits", "branches", "refs"},
	{"pull", "download", "fetch", "clone", "copy"},
	{"login", "signin", "authenticate", "auth"},
	{"logout", "signout", "unlink"},
	{"status", "info", "inspect", "state", "health"},
	{"search", "find", "query", "lookup", "locate", "filter"},
	{"apply", "provision", "reconcile"},
	{"plan", "preview", "dryrun", "diff"},
	{"scale", "resize", "replicas", "autoscale"},
	{"restart", "reboot", "reload", "redeploy"},
	{"connect", "ssh", "tunnel", "proxy", "portforward", "forward"},
	{"billing", "cost", "costs", "usage", "invoice", "price", "pricing"},
	{"function", "functions", "lambda", "serverless", "worker", "workers"},
	{"instance", "instances", "vm", "vms", "virtual", "machine", "machines", "server", "servers"},
	{"volume", "volumes", "disk", "disks", "drive", "drives", "storage", "ebs"},
	{"firewall", "firewalls", "security", "rules", "rule", "acl"},
	{"snapshot", "snapshots", "backup", "backups", "restore"},
	{"tag", "tags", "label", "labels", "annotate", "annotations"},
	{"template", "templates", "manifest", "manifests", "chart", "charts"},
	{"history", "revisions", "commits", "commit", "changes"},
	{"issue", "issues", "bug", "bugs", "ticket", "tickets"},
	{"pullrequest", "pr", "prs", "merge", "review", "reviews"},
	{"workflow", "workflows", "pipeline", "pipelines", "action", "actions", "ci", "cd"},
	{"repo", "repository", "repositories", "project", "projects", "workspace", "workspaces"},
	{"stats", "statistics", "metrics", "analytics", "monitor", "monitoring", "usage"},
	{"output", "export", "save", "dump"},
	{"import", "load", "migrate"},
	{"info", "details", "explain", "about", "version"},
	{"cache", "caching", "cdn"},
	{"route", "routes", "routing", "redirect", "redirects", "rewrite", "rewrites"},
	{"cron", "cronjob", "cronjobs", "schedule", "scheduled", "job", "jobs", "task", "tasks"},
	{"queue", "queues", "message", "messages", "pubsub", "topic", "topics"},
	{"install", "setup", "bootstrap", "onboard"},
	{"open", "browse", "view", "dashboard", "console"},
	{"debug", "diagnose", "troubleshoot", "doctor", "trace"},
	{"whoami", "identity", "profile", "profiles", "context", "contexts"},
	{"http", "request", "requests", "api", "rest", "endpoint", "url", "webhook", "webhooks"},
	{"json", "yaml", "toml", "format", "formatted"},
	{"debug", "verbose", "quiet", "silent"},
	{"all", "everything", "global", "recursive"},
	{"enable", "activate", "on", "allow"},
	{"disable", "deactivate", "off", "deny", "revoke"},
	{"attach", "detach", "associate", "association", "allocate", "assignment", "bind", "unbind", "link", "unlink"},
	{"archive", "compress", "unzip", "extract"},
	{"diff", "compare", "changes"},
	{"status", "summary", "overview"},
	{"limits", "quota", "quotas"},
	{"region", "regions", "location", "locations", "zone"},
}

var (
	lexicon    map[string][]string
	stopTokens map[string]struct{}
)

func init() {
	lexicon = make(map[string][]string)
	for _, group := range lexiconGroups {
		seen := make(map[string]struct{}, len(group))
		for _, w := range group {
			if _, ok := seen[w]; ok {
				continue
			}
			seen[w] = struct{}{}
			for _, other := range group {
				if other == w {
					continue
				}
				lexicon[w] = appendUnique(lexicon[w], other)
			}
		}
	}
	stopWords := []string{
		"a", "an", "the", "to", "of", "in", "on", "for", "with", "from", "by", "at", "as",
		"is", "are", "be", "i", "my", "me", "we", "our", "you", "your", "it", "this", "that",
		"how", "do", "does", "can", "should", "want", "need", "please", "using", "use", "into",
		"and", "or", "but", "if", "then", "than", "so", "via", "per", "about", "all", "some",
		"last", "latest", "recent", "previous",
		"gb", "mb", "tb", "kb", "gib", "mib", "tib",
	}
	stopTokens = make(map[string]struct{}, len(stopWords))
	for _, w := range stopWords {
		stopTokens[w] = struct{}{}
	}
}

func appendUnique(dst []string, values ...string) []string {
	seen := make(map[string]struct{}, len(dst))
	for _, d := range dst {
		seen[d] = struct{}{}
	}
	for _, v := range values {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		dst = append(dst, v)
	}
	return dst
}
