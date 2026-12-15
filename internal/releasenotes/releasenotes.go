// Package releasenotes reads the small subset of Markdown used in GitHub release notes, so the
// updater can show them as formatted text: headings, bullet lists, paragraphs, bold, inline
// code and links. Anything else is kept as plain text.
package releasenotes

import "strings"

type Kind int

const (
	Paragraph Kind = iota
	Heading
	Bullet
)

// Span is a run of text with one style.
type Span struct {
	Text string
	Bold bool
}

// Block is one heading, bullet item or paragraph.
type Block struct {
	Kind  Kind
	Spans []Span
}

// Parse splits notes into blocks. Consecutive text lines join into one paragraph or bullet,
// and a blank line, heading or new bullet ends the current block.
func Parse(text string) []Block {
	var blocks []Block
	var kind Kind
	var lines []string
	flush := func() {
		if len(lines) > 0 {
			blocks = append(blocks, Block{Kind: kind, Spans: inline(strings.Join(lines, " "))})
			lines = lines[:0]
		}
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "#"):
			flush()
			if title := strings.TrimSpace(strings.TrimLeft(line, "#")); title != "" {
				kind, lines = Heading, append(lines, title)
				flush()
			}
		case strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "+ "):
			flush()
			kind, lines = Bullet, append(lines, strings.TrimSpace(line[2:]))
		default:
			if len(lines) == 0 {
				kind = Paragraph
			}
			lines = append(lines, line)
		}
	}
	flush()
	return blocks
}

// inline reads **bold** (or __bold__), `code` and [text](url) links; links keep only their text.
func inline(text string) []Span {
	var spans []Span
	var current strings.Builder
	bold := false
	emit := func() {
		if current.Len() > 0 {
			spans = append(spans, Span{Text: current.String(), Bold: bold})
			current.Reset()
		}
	}
	for i := 0; i < len(text); {
		switch {
		case strings.HasPrefix(text[i:], "**") || strings.HasPrefix(text[i:], "__"):
			emit()
			bold = !bold
			i += 2
		case text[i] == '`':
			if end := strings.IndexByte(text[i+1:], '`'); end >= 0 {
				current.WriteString(text[i+1 : i+1+end])
				i += end + 2
			} else {
				current.WriteByte('`')
				i++
			}
		case text[i] == '[':
			label, rest, ok := strings.Cut(text[i+1:], "](")
			if url, _, closed := strings.Cut(rest, ")"); ok && closed && !strings.Contains(label, "]") && !strings.ContainsAny(url, " \t") {
				current.WriteString(label)
				i += 1 + len(label) + 2 + len(url) + 1
			} else {
				current.WriteByte('[')
				i++
			}
		default:
			current.WriteByte(text[i])
			i++
		}
	}
	emit()
	return spans
}
