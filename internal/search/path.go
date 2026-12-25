package search

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"spell/internal/textutil"
)

// pathDoc is one command entry's path, indexed for PathRecall candidate
// selection without reading long help text from FTS.
type pathDoc struct {
	db     int
	id     string
	tool   string
	tokens []string
	set    map[string]struct{}
}

// pathIndexData holds the path index grouped by database index.
type pathIndexData [][]pathDoc

// pathScore pairs a pathDoc with its query path relevance score.
type pathScore struct {
	doc   *pathDoc
	score float64
}

// isNumericToken reports whether tok consists only of ASCII digits.
func isNumericToken(tok string) bool {
	if tok == "" {
		return false
	}
	for _, r := range tok {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// loadPathIndex builds and caches per-database command path token indexes.
func (e *Engine) loadPathIndex(ctx context.Context) ([][]pathDoc, error) {
	e.mu.Lock()
	if e.paths != nil {
		docs := *e.paths
		e.mu.Unlock()
		return docs, nil
	}
	e.mu.Unlock()

	built := make([][]pathDoc, len(e.dbs))
	for di, db := range e.dbs {
		rows, err := db.QueryContext(ctx, `SELECT id, tool_id, path FROM commands`)
		if err != nil {
			return nil, fmt.Errorf("load path index: %w", err)
		}
		var docs []pathDoc
		for rows.Next() {
			var d pathDoc
			var path string
			if err := rows.Scan(&d.id, &d.tool, &path); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan path index: %w", err)
			}
			d.tokens = textutil.Tokenize(path)
			if len(d.tokens) == 0 {
				continue
			}
			d.set = toSet(d.tokens)
			d.db = di
			docs = append(docs, d)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("iterate path index: %w", err)
		}
		_ = rows.Close()
		built[di] = docs
	}

	e.mu.Lock()
	if e.paths == nil {
		data := pathIndexData(built)
		e.paths = &data
		built = append([][]pathDoc(nil), (*e.paths)...)
	} else {
		built = append([][]pathDoc(nil), (*e.paths)...)
	}
	e.mu.Unlock()
	return built, nil
}

// rankPathDocs scores docs by how well their command path matches originals
// directly or through the intent lexicon. Shorter paths whose words are
// explained by the query rank ahead of long unrelated paths.
func rankPathDocs(docs []pathDoc, originals []string, tool string) []pathScore {
	if len(originals) == 0 {
		return nil
	}
	out := make([]pathScore, 0, 16)
	for i := range docs {
		doc := &docs[i]
		if tool != "" && doc.tool != tool {
			continue
		}
		score := pathMatchScore(doc, originals)
		if score <= 0 {
			continue
		}
		out = append(out, pathScore{doc: doc, score: score})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].doc.id < out[j].doc.id
	})
	return out
}

// tokenMatchesWord matches a lowercase path token against a query word,
// treating simple English plurals as the same word.
func tokenMatchesWord(word, tok string) bool {
	if word == tok {
		return true
	}
	if len(tok) < 3 {
		return false
	}
	if word == tok+"s" || word == tok+"es" {
		return true
	}
	if strings.HasSuffix(tok, "y") && word == tok[:len(tok)-1]+"ies" {
		return true
	}
	if strings.HasSuffix(tok, "s") && word == strings.TrimSuffix(tok, "s") {
		return true
	}
	return false
}

// hasWord reports whether set contains tok or its simple plural form.
func hasWord(set map[string]struct{}, tok string) bool {
	for word := range set {
		if tokenMatchesWord(word, tok) {
			return true
		}
	}
	return false
}

// pathMatchScore scores one command path against the query tokens.
func pathMatchScore(doc *pathDoc, originals []string) float64 {
	total := 0.0
	matched := 0
	for _, tok := range originals {
		best := 0.0
		if hasWord(doc.set, tok) {
			best = 1.0
		} else if len(tok) >= 3 && hasPrefixToken(doc.set, tok) {
			best = 0.8
		} else {
			for _, syn := range lexiconFor(tok) {
				if _, stop := stopTokens[syn]; stop {
					continue
				}
				if hasWord(doc.set, syn) {
					best = 0.85
					break
				}
				if len(syn) >= 3 && hasPrefixToken(doc.set, syn) {
					best = 0.7
					break
				}
			}
		}
		if best > 0 {
			total += best
			matched++
		}
	}
	if matched == 0 {
		return 0
	}
	covered := 0
	for _, pt := range doc.tokens {
		if pathTokenCovered(pt, originals) {
			covered++
		}
	}
	ratio := float64(covered) / float64(len(doc.tokens))
	return total*(0.5+0.5*ratio) + ratio
}

// pathTokenCovered reports whether path token pt is explained by the query
// tokens or their lexicon concepts.
func pathTokenCovered(pt string, originals []string) bool {
	for _, tok := range originals {
		if tokenMatchesWord(pt, tok) || (len(tok) >= 3 && strings.HasPrefix(pt, tok)) {
			return true
		}
		for _, syn := range lexiconFor(tok) {
			if _, stop := stopTokens[syn]; stop {
				continue
			}
			if tokenMatchesWord(pt, syn) || (len(syn) >= 3 && strings.HasPrefix(pt, syn)) {
				return true
			}
		}
	}
	return false
}

// fetchCandidatesByID loads full candidate rows for ids from one database.
func fetchCandidatesByID(ctx context.Context, db *sql.DB, ids []string) ([]candidate, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	query := `SELECT c.id, c.tool_id, COALESCE(t.name, ''), COALESCE(t.aliases, ''), COALESCE(t.summary, ''),
       c.path, c.summary, c.intent,
       commands_fts.flags, commands_fts.explanation, commands_fts.examples,
       COALESCE((SELECT group_concat(p.name || ' ' || p.short, ' ') FROM params p WHERE p.command_id = c.id AND p.kind IN ('flag', 'arg')), ''),
       COALESCE(c.synopsis, ''),
       COALESCE((SELECT e.command FROM examples e WHERE e.command_id = c.id ORDER BY e.ord LIMIT 1), '')
FROM commands c JOIN commands_fts ON commands_fts.command_id = c.id
LEFT JOIN tools t ON t.id = c.tool_id
WHERE c.id IN (` + placeholders + `)`
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("fetch path candidates: %w", err)
	}
	defer rows.Close()
	var out []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.tool, &c.toolName, &c.toolAliases, &c.toolSummary, &c.path, &c.summary, &c.intent, &c.flags, &c.explanation, &c.examples, &c.paramNames, &c.synopsis, &c.example); err != nil {
			return nil, fmt.Errorf("scan path candidate: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate path candidates: %w", err)
	}
	return out, nil
}
