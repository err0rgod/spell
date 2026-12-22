package spellbook

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Catalog is the read-only query surface shared by a single Store and a
// Library of per-tool packs. Search, completion, the web app, the TUI, and
// the cast agent depend on this interface rather than one concrete database.
type Catalog interface {
	Tools(ctx context.Context) ([]ToolInfo, error)
	Tool(ctx context.Context, idOrAlias string) (*ToolInfo, error)
	Entry(ctx context.Context, id string) (*Entry, error)
	EntryByPath(ctx context.Context, toolID string, path []string) (*Entry, error)
	EntriesByTool(ctx context.Context, toolID string) ([]Entry, error)
	CompletionEntries(ctx context.Context, toolID string) ([]Entry, error)
	RelatedEntries(ctx context.Context, e Entry) ([]Entry, error)
	ToolGroups(ctx context.Context, toolID string) ([]Group, error)
	Stats(ctx context.Context) (Stats, error)
	Databases() []*sql.DB
}

// Store implements Catalog.
var _ Catalog = (*Store)(nil)

// Library implements Catalog.
var _ Catalog = (*Library)(nil)

// Databases returns the underlying database handle as a single-element slice.
func (s *Store) Databases() []*sql.DB {
	if s == nil || s.db == nil {
		return nil
	}
	return []*sql.DB{s.db}
}

// Library is a read-only view over several spellbook databases, normally one
// per installed tool pack. Tool IDs are globally unique across packs, so
// per-tool lookups route to the owning database while cross-tool operations
// (search, tool listing, stats) iterate over every pack.
type Library struct {
	stores []*Store

	mu     sync.Mutex
	loaded bool
	byTool map[string]*Store
	tools  []ToolInfo
}

// NewLibrary wraps already-open stores. The library takes ownership of the
// stores and closes them with Close.
func NewLibrary(stores ...*Store) *Library {
	filtered := make([]*Store, 0, len(stores))
	for _, s := range stores {
		if s != nil {
			filtered = append(filtered, s)
		}
	}
	return &Library{stores: filtered}
}

// OpenLibrary opens each path read-only and returns a library over them.
func OpenLibrary(ctx context.Context, paths ...string) (*Library, error) {
	var stores []*Store
	for _, p := range paths {
		s, err := Open(ctx, p)
		if err != nil {
			for _, opened := range stores {
				opened.Close()
			}
			return nil, err
		}
		stores = append(stores, s)
	}
	return NewLibrary(stores...), nil
}

// Close closes every store owned by the library.
func (l *Library) Close() error {
	if l == nil {
		return nil
	}
	var firstErr error
	for _, s := range l.stores {
		if err := s.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Databases returns every underlying database handle in deterministic order.
func (l *Library) Databases() []*sql.DB {
	if l == nil {
		return nil
	}
	out := make([]*sql.DB, 0, len(l.stores))
	for _, s := range l.stores {
		if s.db != nil {
			out = append(out, s.db)
		}
	}
	return out
}

// Stores returns the underlying stores in order.
func (l *Library) Stores() []*Store {
	if l == nil {
		return nil
	}
	return l.stores
}

// ensure loads the tools table of every store once and builds the tool
// routing map. If two packs contain the same tool ID, the later store wins.
func (l *Library) ensure(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.loaded {
		return nil
	}
	byTool := make(map[string]*Store)
	byID := make(map[string]ToolInfo)
	for _, s := range l.stores {
		ts, err := s.Tools(ctx)
		if err != nil {
			return err
		}
		for _, t := range ts {
			byTool[t.ID] = s
			byID[t.ID] = t
		}
	}
	tools := make([]ToolInfo, 0, len(byID))
	for _, t := range byID {
		tools = append(tools, t)
	}
	sort.SliceStable(tools, func(i, j int) bool { return tools[i].ID < tools[j].ID })
	l.byTool = byTool
	l.tools = tools
	l.loaded = true
	return nil
}

// Tools returns every indexed tool across all packs ordered by ID.
func (l *Library) Tools(ctx context.Context) ([]ToolInfo, error) {
	if err := l.ensure(ctx); err != nil {
		return nil, err
	}
	out := make([]ToolInfo, len(l.tools))
	copy(out, l.tools)
	return out, nil
}

// Tool resolves a tool by ID, name, or alias across all packs.
func (l *Library) Tool(ctx context.Context, idOrAlias string) (*ToolInfo, error) {
	key := strings.ToLower(strings.TrimSpace(idOrAlias))
	if key == "" {
		return nil, ErrNotFound
	}
	tools, err := l.Tools(ctx)
	if err != nil {
		return nil, err
	}
	for i := range tools {
		t := &tools[i]
		if strings.ToLower(t.ID) == key || strings.ToLower(t.Name) == key {
			return t, nil
		}
		for _, a := range t.Aliases {
			if strings.ToLower(a) == key {
				return t, nil
			}
		}
	}
	return nil, ErrNotFound
}

// storeForTool resolves the store that owns toolID.
func (l *Library) storeForTool(ctx context.Context, toolID string) (*Store, bool, error) {
	if err := l.ensure(ctx); err != nil {
		return nil, false, err
	}
	s, ok := l.byTool[toolID]
	return s, ok, nil
}

// storeForEntry routes an entry ID to the store whose tool owns it. Entry IDs
// are either the tool ID itself (root command) or begin with "<toolID>:".
// The longest matching tool ID wins so prefixes never collide.
func (l *Library) storeForEntry(ctx context.Context, id string) (*Store, error) {
	if err := l.ensure(ctx); err != nil {
		return nil, err
	}
	bestLen := -1
	var best *Store
	for toolID, s := range l.byTool {
		if id == toolID || strings.HasPrefix(id, toolID+":") {
			if len(toolID) > bestLen {
				bestLen = len(toolID)
				best = s
			}
		}
	}
	return best, nil
}

// EntriesByTool returns full entries for one tool ordered by path.
func (l *Library) EntriesByTool(ctx context.Context, toolID string) ([]Entry, error) {
	s, ok, err := l.storeForTool(ctx, toolID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("tool %q: %w", toolID, ErrNotFound)
	}
	return s.EntriesByTool(ctx, toolID)
}

// CompletionEntries returns entries for one tool with flags and args only.
func (l *Library) CompletionEntries(ctx context.Context, toolID string) ([]Entry, error) {
	s, ok, err := l.storeForTool(ctx, toolID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("tool %q: %w", toolID, ErrNotFound)
	}
	return s.CompletionEntries(ctx, toolID)
}

// Entry returns one full entry by ID.
func (l *Library) Entry(ctx context.Context, id string) (*Entry, error) {
	s, err := l.storeForEntry(ctx, id)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, fmt.Errorf("command %q: %w", id, ErrNotFound)
	}
	return s.Entry(ctx, id)
}

// EntryByPath resolves a command by tool ID and subcommand path.
func (l *Library) EntryByPath(ctx context.Context, toolID string, path []string) (*Entry, error) {
	s, ok, err := l.storeForTool(ctx, toolID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("command %q: %w", strings.Join(append([]string{toolID}, path...), " "), ErrNotFound)
	}
	return s.EntryByPath(ctx, toolID, path)
}

// RelatedEntries loads related entries, preserving order and skipping IDs
// that do not exist in any installed pack.
func (l *Library) RelatedEntries(ctx context.Context, e Entry) ([]Entry, error) {
	out := make([]Entry, 0, len(e.Related))
	for _, id := range e.Related {
		rel, err := l.Entry(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, *rel)
	}
	return out, nil
}

// ToolGroups returns first-level groups for a tool ordered by name.
func (l *Library) ToolGroups(ctx context.Context, toolID string) ([]Group, error) {
	s, ok, err := l.storeForTool(ctx, toolID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("tool %q: %w", toolID, ErrNotFound)
	}
	return s.ToolGroups(ctx, toolID)
}

// Stats returns counts across the library. Provenance fields come from the
// first store; LogicalDigest is empty when several stores are present because
// each pack carries its own digest.
func (l *Library) Stats(ctx context.Context) (Stats, error) {
	var total Stats
	for i, s := range l.stores {
		st, err := s.Stats(ctx)
		if err != nil {
			return total, err
		}
		if i == 0 {
			total.SchemaVersion = st.SchemaVersion
			total.GeneratorVersion = st.GeneratorVersion
			if len(l.stores) == 1 {
				total.LogicalDigest = st.LogicalDigest
			}
		}
		total.Tools += st.Tools
		total.Commands += st.Commands
		total.Flags += st.Flags
		total.Args += st.Args
		total.Examples += st.Examples
	}
	return total, nil
}
