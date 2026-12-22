// Package gcloud indexes the gcloud CLI reference documentation from
// cloud.google.com into spellbook entries.
//
// This is a docs-snapshot adapter: the gcloud binary itself was not
// available, so fixtures capture the official command reference pages at
// https://cloud.google.com/sdk/gcloud/reference/. Each captured page yields
// the command name, synopsis, description, examples, positional arguments,
// flags, and the list of child commands for group pages.
//
// Fixture model:
//
//	fixtures/meta.json  snapshot date, source reference, capture notes
//	fixtures/help.json  JSON object mapping a command path ("" is the root
//	                    reference page) to the cleaned reference page text
//
// Index is deterministic and offline: it parses only those files. All
// network access and HTML parsing belongs to Refresh.
package gcloud

import (
	"html"
	"strings"
)

// domNode is a minimal HTML element or text node retained during
// extraction. Text nodes use tag "#text"; preformatted blocks accumulate
// their raw text in the pre element itself.
type domNode struct {
	tag      string
	id       string
	class    string
	text     string
	parent   *domNode
	children []*domNode
}

// textTag marks synthesized text nodes.
const textTag = "#text"

// voidTags never contain content and are not pushed on the element stack.
var voidTags = map[string]bool{
	"br": true, "img": true, "hr": true, "input": true, "meta": true,
	"link": true, "source": true, "wbr": true, "area": true, "col": true,
	"embed": true, "track": true,
}

// skipTags are element subtrees removed entirely: site chrome, scripts, and
// embedded tooling. devsite-code is NOT skipped: it wraps the pre blocks
// that hold example commands.
var skipTags = map[string]bool{
	"script": true, "style": true, "svg": true, "iframe": true,
	"nav": true, "header": true, "footer": true, "form": true,
	"button": true, "select": true, "textarea": true, "template": true,
	"devsite-feedback": true, "devsite-toc": true, "devsite-nav": true,
	"devsite-header": true, "devsite-footer": true, "devsite-bookmark": true,
	"devsite-actions": true, "devsite-feature-tooltip": true,
	"devsite-recommended-content": true, "devsite-expand": true,
	"devsite-kernel": true,
}

// parseHTML builds a minimal DOM from a docs page. The devsite markup is
// well-formed enough for a tolerant scanner: mismatched close tags pop to
// the nearest matching ancestor, unknown tags are treated as generic
// containers, and unclosed subtrees reattach to their parent on close.
func parseHTML(s string) *domNode {
	root := &domNode{tag: "#root"}
	cur := root
	skipName := ""
	skipDepth := 0
	i := 0
	for i < len(s) {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			addText(cur, s[i:])
			break
		}
		if lt > 0 {
			addText(cur, s[i:i+lt])
		}
		i += lt
		rest := s[i:]
		switch {
		case strings.HasPrefix(rest, "<!--"):
			end := strings.Index(rest, "-->")
			if end < 0 {
				i = len(s)
			} else {
				i += end + 3
			}
			continue
		case strings.HasPrefix(rest, "<!"), strings.HasPrefix(rest, "<?"):
			end := strings.IndexByte(rest, '>')
			if end < 0 {
				i = len(s)
			} else {
				i += end + 1
			}
			continue
		}
		end := strings.IndexByte(rest, '>')
		if end < 0 {
			i = len(s)
			continue
		}
		raw := rest[1:end]
		i += end + 1
		selfClosing := strings.HasSuffix(raw, "/")
		raw = strings.TrimSuffix(raw, "/")
		closing := strings.HasPrefix(raw, "/")
		if closing {
			raw = raw[1:]
		}
		name := tagLower(firstToken(raw))
		if name == "" {
			continue
		}
		if closing {
			if skipName != "" {
				if name == skipName {
					skipDepth--
					if skipDepth == 0 {
						skipName = ""
					}
				}
				continue
			}
			// Pop to the nearest matching ancestor; ignore unmatched
			// closes so sloppy markup cannot detach the tree.
			p := cur
			for p != nil && p != root && p.tag != name {
				p = p.parent
			}
			if p != nil && p != root && p.parent != nil {
				cur = p.parent
			}
			continue
		}
		if skipName != "" {
			if name == skipName {
				skipDepth++
			}
			continue
		}
		if skipTags[name] {
			if !selfClosing && !voidTags[name] {
				skipName = name
				skipDepth = 1
			}
			continue
		}
		if name == "br" {
			if inPre(cur) {
				preRoot(cur).text += "\n"
			} else {
				cur.addTextChild(" ")
			}
			continue
		}
		if voidTags[name] || selfClosing {
			continue
		}
		cur = closeImplicitParagraph(cur, name)
		child := &domNode{tag: name, parent: cur}
		child.id = attrValue(raw, "id")
		child.class = attrValue(raw, "class")
		cur.children = append(cur.children, child)
		cur = child
	}
	return root
}

// closeImplicitParagraph closes an open p element when a block-level start
// tag arrives, matching how browsers treat unclosed paragraphs in devsite
// markup such as "<p>text\n<div>...</div>".
func closeImplicitParagraph(cur *domNode, name string) *domNode {
	if cur == nil || cur.tag != "p" {
		return cur
	}
	switch name {
	case "p", "div", "pre", "dl", "ul", "ol", "li", "table",
		"section", "article", "blockquote", "devsite-code":
		if cur.parent != nil {
			return cur.parent
		}
	}
	return cur
}

// addText appends a text segment in the right place: preformatted content
// accumulates in document order on the enclosing pre element, a text child
// node everywhere else.
func addText(cur *domNode, s string) {
	if s == "" {
		return
	}
	if inPre(cur) {
		preRoot(cur).text += html.UnescapeString(s)
		return
	}
	cur.addTextChild(s)
}

// preRoot returns the nearest pre ancestor of n, or n itself when n is a pre
// element. Preformatted content is stored on the pre element so text nested
// in syntax-highlighting spans keeps its document order and spaces.
func preRoot(n *domNode) *domNode {
	for p := n; p != nil; p = p.parent {
		if p.tag == "pre" {
			return p
		}
	}
	return n
}

// addTextChild appends a text child node. Inter-tag whitespace collapses to a
// single space node so inline elements such as "a <code>b</code>" keep their
// separation; pure whitespace is dropped only when it carries no layout
// meaning for the caller.
func (n *domNode) addTextChild(s string) {
	if s == "" {
		return
	}
	if strings.TrimSpace(s) == "" {
		if strings.ContainsAny(s, " \t\n\r") {
			n.children = append(n.children, &domNode{tag: textTag, text: " "})
		}
		return
	}
	n.children = append(n.children, &domNode{tag: textTag, text: html.UnescapeString(s)})
}

// firstToken returns the first whitespace-delimited token of a tag body.
func firstToken(raw string) string {
	raw = strings.TrimSpace(raw)
	if idx := strings.IndexAny(raw, " \t\n"); idx >= 0 {
		return raw[:idx]
	}
	return raw
}

// tagLower lowercases a tag name; devsite pages are lowercase already.
func tagLower(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// attrValue extracts an attribute value from a raw tag body.
func attrValue(raw, name string) string {
	idx := strings.Index(strings.ToLower(raw), strings.ToLower(name)+"=")
	if idx < 0 {
		return ""
	}
	rest := raw[idx+len(name)+1:]
	if rest == "" {
		return ""
	}
	switch rest[0] {
	case '"':
		if end := strings.Index(rest[1:], `"`); end >= 0 {
			return rest[1 : 1+end]
		}
	case '\'':
		if end := strings.Index(rest[1:], `'`); end >= 0 {
			return rest[1 : 1+end]
		}
	default:
		if end := strings.IndexAny(rest, " \t\n"); end >= 0 {
			return rest[:end]
		}
		return rest
	}
	return ""
}

// inPre reports whether the node or an ancestor is a pre element.
func inPre(n *domNode) bool {
	for p := n; p != nil; p = p.parent {
		if p.tag == "pre" {
			return true
		}
	}
	return false
}

// inlineText concatenates all descendant text of n, collapsing whitespace.
func inlineText(n *domNode) string {
	var b strings.Builder
	var walk func(*domNode)
	walk = func(x *domNode) {
		if x.tag == textTag {
			b.WriteString(x.text)
			return
		}
		b.WriteString(x.text)
		for _, c := range x.children {
			walk(c)
		}
	}
	walk(n)
	return collapseSpace(b.String())
}

// preLines returns the trimmed, non-empty lines of a pre block. All text
// inside a pre element is accumulated on that element by addText, so the
// stored text is already in document order.
func preLines(n *domNode) []string {
	var out []string
	for _, line := range strings.Split(n.text, "\n") {
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(line) == "" {
			continue
		}
		out = append(out, strings.TrimLeft(line, " \t"))
	}
	return out
}

// findPre returns the first pre element under n, or nil.
func findPre(n *domNode) *domNode {
	if n.tag == "pre" {
		return n
	}
	for _, c := range n.children {
		if p := findPre(c); p != nil {
			return p
		}
	}
	return nil
}

// collapseSpace trims and collapses all whitespace runs to single spaces.
func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// findSections returns, in document order, every section element with an id.
func findSections(root *domNode) []*domNode {
	var out []*domNode
	var walk func(*domNode)
	walk = func(n *domNode) {
		if n.tag == "section" && n.id != "" {
			out = append(out, n)
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	walk(root)
	return out
}

// sectionTitle returns the text of the section's leading dt element.
func sectionTitle(sec *domNode) string {
	for _, c := range sec.children {
		if c.tag == "dt" {
			return collapseSpace(inlineText(c))
		}
	}
	return ""
}

// sectionBody returns the section's dd content node, or nil.
func sectionBody(sec *domNode) *domNode {
	for _, c := range sec.children {
		if c.tag == "dd" {
			return c
		}
	}
	return nil
}

// definitionPairs returns the dt/dd pairs of every definition list under
// root, in document order. Only direct dt/dd children of a dl participate, so
// nested definition lists inside a dd description (for example flag value
// enumerations) are not captured as separate top-level pairs.
func definitionPairs(root *domNode) [][2]*domNode {
	var out [][2]*domNode
	var collect func(*domNode)
	collect = func(dl *domNode) {
		var cur *domNode
		for _, c := range dl.children {
			switch c.tag {
			case "dt":
				cur = c
			case "dd":
				if cur != nil {
					out = append(out, [2]*domNode{cur, c})
					cur = nil
				}
			}
		}
	}
	var walk func(*domNode)
	walk = func(n *domNode) {
		if n.tag == "dl" {
			collect(n)
			return
		}
		if n.tag == textTag {
			return
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	walk(root)
	return out
}
