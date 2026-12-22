package gcloud

import (
	"fmt"
	"strings"
)

// Reference document section titles found on gcloud reference pages. Any
// section whose title ends with "FLAGS" (other than GCLOUD WIDE FLAGS) is a
// flag section, for example "LIST COMMAND FLAGS".
const (
	secName        = "NAME"
	secSynopsis    = "SYNOPSIS"
	secDescription = "DESCRIPTION"
	secExamples    = "EXAMPLES"
	secPositional  = "POSITIONAL ARGUMENTS"
	secWideFlags   = "GCLOUD WIDE FLAGS"
	secGroups      = "GROUPS"
	secCommands    = "COMMANDS"
	secNotes       = "NOTES"
)

// docBlock is one content block of a section. Text holds either a single
// unwrapped paragraph ("text"), preformatted lines joined with newline
// ("pre"), or a "header" first line followed by a description line ("pair").
type docBlock struct {
	Kind string
	Text string
}

// docSection is one titled section of a reference page.
type docSection struct {
	Title  string
	Blocks []docBlock
}

// docPage is the extracted structure of one reference page.
type docPage struct {
	Sections []docSection
}

// isFlagSection reports whether a section title holds flag definitions.
func isFlagSection(title string) bool {
	return strings.HasSuffix(title, "FLAGS") && title != secWideFlags && title != secNotes
}

// extractPage converts one reference page's HTML into cleaned text. Sections
// that carry no spellbook value (site chrome, NOTES) are dropped.
func extractPage(htmlText string) (string, error) {
	root := parseHTML(htmlText)
	page := docPage{}
	for _, sec := range findSections(root) {
		title := sectionTitle(sec)
		body := sectionBody(sec)
		if title == "" || body == nil || title == secNotes {
			continue
		}
		switch {
		case title == secName || title == secSynopsis || title == secWideFlags:
			page.Sections = append(page.Sections, docSection{
				Title:  title,
				Blocks: []docBlock{{Kind: "text", Text: inlineText(body)}},
			})
		case title == secDescription:
			page.Sections = append(page.Sections, docSection{
				Title:  title,
				Blocks: contentBlocks(body),
			})
		case title == secExamples:
			page.Sections = append(page.Sections, docSection{
				Title:  title,
				Blocks: contentBlocks(body),
			})
		case title == secPositional || title == secGroups || title == secCommands:
			page.Sections = append(page.Sections, docSection{
				Title:  title,
				Blocks: pairBlocks(body),
			})
		case isFlagSection(title):
			page.Sections = append(page.Sections, docSection{
				Title:  title,
				Blocks: flagBlocks(body),
			})
		}
	}
	if len(page.Sections) == 0 {
		return "", fmt.Errorf("no reference sections found on page")
	}
	return sanitizeText(renderPage(page)), nil
}

// contentBlocks flattens a dd body into text and pre blocks, preserving
// document order so example descriptions pair with their command blocks.
// Inline elements inside prose stay in the current paragraph so code spans
// and punctuation are not split apart by stray spaces.
func contentBlocks(body *domNode) []docBlock {
	var out []docBlock
	var buf strings.Builder
	flush := func() {
		if para := collapseSpace(buf.String()); para != "" {
			out = append(out, docBlock{Kind: "text", Text: para})
		}
		buf.Reset()
	}
	var walk func(*domNode)
	walk = func(n *domNode) {
		switch n.tag {
		case textTag:
			buf.WriteString(n.text)
		case "p":
			flush()
			if para := inlineText(n); para != "" {
				out = append(out, docBlock{Kind: "text", Text: para})
			}
		case "pre":
			flush()
			if lines := preLines(n); len(lines) > 0 {
				out = append(out, docBlock{Kind: "pre", Text: strings.Join(lines, "\n")})
			}
		case "dl":
			// Definition lists inside prose flatten to paragraphs.
			flush()
			for _, pair := range definitionPairs(n) {
				term := inlineText(pair[0])
				def := paragraphText(pair[1])
				if term == "" && def == "" {
					continue
				}
				out = append(out, docBlock{Kind: "text", Text: strings.TrimSpace(term + " - " + def)})
			}
		case "li":
			flush()
			if para := inlineText(n); para != "" {
				out = append(out, docBlock{Kind: "text", Text: para})
			}
		case "br":
			buf.WriteString(" ")
		case "div", "devsite-code":
			// Block containers recurse so nested pre blocks are emitted in
			// document order alongside surrounding paragraphs.
			flush()
			for _, c := range n.children {
				walk(c)
			}
			flush()
		case "section", "article", "blockquote":
			flush()
			for _, c := range n.children {
				walk(c)
			}
			flush()
		default:
			// Inline element: keep its text in the current paragraph.
			if len(n.children) == 0 {
				if n.text != "" {
					buf.WriteString(n.text)
				}
				return
			}
			for _, c := range n.children {
				walk(c)
			}
		}
	}
	walk(body)
	flush()
	return out
}

// flagBlocks extracts flag definition pairs. The flag header line (for
// example "--regexp=REGEXP, -r REGEXP") is followed by its description
// flattened to one line.
func flagBlocks(body *domNode) []docBlock {
	var out []docBlock
	for _, pair := range definitionPairs(body) {
		header := inlineText(pair[0])
		if header == "" || !strings.HasPrefix(header, "--") {
			continue
		}
		out = append(out, docBlock{
			Kind: "pair",
			Text: header + "\n" + paragraphText(pair[1]),
		})
	}
	return out
}

// pairBlocks extracts child command/group/argument pairs: a name header
// line followed by a one-line description.
func pairBlocks(body *domNode) []docBlock {
	var out []docBlock
	for _, pair := range definitionPairs(body) {
		header := inlineText(pair[0])
		desc := paragraphText(pair[1])
		if header == "" {
			continue
		}
		out = append(out, docBlock{Kind: "pair", Text: header + "\n" + desc})
	}
	return out
}

// paragraphText flattens a dd description body into one line. Nested
// definition lists (flag value enumerations) flatten to "value - description"
// paragraphs so the information is retained.
func paragraphText(body *domNode) string {
	var paras []string
	for _, b := range contentBlocks(body) {
		switch b.Kind {
		case "text":
			paras = append(paras, b.Text)
		case "pre":
			paras = append(paras, strings.Join(strings.Split(b.Text, "\n"), " "))
		}
	}
	return strings.Join(paras, " ")
}

// renderPage renders the extracted page as deterministic text:
//
//	TITLE
//	block content
//
//	OTHER TITLE
//	...
//
// Pre blocks render with a two-space indent so example commands stay
// distinguishable from description text after the round trip.
func renderPage(page docPage) string {
	var b strings.Builder
	for _, sec := range page.Sections {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(sec.Title)
		b.WriteString("\n")
		for i, block := range sec.Blocks {
			if i > 0 {
				b.WriteString("\n")
			}
			switch block.Kind {
			case "pre":
				for _, line := range strings.Split(block.Text, "\n") {
					b.WriteString("  ")
					b.WriteString(line)
					b.WriteString("\n")
				}
			default:
				b.WriteString(block.Text)
				b.WriteString("\n")
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
