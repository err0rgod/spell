package gcloud

import "strings"

// intentSynonyms extends command verbs and domain words with alternate
// phrasings so deterministic search can match natural questions. Keys and
// values are single words; multi-word values are expanded as separate words
// by intentFor.
var intentSynonyms = map[string][]string{
	"deploy":    {"publish", "release"},
	"publish":   {"deploy", "release"},
	"release":   {"deploy", "publish"},
	"delete":    {"remove", "destroy", "terminate", "purge"},
	"remove":    {"delete", "destroy", "terminate"},
	"destroy":   {"delete", "remove"},
	"terminate": {"delete", "stop"},
	"purge":     {"delete", "remove"},
	"drop":      {"delete", "remove"},
	"revoke":    {"deny"},
	"disable":   {"deactivate"},
	"list":      {"ls", "show", "get", "describe"},
	"ls":        {"list"},
	"show":      {"get", "describe", "display"},
	"get":       {"show", "describe"},
	"describe":  {"show", "get"},
	"create":    {"new", "add"},
	"add":       {"create", "new"},
	"new":       {"create"},
	"update":    {"edit", "modify", "set"},
	"edit":      {"update", "modify"},
	"modify":    {"update", "edit"},
	"set":       {"update", "configure"},
	"logs":      {"log", "logging"},
	"log":       {"logs", "logging"},
	"config":    {"configure", "configuration", "settings"},
	"configure": {"config", "configuration"},
	"secret":    {"secrets", "credentials", "keys"},
	"secrets":   {"secret", "credentials"},
	"key":       {"keys", "secrets"},
	"keys":      {"key"},
	"network":   {"dns", "vpc"},
	"dns":       {"network", "zone"},
	"database":  {"db"},
	"db":        {"database"},
	"sql":       {"database"},
	"container": {"containers", "docker", "cluster"},
	"cluster":   {"clusters", "kubernetes", "gke"},
	"clusters":  {"cluster"},
	"vm":        {"virtual", "machine", "compute"},
	"storage":   {"bucket", "object"},
	"iam":       {"access", "roles", "permissions"},
	"role":      {"roles", "rbac"},
}

// destructiveVerbs mark entries whose action destroys resources. The runner
// consults RiskHints in addition to its own rules.
var destructiveVerbs = map[string]bool{
	"delete":    true,
	"remove":    true,
	"destroy":   true,
	"terminate": true,
	"purge":     true,
	"drop":      true,
	"revoke":    true,
	"disable":   true,
}

// pathWords lowercases a command path and splits it into individual words,
// treating slashes and spaces as token separators and breaking hyphenated
// tokens apart ("compute/instances/set-machine-type" yields compute,
// instances, set, machine, type).
func pathWords(path string) []string {
	if path == "" {
		return nil
	}
	var words []string
	seen := map[string]bool{}
	add := func(w string) {
		if w == "" || seen[w] {
			return
		}
		seen[w] = true
		words = append(words, w)
	}
	for _, part := range strings.FieldsFunc(strings.ToLower(path), func(r rune) bool { return r == '/' || r == ' ' || r == '\t' }) {
		add(part)
		for _, sub := range strings.Split(part, "-") {
			add(sub)
		}
	}
	return words
}

// intentFor builds the Intent keyword string from path words plus synonyms.
func intentFor(path string) string {
	words := pathWords(path)
	seen := map[string]bool{}
	for _, w := range words {
		seen[w] = true
	}
	var extra []string
	for _, w := range words {
		for _, syn := range intentSynonyms[w] {
			for _, part := range strings.Fields(syn) {
				if seen[part] {
					continue
				}
				seen[part] = true
				extra = append(extra, part)
			}
		}
	}
	all := append(append([]string{}, words...), extra...)
	return strings.Join(all, " ")
}

// riskHints returns the deterministic risk hints for a command path.
func riskHints(path string) []string {
	for _, w := range pathWords(path) {
		if destructiveVerbs[w] {
			return []string{"destructive"}
		}
	}
	return nil
}

// humanizePath renders a path as a readable summary fallback.
func humanizePath(path string) string {
	words := pathWords(path)
	if len(words) == 0 {
		return "gcloud"
	}
	return "gcloud command: " + strings.Join(words, " ")
}
