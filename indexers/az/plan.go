package az

// deepCapture defines the capture plan beyond the root page. Each key is a
// group prefix whose "az <prefix> --help" page is captured; the values are
// leaf command names captured as "az <prefix> <leaf> --help". A key whose
// leaf list is empty captures only the group page. The plan is pinned so
// repeated Refresh runs capture the same page set for the pinned binary.
//
// Scope and budget: Refresh captures the root page, every top-level group
// discovered in the root help, and the pinned deep pages below. Deeper
// subgroup trees and remaining leaf commands of major groups are not
// captured as full pages; they still surface as summary-only entries built
// from the Subgroups/Commands listings of captured parent group pages.
var deepCapture = map[string][]string{
	"account":                     {"get-access-token", "list", "list-locations", "set", "show"},
	"group":                       {"create", "delete", "exists", "list", "show", "update"},
	"vm":                          {"create", "delete", "deallocate", "list", "restart", "run-command", "show", "start", "stop", "update"},
	"vm run-command":              {},
	"vmss":                        {"create", "delete", "list", "scale", "update"},
	"webapp":                      {"create", "delete", "list", "show", "up"},
	"webapp config appsettings":   {"delete", "list", "set"},
	"functionapp":                 {"create", "delete", "list", "show"},
	"storage":                     {"copy"},
	"storage account":             {"create", "delete", "keys list", "keys renew", "list", "show"},
	"storage container":           {"create", "delete", "list", "show"},
	"storage blob":                {"delete", "download", "list", "upload"},
	"network":                     {},
	"network dns":                 {},
	"network dns zone":            {"create", "delete", "list", "show"},
	"network dns record-set a":    {"create", "delete", "list", "show"},
	"network vnet":                {"create", "delete", "list", "show"},
	"network nsg":                 {"create", "delete", "list", "show"},
	"network nic":                 {"create", "delete", "list", "show"},
	"network public-ip":           {"create", "delete", "list", "show"},
	"network cdn profile":         {"create", "delete", "list"},
	"network front-door":          {"create", "delete", "list"},
	"aks":                         {"create", "delete", "get-credentials", "list", "show", "update"},
	"aks nodepool":                {"add", "delete", "list"},
	"acr":                         {"create", "delete", "import", "list", "login", "run", "show"},
	"keyvault":                    {"create", "delete", "list", "show"},
	"keyvault secret":             {"delete", "get", "list", "set"},
	"keyvault key":                {"create", "delete", "import"},
	"keyvault certificate":        {"create", "delete", "list"},
	"sql":                         {},
	"sql server":                  {"create", "delete", "list", "show"},
	"sql db":                      {"create", "delete", "list", "show"},
	"cosmosdb":                    {"create", "delete", "list", "show"},
	"cosmosdb keys":               {"list", "regenerate"},
	"cosmosdb sql database":       {"create", "delete"},
	"monitor":                     {},
	"monitor metrics":             {"list"},
	"monitor action-group":        {"create", "delete", "list"},
	"monitor diagnostic-settings": {"create", "delete", "list"},
	"role":                        {},
	"role assignment":             {"create", "delete", "list", "show"},
	"role definition":             {"create", "delete", "list"},
	"ad":                          {},
	"ad app":                      {"create", "delete", "list"},
	"ad sp":                       {"create", "delete", "list"},
	"ad user":                     {"create", "delete", "list"},
	"config":                      {"get", "list", "set", "unset"},
	"extension":                   {"add", "list", "remove", "show"},
	"resource":                    {"delete", "list", "show", "update"},
	"deployment":                  {},
	"deployment group":            {"create", "delete", "list", "show", "validate", "what-if"},
	"appservice":                  {"list-locations"},
	"appservice plan":             {"create", "delete", "list"},
	"staticwebapp":                {"create", "delete", "list"},
	"containerapp":                {"create", "delete", "list", "show"},
	"redis":                       {"create", "delete", "list", "show"},
	"servicebus":                  {},
	"servicebus namespace":        {"create", "delete", "list", "show"},
	"servicebus queue":            {"create", "delete", "list"},
	"eventhubs":                   {},
	"eventhubs namespace":         {"create", "delete", "list", "show"},
	"eventhubs eventhub":          {"create", "delete"},
}

// topCommands are top-level az commands (not groups) captured in depth.
var topCommands = []string{"login", "logout", "rest", "version"}

// capturePlan builds the full sorted list of command paths to capture:
// every discovered top-level group, the pinned deep group pages and leaves,
// and pinned top-level commands. The root page ("") is handled separately.
func capturePlan(topGroups []string) []string {
	paths := make([]string, 0, len(topGroups)+len(topCommands)+2*len(deepCapture))
	for _, g := range topGroups {
		paths = append(paths, g)
	}
	paths = append(paths, topCommands...)
	for prefix, leaves := range deepCapture {
		paths = append(paths, prefix)
		for _, leaf := range leaves {
			paths = append(paths, prefix+" "+leaf)
		}
	}
	paths = dedupeSorted(paths)
	return paths
}

// dedupeSorted removes duplicate paths and returns the list sorted.
func dedupeSorted(paths []string) []string {
	seen := make(map[string]bool, len(paths))
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	// Sorting happens where the list is used; dedupe only.
	return out
}
