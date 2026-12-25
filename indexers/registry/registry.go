// Package registry lists every tool adapter compiled into spellgen. Adding a
// tool is a single entry here plus its adapter package.
package registry

import (
	"spell/indexers/apt"
	"spell/indexers/awscli"
	"spell/indexers/az"
	"spell/indexers/cloudflare"
	"spell/indexers/curl"
	"spell/indexers/docker"
	"spell/indexers/flyctl"
	"spell/indexers/gcloud"
	"spell/indexers/gh"
	"spell/indexers/git"
	"spell/indexers/helm"
	"spell/indexers/kubectl"
	"spell/indexers/netlify"
	"spell/indexers/railway"
	"spell/indexers/rclone"
	"spell/indexers/render"
	"spell/indexers/stripe"
	"spell/indexers/supabase"
	"spell/indexers/terraform"
	"spell/indexers/vercel"
	"spell/internal/spellbook"
)

// Adapters returns the registered adapters in deterministic order.
func Adapters() []spellbook.Adapter {
	return []spellbook.Adapter{
		git.New(),
		awscli.New(),
		apt.New(),
		cloudflare.New(),
		render.New(),
		gh.New(),
		docker.New(),
		kubectl.New(),
		curl.New(),
		terraform.New(),
		vercel.New(),
		netlify.New(),
		flyctl.New(),
		railway.New(),
		supabase.New(),
		helm.New(),
		stripe.New(),
		rclone.New(),
		az.New(),
		gcloud.New(),
	}
}
