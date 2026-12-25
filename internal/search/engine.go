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
	// PathRecall adds commands whose command path matches query tokens or
	// intent lexicon concepts, even when their long help text ranks them
	// below the BM25 candidate cutoff. Cast retrieval enables it so long
	// entries such as ec2 run-instances are not lost to large AWS commands.
	PathRecall bool
}

// minConfidentScore is the minimum score for a partial match without a
// named tool to be shown in normal search. Queries whose best command only
// weakly overlaps and has no tool or strong-score signal return no results
// so callers can suggest cast instead of showing confident junk.
const minConfidentScore = 70.0

// Hit is a ranked search result.
type Hit struct {
	EntryID  string   `json:"entry_id"`
	Tool     string   `json:"tool"`
	Path     []string `json:"path,omitempty"`
	Summary  string   `json:"summary"`
	Score    float64  `json:"score"`
	Matched  []string `json:"matched,omitempty"`
	Example  string   `json:"example,omitempty"`
	Synopsis string   `json:"synopsis,omitempty"`
}

// Engine searches one or more spellbook databases. Scores are computed by
// deterministic Go rescoring, so results from separate per-tool packs are
// directly comparable and merge into one ranked list.
type Engine struct {
	dbs []*sql.DB

	mu    sync.Mutex
	vocab *vocabData
	paths *pathIndexData
}

// vocabEntry is one vocabulary term with its summed document frequency.
type vocabEntry struct {
	term string
	df   int
}

// vocabData is an immutable, indexed view of the combined vocabulary. It is
// built once by loadVocab and shared by readers without holding Engine.mu.
type vocabData struct {
	df     map[string]int
	byLen  map[int][]vocabEntry
	sorted []string
}

// dfOf returns the summed document frequency of term.
func (v *vocabData) dfOf(term string) (int, bool) {
	if v == nil {
		return 0, false
	}
	df, ok := v.df[term]
	return df, ok
}

// hasPrefix reports whether any vocabulary term starts with prefix. sorted is
// the lexicographically sorted list of terms, so terms sharing a prefix are
// contiguous and a binary search finds the first candidate.
func (v *vocabData) hasPrefix(prefix string) bool {
	if v == nil || prefix == "" {
		return false
	}
	idx := sort.SearchStrings(v.sorted, prefix)
	return idx < len(v.sorted) && strings.HasPrefix(v.sorted[idx], prefix)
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
		if isNumericToken(tok) {
			continue
		}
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
		if stem := stemToken(tok); stem != "" && stem != tok {
			add(term{text: stem, weight: 0.7, prefix: len(stem) >= 3})
		}
		for _, syn := range lexiconFor(tok) {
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
	paramNames  string
	toolName    string
	toolAliases string
	toolSummary string
	path        string
	summary     string
	intent      string
	flags       string
	explanation string
	examples    string
	example     string
	synopsis    string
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
	hits, err := e.searchTerms(ctx, originals, terms, opts.Tool, limit, opts.PathRecall)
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
	return e.searchTerms(ctx, corrected, terms, opts.Tool, limit, opts.PathRecall)
}

func (e *Engine) searchTerms(ctx context.Context, originals []string, terms []term, tool string, limit int, pathRecall bool) ([]Hit, error) {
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
	// Candidate limits are per database. Each pack contributes a healthy
	// floor (so a large pack cannot crowd out an exact match in a small
	// pack) while the overall pool stays bounded for many packs.
	perDB := candidateLimit
	if len(e.dbs) > 1 {
		perDB = candidateLimit / len(e.dbs)
		if perDB < 120 {
			perDB = 120
		}
	}
	const maxTotalCandidates = 2500
	var pathDocs [][]pathDoc
	if pathRecall {
		docs, err := e.loadPathIndex(ctx)
		if err != nil {
			return nil, err
		}
		pathDocs = docs
	}
	var candidates []candidate
	for dbIdx, db := range e.dbs {
		cs, err := searchCandidates(ctx, db, match, tool, perDB)
		if err != nil {
			return nil, err
		}
		// BM25 scores are not comparable across separate databases (each
		// has its own document count and IDF). Replace the raw value with a
		// rank-based weight inside this pack so the deterministic rescoring
		// below decides the cross-pack ranking. Sorting by descending BM25
		// with an ID tie-break yields the same ranks as an O(n^2) comparison.
		sort.Slice(cs, func(i, j int) bool {
			if cs[i].base != cs[j].base {
				return cs[i].base > cs[j].base
			}
			return cs[i].id < cs[j].id
		})
		seen := make(map[string]struct{}, len(cs))
		for rank := range cs {
			cs[rank].base = 1.0 / (1.0 + 0.15*float64(rank))
			seen[cs[rank].id] = struct{}{}
		}
		if pathRecall && len(pathDocs) > dbIdx && pathDocs[dbIdx] != nil {
			pathLimit := 30
			if len(originals) > 3 {
				pathLimit = 45
			}
			ranked := rankPathDocs(pathDocs[dbIdx], originals, tool)
			if len(ranked) > pathLimit {
				ranked = ranked[:pathLimit]
			}
			ids := make([]string, 0, len(ranked))
			for _, item := range ranked {
				if _, dup := seen[item.doc.id]; dup {
					continue
				}
				ids = append(ids, item.doc.id)
			}
			if len(ids) > 0 {
				extra, err := fetchCandidatesByID(ctx, db, ids)
				if err != nil {
					return nil, err
				}
				for i := range extra {
					extra[i].base = 0.8 / (1.0 + 0.15*float64(i))
				}
				cs = append(cs, extra...)
			}
		}
		candidates = append(candidates, cs...)
		if len(candidates) >= maxTotalCandidates {
			candidates = candidates[:maxTotalCandidates]
			break
		}
	}

	synonyms := make([]string, 0)
	for _, t := range terms {
		if !t.orig {
			synonyms = append(synonyms, t.text)
		}
	}

	// Load the vocabulary so query tokens can be weighted by how specific
	// they are across the installed packs. A failure here is not fatal:
	// scoring falls back to unweighted coverage.
	vocab, _ := e.loadVocab(ctx)

	hits := make([]Hit, 0, len(candidates))
	for _, c := range candidates {
		pathTokens := textutil.Tokenize(c.path)
		pathSet := toSet(pathTokens)
		summarySet := toSet(textutil.Tokenize(c.summary))
		intentSet := toSet(textutil.Tokenize(c.intent))
		toolSet := toSet(textutil.Tokenize(c.tool + " " + c.toolName + " " + c.toolAliases))
		toolSummarySet := toSet(textutil.Tokenize(c.toolSummary))
		flagsSet := toSet(textutil.Tokenize(c.flags))
		flagNameSet := toSet(textutil.Tokenize(c.paramNames))
		explanationSet := toSet(textutil.Tokenize(c.explanation))
		examplesSet := toSet(textutil.Tokenize(c.examples))
		score := c.base * 2.5
		matched := make([]string, 0, len(originals))
		// coverage is a weighted sum over query tokens: an exact path, tool,
		// intent, or concept match counts as a full match, while summary,
		// flag, explanation, and example matches count less. Specialized
		// path tokens (those that only a handful of entries use) are worth
		// more than generic tokens such as "create", "list", "show", so an
		// exact concept match in a small pack (gh pr create for "create pull
		// request") beats a long AWS command that merely shares generic
		// path words.
		coverage := 0.0
		totalWeight := 0.0
		conceptHits := 0.0
		coveredTokens := 0
		pathMatchBonus := 0.0
		matchedTool := false
		lc := strings.ToLower
		phraseTokens := make(map[string]struct{})
		if len(originals) > 1 {
			prose := lc(c.flags) + "\n" + lc(c.examples) + "\n" + lc(c.explanation)
			for i := 0; i+1 < len(originals); i++ {
				if strings.Contains(prose, originals[i]+" "+originals[i+1]) {
					phraseTokens[originals[i]] = struct{}{}
					phraseTokens[originals[i+1]] = struct{}{}
				}
			}
		}
		for _, tok := range originals {
			tokWeight := 1.0
			if df, ok := vocab.dfOf(tok); ok && df > 0 {
				switch {
				case df <= 1:
					tokWeight = 2.0
				case df <= 3:
					tokWeight = 1.6
				case df <= 12:
					tokWeight = 1.3
				case df >= 80:
					tokWeight = 0.55
				case df >= 30:
					tokWeight = 0.75
				}
			}
			totalWeight += tokWeight
			best := 0.0
			strong := false
			pathExact := false
			pathWeight := tokWeight
			if pathWeight > 1.0 {
				pathWeight = 1.0
			}
			if pathRecall {
				pathExact = hasWord(pathSet, tok)
			} else {
				_, pathExact = pathSet[tok]
			}
			if pathExact {
				pathMatchBonus += 15.0 * pathWeight
				best = 1.0
				strong = true
			} else if len(tok) >= 3 && hasPrefixToken(pathSet, tok) {
				pathMatchBonus += 6.0 * pathWeight
				best = 0.8
				strong = true
			}
			if _, ok := toolSet[tok]; ok {
				// The user named this entry's tool (by ID, name, or alias).
				// That is as specific as naming the command path, so it earns
				// the same strong bonus and full coverage.
				matchedTool = true
				score += 20.0
				if best < 1.0 {
					best = 1.0
				}
				strong = true
			}
			if _, ok := intentSet[tok]; ok {
				score += 3.0
				if best < 0.9 {
					best = 0.9
				}
				strong = true
			} else if len(tok) >= 4 && hasPrefixToken(intentSet, tok) {
				score += 0.75
				if best < 0.6 {
					best = 0.6
				}
			}
			if !strong {
				direct := false
				if _, ok := toolSummarySet[tok]; ok {
					// The tool's own description tells what the tool is for, so
					// a query word from it is almost as strong as a summary word.
					score += 4.0
					if best < 0.85 {
						best = 0.85
					}
					direct = true
				}
				if _, ok := summarySet[tok]; ok {
					// The summary is the human description of the command, so
					// an exact word there is a strong signal.
					score += 4.0
					if best < 0.85 {
						best = 0.85
					}
					direct = true
				} else if len(tok) >= 4 && hasPrefixToken(summarySet, tok) {
					score += 0.5
					if best < 0.6 {
						best = 0.6
					}
					direct = true
				}
				if _, ok := flagNameSet[tok]; ok {
					// Flag and argument names are useful when a short query
					// names an option, but in long natural-language requests
					// they are a weak incidental signal. Add a small score and
					// only count coverage for short option-centric queries.
					score += 1.5
					if len(originals) <= 3 && best < 0.15 {
						best = 0.15
					}
				}
				// Flag and argument descriptions are prose similar to help
				// text. They provide a small recall signal but must not count
				// as coverage, or commands with many documented flags would
				// outrank commands whose path matches the request.
				if _, ok := flagsSet[tok]; ok {
					score += 0.15
				}
				// A contiguous query phrase found in flag, example, or explanation
				// prose is much stronger than an incidental single word in a
				// large help page. Count both tokens as covered so documented
				// phrases such as "follow redirects" rank high without letting
				// unrelated words from long help pages dominate.
				if _, ok := phraseTokens[tok]; ok {
					score += 2.0
					if best < 0.75 {
						best = 0.75
					}
					direct = true
				}
				if _, ok := explanationSet[tok]; ok {
					score += 0.5
					if best < 0.3 {
						best = 0.3
					}
				}
				if _, ok := examplesSet[tok]; ok {
					score += 0.5
					if best < 0.3 {
						best = 0.3
					}
				}
				// Concept matches: if the query token maps through the intent
				// lexicon to a word in this command's path, intent, or
				// summary, treat the token as covered. This is what lets
				// "undo" reach reset, revert, or amend even when the command
				// never says "undo". A curated lexicon word in the command
				// path counts as a full path match so natural requests such as
				// "create a ec2 instance" reach run-instances despite the
				// literal verb differing.
				if !direct || (pathRecall && best < 0.7) {
					if !pathRecall {
						for _, syn := range lexiconFor(tok) {
							if _, isStop := stopTokens[syn]; isStop {
								continue
							}
							if _, ok := pathSet[syn]; ok {
								score += 5.0
								if best < 0.7 {
									best = 0.7
								}
								conceptHits += 1.0
								break
							}
							if hasPrefixToken(pathSet, syn) && len(syn) >= 3 {
								score += 4.0
								if best < 0.62 {
									best = 0.62
								}
								conceptHits += 1.0
								break
							}
							if _, ok := intentSet[syn]; ok {
								score += 3.5
								if best < 0.6 {
									best = 0.6
								}
								conceptHits += 1.0
								break
							}
							if hasPrefixToken(intentSet, syn) && len(syn) >= 3 {
								score += 3.0
								if best < 0.55 {
									best = 0.55
								}
								conceptHits += 1.0
								break
							}
							if _, ok := summarySet[syn]; ok {
								score += 1.2
								if best < 0.45 {
									best = 0.45
								}
								conceptHits += 0.5
								break
							}
						}
					} else {
						foundPathConcept := false
						for _, syn := range lexiconFor(tok) {
							if _, isStop := stopTokens[syn]; isStop {
								continue
							}
							if hasWord(pathSet, syn) {
								score += 5.0
								pathMatchBonus += 15.0 * pathWeight
								best = 1.0
								foundPathConcept = true
								break
							}
							if hasPrefixToken(pathSet, syn) && len(syn) >= 3 {
								score += 4.0
								pathMatchBonus += 6.0 * pathWeight
								if best < 0.85 {
									best = 0.85
								}
								conceptHits += 0.5
								foundPathConcept = true
								break
							}
						}
						if !foundPathConcept {
							for _, syn := range lexiconFor(tok) {
								if _, isStop := stopTokens[syn]; isStop {
									continue
								}
								if _, ok := intentSet[syn]; ok {
									score += 3.5
									if best < 0.6 {
										best = 0.6
									}
									conceptHits += 1.0
									break
								}
								if hasPrefixToken(intentSet, syn) && len(syn) >= 3 {
									score += 3.0
									if best < 0.55 {
										best = 0.55
									}
									conceptHits += 1.0
									break
								}
								if _, ok := summarySet[syn]; ok {
									score += 1.2
									if best < 0.45 {
										best = 0.45
									}
									conceptHits += 0.5
									break
								}
								if len(syn) >= 4 && hasPrefixToken(summarySet, syn) {
									score += 0.8
									if best < 0.4 {
										best = 0.4
									}
									conceptHits += 0.5
									break
								}
							}
						}
					}
				}
			}
			if best > 0 {
				matched = append(matched, tok)
				coveredTokens++
			}
			coverage += best * tokWeight
		}
		matchRatio := 0.0
		if len(originals) > 0 {
			matchRatio = float64(coveredTokens) / float64(len(originals))
		}
		if len(originals) > 0 && totalWeight > 0 {
			// Reward covering every query token much more than covering a
			// subset, so a command that matches all words beats one that
			// matches one word plus several loose synonyms. Concept-only
			// coverage receives a slightly smaller share so a direct match
			// on every word wins on ties.
			directFraction := 1.0
			if conceptHits > 0 {
				directFraction = 1.0 - 0.3*conceptHits/float64(len(originals))
				if directFraction < 0.45 {
					directFraction = 0.45
				}
			}
			frac := coverage / totalWeight
			// Square the coverage so partial matches fall away quickly.
			score += 55.0 * frac * frac * directFraction
			// Reward matching every query word even when some matches come
			// from weaker fields such as flags, examples, or the lexicon.
			// Without this a command that matches one word exactly (and
			// ignores the rest of the query) can outrank one that covers
			// every word through intent, summary, or flag matches.
			score += 40.0 * matchRatio * matchRatio * directFraction
			if frac >= 0.82 {
				score += 68.0 * frac * frac * directFraction
			}
			if frac >= 0.999 {
				score += 40.0 * directFraction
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
		if joined != "" && len(originals) > 1 {
			lc := strings.ToLower
			if strings.Contains(lc(c.path), joined) || strings.Contains(lc(c.summary), joined) || strings.Contains(lc(c.intent), joined) {
				score += 3.0
			}
			// An exact phrase match in flag or example text is a strong
			// signal: "follow redirects" is the documented description of
			// curl --location even though neither word is in its summary.
			if strings.Contains(lc(c.flags), joined) || strings.Contains(lc(c.examples), joined) {
				score += 45.0
			}
			// Reward contiguous query bigrams. "create pull request" contains
			// the bigram "pull request", which appears verbatim in the gh pr
			// create summary, while an AWS command that merely has "create"
			// and "request" as separate path words shares no user bigram.
			phraseBonus := 0.0
			for i := 0; i+1 < len(originals); i++ {
				pair := originals[i] + " " + originals[i+1]
				text := lc(c.path) + " | " + lc(c.summary) + " | " + lc(c.intent)
				if strings.Contains(text, pair) {
					phraseBonus += 7.0
				}
			}
			// Also count bigrams spread across hyphenated path words, where
			// textutil tokenizes "pull-request" into two adjacent tokens.
			for i := 0; i+1 < len(pathTokens); i++ {
				pair := pathTokens[i] + " " + pathTokens[i+1]
				for j := 0; j+1 < len(originals); j++ {
					if originals[j]+" "+originals[j+1] == pair {
						phraseBonus += 2.0
					}
				}
			}
			if phraseBonus > 18.0 {
				phraseBonus = 18.0
			}
			score += phraseBonus
		}
		// Path coverage: how much of the command path the query explains.
		// One-word paths that match the request (git commit for "undo last
		// commit", terraform plan for "plan infrastructure changes") beat
		// long paths that happen to share a single generic word (an AWS
		// describe-training-plan-extension-history for "plan ...").
		// A literal path word match is scaled by the share of the path the
		// query explains, so matching the action word at the end of a long
		// unrelated path (config migrate undo for "undo last commit") earns
		// much less than matching the whole path (commit for "undo commit").
		pathCoveredRatio := 0.0
		if len(pathTokens) > 0 {
			coveredPath := 0
			wantDirect := toSet(originals)
			wantConcept := toSet(synonyms)
			for _, pt := range pathTokens {
				if !pathRecall {
					if _, ok := wantDirect[pt]; ok {
						coveredPath++
						continue
					}
					if _, ok := wantConcept[pt]; ok {
						coveredPath++
						continue
					}
					matchedWord := false
					for _, tok := range originals {
						if len(tok) >= 3 && strings.HasPrefix(pt, tok) {
							matchedWord = true
							break
						}
						for _, syn := range lexiconFor(tok) {
							if syn == pt {
								matchedWord = true
								break
							}
						}
						if matchedWord {
							break
						}
					}
					if matchedWord {
						coveredPath++
					}
					continue
				}
				if hasWord(wantDirect, pt) || hasWord(wantConcept, pt) {
					coveredPath++
					continue
				}
				// Prefix and concept-prefix coverage for path words.
				matchedWord := false
				for _, tok := range originals {
					if tokenMatchesWord(pt, tok) || (len(tok) >= 3 && strings.HasPrefix(pt, tok)) {
						matchedWord = true
						break
					}
					for _, syn := range lexiconFor(tok) {
						if tokenMatchesWord(pt, syn) || strings.HasPrefix(pt, syn) {
							matchedWord = true
							break
						}
					}
					if matchedWord {
						break
					}
				}
				if matchedWord {
					coveredPath++
				}
			}
			pathCoveredRatio = float64(coveredPath) / float64(len(pathTokens))
			if pathMatchBonus > 0 {
				// Discount the literal path-word bonus by the share of the
				// command path the query explains. Matching only generic
				// action words in a long unrelated path (create-code-repository
				// for "create a git repo") should not earn the same bonus as a
				// command whose whole path is relevant.
				factor := pathCoveredRatio
				if len(pathTokens) <= 2 && factor >= 0.5 {
					// A short command such as "scale deployment" still matches
					// directly when one of its two path words is in the query.
					factor = 1.0
				}
				if factor > 1.0 {
					factor = 1.0
				}
				score += pathMatchBonus * factor
			}
			score += 14.0 * pathCoveredRatio
			// A multi-word command path fully explained by the query is a
			// strong semantic match, for example "create a ec2 instance"
			// reaching "ec2 run-instances" through the create/run concept.
			if pathRecall && len(pathTokens) >= 2 && pathCoveredRatio >= 0.999 {
				score += 10.0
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
		if !pathRecall && len(originals) > 0 && matchRatio < 0.999 && score < minConfidentScore && !matchedTool {
			continue
		}
		path := []string(nil)
		if c.path != "" {
			path = strings.Split(c.path, " ")
		}
		hits = append(hits, Hit{
			EntryID:  c.id,
			Tool:     c.tool,
			Path:     path,
			Summary:  c.summary,
			Score:    score,
			Matched:  matched,
			Example:  c.example,
			Synopsis: c.synopsis,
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
	query := `SELECT c.id, c.tool_id, COALESCE(t.name, ''), COALESCE(t.aliases, ''), COALESCE(t.summary, ''),
       c.path, c.summary, c.intent,
       commands_fts.flags, commands_fts.explanation, commands_fts.examples,
       COALESCE((SELECT group_concat(p.name || ' ' || p.short, ' ') FROM params p WHERE p.command_id = c.id AND p.kind IN ('flag', 'arg')), ''),
       COALESCE(c.synopsis, ''),
       COALESCE((SELECT e.command FROM examples e WHERE e.command_id = c.id ORDER BY e.ord LIMIT 1), ''),
       -bm25(commands_fts, 0.0, 5.0, 10.0, 4.0, 2.0, 1.5, 1.0, 4.0) AS score
FROM commands_fts JOIN commands c ON c.id = commands_fts.command_id
LEFT JOIN tools t ON t.id = c.tool_id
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
		if err := rows.Scan(&c.id, &c.tool, &c.toolName, &c.toolAliases, &c.toolSummary, &c.path, &c.summary, &c.intent, &c.flags, &c.explanation, &c.examples, &c.paramNames, &c.synopsis, &c.example, &c.base); err != nil {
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

// DF returns the summed document frequency of term across every database, or
// zero when the term is unknown. It is used by diagnostics and tests.
func (e *Engine) DF(term string) int {
	df, _ := e.vocabDF(term)
	return df
}

// vocabDF returns the summed document frequency of term across every
// database. When the vocabulary is not loaded yet, for example because
// LoadVocab has not been called, it returns false so scoring falls back to
// unweighted coverage.
func (e *Engine) vocabDF(term string) (int, bool) {
	return e.vocabSnapshot().dfOf(term)
}

// vocabSnapshot returns the cached vocabulary, loading it lazily when needed.
// The returned value is immutable, so callers do not hold any lock while
// scoring.
func (e *Engine) vocabSnapshot() *vocabData {
	e.mu.Lock()
	v := e.vocab
	e.mu.Unlock()
	return v
}

// LoadVocab loads the combined vocabulary up front. Multi-pack search calls
// it before scoring so rare versus generic query tokens can be weighted by
// document frequency.
func (e *Engine) LoadVocab(ctx context.Context) error {
	_, err := e.loadVocab(ctx)
	return err
}

// loadVocab lazily loads the vocabulary across every database for typo
// correction. Document frequencies are summed so words used in more packs win
// ties. Queries run outside the engine lock so concurrent callers are not
// serialized behind a slow pack; the built index is immutable once stored.
func (e *Engine) loadVocab(ctx context.Context) (*vocabData, error) {
	if v := e.vocabSnapshot(); v != nil {
		return v, nil
	}
	df := make(map[string]int)
	for _, db := range e.dbs {
		rows, err := db.QueryContext(ctx, `SELECT term, df FROM vocab`)
		if err != nil {
			return nil, fmt.Errorf("load vocabulary: %w", err)
		}
		for rows.Next() {
			var term string
			var count int
			if err := rows.Scan(&term, &count); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scan vocabulary: %w", err)
			}
			df[term] += count
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("load vocabulary: %w", err)
		}
		rows.Close()
	}
	terms := make([]string, 0, len(df))
	byLen := make(map[int][]vocabEntry)
	for term, count := range df {
		terms = append(terms, term)
		byLen[len(term)] = append(byLen[len(term)], vocabEntry{term: term, df: count})
	}
	sort.Strings(terms)
	built := &vocabData{df: df, byLen: byLen, sorted: terms}
	e.mu.Lock()
	if e.vocab == nil {
		e.vocab = built
	}
	stored := e.vocab
	e.mu.Unlock()
	return stored, nil
}

// distanceWorkspace holds the reusable DP row buffers for boundedDistance so
// scanning the vocabulary does not allocate per candidate term.
type distanceWorkspace struct {
	prevPrev []int
	prev     []int
	cur      []int
}

// boundedDistance computes the optimal string alignment distance between two
// lowercase ASCII tokens, giving up once the best possible value exceeds max.
func boundedDistance(a, b string, max int, ws *distanceWorkspace) int {
	la, lb := len(a), len(b)
	if abs(la-lb) > max {
		return max + 1
	}
	need := lb + 1
	if cap(ws.prev) < need {
		ws.prev = make([]int, need)
		ws.prevPrev = make([]int, need)
		ws.cur = make([]int, need)
	}
	ws.prevPrev = ws.prevPrev[:need]
	ws.prev = ws.prev[:need]
	ws.cur = ws.cur[:need]
	prevPrev, prev, cur := ws.prevPrev, ws.prev, ws.cur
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

// correctTokens replaces unknown tokens with the closest vocabulary term when
// the edit distance is within a small bound. It returns the possibly corrected
// tokens and whether anything changed. Ties are broken deterministically by
// highest summed document frequency, then lexicographically smallest term.
func (e *Engine) correctTokens(ctx context.Context, tokens []string) ([]string, bool, error) {
	vocab, err := e.loadVocab(ctx)
	if err != nil {
		return nil, false, err
	}
	out := make([]string, len(tokens))
	copy(out, tokens)
	changed := false
	var ws distanceWorkspace
	for i, tok := range tokens {
		if len(tok) < 4 {
			continue
		}
		if _, ok := vocab.df[tok]; ok {
			continue
		}
		if vocab.hasPrefix(tok) {
			continue
		}
		maxDist := 1
		if len(tok) >= 7 {
			maxDist = 2
		}
		best := ""
		bestDF := -1
		for l := len(tok) - maxDist; l <= len(tok)+maxDist; l++ {
			for _, cand := range vocab.byLen[l] {
				if boundedDistance(tok, cand.term, maxDist, &ws) > maxDist {
					continue
				}
				if cand.df > bestDF || (cand.df == bestDF && (best == "" || cand.term < best)) {
					best = cand.term
					bestDF = cand.df
				}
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
