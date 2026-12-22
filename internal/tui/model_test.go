package tui

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"spell/internal/complete"
	"spell/internal/spellbook"
	"spell/internal/testbook"
)

func newTestModel(t *testing.T, initial string) *model {
	t.Helper()
	store := testbook.BuildStore(t)
	return newModel(store, initial)
}

func runesKey(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func keyMsg(t tea.KeyType) tea.KeyMsg {
	return tea.KeyMsg{Type: t}
}

// sendKey sends one message and returns the command produced by Update.
func sendKey(m *model, msg tea.Msg) tea.Cmd {
	_, cmd := m.Update(msg)
	return cmd
}

// typeText sends one KeyRunes message per rune, mirroring terminal input.
func typeText(m *model, s string) {
	for _, r := range s {
		sendKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func mustQuit(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected tea.Quit command, got nil")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("expected tea.QuitMsg, got %T", cmd())
	}
}

func containsSuggestion(s []complete.Suggestion, text string) bool {
	for i := range s {
		if s[i].Text == text {
			return true
		}
	}
	return false
}

func TestNewModelInitialState(t *testing.T) {
	m := newTestModel(t, "git co")
	if m.input != "git co" {
		t.Fatalf("input = %q", m.input)
	}
	if m.cursor != len("git co") {
		t.Fatalf("cursor = %d, want end of initial input %d", m.cursor, len("git co"))
	}
	if m.hintErr != "" {
		t.Fatalf("unexpected hintErr: %q", m.hintErr)
	}
	if m.sel != 0 {
		t.Fatalf("sel = %d, want 0", m.sel)
	}
	if !containsSuggestion(m.suggest, "commit") {
		t.Fatalf("expected commit suggestion for %q, got %+v", m.input, m.suggest)
	}

	empty := newTestModel(t, "")
	if empty.cursor != 0 {
		t.Fatalf("empty cursor = %d, want 0", empty.cursor)
	}
	if len(empty.suggest) == 0 {
		t.Fatal("expected tool suggestions for empty input")
	}
	if empty.hintErr != "" {
		t.Fatalf("unexpected hintErr for empty input: %q", empty.hintErr)
	}
}

func TestRunRequiresStore(t *testing.T) {
	err := Run(context.Background(), Options{})
	if err == nil {
		t.Fatal("expected error for nil store")
	}
	if !strings.Contains(err.Error(), "store is required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestTypingInsertsAtCursor(t *testing.T) {
	m := newTestModel(t, "git ")
	typeText(m, "co")
	if m.input != "git co" || m.cursor != len("git co") {
		t.Fatalf("after typing: input=%q cursor=%d", m.input, m.cursor)
	}
	if !containsSuggestion(m.suggest, "commit") {
		t.Fatalf("expected commit suggestion, got %+v", m.suggest)
	}

	sendKey(m, keyMsg(tea.KeyHome))
	if m.cursor != 0 {
		t.Fatalf("home cursor = %d", m.cursor)
	}
	typeText(m, "x")
	if m.input != "xgit co" || m.cursor != 1 {
		t.Fatalf("insert at start: input=%q cursor=%d", m.input, m.cursor)
	}

	sendKey(m, keyMsg(tea.KeyEnd))
	typeText(m, "m")
	if m.input != "xgit com" || m.cursor != len("xgit com") {
		t.Fatalf("insert at end: input=%q cursor=%d", m.input, m.cursor)
	}

	// Insert in the middle of the line. Esc dismisses the tool suggestions at
	// the start of the line so Right moves the cursor instead of accepting.
	sendKey(m, keyMsg(tea.KeyHome))
	sendKey(m, keyMsg(tea.KeyEscape))
	sendKey(m, keyMsg(tea.KeyRight))
	typeText(m, "Y")
	if m.input != "xYgit com" || m.cursor != 2 {
		t.Fatalf("insert in middle: input=%q cursor=%d", m.input, m.cursor)
	}
}

func TestTypingSpaceAndMultibyte(t *testing.T) {
	m := newTestModel(t, "")
	sendKey(m, tea.KeyMsg{Type: tea.KeySpace})
	if m.input != " " || m.cursor != 1 {
		t.Fatalf("space key: input=%q cursor=%d", m.input, m.cursor)
	}

	// A KeySpace message with explicit runes must not duplicate the space.
	sendKey(m, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	if m.input != "  " || m.cursor != 2 {
		t.Fatalf("space with runes: input=%q cursor=%d", m.input, m.cursor)
	}

	m2 := newTestModel(t, "caf")
	typeText(m2, "é")
	if m2.input != "café" || m2.cursor != len("café") {
		t.Fatalf("multibyte insert: input=%q cursor=%d", m2.input, m2.cursor)
	}
}

func TestPastedRunesAreInsertedLiterally(t *testing.T) {
	m := newTestModel(t, "git ")
	sendKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("commit --amend"), Paste: true})
	if m.input != "git commit --amend" {
		t.Fatalf("pasted input = %q", m.input)
	}
	if m.cursor != len(m.input) {
		t.Fatalf("cursor = %d, want %d", m.cursor, len(m.input))
	}
}

func TestCursorMovementMultibyte(t *testing.T) {
	// xéy has no tool or command suggestions at any cursor position, so Right
	// always moves one rune. Esc is re-sent after each move because moving the
	// cursor back to the start refreshes suggestions for the left prefix.
	m := newTestModel(t, "xéy")
	if m.cursor != 4 {
		t.Fatalf("initial cursor = %d, want 4", m.cursor)
	}
	sendKey(m, keyMsg(tea.KeyLeft))
	if m.cursor != 3 {
		t.Fatalf("left 1 cursor = %d, want 3", m.cursor)
	}
	sendKey(m, keyMsg(tea.KeyLeft))
	if m.cursor != 1 {
		t.Fatalf("left 2 cursor = %d, want 1", m.cursor)
	}
	sendKey(m, keyMsg(tea.KeyLeft))
	if m.cursor != 0 {
		t.Fatalf("left 3 cursor = %d, want 0", m.cursor)
	}
	sendKey(m, keyMsg(tea.KeyLeft))
	if m.cursor != 0 {
		t.Fatalf("left at start cursor = %d, want 0", m.cursor)
	}

	for _, want := range []int{1, 3, 4, 4} {
		sendKey(m, keyMsg(tea.KeyEscape))
		sendKey(m, keyMsg(tea.KeyRight))
		if m.cursor != want {
			t.Fatalf("right cursor = %d, want %d", m.cursor, want)
		}
	}
	if m.input != "xéy" {
		t.Fatalf("cursor moves changed input: %q", m.input)
	}

	sendKey(m, keyMsg(tea.KeyHome))
	if m.cursor != 0 {
		t.Fatalf("home cursor = %d", m.cursor)
	}
	sendKey(m, keyMsg(tea.KeyEnd))
	if m.cursor != 4 {
		t.Fatalf("end cursor = %d", m.cursor)
	}
	sendKey(m, keyMsg(tea.KeyCtrlA))
	if m.cursor != 0 {
		t.Fatalf("ctrl+a cursor = %d", m.cursor)
	}
	sendKey(m, keyMsg(tea.KeyCtrlE))
	if m.cursor != 4 {
		t.Fatalf("ctrl+e cursor = %d", m.cursor)
	}
}

func TestBackspaceAndDeleteMultibyte(t *testing.T) {
	m := newTestModel(t, "aéb")
	sendKey(m, keyMsg(tea.KeyBackspace))
	if m.input != "aé" || m.cursor != 3 {
		t.Fatalf("backspace 1: input=%q cursor=%d", m.input, m.cursor)
	}
	sendKey(m, keyMsg(tea.KeyBackspace))
	if m.input != "a" || m.cursor != 1 {
		t.Fatalf("backspace 2: input=%q cursor=%d", m.input, m.cursor)
	}
	sendKey(m, keyMsg(tea.KeyBackspace))
	if m.input != "" || m.cursor != 0 {
		t.Fatalf("backspace 3: input=%q cursor=%d", m.input, m.cursor)
	}
	sendKey(m, keyMsg(tea.KeyBackspace))
	if m.input != "" || m.cursor != 0 {
		t.Fatalf("backspace at start: input=%q cursor=%d", m.input, m.cursor)
	}

	m2 := newTestModel(t, "aéb")
	sendKey(m2, keyMsg(tea.KeyHome))
	sendKey(m2, keyMsg(tea.KeyDelete))
	if m2.input != "éb" || m2.cursor != 0 {
		t.Fatalf("delete 1: input=%q cursor=%d", m2.input, m2.cursor)
	}
	sendKey(m2, keyMsg(tea.KeyDelete))
	if m2.input != "b" || m2.cursor != 0 {
		t.Fatalf("delete 2: input=%q cursor=%d", m2.input, m2.cursor)
	}
	sendKey(m2, keyMsg(tea.KeyDelete))
	if m2.input != "" || m2.cursor != 0 {
		t.Fatalf("delete 3: input=%q cursor=%d", m2.input, m2.cursor)
	}
	sendKey(m2, keyMsg(tea.KeyDelete))
	if m2.input != "" || m2.cursor != 0 {
		t.Fatalf("delete at end: input=%q cursor=%d", m2.input, m2.cursor)
	}

	// Backspace in the middle of a line removes the rune before the cursor.
	m3 := newTestModel(t, "aéb")
	sendKey(m3, keyMsg(tea.KeyLeft))
	sendKey(m3, keyMsg(tea.KeyLeft))
	// cursor is now before e-acute, at byte 1
	sendKey(m3, keyMsg(tea.KeyBackspace))
	if m3.input != "éb" || m3.cursor != 0 {
		t.Fatalf("mid backspace: input=%q cursor=%d", m3.input, m3.cursor)
	}
}

func TestDeleteWord(t *testing.T) {
	cases := []struct {
		name       string
		initial    string
		cursor     int
		wantInput  string
		wantCursor int
	}{
		{"empty", "", 0, "", 0},
		{"single word", "commit", 6, "", 0},
		{"last word", "git commit", 10, "git ", 4},
		{"trailing spaces", "git commit   ", 13, "git ", 4},
		{"leading spaces only", "   ", 3, "", 0},
		{"multibyte word", "git café", 9, "git ", 4},
		{"multibyte followed by ascii", "日本語 test", 14, "日本語 ", 10},
		{"multibyte only", "日本語", 9, "", 0},
		{"middle of line", "git commit --amend", 10, "git  --amend", 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t, tc.initial)
			m.cursor = tc.cursor
			sendKey(m, keyMsg(tea.KeyCtrlW))
			if m.input != tc.wantInput || m.cursor != tc.wantCursor {
				t.Fatalf("after ctrl+w: input=%q cursor=%d, want input=%q cursor=%d", m.input, m.cursor, tc.wantInput, tc.wantCursor)
			}
		})
	}

	// Deleting a word twice from a mixed line removes the trailing space run
	// and then the multibyte token.
	m := newTestModel(t, "日本語 test")
	sendKey(m, keyMsg(tea.KeyCtrlW))
	sendKey(m, keyMsg(tea.KeyCtrlW))
	if m.input != "" || m.cursor != 0 {
		t.Fatalf("two ctrl+w: input=%q cursor=%d", m.input, m.cursor)
	}
}

func TestCtrlUClears(t *testing.T) {
	m := newTestModel(t, "git commit")
	sendKey(m, keyMsg(tea.KeyEscape))
	sendKey(m, keyMsg(tea.KeyLeft))
	sendKey(m, keyMsg(tea.KeyLeft))
	sendKey(m, keyMsg(tea.KeyCtrlU))
	if m.input != "" || m.cursor != 0 {
		t.Fatalf("after ctrl+u: input=%q cursor=%d", m.input, m.cursor)
	}
	if m.sel != 0 {
		t.Fatalf("sel = %d after ctrl+u", m.sel)
	}
	view := m.View()
	if strings.Contains(view, "completion error") {
		t.Fatalf("unexpected error in view: %q", view)
	}
}

func TestTabAcceptsSuggestion(t *testing.T) {
	m := newTestModel(t, "git com")
	if !containsSuggestion(m.suggest, "commit") {
		t.Fatalf("expected commit suggestion, got %+v", m.suggest)
	}
	sendKey(m, keyMsg(tea.KeyTab))
	if m.input != "git commit " {
		t.Fatalf("after tab: input=%q, want %q", m.input, "git commit ")
	}
	if m.cursor != len("git commit ") {
		t.Fatalf("cursor = %d, want %d", m.cursor, len("git commit "))
	}

	// Accepting a whole tool at the end appends exactly one trailing space.
	m2 := newTestModel(t, "")
	if len(m2.suggest) == 0 {
		t.Fatal("expected tool suggestions")
	}
	want := m2.suggest[0].Text + " "
	sendKey(m2, keyMsg(tea.KeyTab))
	if m2.input != want {
		t.Fatalf("after accepting tool: input=%q, want %q", m2.input, want)
	}
	if strings.HasSuffix(m2.input, "  ") {
		t.Fatalf("after accepting tool: double trailing space in %q", m2.input)
	}
	if m2.cursor != len(m2.input) {
		t.Fatalf("cursor = %d, want end %d", m2.cursor, len(m2.input))
	}

	// Tab with nothing to accept is a no-op.
	m3 := newTestModel(t, "zzz")
	if len(m3.suggest) != 0 {
		t.Fatalf("expected no suggestions for zzz, got %+v", m3.suggest)
	}
	sendKey(m3, keyMsg(tea.KeyTab))
	if m3.input != "zzz" || m3.cursor != 3 {
		t.Fatalf("tab without suggestions changed state: input=%q cursor=%d", m3.input, m3.cursor)
	}
}

func TestAcceptAtEndDoesNotDoubleSpace(t *testing.T) {
	m := newTestModel(t, "git c")
	// Take the second suggestion, commit.
	if len(m.suggest) < 2 {
		t.Fatalf("expected multiple suggestions for %q, got %+v", m.input, m.suggest)
	}
	m.sel = 1
	if m.suggest[m.sel].Text != "commit" {
		t.Fatalf("second suggestion = %q, want commit", m.suggest[m.sel].Text)
	}
	sendKey(m, keyMsg(tea.KeyTab))
	if m.input != "git commit " {
		t.Fatalf("after accept: input=%q", m.input)
	}
	if m.cursor != len("git commit ") {
		t.Fatalf("cursor = %d, want %d", m.cursor, len("git commit "))
	}
}

func TestAcceptMiddleOfToken(t *testing.T) {
	// Cursor sits in the middle of the token commX; the whole token is
	// replaced and a trailing space is added because the token is at EOL.
	m := newTestModel(t, "git commX")
	sendKey(m, keyMsg(tea.KeyLeft))
	if m.cursor != 8 {
		t.Fatalf("cursor = %d, want 8", m.cursor)
	}
	if !containsSuggestion(m.suggest, "commit") {
		t.Fatalf("expected commit suggestion, got %+v", m.suggest)
	}
	sendKey(m, keyMsg(tea.KeyTab))
	if m.input != "git commit " || m.cursor != len("git commit ") {
		t.Fatalf("mid-token accept: input=%q cursor=%d", m.input, m.cursor)
	}

	// Same mid-token replacement when text follows the token: the token end
	// must be respected and no trailing space is added.
	m2 := newTestModel(t, "git commX foo")
	for i := 0; i < 5; i++ {
		sendKey(m2, keyMsg(tea.KeyLeft))
	}
	if m2.cursor != 8 {
		t.Fatalf("cursor = %d, want 8", m2.cursor)
	}
	sendKey(m2, keyMsg(tea.KeyTab))
	if m2.input != "git commit foo" {
		t.Fatalf("mid-token accept with suffix: input=%q", m2.input)
	}
	if m2.cursor != len("git commit") {
		t.Fatalf("cursor = %d, want %d", m2.cursor, len("git commit"))
	}

	// Flag accepted mid-line keeps the rest of the line and adds no space.
	m3 := newTestModel(t, "git commit --am foo")
	for i := 0; i < 4; i++ {
		sendKey(m3, keyMsg(tea.KeyLeft))
	}
	if m3.cursor != 15 {
		t.Fatalf("cursor = %d, want 15", m3.cursor)
	}
	sendKey(m3, keyMsg(tea.KeyTab))
	if m3.input != "git commit --amend foo" {
		t.Fatalf("flag accept: input=%q", m3.input)
	}
	if m3.cursor != len("git commit --amend") {
		t.Fatalf("cursor = %d, want %d", m3.cursor, len("git commit --amend"))
	}

	// Flag accepted at EOL gets a single trailing space.
	m4 := newTestModel(t, "git commit --am")
	sendKey(m4, keyMsg(tea.KeyTab))
	if m4.input != "git commit --amend " {
		t.Fatalf("flag accept at EOL: input=%q", m4.input)
	}
	if m4.cursor != len(m4.input) {
		t.Fatalf("cursor = %d, want %d", m4.cursor, len(m4.input))
	}
}

func TestAcceptRejectsInvalidSuggestions(t *testing.T) {
	m := newTestModel(t, "git com")
	orig := m.input

	m.sel = 99
	if m.accept() {
		t.Fatal("accept with out-of-range selection should fail")
	}
	if m.input != orig {
		t.Fatalf("input changed after rejected accept: %q", m.input)
	}

	m.sel = 0
	m.suggest = []complete.Suggestion{{Text: "", ReplaceStart: 0, ReplaceEnd: 2}}
	if m.accept() {
		t.Fatal("accept with empty text should fail")
	}

	m.suggest = []complete.Suggestion{{Text: "x", ReplaceStart: 5, ReplaceEnd: 2}}
	if m.accept() {
		t.Fatal("accept with inverted range should fail")
	}

	m.suggest = []complete.Suggestion{{Text: "x", ReplaceStart: -1, ReplaceEnd: 2}}
	if m.accept() {
		t.Fatal("accept with negative start should fail")
	}

	m.suggest = []complete.Suggestion{{Text: "x", ReplaceStart: 0, ReplaceEnd: len(m.input) + 1}}
	if m.accept() {
		t.Fatal("accept with end past input should fail")
	}

	m.suggest = []complete.Suggestion{{Text: "x", ReplaceStart: 2, ReplaceEnd: 2}}
	// Start at a rune boundary is fine, so this one succeeds.
	if !m.accept() {
		t.Fatal("accept with valid collapsed range should succeed")
	}
}

func TestRightAcceptsOrMoves(t *testing.T) {
	// Right accepts when a suggestion is selected.
	m := newTestModel(t, "cl")
	if !containsSuggestion(m.suggest, "cloudflare") {
		t.Fatalf("expected cloudflare suggestion, got %+v", m.suggest)
	}
	sendKey(m, keyMsg(tea.KeyRight))
	if m.input != "cloudflare " || m.cursor != len("cloudflare ") {
		t.Fatalf("right accept: input=%q cursor=%d", m.input, m.cursor)
	}

	// Right moves the cursor when no suggestion exists.
	m2 := newTestModel(t, "xéy")
	sendKey(m2, keyMsg(tea.KeyHome))
	sendKey(m2, keyMsg(tea.KeyEscape))
	sendKey(m2, keyMsg(tea.KeyRight))
	if m2.cursor != 1 {
		t.Fatalf("right move 1 cursor = %d", m2.cursor)
	}
	sendKey(m2, keyMsg(tea.KeyRight))
	if m2.cursor != 3 {
		t.Fatalf("right move 2 cursor = %d", m2.cursor)
	}
	sendKey(m2, keyMsg(tea.KeyRight))
	if m2.cursor != 4 {
		t.Fatalf("right move 3 cursor = %d", m2.cursor)
	}

	// After esc, right moves the cursor instead of accepting. For
	// "git commit message foo" with the cursor inside the argument token
	// "foo" there is nothing to suggest, so Right advances the cursor.
	m3 := newTestModel(t, "git commit message foo")
	for i := 0; i < 9; i++ {
		sendKey(m3, keyMsg(tea.KeyLeft))
	}
	sendKey(m3, keyMsg(tea.KeyEscape))
	if len(m3.suggest) != 0 || m3.cursor != 13 {
		t.Fatalf("setup: suggest=%+v cursor=%d", m3.suggest, m3.cursor)
	}
	sendKey(m3, keyMsg(tea.KeyRight))
	if m3.cursor != 14 || m3.input != "git commit message foo" {
		t.Fatalf("right after esc: input=%q cursor=%d", m3.input, m3.cursor)
	}
	if len(m3.suggest) != 0 {
		t.Fatalf("unexpected suggestions after moving right: %+v", m3.suggest)
	}
}

func TestUpDownCycleSuggestions(t *testing.T) {
	m := newTestModel(t, "git c")
	if len(m.suggest) != 2 {
		t.Fatalf("expected 2 suggestions for git c, got %+v", m.suggest)
	}
	if m.suggest[0].Text != "clean" || m.suggest[1].Text != "commit" {
		t.Fatalf("unexpected suggestion order: %+v", m.suggest)
	}
	if m.sel != 0 {
		t.Fatalf("sel = %d", m.sel)
	}

	sendKey(m, keyMsg(tea.KeyDown))
	if m.sel != 1 {
		t.Fatalf("after down sel = %d, want 1", m.sel)
	}
	if m.input != "git c" {
		t.Fatalf("cycling changed input: %q", m.input)
	}
	sendKey(m, keyMsg(tea.KeyDown))
	if m.sel != 0 {
		t.Fatalf("down wrap sel = %d, want 0", m.sel)
	}
	sendKey(m, keyMsg(tea.KeyUp))
	if m.sel != 1 {
		t.Fatalf("up wrap sel = %d, want 1", m.sel)
	}
	sendKey(m, keyMsg(tea.KeyUp))
	if m.sel != 0 {
		t.Fatalf("up sel = %d, want 0", m.sel)
	}

	// Ctrl+N and Ctrl+P behave like down and up.
	sendKey(m, keyMsg(tea.KeyCtrlN))
	if m.sel != 1 {
		t.Fatalf("ctrl+n sel = %d, want 1", m.sel)
	}
	sendKey(m, keyMsg(tea.KeyCtrlP))
	if m.sel != 0 {
		t.Fatalf("ctrl+p sel = %d, want 0", m.sel)
	}
}

func TestSelectionClampedWhenSuggestionsShrink(t *testing.T) {
	m := newTestModel(t, "git ")
	if len(m.suggest) < 2 {
		t.Fatalf("expected multiple suggestions, got %+v", m.suggest)
	}
	sendKey(m, keyMsg(tea.KeyUp)) // wraps to last suggestion
	if m.sel != len(m.suggest)-1 {
		t.Fatalf("sel = %d, want %d", m.sel, len(m.suggest)-1)
	}
	// Moving the cursor back into the tool token shrinks the suggestion list
	// from many subcommands to the single tool suggestion.
	sendKey(m, keyMsg(tea.KeyLeft))
	if len(m.suggest) != 1 {
		t.Fatalf("expected 1 suggestion for git, got %+v", m.suggest)
	}
	if m.sel != 0 {
		t.Fatalf("sel = %d after shrink, want 0", m.sel)
	}

	m.sel = 99
	m.refresh()
	if m.sel != 0 {
		t.Fatalf("sel = %d after refresh clamp, want 0", m.sel)
	}
	m.sel = -3
	m.refresh()
	if m.sel != 0 {
		t.Fatalf("sel = %d after negative refresh clamp, want 0", m.sel)
	}
}

func TestOutOfRangeSelectionDoesNotPanic(t *testing.T) {
	m := newTestModel(t, "git c")
	m.sel = 42
	view := m.View()
	if view == "" {
		t.Fatal("empty view")
	}
	if h := m.hint(); !strings.Contains(h, "Tab/Right accept") {
		t.Fatalf("hint with invalid selection = %q", h)
	}
	if m.accept() {
		t.Fatal("accept with invalid selection should fail")
	}
	sendKey(m, keyMsg(tea.KeyEnter))
	m.sel = -1
	_ = m.View()
}

func TestEscDismissesSuggestions(t *testing.T) {
	m := newTestModel(t, "cl")
	if len(m.suggest) == 0 {
		t.Fatal("expected suggestions before esc")
	}
	sendKey(m, keyMsg(tea.KeyEscape))
	if len(m.suggest) != 0 || m.sel != 0 {
		t.Fatalf("after esc: suggest=%+v sel=%d", m.suggest, m.sel)
	}
	if m.input != "cl" || m.cursor != 2 {
		t.Fatalf("esc changed input: %q cursor=%d", m.input, m.cursor)
	}
	view := m.View()
	if strings.Contains(view, "oudflare") {
		t.Fatalf("ghost suffix still visible after esc: %q", view)
	}
	// Hint falls back to the help line.
	if !strings.Contains(m.hint(), "Esc dismiss") {
		t.Fatalf("hint after esc = %q", m.hint())
	}
}

func TestViewShowsGhostSuffix(t *testing.T) {
	m := newTestModel(t, "cl")
	if len(m.suggest) == 0 || m.suggest[0].Append != "oudflare" {
		t.Fatalf("unexpected suggestions: %+v", m.suggest)
	}
	ri := m.renderInput()
	if !strings.Contains(ri, "oudflare") {
		t.Fatalf("renderInput missing ghost suffix: %q", ri)
	}
	if strings.Index(ri, "cl") > strings.Index(ri, "oudflare") {
		t.Fatalf("ghost suffix rendered before typed prefix: %q", ri)
	}
	view := m.View()
	if !strings.Contains(view, "oudflare") {
		t.Fatalf("view missing ghost suffix: %q", view)
	}
	h := m.hint()
	if !strings.Contains(h, "1/1") || !strings.Contains(h, "cloudflare") {
		t.Fatalf("hint = %q", h)
	}

	// After cycling, the ghost suffix belongs to the selected suggestion.
	m2 := newTestModel(t, "git c")
	if !strings.Contains(m2.renderInput(), "lean") {
		t.Fatalf("expected clean ghost, input render: %q", m2.renderInput())
	}
	sendKey(m2, keyMsg(tea.KeyDown))
	ri2 := m2.renderInput()
	if !strings.Contains(ri2, "ommit") {
		t.Fatalf("expected commit ghost after down, input render: %q", ri2)
	}
	h2 := m2.hint()
	if !strings.Contains(h2, "2/2") || !strings.Contains(h2, "git commit") {
		t.Fatalf("hint after down = %q", h2)
	}
}

func TestUpDownFallBackToHistory(t *testing.T) {
	m := newTestModel(t, "")
	// No history yet: up and down must not panic or clear typed input.
	typeText(m, "qqqq")
	if len(m.suggest) != 0 {
		t.Fatalf("expected no suggestions for qqqq, got %+v", m.suggest)
	}
	sendKey(m, keyMsg(tea.KeyDown))
	if m.input != "qqqq" || m.cursor != 4 {
		t.Fatalf("down with empty history: input=%q cursor=%d", m.input, m.cursor)
	}
	sendKey(m, keyMsg(tea.KeyUp))
	if m.input != "qqqq" || m.cursor != 4 {
		t.Fatalf("up with empty history: input=%q cursor=%d", m.input, m.cursor)
	}

	sendKey(m, keyMsg(tea.KeyEnter))
	if len(m.history) != 1 || m.history[0] != "qqqq" {
		t.Fatalf("history = %v", m.history)
	}
	// Down at the draft position after submit preserves the line.
	sendKey(m, keyMsg(tea.KeyDown))
	if m.input != "qqqq" {
		t.Fatalf("down at draft changed input: %q", m.input)
	}

	// Submit a second entry.
	sendKey(m, keyMsg(tea.KeyCtrlU))
	typeText(m, "wwww")
	sendKey(m, keyMsg(tea.KeyEnter))
	if len(m.history) != 2 || m.history[1] != "wwww" {
		t.Fatalf("history = %v", m.history)
	}
	if m.histIdx != 2 {
		t.Fatalf("histIdx = %d, want 2", m.histIdx)
	}

	// Up walks back through history.
	sendKey(m, keyMsg(tea.KeyUp))
	if m.input != "wwww" || m.histIdx != 1 {
		t.Fatalf("up 1: input=%q histIdx=%d", m.input, m.histIdx)
	}
	if m.cursor != len("wwww") {
		t.Fatalf("cursor = %d, want end of history line", m.cursor)
	}
	sendKey(m, keyMsg(tea.KeyUp))
	if m.input != "qqqq" || m.histIdx != 0 {
		t.Fatalf("up 2: input=%q histIdx=%d", m.input, m.histIdx)
	}
	// Up at the oldest entry stays put.
	sendKey(m, keyMsg(tea.KeyUp))
	if m.input != "qqqq" || m.histIdx != 0 {
		t.Fatalf("up at oldest: input=%q histIdx=%d", m.input, m.histIdx)
	}
	// Down returns toward the draft.
	sendKey(m, keyMsg(tea.KeyDown))
	if m.input != "wwww" || m.histIdx != 1 {
		t.Fatalf("down 1: input=%q histIdx=%d", m.input, m.histIdx)
	}
	sendKey(m, keyMsg(tea.KeyDown))
	if m.input != "" || m.histIdx != 2 {
		t.Fatalf("down 2: input=%q histIdx=%d", m.input, m.histIdx)
	}

	// With a single suggestion, up uses history rather than cycling.
	m2 := newTestModel(t, "")
	typeText(m2, "qqqq")
	sendKey(m2, keyMsg(tea.KeyEnter))
	sendKey(m2, keyMsg(tea.KeyCtrlU))
	typeText(m2, "wwww")
	sendKey(m2, keyMsg(tea.KeyEnter))
	sendKey(m2, keyMsg(tea.KeyCtrlU))
	typeText(m2, "git")
	if len(m2.suggest) != 1 {
		t.Fatalf("expected single suggestion for git, got %+v", m2.suggest)
	}
	if m2.histIdx != 2 {
		t.Fatalf("histIdx = %d, want 2", m2.histIdx)
	}
	sendKey(m2, keyMsg(tea.KeyUp))
	if m2.input != "wwww" || m2.histIdx != 1 {
		t.Fatalf("up with single suggestion: input=%q histIdx=%d", m2.input, m2.histIdx)
	}
}

func TestSubmitAnatomy(t *testing.T) {
	m := newTestModel(t, "git commit")
	if len(m.suggest) == 0 {
		t.Fatal("expected suggestions before submit")
	}
	cmd := sendKey(m, keyMsg(tea.KeyEnter))
	if cmd != nil {
		t.Fatal("enter should not return a command")
	}
	if len(m.results) == 0 {
		t.Fatal("expected anatomy results")
	}
	joined := strings.Join(m.results, "\n")
	if !strings.Contains(joined, "git commit") {
		t.Fatalf("results missing command name: %q", joined)
	}
	if !strings.Contains(joined, "--amend") {
		t.Fatalf("results missing flag: %q", joined)
	}
	if len(m.history) != 1 || m.history[0] != "git commit" {
		t.Fatalf("history = %v", m.history)
	}
	if m.histIdx != 1 {
		t.Fatalf("histIdx = %d, want 1", m.histIdx)
	}
	if m.input != "git commit" {
		t.Fatalf("submit should keep input, got %q", m.input)
	}
	// Submitting clears completion state so no stale ghost remains.
	if len(m.suggest) != 0 || m.sel != 0 || m.hintErr != "" {
		t.Fatalf("submit left completion state: suggest=%+v sel=%d hintErr=%q", m.suggest, m.sel, m.hintErr)
	}
	ri := m.renderInput()
	if strings.Contains(ri, "--amend") {
		t.Fatalf("stale ghost still rendered: %q", ri)
	}
	if strings.Contains(m.hint(), "1/") {
		t.Fatalf("stale suggestion hint rendered: %q", m.hint())
	}
	view := m.View()
	if !strings.Contains(view, "Spell interactive mode") || !strings.Contains(view, "git commit") {
		t.Fatalf("view missing expected content: %q", view)
	}
}

func TestSubmitSearchByIntent(t *testing.T) {
	m := newTestModel(t, "undo last commit")
	sendKey(m, keyMsg(tea.KeyEnter))
	if len(m.results) == 0 {
		t.Fatal("expected search results")
	}
	joined := strings.Join(m.results, "\n")
	if !strings.Contains(joined, "git commit") {
		t.Fatalf("search results missing git commit: %q", joined)
	}
	if len(m.history) != 1 || m.history[0] != "undo last commit" {
		t.Fatalf("history = %v", m.history)
	}
	if len(m.suggest) != 0 {
		t.Fatalf("expected suggestions cleared after submit, got %+v", m.suggest)
	}
}

func TestSubmitToolSearchFallback(t *testing.T) {
	m := newTestModel(t, "git stat")
	sendKey(m, keyMsg(tea.KeyEnter))
	if len(m.results) == 0 {
		t.Fatal("expected search results")
	}
	joined := strings.Join(m.results, "\n")
	if !strings.Contains(joined, "git status") {
		t.Fatalf("tool search fallback missing git status: %q", joined)
	}
	if !strings.Contains(joined, "No exact command") {
		t.Fatalf("expected no exact command note: %q", joined)
	}
}

func TestSubmitNoMatch(t *testing.T) {
	m := newTestModel(t, "qqqq wwww")
	sendKey(m, keyMsg(tea.KeyEnter))
	if len(m.results) == 0 {
		t.Fatal("expected non-empty results message")
	}
	joined := strings.Join(m.results, "\n")
	if !strings.Contains(joined, "No commands match") {
		t.Fatalf("unexpected results: %q", joined)
	}
}

func TestSubmitBlankAndDeduplicatesHistory(t *testing.T) {
	m := newTestModel(t, "   ")
	sendKey(m, keyMsg(tea.KeyEnter))
	if len(m.results) != 0 {
		t.Fatalf("blank submit produced results: %v", m.results)
	}
	if len(m.history) != 0 {
		t.Fatalf("blank submit added history: %v", m.history)
	}

	m2 := newTestModel(t, "git status")
	sendKey(m2, keyMsg(tea.KeyEnter))
	sendKey(m2, keyMsg(tea.KeyEnter))
	if len(m2.history) != 1 {
		t.Fatalf("duplicate submit added history: %v", m2.history)
	}
	if len(m2.results) == 0 {
		t.Fatal("expected results on repeated submit")
	}
}

func TestCtrlCAndCtrlDQuit(t *testing.T) {
	m := newTestModel(t, "git")
	mustQuit(t, sendKey(m, keyMsg(tea.KeyCtrlC)))
	mustQuit(t, sendKey(m, keyMsg(tea.KeyCtrlD)))
	if m.input != "git" {
		t.Fatalf("quit keys changed input: %q", m.input)
	}
}

func TestWindowSizeAndTruncation(t *testing.T) {
	m := newTestModel(t, "git commit")
	sendKey(m, keyMsg(tea.KeyEnter))
	if len(m.results) == 0 {
		t.Fatal("expected results before truncation test")
	}

	for _, w := range []int{1, 2, 3, 4, 8, 12, 20, 40, 80} {
		cmd := sendKey(m, tea.WindowSizeMsg{Width: w, Height: 24})
		if cmd != nil {
			t.Fatalf("WindowSizeMsg width %d returned a command", w)
		}
		if m.width != w {
			t.Fatalf("width = %d, want %d", m.width, w)
		}
		view := m.View()
		lines := strings.Split(strings.TrimSuffix(view, "\n"), "\n")
		if len(lines) < 3 {
			t.Fatalf("width %d: expected at least 3 lines, got %q", w, view)
		}
		for i, line := range lines {
			if got := lipgloss.Width(line); got > w {
				t.Fatalf("width %d: line %d width = %d (%q)", w, i, got, line)
			}
		}
	}

	// Zero and negative widths disable truncation without panicking.
	for _, w := range []int{0, -1, -25} {
		sendKey(m, tea.WindowSizeMsg{Width: w, Height: 24})
		view := m.View()
		if !strings.Contains(view, "Synopsis: git commit") {
			t.Fatalf("width %d truncated content unexpectedly: %q", w, view)
		}
	}

	// Narrow window with active ghost text and hint also stays within width.
	m2 := newTestModel(t, "git com")
	sendKey(m2, tea.WindowSizeMsg{Width: 10, Height: 20})
	view := m2.View()
	for i, line := range strings.Split(strings.TrimSuffix(view, "\n"), "\n") {
		if got := lipgloss.Width(line); got > 10 {
			t.Fatalf("narrow ghost view line %d width = %d (%q)", i, got, line)
		}
	}
}

func TestUnknownMessageIsIgnored(t *testing.T) {
	m := newTestModel(t, "git ")
	_, cmd := m.Update(struct{ Unrelated int }{Unrelated: 1})
	if cmd != nil {
		t.Fatal("unknown message returned a command")
	}
	if m.input != "git " || m.cursor != 4 {
		t.Fatalf("unknown message changed state: input=%q cursor=%d", m.input, m.cursor)
	}
}

func TestEmptyCatalog(t *testing.T) {
	ctx := context.Background()
	prepared, err := spellbook.PrepareResults(nil)
	if err != nil {
		t.Fatalf("PrepareResults: %v", err)
	}
	path := filepath.Join(t.TempDir(), "empty.db")
	if _, err := spellbook.BuildDB(ctx, path, prepared); err != nil {
		t.Fatalf("BuildDB: %v", err)
	}
	store, err := spellbook.Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	m := newModel(store, "")
	if m.hintErr != "" {
		t.Fatalf("unexpected hint error on empty catalog: %q", m.hintErr)
	}
	if len(m.suggest) != 0 {
		t.Fatalf("expected no suggestions for empty catalog, got %+v", m.suggest)
	}
	typeText(m, "git commit")
	if len(m.suggest) != 0 {
		t.Fatalf("expected no suggestions while typing, got %+v", m.suggest)
	}
	// Editing keys must not panic on an empty catalog.
	sendKey(m, keyMsg(tea.KeyLeft))
	sendKey(m, keyMsg(tea.KeyRight))
	sendKey(m, keyMsg(tea.KeyTab))
	sendKey(m, keyMsg(tea.KeyUp))
	sendKey(m, keyMsg(tea.KeyDown))
	sendKey(m, keyMsg(tea.KeyCtrlW))
	sendKey(m, keyMsg(tea.KeyCtrlU))
	if m.input != "" || m.cursor != 0 {
		t.Fatalf("after ctrl+u: input=%q cursor=%d", m.input, m.cursor)
	}
	typeText(m, "git commit")
	sendKey(m, keyMsg(tea.KeyEnter))
	if len(m.results) == 0 {
		t.Fatal("expected non-empty no-match results on empty catalog")
	}
	if joined := strings.Join(m.results, "\n"); !strings.Contains(joined, "No commands match") {
		t.Fatalf("unexpected results on empty catalog: %q", joined)
	}
	sendKey(m, tea.WindowSizeMsg{Width: 16, Height: 10})
	view := m.View()
	if view == "" {
		t.Fatal("empty view on empty catalog")
	}
	for i, line := range strings.Split(strings.TrimSuffix(view, "\n"), "\n") {
		if got := lipgloss.Width(line); got > 16 {
			t.Fatalf("empty catalog line %d width = %d (%q)", i, got, line)
		}
	}
	mustQuit(t, sendKey(m, keyMsg(tea.KeyCtrlC)))
}

// errorCatalog is a Catalog whose lookups always fail.
type errorCatalog struct {
	err error
}

func (c errorCatalog) Tools(context.Context) ([]spellbook.ToolInfo, error) { return nil, c.err }
func (c errorCatalog) Tool(context.Context, string) (*spellbook.ToolInfo, error) {
	return nil, c.err
}
func (c errorCatalog) Entry(context.Context, string) (*spellbook.Entry, error) {
	return nil, c.err
}
func (c errorCatalog) EntryByPath(context.Context, string, []string) (*spellbook.Entry, error) {
	return nil, c.err
}
func (c errorCatalog) EntriesByTool(context.Context, string) ([]spellbook.Entry, error) {
	return nil, c.err
}
func (c errorCatalog) CompletionEntries(context.Context, string) ([]spellbook.Entry, error) {
	return nil, c.err
}
func (c errorCatalog) RelatedEntries(context.Context, spellbook.Entry) ([]spellbook.Entry, error) {
	return nil, c.err
}
func (c errorCatalog) ToolGroups(context.Context, string) ([]spellbook.Group, error) {
	return nil, c.err
}
func (c errorCatalog) Stats(context.Context) (spellbook.Stats, error) {
	return spellbook.Stats{}, c.err
}
func (c errorCatalog) Databases() []*sql.DB { return nil }

func TestErroringCatalogDoesNotPanic(t *testing.T) {
	cat := errorCatalog{err: errors.New("catalog unavailable")}
	m := newModel(cat, "")
	if m.hintErr == "" || !strings.Contains(m.hintErr, "catalog unavailable") {
		t.Fatalf("hintErr = %q, want catalog unavailable", m.hintErr)
	}
	if len(m.suggest) != 0 || m.sel != 0 {
		t.Fatalf("expected cleared suggestions, got suggest=%+v sel=%d", m.suggest, m.sel)
	}
	view := m.View()
	if !strings.Contains(view, "completion error: catalog unavailable") {
		t.Fatalf("view missing completion error: %q", view)
	}

	// Editing keys must stay safe while every lookup fails.
	typeText(m, "git commit")
	sendKey(m, keyMsg(tea.KeyHome))
	sendKey(m, keyMsg(tea.KeyRight))
	sendKey(m, keyMsg(tea.KeyLeft))
	sendKey(m, keyMsg(tea.KeyEnd))
	sendKey(m, keyMsg(tea.KeyTab))
	sendKey(m, keyMsg(tea.KeyRight))
	sendKey(m, keyMsg(tea.KeyUp))
	sendKey(m, keyMsg(tea.KeyDown))
	sendKey(m, keyMsg(tea.KeyCtrlW))
	sendKey(m, keyMsg(tea.KeyCtrlU))
	typeText(m, "git commit")
	sendKey(m, keyMsg(tea.KeyDelete))
	if m.input != "git commit" {
		t.Fatalf("input = %q, want git commit", m.input)
	}

	// Submit falls through to search with no databases and returns a message.
	sendKey(m, keyMsg(tea.KeyEnter))
	if len(m.results) == 0 {
		t.Fatal("expected a non-empty lookup message on erroring catalog")
	}
	if joined := strings.Join(m.results, "\n"); !strings.Contains(joined, "No commands match") {
		t.Fatalf("unexpected erroring catalog results: %q", joined)
	}

	// Esc clears the completion error from the hint.
	sendKey(m, keyMsg(tea.KeyEscape))
	if m.hintErr != "" {
		t.Fatalf("hintErr after esc = %q", m.hintErr)
	}
	if strings.Contains(m.View(), "completion error") {
		t.Fatal("completion error still shown after esc")
	}

	sendKey(m, tea.WindowSizeMsg{Width: 4, Height: 4})
	_ = m.View()
	mustQuit(t, sendKey(m, keyMsg(tea.KeyCtrlC)))
}

func TestErrorTextIsSingleLineAndBounded(t *testing.T) {
	cat := errorCatalog{err: errors.New("first line\nsecond line\tinjected " + strings.Repeat("x", 200))}
	m := newModel(cat, "git")
	view := m.View()
	lines := strings.Split(strings.TrimSuffix(view, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 lines for error view, got %d: %q", len(lines), view)
	}
	hint := lines[2]
	if !strings.Contains(hint, "completion error: first line second line injected") {
		t.Fatalf("hint = %q", hint)
	}
	if strings.Contains(hint, "\t") {
		t.Fatalf("hint contains a tab: %q", hint)
	}
	if len([]rune(strings.TrimPrefix(hint, "completion error: "))) > 120 {
		t.Fatalf("hint error text not bounded: %q", hint)
	}
}

// brokenSearchCatalog wraps a working store but exposes a database without a
// spellbook schema to the search engine so the search error path runs.
type brokenSearchCatalog struct {
	*spellbook.Store
	broken *sql.DB
}

func (c brokenSearchCatalog) Databases() []*sql.DB { return []*sql.DB{c.broken} }

func TestSearchErrorIsReported(t *testing.T) {
	store := testbook.BuildStore(t)
	broken, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "empty.db"))
	if err != nil {
		t.Fatalf("open broken db: %v", err)
	}
	t.Cleanup(func() { broken.Close() })
	cat := brokenSearchCatalog{Store: store, broken: broken}

	// Tool resolves and the command path is missing, forcing tool-scoped search.
	m := newModel(cat, "git nosuch")
	if m.hintErr != "" {
		t.Fatalf("unexpected completion error: %q", m.hintErr)
	}
	sendKey(m, keyMsg(tea.KeyEnter))
	if len(m.results) == 0 {
		t.Fatal("expected a search error message")
	}
	joined := strings.Join(m.results, "\n")
	if !strings.Contains(joined, "Search error:") {
		t.Fatalf("expected search error text, got %q", joined)
	}

	// Unknown tool falls back to global search, which also fails.
	m2 := newModel(cat, "nosuchtool")
	sendKey(m2, keyMsg(tea.KeyEnter))
	joined2 := strings.Join(m2.results, "\n")
	if !strings.Contains(joined2, "Search error:") {
		t.Fatalf("expected search error text for unknown tool, got %q", joined2)
	}
	sendKey(m2, tea.WindowSizeMsg{Width: 20, Height: 10})
	for i, line := range strings.Split(strings.TrimSuffix(m2.View(), "\n"), "\n") {
		if got := lipgloss.Width(line); got > 20 {
			t.Fatalf("error view line %d width = %d (%q)", i, got, line)
		}
	}
}

func TestCursorClampedOnUnsafeState(t *testing.T) {
	m := newTestModel(t, "aéb")
	// Manually corrupt the cursor to exercise defensive clamping.
	m.cursor = 2 // inside the two-byte e-acute
	_ = m.View()
	// The cursor snaps back to the boundary before e-acute (byte 1); the
	// backspace then removes the rune before it.
	sendKey(m, keyMsg(tea.KeyBackspace))
	if m.input != "éb" || m.cursor != 0 {
		t.Fatalf("after unsafe backspace: input=%q cursor=%d", m.input, m.cursor)
	}

	m2 := newTestModel(t, "abc")
	m2.cursor = -5
	_ = m2.View()
	sendKey(m2, keyMsg(tea.KeyRight))
	if m2.cursor != 1 {
		t.Fatalf("cursor after negative clamp and right = %d, want 1", m2.cursor)
	}
	m2.cursor = 99
	_ = m2.View()
	sendKey(m2, keyMsg(tea.KeyLeft))
	if m2.cursor != 2 {
		t.Fatalf("cursor after high clamp and left = %d, want 2", m2.cursor)
	}
}
