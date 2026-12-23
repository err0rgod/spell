package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"spell/internal/complete"
)

// syntheticSuggestions builds n fake suggestions with predictable display
// names and descriptions for exercising dropdown windowing.
func syntheticSuggestions(n int) []complete.Suggestion {
	out := make([]complete.Suggestion, n)
	for i := range out {
		out[i] = complete.Suggestion{
			Text:        fmt.Sprintf("cmd-%02d", i),
			Display:     fmt.Sprintf("cmd-%02d", i),
			Description: fmt.Sprintf("description for command %02d", i),
			Append:      fmt.Sprintf("-%02d", i),
		}
	}
	return out
}

func dropdownSuggestionRowCount(rows []string) int {
	count := 0
	for _, row := range rows {
		if strings.Contains(row, "cmd-") {
			count++
		}
	}
	return count
}

func TestDropdownListsAllSuggestionsAndTracksSelection(t *testing.T) {
	m := newTestModel(t, "git c")
	if len(m.suggest) != 2 {
		t.Fatalf("expected 2 suggestions for git c, got %+v", m.suggest)
	}
	if m.suggest[0].Text != "clean" || m.suggest[1].Text != "commit" {
		t.Fatalf("unexpected suggestion order: %+v", m.suggest)
	}

	rows := m.dropdownLines()
	if len(rows) != 2 {
		t.Fatalf("expected 2 dropdown rows, got %d: %q", len(rows), rows)
	}
	if !strings.Contains(rows[0], "> git clean") {
		t.Fatalf("first row should mark git clean selected: %q", rows[0])
	}
	if strings.Contains(rows[1], ">") {
		t.Fatalf("second row should not be selected: %q", rows[1])
	}
	if !strings.Contains(rows[1], "git commit") {
		t.Fatalf("second row missing git commit: %q", rows[1])
	}
	if !strings.Contains(rows[0], m.suggest[0].Description) {
		t.Fatalf("first row missing description: %q", rows[0])
	}

	view := m.View()
	for _, row := range rows {
		if !strings.Contains(view, row) {
			t.Fatalf("view missing dropdown row %q: %q", row, view)
		}
	}
	if !strings.Contains(m.renderInput(), "lean") {
		t.Fatalf("expected clean ghost suffix: %q", m.renderInput())
	}

	sendKey(m, keyMsg(tea.KeyDown))
	if m.sel != 1 {
		t.Fatalf("after down sel = %d, want 1", m.sel)
	}
	rows = m.dropdownLines()
	if len(rows) != 2 {
		t.Fatalf("expected 2 dropdown rows after down, got %d: %q", len(rows), rows)
	}
	if strings.Contains(rows[0], ">") {
		t.Fatalf("first row should not be selected after down: %q", rows[0])
	}
	if !strings.Contains(rows[1], "> git commit") {
		t.Fatalf("second row should mark git commit selected: %q", rows[1])
	}
	if !strings.Contains(rows[1], m.suggest[1].Description) {
		t.Fatalf("selected row missing description: %q", rows[1])
	}
	if !strings.Contains(m.renderInput(), "ommit") {
		t.Fatalf("expected commit ghost suffix after down: %q", m.renderInput())
	}
	view = m.View()
	if !strings.Contains(view, "> git commit") {
		t.Fatalf("view missing selected commit row: %q", view)
	}
}

func TestDropdownWindowScrollsWithSelection(t *testing.T) {
	m := newTestModel(t, "git c")
	m.suggest = syntheticSuggestions(20)

	m.sel = 0
	rows := m.dropdownLines()
	if got := dropdownSuggestionRowCount(rows); got != maxDropdownRows {
		t.Fatalf("sel 0: visible rows = %d, want %d: %q", got, maxDropdownRows, rows)
	}
	if len(rows) != maxDropdownRows+1 {
		t.Fatalf("sel 0: expected %d rows with one indicator, got %d: %q", maxDropdownRows+1, len(rows), rows)
	}
	if !strings.Contains(rows[0], "> cmd-00") {
		t.Fatalf("sel 0: first row should be selected: %q", rows[0])
	}
	if strings.Contains(strings.Join(rows, "\n"), "more above") {
		t.Fatalf("sel 0: unexpected above indicator: %q", rows)
	}
	if !strings.Contains(rows[len(rows)-1], "12 more below") {
		t.Fatalf("sel 0: missing below indicator: %q", rows[len(rows)-1])
	}

	m.sel = 10
	rows = m.dropdownLines()
	if got := dropdownSuggestionRowCount(rows); got != maxDropdownRows {
		t.Fatalf("sel 10: visible rows = %d, want %d: %q", got, maxDropdownRows, rows)
	}
	if len(rows) != maxDropdownRows+2 {
		t.Fatalf("sel 10: expected %d rows with two indicators, got %d: %q", maxDropdownRows+2, len(rows), rows)
	}
	if !strings.Contains(rows[0], "6 more above") {
		t.Fatalf("sel 10: missing above indicator: %q", rows[0])
	}
	if !strings.Contains(rows[len(rows)-1], "6 more below") {
		t.Fatalf("sel 10: missing below indicator: %q", rows[len(rows)-1])
	}
	joined := strings.Join(rows, "\n")
	if !strings.Contains(joined, "> cmd-10") {
		t.Fatalf("sel 10: selected row not visible: %q", rows)
	}
	if strings.Contains(joined, "cmd-00") || strings.Contains(joined, "cmd-19") {
		t.Fatalf("sel 10: window should not include list edges: %q", rows)
	}

	m.sel = 19
	rows = m.dropdownLines()
	if got := dropdownSuggestionRowCount(rows); got != maxDropdownRows {
		t.Fatalf("sel 19: visible rows = %d, want %d: %q", got, maxDropdownRows, rows)
	}
	if len(rows) != maxDropdownRows+1 {
		t.Fatalf("sel 19: expected %d rows with one indicator, got %d: %q", maxDropdownRows+1, len(rows), rows)
	}
	if !strings.Contains(rows[0], "12 more above") {
		t.Fatalf("sel 19: missing above indicator: %q", rows[0])
	}
	if strings.Contains(strings.Join(rows, "\n"), "more below") {
		t.Fatalf("sel 19: unexpected below indicator: %q", rows)
	}
	if !strings.Contains(rows[len(rows)-1], "> cmd-19") {
		t.Fatalf("sel 19: last row should be selected and visible: %q", rows[len(rows)-1])
	}

	// Wrapping from the first suggestion to the last with Up keeps the last
	// row visible in the dropdown window.
	m.sel = 0
	sendKey(m, keyMsg(tea.KeyUp))
	if m.sel != 19 {
		t.Fatalf("up wrap sel = %d, want 19", m.sel)
	}
	rows = m.dropdownLines()
	if !strings.Contains(rows[len(rows)-1], "> cmd-19") {
		t.Fatalf("after up wrap last row not selected: %q", rows)
	}
	view := m.View()
	if !strings.Contains(view, "> cmd-19") {
		t.Fatalf("view after up wrap missing selected last row: %q", view)
	}
	if !strings.Contains(view, "12 more above") {
		t.Fatalf("view after up wrap missing above indicator: %q", view)
	}
}

func TestDropdownHiddenWithoutSuggestions(t *testing.T) {
	m := newTestModel(t, "qqqq wwww")
	if len(m.suggest) != 0 {
		t.Fatalf("expected no suggestions, got %+v", m.suggest)
	}
	if rows := m.dropdownLines(); len(rows) != 0 {
		t.Fatalf("expected no dropdown rows, got %q", rows)
	}
	view := m.View()
	if strings.Contains(view, "  > ") || strings.Contains(view, "more above") || strings.Contains(view, "more below") {
		t.Fatalf("unexpected dropdown content in view: %q", view)
	}
	if !strings.Contains(view, "Tab/Right accept") {
		t.Fatalf("fallback hint missing from view: %q", view)
	}

	m2 := newTestModel(t, "git commit")
	sendKey(m2, keyMsg(tea.KeyEnter))
	if len(m2.suggest) != 0 {
		t.Fatalf("expected suggestions cleared after submit, got %+v", m2.suggest)
	}
	if rows := m2.dropdownLines(); len(rows) != 0 {
		t.Fatalf("expected no dropdown rows after submit, got %q", rows)
	}
	view = m2.View()
	if !strings.Contains(view, "Synopsis: git commit") {
		t.Fatalf("results missing after submit: %q", view)
	}
	if !strings.Contains(view, "Tab/Right accept") {
		t.Fatalf("fallback hint missing after submit: %q", view)
	}

	m3 := newTestModel(t, "cl")
	if len(m3.dropdownLines()) == 0 {
		t.Fatal("expected dropdown rows before esc")
	}
	sendKey(m3, keyMsg(tea.KeyEscape))
	if len(m3.suggest) != 0 {
		t.Fatalf("expected suggestions cleared after esc, got %+v", m3.suggest)
	}
	if rows := m3.dropdownLines(); len(rows) != 0 {
		t.Fatalf("expected no dropdown rows after esc, got %q", rows)
	}
	view = m3.View()
	if strings.Contains(view, "> cloudflare") || strings.Contains(view, "  > ") {
		t.Fatalf("dropdown still rendered after esc: %q", view)
	}
	if !strings.Contains(view, "Tab/Right accept") {
		t.Fatalf("fallback hint missing after esc: %q", view)
	}
}

func TestDropdownFitsNarrowWidths(t *testing.T) {
	checkWidth := func(t *testing.T, m *model, w int) {
		t.Helper()
		sendKey(m, tea.WindowSizeMsg{Width: w, Height: 24})
		view := m.View()
		for i, line := range strings.Split(strings.TrimSuffix(view, "\n"), "\n") {
			if got := lipgloss.Width(line); got > w {
				t.Fatalf("width %d: line %d width = %d (%q)", w, i, got, line)
			}
		}
	}

	for _, w := range []int{1, 2, 3, 5, 10, 20, 40} {
		m := newTestModel(t, "git com")
		if len(m.dropdownLines()) == 0 {
			t.Fatalf("width %d: expected dropdown rows for git com", w)
		}
		checkWidth(t, m, w)
	}

	// Windowing indicators and the selected last row also fit narrow widths.
	for _, w := range []int{1, 5, 10, 20} {
		m := newTestModel(t, "git c")
		m.suggest = syntheticSuggestions(20)
		m.sel = 19
		checkWidth(t, m, w)
	}

	// Zero and negative widths skip truncation without panicking.
	for _, w := range []int{0, -1} {
		m := newTestModel(t, "git com")
		sendKey(m, tea.WindowSizeMsg{Width: w, Height: 24})
		view := m.View()
		if !strings.Contains(view, "git commit") {
			t.Fatalf("width %d: dropdown missing content: %q", w, view)
		}
		if rows := m.dropdownLines(); len(rows) == 0 {
			t.Fatalf("width %d: expected untruncated dropdown rows", w)
		}
	}
}

func TestDropdownHandlesInvalidAndUnusualSuggestions(t *testing.T) {
	m := newTestModel(t, "git c")
	m.sel = 42
	if rows := m.dropdownLines(); len(rows) != 0 {
		t.Fatalf("expected no dropdown rows for out-of-range selection, got %q", rows)
	}
	_ = m.View()
	m.sel = -1
	if rows := m.dropdownLines(); len(rows) != 0 {
		t.Fatalf("expected no dropdown rows for negative selection, got %q", rows)
	}
	_ = m.View()

	m2 := newTestModel(t, "git c")
	m2.suggest = []complete.Suggestion{
		{Text: "fallback-name", Display: "", Description: "uses text when display is empty"},
		{Text: "", Display: "", Description: ""},
		{Text: "long", Display: "日本語コマンドのとても長い表示名", Description: strings.Repeat("説明 ", 40) + "\n\tsecond line"},
	}
	m2.sel = 0
	rows := m2.dropdownLines()
	if len(rows) != 3 {
		t.Fatalf("expected 3 dropdown rows, got %d: %q", len(rows), rows)
	}
	if !strings.Contains(rows[0], "fallback-name") && !strings.Contains(rows[0], "fallback-na...") {
		t.Fatalf("row should fall back to suggestion text, got %q", rows[0])
	}
	if !strings.Contains(rows[1], "(unnamed)") {
		t.Fatalf("row with empty display and text should use placeholder, got %q", rows[1])
	}
	for _, row := range rows {
		if strings.ContainsAny(row, "\n\t\r") {
			t.Fatalf("dropdown row contains control whitespace: %q", row)
		}
	}

	m2.sel = 2
	for _, w := range []int{0, 1, 10, 20} {
		sendKey(m2, tea.WindowSizeMsg{Width: w, Height: 24})
		view := m2.View()
		if w <= 0 {
			continue
		}
		for i, line := range strings.Split(strings.TrimSuffix(view, "\n"), "\n") {
			if got := lipgloss.Width(line); got > w {
				t.Fatalf("multibyte width %d: line %d width = %d (%q)", w, i, got, line)
			}
		}
	}
}
