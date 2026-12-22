package gcloud

// majorGroups are the top-level gcloud groups captured as full reference
// pages beyond the root page. The root reference page lists every top-level
// group; capturing all of them would exceed the page budget, so Refresh
// prioritizes the most-used groups and leaves other groups as summary-only
// entries built from the root GROUPS listing.
var majorGroups = []string{
	"artifacts",
	"auth",
	"bigquery",
	"billing",
	"builds",
	"compute",
	"config",
	"container",
	"deploy",
	"dns",
	"functions",
	"iam",
	"kms",
	"logging",
	"monitoring",
	"organizations",
	"projects",
	"pubsub",
	"resource-manager",
	"run",
	"secrets",
	"sql",
	"storage",
}

// deepPaths pins the reference pages captured in depth beyond the root page
// and the major top-level groups in majorGroups. The list prioritizes the
// documented areas: compute (instances, firewall rules, disks, images,
// snapshots, networks, subnetworks), storage (buckets, objects, core
// commands), projects, config, auth, iam, run, functions, container clusters,
// sql, logging, pubsub, secrets, dns, builds, deploy, kms, artifacts,
// bigquery, monitoring, billing, organizations, and resource-manager.
//
// The total capture plan is bounded: root page plus majorGroups plus
// deepPaths stays at roughly 200 pages. Refresh keeps this exact page list;
// uncaptured commands surface as summary-only entries from the GROUPS and
// COMMANDS listings of captured parent pages. New gcloud commands appear in
// depth only after this list is extended deliberately.
var deepPaths = []string{
	// Compute Engine: group pages and the most-used leaves.
	"compute/instances",
	"compute/firewall-rules",
	"compute/disks",
	"compute/images",
	"compute/snapshots",
	"compute/networks",
	"compute/subnetworks",
	"compute/instances/list",
	"compute/instances/create",
	"compute/instances/delete",
	"compute/instances/describe",
	"compute/instances/start",
	"compute/instances/stop",
	"compute/firewall-rules/list",
	"compute/firewall-rules/create",
	"compute/firewall-rules/delete",
	"compute/disks/list",
	"compute/disks/create",
	"compute/disks/delete",
	"compute/images/list",
	"compute/images/delete",
	"compute/snapshots/list",
	"compute/networks/list",
	"compute/networks/create",
	"compute/networks/delete",
	"compute/subnetworks/list",
	"compute/subnetworks/create",

	// Cloud Storage: buckets, objects, and core file operations.
	"storage/buckets",
	"storage/objects",
	"storage/buckets/list",
	"storage/buckets/create",
	"storage/buckets/delete",
	"storage/buckets/describe",
	"storage/objects/list",
	"storage/ls",
	"storage/cp",
	"storage/rm",
	"storage/mv",
	"storage/rsync",

	// Projects.
	"projects/list",
	"projects/create",
	"projects/delete",
	"projects/describe",
	"projects/update",
	"projects/get-iam-policy",
	"projects/add-iam-policy-binding",

	// Configuration.
	"config/list",
	"config/get",
	"config/set",
	"config/unset",
	"config/configurations/create",
	"config/configurations/activate",
	"config/configurations/delete",
	"config/configurations/list",

	// Authentication.
	"auth/list",
	"auth/login",
	"auth/activate-service-account",
	"auth/print-access-token",

	// IAM: roles, service accounts, keys.
	"iam/roles",
	"iam/service-accounts",
	"iam/roles/list",
	"iam/roles/create",
	"iam/roles/delete",
	"iam/service-accounts/list",
	"iam/service-accounts/describe",
	"iam/service-accounts/create",
	"iam/service-accounts/delete",
	"iam/service-accounts/keys",
	"iam/service-accounts/keys/list",
	"iam/service-accounts/keys/create",
	"iam/service-accounts/keys/delete",

	// Cloud Run.
	"run/services",
	"run/jobs",
	"run/services/list",
	"run/services/describe",
	"run/services/deploy",
	"run/services/delete",
	"run/jobs/list",
	"run/jobs/describe",
	"run/jobs/execute",

	// Cloud Functions.
	"functions/deploy",
	"functions/delete",
	"functions/describe",
	"functions/list",
	"functions/call",

	// Kubernetes Engine.
	"container/clusters",
	"container/node-pools",
	"container/clusters/list",
	"container/clusters/describe",
	"container/clusters/create",
	"container/clusters/delete",
	"container/clusters/get-credentials",
	"container/clusters/resize",
	"container/node-pools/list",
	"container/node-pools/describe",

	// Cloud SQL.
	"sql/instances",
	"sql/databases",
	"sql/instances/list",
	"sql/instances/describe",
	"sql/instances/create",
	"sql/instances/delete",
	"sql/databases/list",
	"sql/databases/create",

	// Cloud Logging.
	"logging/logs",
	"logging/sinks",
	"logging/read",
	"logging/logs/list",
	"logging/logs/delete",
	"logging/sinks/list",
	"logging/sinks/create",
	"logging/sinks/delete",

	// Pub/Sub.
	"pubsub/topics",
	"pubsub/subscriptions",
	"pubsub/topics/list",
	"pubsub/topics/describe",
	"pubsub/topics/create",
	"pubsub/topics/delete",
	"pubsub/topics/publish",
	"pubsub/subscriptions/list",
	"pubsub/subscriptions/create",

	// Secret Manager.
	"secrets/list",
	"secrets/create",
	"secrets/delete",
	"secrets/describe",
	"secrets/add-iam-policy-binding",
	"secrets/versions",
	"secrets/versions/access",
	"secrets/versions/destroy",

	// Cloud DNS.
	"dns/managed-zones",
	"dns/record-sets",
	"dns/managed-zones/list",
	"dns/managed-zones/describe",
	"dns/managed-zones/create",
	"dns/record-sets/list",
	"dns/record-sets/describe",
	"dns/record-sets/create",
	"dns/record-sets/delete",

	// Cloud Build.
	"builds/submit",
	"builds/describe",
	"builds/list",
	"builds/triggers",
	"builds/triggers/list",
	"builds/triggers/describe",
	"builds/triggers/create",
	"builds/triggers/delete",

	// Cloud Deploy.
	"deploy/apply",
	"deploy/releases",
	"deploy/releases/create",
	"deploy/releases/list",
	"deploy/deliveries/list",

	// KMS.
	"kms/keyrings",
	"kms/keys",
	"kms/versions",
	"kms/keyrings/create",
	"kms/keys/create",
	"kms/versions/destroy",

	// Artifact Registry.
	"artifacts/repositories",
	"artifacts/repositories/create",
	"artifacts/repositories/delete",
	"artifacts/repositories/describe",
	"artifacts/repositories/list",

	// BigQuery.
	"bigquery/datasets",
	"bigquery/tables",
	"bigquery/datasets/create",
	"bigquery/datasets/delete",
	"bigquery/datasets/list",
	"bigquery/tables/describe",

	// Monitoring.
	"monitoring/dashboards",
	"monitoring/dashboards/create",
	"monitoring/dashboards/delete",
	"monitoring/dashboards/describe",
	"monitoring/dashboards/list",

	// Billing.
	"billing/projects",
	"billing/accounts",
	"billing/projects/describe",
	"billing/projects/list",

	// Organizations and resource hierarchy.
	"organizations/list",
	"organizations/describe",
	"organizations/get-iam-policy",
	"resource-manager/folders",
	"resource-manager/folders/create",
	"resource-manager/folders/delete",
	"resource-manager/folders/list",
}

// pageURL builds the reference URL for a command path ("" is the root).
func pageURL(path string) string {
	const base = "https://cloud.google.com/sdk/gcloud/reference/"
	if path == "" {
		return base
	}
	return base + path + "/"
}
