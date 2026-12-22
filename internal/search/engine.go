// Package search implements Spell's deterministic search engine. It combines
// SQLite FTS5 BM25 retrieval with deterministic rescoring, prefix matching,
// intent lexicon expansion, and bounded typo correction. It never calls an LLM
// or the network.
package search

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"sync"

	"spell/internal/textutil"
)

// Options controls a search request.
type Options struct {
	// Tool optionally restricts results to one canonical tool ID.
	Tool string
	// Limit is the maximum number of hits. Values below one default to 10.
	Limit int
}

// Hit is a ranked search result.
type Hit struct {
	EntryID string   `json:"entry_id"`
	Tool    string   `json:"tool"`
	Path    []string `json:"path,omitempty"`
	Summary string   `json:"summary"`
	Score   float64  `json:"score"`
	Matched []string `json:"matched,omitempty"`
}

// Engine searches one or more spellbook databases. Scores are computed by
// deterministic Go rescoring, so results from separate per-tool packs are
// directly comparable and merge into one ranked list.
type Engine struct {
	dbs []*sql.DB

	mu          sync.Mutex
	vocab       map[string]int
	vocabLoaded bool
}

// New creates a search engine over a single spellbook database.
func New(db *sql.DB) *Engine { return NewMulti(db) }

// NewFor creates a search engine over every database exposed by a Catalog
// (a single Store or a Library of per-tool packs).
func NewFor(c interface{ Databases() []*sql.DB }) *Engine {
	if c == nil {
		return NewMulti()
	}
	return NewMulti(c.Databases()...)
}

// NewMulti creates a search engine over several spellbook databases. BM25
// candidates are gathered from each database and rescored together.
func NewMulti(dbs ...*sql.DB) *Engine {
	filtered := make([]*sql.DB, 0, len(dbs))
	for _, db := range dbs {
		if db != nil {
			filtered = append(filtered, db)
		}
	}
	return &Engine{dbs: filtered}
}

// term is one expanded query term.
type term struct {
	text   string
	weight float64
	prefix bool
	orig   bool
}

// analyze tokenizes a query, drops stopwords, and expands intent lexicon
// entries. It returns the original tokens in order and the expanded terms.
func analyze(query string) (originals []string, terms []term) {
	raw := textutil.Tokenize(query)
	seen := make(map[string]struct{})
	for _, tok := range raw {
		if _, stop := stopTokens[tok]; stop {
			continue
		}
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		originals = append(originals, tok)
	}
	if len(originals) == 0 {
		for _, tok := range raw {
			if _, dup := seen[tok]; dup {
				continue
			}
			seen[tok] = struct{}{}
			originals = append(originals, tok)
		}
	}
	termIndex := make(map[string]int)
	add := func(t term) {
		if t.text == "" {
			return
		}
		if i, ok := termIndex[t.text]; ok {
			if t.weight > terms[i].weight {
				terms[i].weight = t.weight
			}
			if t.prefix {
				terms[i].prefix = true
			}
			return
		}
		termIndex[t.text] = len(terms)
		terms = append(terms, t)
	}
	for _, tok := range originals {
		add(term{text: tok, weight: 1.0, prefix: len(tok) >= 3, orig: true})
	}
	for _, tok := range originals {
		for _, syn := range lexicon[tok] {
			if _, isStop := stopTokens[syn]; isStop {
				continue
			}
			add(term{text: syn, weight: 0.45})
		}
	}
	return originals, terms
}

func buildMatch(terms []term) string {
	parts := make([]string, 0, len(terms))
	for _, t := range terms {
		if t.prefix {
			parts = append(parts, t.text+"*")
		} else {
			parts = append(parts, `"`+t.text+`"`)
		}
	}
	return strings.Join(parts, " OR ")
}

type candidate struct {
	id          string
	tool        string
	path        string
	summary     string
	intent      string
	flags       string
	explanation string
	examples    string
	base        float64
}

// Search returns ranked hits for a natural language or command query.
func (e *Engine) Search(ctx context.Context, query string, opts Options) ([]Hit, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	originals, terms := analyze(query)
	if len(originals) == 0 {
		return nil, nil
	}
	hits, err := e.searchTerms(ctx, originals, terms, opts.Tool, limit)
	if err != nil {
		return nil, err
	}
	if len(hits) > 0 {
		return hits, nil
	}
	corrected, changed, err := e.correctTokens(ctx, originals)
	if err != nil {
		return nil, err
	}
	if !changed {
		return nil, nil
	}
	_, terms = analyze(strings.Join(corrected, " "))
	return e.searchTerms(ctx, corrected, terms, opts.Tool, limit)
}

func (e *Engine) searchTerms(ctx context.Context, originals []string, terms []term, tool string, limit int) ([]Hit, error) {
	match := buildMatch(terms)
	if match == "" {
		return nil, nil
	}
	candidateLimit := limit * 12
	if candidateLimit < 120 {
		candidateLimit = 120
	}
	if candidateLimit > 600 {
		candidateLimit = 600
	}
	// Search candidate limits below are per database. The candidate pool for
	// rescoring is bounded as a whole so installing many packs stays fast.
	perDB := candidateLimit
	if len(e.dbs) > 1 {
		perDB = candidateLimit / len(e.dbs)
		if perDB < 40 {
			perDB = 40
		}
	}
	var candidates []candidate
	for _, db := range e.dbs {
		cs, err := searchCandidates(ctx, db, match, tool, perDB)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, cs...)
	}

	synonyms := make([]string, 0)
	for _, t := range terms {
		if !t.orig {
			synonyms = append(synonyms, t.text)
		}
	}

	hits := make([]Hit, 0, len(candidates))
	for _, c := range candidates {
		pathTokens := textutil.Tokenize(c.path)
		pathSet := toSet(pathTokens)
		summarySet := toSet(textutil.Tokenize(c.summary))
		intentSet := toSet(textutil.Tokenize(c.intent))
		toolSet := toSet(textutil.Tokenize(c.tool))
		flagsSet := toSet(textutil.Tokenize(c.flags))
		explanationSet := toSet(textutil.Tokenize(c.explanation))
		examplesSet := toSet(textutil.Tokenize(c.examples))
		score := c.base
		matched := make([]string, 0, len(originals))
		covered := 0
		for _, tok := range originals {
			hit := false
			if _, ok := pathSet[tok]; ok {
				score += 15.0
				hit = true
			} else if len(tok) >= 3 && hasPrefixToken(pathSet, tok) {
				score += 6.0
				hit = true
			}
			if _, ok := toolSet[tok]; ok {
				score += 6.0
				hit = true
			}
			if _, ok := summarySet[tok]; ok {
				score += 2.0
				hit = true
			} else if len(tok) >= 4 && hasPrefixToken(summarySet, tok) {
				score += 0.5
				hit = true
			}
			if _, ok := intentSet[tok]; ok {
				score += 3.0
				hit = true
			} else if len(tok) >= 4 && hasPrefixToken(intentSet, tok) {
				score += 0.75
				hit = true
			}
			if _, ok := flagsSet[tok]; ok {
				score += 2.5
				hit = true
			}
			if _, ok := explanationSet[tok]; ok {
				score += 0.5
				hit = true
			}
			if _, ok := examplesSet[tok]; ok {
				score += 0.5
				hit = true
			}
			if hit {
				matched = append(matched, tok)
				covered++
			}
		}
		if len(originals) > 0 {
			// Reward covering every query token much more than covering a
			// subset, so a command that matches all words beats one that
			// matches one word plus several loose synonyms.
			score += 18.0 * float64(covered) / float64(len(originals))
			if covered == len(originals) {
				score += 14.0
			}
		}
		for _, syn := range synonyms {
			if _, ok := pathSet[syn]; ok {
				score += 1.5
			}
			if _, ok := intentSet[syn]; ok {
				score += 0.8
			}
			if _, ok := summarySet[syn]; ok {
				score += 0.4
			}
			if _, ok := flagsSet[syn]; ok {
				score += 0.4
			}
		}
		joined := strings.Join(originals, " ")
		if joined != "" {
			if strings.Contains(strings.ToLower(c.path), joined) || strings.Contains(strings.ToLower(c.summary), joined) || strings.Contains(strings.ToLower(c.intent), joined) {
				score += 3.0
			}
		}
		if len(pathTokens) == len(originals) {
			same := true
			for i := range originals {
				if pathTokens[i] != originals[i] {
					same = false
					break
				}
			}
			if same {
				score += 10.0
			}
		}
		if len(originals) > 0 && originals[0] == c.tool && len(pathTokens) == len(originals)-1 {
			same := true
			for i := 1; i < len(originals); i++ {
				if pathTokens[i-1] != originals[i] {
					same = false
					break
				}
			}
			if same {
				score += 15.0
			}
		}
		path := []string(nil)
		if c.path != "" {
			path = strings.Split(c.path, " ")
		}
		hits = append(hits, Hit{
			EntryID: c.id,
			Tool:    c.tool,
			Path:    path,
			Summary: c.summary,
			Score:   score,
			Matched: matched,
		})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].EntryID < hits[j].EntryID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

func searchCandidates(ctx context.Context, db *sql.DB, match, tool string, candidateLimit int) ([]candidate, error) {
	query := `SELECT c.id, c.tool_id, c.path, c.summary, c.intent,
       commands_fts.flags, commands_fts.explanation, commands_fts.examples,
       -bm25(commands_fts, 0.0, 5.0, 10.0, 4.0, 2.0, 1.5, 1.0, 4.0) AS score
FROM commands_fts JOIN commands c ON c.id = commands_fts.command_id
WHERE commands_fts MATCH ?`
	args := []any{match}
	if tool != "" {
		query += ` AND c.tool_id = ?`
		args = append(args, tool)
	}
	query += ` ORDER BY score DESC, c.id ASC LIMIT ?`
	args = append(args, candidateLimit)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("search query: %w", err)
	}
	defer rows.Close()
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.tool, &c.path, &c.summary, &c.intent, &c.flags, &c.explanation, &c.examples, &c.base); err != nil {
			return nil, fmt.Errorf("scan search hit: %w", err)
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search query: %w", err)
	}
	return candidates, nil
}

func toSet(tokens []string) map[string]struct{} {
	m := make(map[string]struct{}, len(tokens))
	for _, t := range tokens {
		m[t] = struct{}{}
	}
	return m
}

func hasPrefixToken(set map[string]struct{}, prefix string) bool {
	for tok := range set {
		if strings.HasPrefix(tok, prefix) {
			return true
		}
	}
	return false
}

// loadVocab lazily loads the vocabulary across every database for typo
// correction. Document frequencies are summed so words used in more packs
// win ties.
func (e *Engine) loadVocab(ctx context.Context) (map[string]int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.vocabLoaded {
		return e.vocab, nil
	}
	vocab := make(map[string]int)
	for _, db := range e.dbs {
		rows, err := db.QueryContext(ctx, `SELECT term, df FROM vocab`)
		if err != nil {
			return nil, fmt.Errorf("load vocabulary: %w", err)
		}
		for rows.Next() {
			var term string
			var df int
			if err := rows.Scan(&term, &df); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scan vocabulary: %w", err)
			}
			vocab[term] += df
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("load vocabulary: %w", err)
		}
		rows.Close()
	}
	e.vocab = vocab
	e.vocabLoaded = true
	return vocab, nil
}

// correctTokens replaces unknown tokens with the closest vocabulary term when
// the edit distance is within a small bound. It returns the possibly corrected
// tokens and whether anything changed.
func (e *Engine) correctTokens(ctx context.Context, tokens []string) ([]string, bool, error) {
	vocab, err := e.loadVocab(ctx)
	if err != nil {
		return nil, false, err
	}
	out := make([]string, len(tokens))
	copy(out, tokens)
	changed := false
	for i, tok := range tokens {
		if len(tok) < 4 {
			continue
		}
		if _, ok := vocab[tok]; ok {
			continue
		}
		knownPrefix := false
		for term := range vocab {
			if strings.HasPrefix(term, tok) {
				knownPrefix = true
				break
			}
		}
		if knownPrefix {
			continue
		}
		maxDist := 1
		if len(tok) >= 7 {
			maxDist = 2
		}
		best := ""
		bestDF := -1
		for term, df := range vocab {
			if abs(len(term)-len(tok)) > maxDist {
				continue
			}
			if boundedDistance(tok, term, maxDist) > maxDist {
				continue
			}
			if df > bestDF || (df == bestDF && term < best) {
				best = term
				bestDF = df
			}
		}
		if best != "" {
			out[i] = best
			changed = true
		}
	}
	return out, changed, nil
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// boundedDistance computes the optimal string alignment distance between two
// lowercase ASCII tokens, giving up once the best possible value exceeds max.
func boundedDistance(a, b string, max int) int {
	la, lb := len(a), len(b)
	if abs(la-lb) > max {
		return max + 1
	}
	prevPrev := make([]int, lb+1)
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		rowMin := cur[0]
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			v := min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				if t := prevPrev[j-2] + 1; t < v {
					v = t
				}
			}
			cur[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin > max {
			return max + 1
		}
		prevPrev, prev, cur = prev, cur, prevPrev
	}
	return prev[lb]
}

func min3(a, b, c int) int {
	m := a
	if b < m {
		m = b
	}
	if c < m {
		m = c
	}
	return m
}
