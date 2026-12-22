// Package registry lists every tool adapter compiled into spellgen. Adding a
// tool is a single entry here plus its adapter package.
package registry

import (
	"spell/indexers/cloudflare"
	"spell/indexers/git"
	"spell/indexers/render"
	"spell/internal/spellbook"
)

// Adapters returns the registered adapters in deterministic order.
func Adapters() []spellbook.Adapter {
	return []spellbook.Adapter{
		git.New(),
		cloudflare.New(),
		render.New(),
	}
}
