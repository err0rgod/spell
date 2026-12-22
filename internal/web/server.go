// Package web implements Spell's embedded web application. It serves search,
// tool browsing, command anatomy, and JSON APIs from the shared spellbook
// store. It never calls an LLM or the network and has no cast endpoint.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"spell/internal/complete"
	"spell/internal/display"
	"spell/internal/search"
	"spell/internal/spellbook"
)

//go:embed templates/*.html static/*
var assets embed.FS

// Options configures a web Server.
type Options struct {
	Store spellbook.Catalog
	// Title is the page title brand. Defaults to "Spell".
	Title string
}

// Server is the Spell web application handler.
type Server struct {
	store    spellbook.Catalog
	search   *search.Engine
	complete *complete.Engine
	mux      *http.ServeMux
	tmpl     *template.Template
	title    string
}

type pageData struct {
	Title  string
	Query  string
	Tool   string
	Tools  []spellbook.ToolInfo
	Active string
	Error  string
	Data   any
}

// New creates a web server over store.
func New(opts Options) (*Server, error) {
	if opts.Store == nil {
		return nil, errors.New("web: store is required")
	}
	title := opts.Title
	if title == "" {
		title = "Spell"
	}
	funcs := template.FuncMap{
		"join": strings.Join,
		"deref": func(s *string) string {
			if s == nil {
				return ""
			}
			return *s
		},
		"add":         func(a, b int) int { return a + b },
		"sub":         func(a, b int) int { return a - b },
		"inc":         func(a int) int { return a + 1 },
		"dec":         func(a int) int { return a - 1 },
		"pathq":       func(p []string) string { return url.QueryEscape(strings.Join(p, " ")) },
		"flagToken":   func(f spellbook.Flag) string { return display.FlagToken(f) },
		"flagDisplay": func(f spellbook.Flag) string { return display.FlagDisplay(f) },
		"cmdline":     func(e spellbook.Entry, name string) string { return display.CommandLine(&e, name) },
		"risk": func(hints []string) bool {
			for _, h := range hints {
				if strings.EqualFold(h, "destructive") {
					return true
				}
			}
			return false
		},
		"truncate": func(s string, max int) string {
			r := []rune(strings.TrimSpace(s))
			if len(r) <= max {
				return string(r)
			}
			if max <= 3 {
				return string(r[:max])
			}
			return string(r[:max-3]) + "..."
		},
		"seq": func(n int) []int {
			out := make([]int, 0, n)
			for i := 1; i <= n; i++ {
				out = append(out, i)
			}
			return out
		},
	}
	tmpl, err := template.New("").Funcs(funcs).ParseFS(assets, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("web: parse templates: %w", err)
	}
	s := &Server{
		store:    opts.Store,
		search:   search.NewFor(opts.Store),
		complete: complete.New(opts.Store),
		mux:      http.NewServeMux(),
		tmpl:     tmpl,
		title:    title,
	}
	s.routes()
	return s, nil
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.mux
}

// ListenAndServe starts the HTTP server and blocks until ctx is cancelled or
// the server fails. It binds the listen address before returning the ready
// callback so callers can print an accurate URL only after a successful bind.
func (s *Server) ListenAndServe(ctx context.Context, addr string, ready func(addr string)) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	if ready != nil {
		ready(ln.Addr().String())
	}
	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /{$}", s.handleHome)
	s.mux.HandleFunc("GET /tools", s.handleTools)
	s.mux.HandleFunc("GET /tools/{tool}", s.handleTool)
	s.mux.HandleFunc("GET /command/{id...}", s.handleCommand)
	s.mux.HandleFunc("GET /api/search", s.handleAPISearch)
	s.mux.HandleFunc("GET /api/complete", s.handleAPIComplete)
	s.mux.HandleFunc("GET /api/tools", s.handleAPITools)
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})

	staticFS, err := fs.Sub(assets, "static")
	if err != nil {
		// The embed pattern is compiled into the binary, so this cannot fail.
		panic(err)
	}
	fileServer := http.FileServer(http.FS(staticFS))
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(fileServer)))
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.renderError(w, r, http.StatusNotFound, "Page not found.")
	})
}

func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) baseData(ctx context.Context, title, active string) (pageData, error) {
	tools, err := s.store.Tools(ctx)
	if err != nil {
		return pageData{}, err
	}
	return pageData{Title: title, Tools: tools, Active: active}, nil
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name string, data pageData) {
	if data.Title == "" {
		data.Title = s.title
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.tmpl.ExecuteTemplate(w, name, data); err != nil {
		// Headers are already sent; log the error for diagnostics.
		log.Printf("web: render %s: %v", name, err)
	}
}

func (s *Server) renderError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	data, err := s.baseData(r.Context(), "Error", "")
	if err != nil {
		data = pageData{Title: "Error"}
	}
	data.Error = msg
	s.render(w, r, status, "error.html", data)
}

type homeData struct {
	ToolCount      int
	CommandCount   int
	FlagCount      int
	ExampleQueries []string
	ToolCards      []toolCard
}

type toolCard struct {
	Tool   spellbook.ToolInfo
	Groups int
	Sample []spellbook.Entry
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	data, err := s.baseData(ctx, s.title+" - command companion", "home")
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Could not load the spellbook.")
		return
	}
	stats, err := s.store.Stats(ctx)
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Could not load the spellbook.")
		return
	}
	hd := homeData{
		ToolCount: stats.Tools, CommandCount: stats.Commands, FlagCount: stats.Flags,
		ExampleQueries: []string{
			"undo last commit", "deploy to cloudflare pages", "list s3 buckets",
			"follow redirects", "get pods", "create pull request", "tail container logs",
		},
	}
	for _, t := range data.Tools {
		groups, err := s.store.ToolGroups(ctx, t.ID)
		if err != nil {
			s.renderError(w, r, http.StatusInternalServerError, "Could not load the spellbook.")
			return
		}
		card := toolCard{Tool: t, Groups: len(groups)}
		entries, err := s.store.EntriesByTool(ctx, t.ID)
		if err == nil {
			for _, e := range entries {
				if len(e.Path) <= 1 && len(card.Sample) < 4 {
					card.Sample = append(card.Sample, e)
				}
			}
		}
		hd.ToolCards = append(hd.ToolCards, card)
	}
	data.Data = hd
	data.Query = r.URL.Query().Get("q")
	s.render(w, r, http.StatusOK, "home.html", data)
}

func (s *Server) handleTools(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	data, err := s.baseData(ctx, "Tools - "+s.title, "tools")
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Could not load the spellbook.")
		return
	}
	s.render(w, r, http.StatusOK, "tools.html", data)
}

type toolPageData struct {
	Tool       spellbook.ToolInfo
	Groups     []spellbook.Group
	Total      int
	Filter     string
	Group      string
	Entries    []spellbook.Entry
	Page       int
	Pages      int
	TotalMatch int
	PageSize   int
}

const toolPageSize = 60

func (s *Server) handleTool(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	idOrAlias := r.PathValue("tool")
	tool, err := s.store.Tool(ctx, idOrAlias)
	if err != nil {
		if errors.Is(err, spellbook.ErrNotFound) {
			s.renderError(w, r, http.StatusNotFound, "Unknown tool: "+idOrAlias)
			return
		}
		s.renderError(w, r, http.StatusInternalServerError, "Could not load the tool.")
		return
	}
	data, err := s.baseData(ctx, tool.Name+" - "+s.title, "tools")
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Could not load the spellbook.")
		return
	}
	data.Tool = tool.ID
	groups, err := s.store.ToolGroups(ctx, tool.ID)
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Could not load the tool.")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	group := strings.TrimSpace(r.URL.Query().Get("group"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	entries, err := s.store.EntriesByTool(ctx, tool.ID)
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Could not load the tool.")
		return
	}
	needle := strings.ToLower(q)
	var filtered []spellbook.Entry
	for _, e := range entries {
		if group != "" && (len(e.Path) == 0 || e.Path[0] != group) {
			continue
		}
		if needle != "" && !entryMatches(&e, needle) {
			continue
		}
		filtered = append(filtered, e)
	}
	total := len(filtered)
	pages := (total + toolPageSize - 1) / toolPageSize
	if pages < 1 {
		pages = 1
	}
	if page > pages {
		page = pages
	}
	start := (page - 1) * toolPageSize
	end := start + toolPageSize
	if end > total {
		end = total
	}
	var pageEntries []spellbook.Entry
	if start < total {
		pageEntries = filtered[start:end]
	}
	data.Data = toolPageData{
		Tool: *tool, Groups: groups, Total: len(entries), Filter: q, Group: group,
		Entries: pageEntries, Page: page, Pages: pages, TotalMatch: total, PageSize: toolPageSize,
	}
	data.Query = q
	s.render(w, r, http.StatusOK, "tool.html", data)
}

func entryMatches(e *spellbook.Entry, needle string) bool {
	if strings.Contains(strings.ToLower(e.PathString()), needle) ||
		strings.Contains(strings.ToLower(e.Summary), needle) ||
		strings.Contains(strings.ToLower(e.Intent), needle) ||
		strings.Contains(strings.ToLower(e.Synopsis), needle) {
		return true
	}
	for _, f := range e.Flags {
		if strings.Contains(strings.ToLower(f.Name), needle) {
			return true
		}
	}
	return false
}

type relatedView struct {
	Entry    spellbook.Entry
	ToolName string
}

type commandPageData struct {
	Entry     spellbook.Entry
	Tool      spellbook.ToolInfo
	ToolName  string
	Related   []relatedView
	ArgCount  int
	FlagCount int
}

func (s *Server) handleCommand(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	id := r.PathValue("id")
	entry, err := s.store.Entry(ctx, id)
	if err != nil {
		if errors.Is(err, spellbook.ErrNotFound) {
			s.renderError(w, r, http.StatusNotFound, "Unknown command: "+id)
			return
		}
		s.renderError(w, r, http.StatusInternalServerError, "Could not load the command.")
		return
	}
	tools, err := s.store.Tools(ctx)
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Could not load the spellbook.")
		return
	}
	tool, err := s.store.Tool(ctx, entry.Tool)
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Could not load the command.")
		return
	}
	data, err := s.baseData(ctx, entry.CommandLine(tool.Name)+" - "+s.title, "")
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Could not load the spellbook.")
		return
	}
	data.Tool = tool.ID
	names := display.ToolNameMap(tools)
	cpd := commandPageData{Entry: *entry, Tool: *tool, ToolName: tool.Name, ArgCount: len(entry.Args), FlagCount: len(entry.Flags)}
	rels, err := s.store.RelatedEntries(ctx, *entry)
	if err == nil {
		for _, rel := range rels {
			name := names[rel.Tool]
			if name == "" {
				name = rel.Tool
			}
			cpd.Related = append(cpd.Related, relatedView{Entry: rel, ToolName: name})
		}
	}
	data.Data = cpd
	s.render(w, r, http.StatusOK, "command.html", data)
}

type apiHit struct {
	EntryID  string   `json:"entry_id"`
	Tool     string   `json:"tool"`
	ToolName string   `json:"tool_name"`
	Path     []string `json:"path,omitempty"`
	Command  string   `json:"command"`
	Summary  string   `json:"summary"`
	Score    float64  `json:"score"`
	URL      string   `json:"url"`
}

func (s *Server) handleAPISearch(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	tools, err := s.store.Tools(ctx)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not load tools")
		return
	}
	toolFilter := strings.TrimSpace(r.URL.Query().Get("tool"))
	if toolFilter != "" {
		// Unknown tool filters are a client error.
		tool, err := s.store.Tool(ctx, toolFilter)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "unknown tool filter: "+toolFilter)
			return
		}
		toolFilter = tool.ID
	}
	names := display.ToolNameMap(tools)
	hits, err := s.search.Search(ctx, q, search.Options{Tool: toolFilter, Limit: limit})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "search failed")
		return
	}
	out := make([]apiHit, 0, len(hits))
	for _, h := range hits {
		name := names[h.Tool]
		if name == "" {
			name = h.Tool
		}
		cmd := name
		if len(h.Path) > 0 {
			cmd += " " + strings.Join(h.Path, " ")
		}
		out = append(out, apiHit{
			EntryID: h.EntryID, Tool: h.Tool, ToolName: name, Path: h.Path, Command: cmd,
			Summary: h.Summary, Score: h.Score, URL: "/command/" + url.PathEscape(h.EntryID),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"query": q, "hits": out})
}

type apiSuggestion struct {
	Text        string `json:"text"`
	Append      string `json:"append,omitempty"`
	Display     string `json:"display"`
	Description string `json:"description,omitempty"`
	Kind        string `json:"kind"`
	EntryID     string `json:"entry_id,omitempty"`
}

func (s *Server) handleAPIComplete(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	line := r.URL.Query().Get("line")
	cursor, err := strconv.Atoi(r.URL.Query().Get("cursor"))
	if err != nil || cursor < 0 || cursor > len(line) {
		cursor = len(line)
	}
	sugs, err := s.complete.Suggest(ctx, line, cursor)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "completion failed")
		return
	}
	out := make([]apiSuggestion, 0, len(sugs))
	for _, sg := range sugs {
		out = append(out, apiSuggestion{Text: sg.Text, Append: sg.Append, Display: sg.Display, Description: sg.Description, Kind: string(sg.Kind), EntryID: sg.EntryID})
	}
	writeJSON(w, http.StatusOK, map[string]any{"line": line, "cursor": cursor, "suggestions": out})
}

func (s *Server) handleAPITools(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tools, err := s.store.Tools(ctx)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not load tools")
		return
	}
	if tools == nil {
		tools = []spellbook.ToolInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tools": tools})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
