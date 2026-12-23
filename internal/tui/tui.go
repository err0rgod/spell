// Package tui implements Spell's interactive command line with inline
// ghost-text autocomplete backed by the spellbook completion engine.
package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"spell/internal/complete"
	"spell/internal/display"
	"spell/internal/search"
	"spell/internal/spellbook"
)

var (
	promptStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	cursorStyle = lipgloss.NewStyle().Reverse(true)
	ghostStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	hintStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	titleStyle  = lipgloss.NewStyle().Bold(true)

	dropdownSelectedStyle = lipgloss.NewStyle().Bold(true).Reverse(true)
)

const (
	// maxDropdownRows caps the number of suggestion rows shown at once.
	maxDropdownRows = 8
	// dropdownDisplayWidth caps the suggestion label column so long display
	// names do not push descriptions off screen.
	dropdownDisplayWidth = 24
)

// Options configures an interactive session.
type Options struct {
	Store   spellbook.Catalog
	Initial string
}

// Run starts the interactive ghost-text session and blocks until the user
// exits with Ctrl+C, Ctrl+D, or the quit key.
func Run(ctx context.Context, opts Options) error {
	if opts.Store == nil {
		return errors.New("tui: store is required")
	}
	m := newModel(opts.Store, opts.Initial)
	p := tea.NewProgram(m, tea.WithContext(ctx))
	_, err := p.Run()
	return err
}

type model struct {
	store    spellbook.Catalog
	engine   *complete.Engine
	input    string
	cursor   int
	suggest  []complete.Suggestion
	sel      int
	history  []string
	histIdx  int
	results  []string
	width    int
	hintErr  string
	tools    []spellbook.ToolInfo
	toolName map[string]string
}

func newModel(store spellbook.Catalog, initial string) *model {
	m := &model{
		store:  store,
		engine: complete.New(store),
		input:  initial,
	}
	m.cursor = len(m.input)
	m.refresh()
	return m
}

// Init implements tea.Model.
func (m *model) Init() tea.Cmd {
	return nil
}

// safeCursor clamps the cursor to the input bounds and moves it back to a
// UTF-8 rune boundary when it points inside a multibyte rune.
func (m *model) safeCursor() int {
	c := m.cursor
	if c < 0 {
		c = 0
	}
	if c > len(m.input) {
		c = len(m.input)
	}
	for c > 0 && c < len(m.input) && !utf8.RuneStart(m.input[c]) {
		c--
	}
	return c
}

// clampSelection keeps the selected suggestion index within the current list.
func (m *model) clampSelection() {
	if m.sel < 0 || m.sel >= len(m.suggest) {
		m.sel = 0
	}
}

// refresh recomputes completion candidates for the current input and cursor.
func (m *model) refresh() {
	m.cursor = m.safeCursor()
	if m.store == nil || m.engine == nil {
		m.hintErr = "store is unavailable"
		m.suggest = nil
		m.sel = 0
		return
	}
	s, err := m.engine.Suggest(context.Background(), m.input, m.cursor)
	if err != nil {
		m.hintErr = err.Error()
		m.suggest = nil
		m.sel = 0
		return
	}
	m.hintErr = ""
	m.suggest = s
	m.clampSelection()
}

func prevRune(s string, i int) int {
	if i <= 0 {
		return 0
	}
	if i > len(s) {
		i = len(s)
	}
	_, size := utf8.DecodeLastRuneInString(s[:i])
	return i - size
}

func nextRune(s string, i int) int {
	if i < 0 {
		return 0
	}
	if i >= len(s) {
		return len(s)
	}
	_, size := utf8.DecodeRuneInString(s[i:])
	return i + size
}

func (m *model) insert(text string) {
	if text == "" {
		return
	}
	m.cursor = m.safeCursor()
	m.input = m.input[:m.cursor] + text + m.input[m.cursor:]
	m.cursor += len(text)
	m.sel = 0
	m.refresh()
}

// accept applies the selected suggestion and reports whether it was applied.
// ReplaceStart and ReplaceEnd delimit the token to replace. A trailing space
// is appended only when the replacement reaches the end of the line.
func (m *model) accept() bool {
	if len(m.suggest) == 0 || m.sel < 0 || m.sel >= len(m.suggest) {
		return false
	}
	s := m.suggest[m.sel]
	if s.Text == "" {
		return false
	}
	start, end := s.ReplaceStart, s.ReplaceEnd
	if start < 0 || end < start || end > len(m.input) {
		return false
	}
	if start < len(m.input) && !utf8.RuneStart(m.input[start]) {
		return false
	}
	if end < len(m.input) && !utf8.RuneStart(m.input[end]) {
		return false
	}
	next := m.input[:start] + s.Text + m.input[end:]
	cur := start + len(s.Text)
	if cur == len(next) && (cur == 0 || next[cur-1] != ' ') {
		next += " "
		cur++
	}
	m.input = next
	m.cursor = cur
	m.sel = 0
	m.refresh()
	return true
}

func (m *model) deleteWord() {
	m.cursor = m.safeCursor()
	i := m.cursor
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(m.input[:i])
		if r != ' ' && r != '\t' {
			break
		}
		i -= size
	}
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(m.input[:i])
		if r == ' ' || r == '\t' {
			break
		}
		i -= size
	}
	m.input = m.input[:i] + m.input[m.cursor:]
	m.cursor = i
	m.sel = 0
	m.refresh()
}

func (m *model) submit() {
	// Submitting dismisses completion state; results replace hints.
	m.suggest = nil
	m.sel = 0
	m.hintErr = ""
	line := strings.TrimSpace(m.input)
	if line == "" {
		m.results = nil
		m.histIdx = len(m.history)
		return
	}
	if len(m.history) == 0 || m.history[len(m.history)-1] != line {
		m.history = append(m.history, line)
	}
	m.histIdx = len(m.history)
	m.results = m.lookup(line)
}

func (m *model) loadTools() {
	if m.toolName != nil {
		return
	}
	tools, err := m.store.Tools(context.Background())
	if err != nil {
		return
	}
	if tools == nil {
		tools = []spellbook.ToolInfo{}
	}
	m.tools = tools
	m.toolName = display.ToolNameMap(tools)
}

func (m *model) lookup(line string) []string {
	ctx := context.Background()
	if m.store == nil {
		return []string{"Lookup error: store is unavailable"}
	}
	m.loadTools()
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return nil
	}
	if tool, err := m.store.Tool(ctx, fields[0]); err == nil {
		rest := fields[1:]
		var path []string
		for _, tok := range rest {
			if strings.HasPrefix(tok, "-") {
				break
			}
			path = append(path, tok)
		}
		if e, err := m.store.EntryByPath(ctx, tool.ID, path); err == nil {
			return display.AnatomyLines(e, tool)
		}
		query := strings.Join(rest, " ")
		if query == "" {
			query = fields[0]
		}
		eng := search.NewFor(m.store)
		hits, err := eng.Search(ctx, query, search.Options{Tool: tool.ID, Limit: 12})
		if err != nil {
			return []string{"Search error: " + err.Error()}
		}
		if len(hits) == 0 {
			return []string{fmt.Sprintf("No command in %s matches %q.", tool.Name, query)}
		}
		out := []string{fmt.Sprintf("No exact command for %q. Matching commands:", line)}
		return append(out, display.HitLines(hits, m.toolName)...)
	}
	eng := search.NewFor(m.store)
	hits, err := eng.Search(ctx, line, search.Options{Limit: 12})
	if err != nil {
		return []string{"Search error: " + err.Error()}
	}
	if len(hits) == 0 {
		return []string{fmt.Sprintf("No commands match %q.", line)}
	}
	return display.HitLines(hits, m.toolName)
}

// Update implements tea.Model.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		return m, nil
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "ctrl+d":
			return m, tea.Quit
		case "esc":
			m.suggest = nil
			m.hintErr = ""
			return m, nil
		case "tab":
			m.accept()
			return m, nil
		case "right":
			m.cursor = m.safeCursor()
			if !m.accept() && m.cursor < len(m.input) {
				m.cursor = nextRune(m.input, m.cursor)
				m.refresh()
			}
			return m, nil
		case "left":
			m.cursor = m.safeCursor()
			if m.cursor > 0 {
				m.cursor = prevRune(m.input, m.cursor)
				m.refresh()
			}
			return m, nil
		case "up", "ctrl+p":
			if len(m.suggest) > 1 {
				m.sel = (m.sel - 1 + len(m.suggest)) % len(m.suggest)
				return m, nil
			}
			if m.histIdx > 0 {
				m.histIdx--
				m.input = m.history[m.histIdx]
				m.cursor = len(m.input)
				m.sel = 0
				m.refresh()
			}
			return m, nil
		case "down", "ctrl+n":
			if len(m.suggest) > 1 {
				m.sel = (m.sel + 1) % len(m.suggest)
				return m, nil
			}
			if m.histIdx < len(m.history)-1 {
				m.histIdx++
				m.input = m.history[m.histIdx]
			} else if m.histIdx < len(m.history) {
				// Leaving the last history entry clears the line; pressing
				// down with no history or already on the draft does nothing
				// so typed input is preserved.
				m.histIdx = len(m.history)
				m.input = ""
			} else {
				return m, nil
			}
			m.cursor = len(m.input)
			m.sel = 0
			m.refresh()
			return m, nil
		case "home", "ctrl+a":
			m.cursor = 0
			m.sel = 0
			m.refresh()
			return m, nil
		case "end", "ctrl+e":
			m.cursor = len(m.input)
			m.sel = 0
			m.refresh()
			return m, nil
		case "backspace":
			m.cursor = m.safeCursor()
			if m.cursor > 0 {
				p := prevRune(m.input, m.cursor)
				m.input = m.input[:p] + m.input[m.cursor:]
				m.cursor = p
				m.sel = 0
				m.refresh()
			}
			return m, nil
		case "delete":
			m.cursor = m.safeCursor()
			if m.cursor < len(m.input) {
				n := nextRune(m.input, m.cursor)
				m.input = m.input[:m.cursor] + m.input[n:]
				m.sel = 0
				m.refresh()
			}
			return m, nil
		case "ctrl+w":
			m.deleteWord()
			return m, nil
		case "ctrl+u":
			m.input = ""
			m.cursor = 0
			m.sel = 0
			m.refresh()
			return m, nil
		case "enter":
			m.submit()
			return m, nil
		}
		if msg.Type == tea.KeyRunes || msg.String() == " " {
			text := string(msg.Runes)
			if msg.String() == " " && text == "" {
				text = " "
			}
			m.insert(text)
		}
	}
	return m, nil
}

func (m *model) renderInput() string {
	m.cursor = m.safeCursor()
	before := m.input[:m.cursor]
	after := m.input[m.cursor:]
	cursorChar := " "
	rest := ""
	if after != "" {
		r, size := utf8.DecodeRuneInString(after)
		cursorChar = string(r)
		rest = after[size:]
	}
	ghost := ""
	if len(m.suggest) > 0 && m.sel >= 0 && m.sel < len(m.suggest) {
		ghost = m.suggest[m.sel].Append
	}
	return promptStyle.Render("spell> ") + before + cursorStyle.Render(cursorChar) + ghostStyle.Render(ghost) + rest
}

func (m *model) hint() string {
	if m.hintErr != "" {
		msg := truncate(oneLine(m.hintErr), 120)
		return hintStyle.Render("completion error: " + msg)
	}
	if len(m.suggest) > 0 && m.sel >= 0 && m.sel < len(m.suggest) {
		s := m.suggest[m.sel]
		text := fmt.Sprintf("%d/%d  %s", m.sel+1, len(m.suggest), s.Display)
		if s.Description != "" {
			text += "  " + s.Description
		}
		if len(m.suggest) > 1 {
			text += "  (Up/Down to cycle)"
		}
		return hintStyle.Render("  " + truncate(text, 140))
	}
	return hintStyle.Render("  Tab/Right accept | Up/Down cycle | Esc dismiss | Enter lookup | Ctrl+C exit")
}

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.TrimSpace(s)
}

func truncate(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	if max <= 3 {
		return string(r[:max])
	}
	return string(r[:max-3]) + "..."
}

// dropdownWindow returns the half-open range of suggestions visible in the
// dropdown for the current selection. The selected row stays inside the window
// and the window is centered on it when possible.
func (m *model) dropdownWindow() (start, end int) {
	n := len(m.suggest)
	if n == 0 {
		return 0, 0
	}
	if n <= maxDropdownRows {
		return 0, n
	}
	start = m.sel - maxDropdownRows/2
	if start < 0 {
		start = 0
	}
	if start+maxDropdownRows > n {
		start = n - maxDropdownRows
	}
	return start, start + maxDropdownRows
}

// fitDropdownLine truncates a plain dropdown line to the window width and
// optionally applies the dim hint style.
func (m *model) fitDropdownLine(s string, dim bool) string {
	if m.width > 0 {
		s = truncate(s, m.width)
	}
	if dim {
		return hintStyle.Render(s)
	}
	return s
}

// dropdownLines renders the visible suggestion list as plain rows, with the
// selected row highlighted. It returns nil when there is no valid selection.
// Each row is truncated to the window width before styling so the rendered
// width never exceeds m.width.
func (m *model) dropdownLines() []string {
	if len(m.suggest) == 0 || m.sel < 0 || m.sel >= len(m.suggest) {
		return nil
	}
	start, end := m.dropdownWindow()
	visible := m.suggest[start:end]
	displays := make([]string, len(visible))
	labelWidth := 0
	for i := range visible {
		d := oneLine(visible[i].Display)
		if d == "" {
			d = oneLine(visible[i].Text)
		}
		if d == "" {
			d = "(unnamed)"
		}
		d = truncate(d, dropdownDisplayWidth)
		displays[i] = d
		if w := utf8.RuneCountInString(d); w > labelWidth {
			labelWidth = w
		}
	}
	lines := make([]string, 0, end-start+2)
	if start > 0 {
		lines = append(lines, m.fitDropdownLine(fmt.Sprintf("  ... %d more above", start), true))
	}
	for i := range visible {
		idx := start + i
		prefix := "    "
		if idx == m.sel {
			prefix = "  > "
		}
		row := prefix + displays[i]
		if desc := oneLine(visible[i].Description); desc != "" {
			pad := labelWidth - utf8.RuneCountInString(displays[i])
			if pad < 0 {
				pad = 0
			}
			row += strings.Repeat(" ", pad) + "  " + truncate(desc, 100)
		}
		row = strings.TrimRight(row, " ")
		if m.width > 0 {
			row = truncate(row, m.width)
		}
		if idx == m.sel {
			lines = append(lines, dropdownSelectedStyle.Render(row))
		} else {
			lines = append(lines, row)
		}
	}
	if end < len(m.suggest) {
		lines = append(lines, m.fitDropdownLine(fmt.Sprintf("  ... %d more below", len(m.suggest)-end), true))
	}
	return lines
}

// View implements tea.Model. When the window width is positive every line is
// truncated to fit; zero or negative widths disable truncation.
func (m *model) View() string {
	lines := []string{
		titleStyle.Render("Spell interactive mode"),
		m.renderInput(),
	}
	lines = append(lines, m.dropdownLines()...)
	lines = append(lines, m.hint())
	if len(m.results) > 0 {
		lines = append(lines, "")
		res := m.results
		if len(res) > 36 {
			res = res[:36]
		}
		for _, l := range res {
			if m.width > 0 {
				l = truncate(l, m.width)
			}
			lines = append(lines, l)
		}
	}
	if m.width > 0 {
		fit := lipgloss.NewStyle().MaxWidth(m.width)
		for i := range lines {
			lines[i] = fit.Render(lines[i])
		}
	}
	return strings.Join(lines, "\n") + "\n"
}
