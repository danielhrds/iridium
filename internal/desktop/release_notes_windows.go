package desktop

import (
	"strings"

	"github.com/AllenDang/cimgui-go/imgui"

	"video-editor/internal/releasenotes"
)

// releaseNotesView draws release notes as formatted text. The notes are parsed and every word
// measured once per release and UI scale; each frame only places the cached words.
type releaseNotesView struct {
	source string
	scale  float32
	blocks []noteBlock
	space  [2]float32 // space width for regular and bold text
}

type noteBlock struct {
	kind  releasenotes.Kind
	words []noteWord
}

type noteWord struct {
	text  string
	bold  bool
	space bool // a space comes before the word
	width float32
}

func noteFont(kind releasenotes.Kind, bold bool) (themeFont, float32) {
	switch {
	case kind == releasenotes.Heading:
		return themeFontUIBold, 14
	case bold:
		return themeFontUIBold, 13
	default:
		return themeFontUI, 13
	}
}

func (n *releaseNotesView) prepare(source string) {
	s := uiScale()
	if n.source == source && n.scale == s && n.blocks != nil {
		return
	}
	n.source, n.scale, n.blocks = source, s, n.blocks[:0]
	for i, bold := range [2]bool{false, true} {
		font, size := noteFont(releasenotes.Paragraph, bold)
		pushThemeFont(font, size)
		n.space[i] = imgui.CalcTextSize(" ").X
		popThemeFont()
	}
	for _, parsed := range releasenotes.Parse(source) {
		block := noteBlock{kind: parsed.Kind}
		pendingSpace := false
		for _, span := range parsed.Spans {
			font, size := noteFont(parsed.Kind, span.Bold)
			pushThemeFont(font, size)
			text := span.Text
			for text != "" {
				if text[0] == ' ' {
					pendingSpace = len(block.words) > 0
					text = strings.TrimLeft(text, " ")
					continue
				}
				end := strings.IndexByte(text, ' ')
				if end < 0 {
					end = len(text)
				}
				word := text[:end]
				block.words = append(block.words, noteWord{text: word, bold: span.Bold, space: pendingSpace, width: imgui.CalcTextSize(word).X})
				pendingSpace = false
				text = text[end:]
			}
			popThemeFont()
		}
		if len(block.words) > 0 {
			n.blocks = append(n.blocks, block)
		}
	}
}

// draw lays the notes out at the cursor, wrapping at width, and reserves their height.
func (n *releaseNotesView) draw(source string, width float32) {
	n.prepare(source)
	s := uiScale()
	dl := imgui.WindowDrawList()
	origin := imgui.CursorScreenPos()
	y := origin.Y
	pushThemeFont(themeFontUI, 13)
	lineH := imgui.TextLineHeight() + 3*s
	popThemeFont()
	bulletIndent := 16 * s
	for i, block := range n.blocks {
		left := origin.X
		height := lineH
		if block.kind == releasenotes.Heading {
			pushThemeFont(themeFontUIBold, 14)
			height = imgui.TextLineHeight() + 3*s
			popThemeFont()
			if i > 0 {
				y += 8 * s
			}
		}
		if block.kind == releasenotes.Bullet {
			left += bulletIndent
			dl.AddCircleFilledV(imgui.Vec2{X: origin.X + 6*s, Y: y + height*0.5 - 1*s}, 2*s, themeU32(themeColTextMuted, 1), 8)
		}
		x := left
		for _, word := range block.words {
			gap := float32(0)
			if word.space {
				gap = n.space[0]
				if word.bold {
					gap = n.space[1]
				}
			}
			if x > left && x+gap+word.width > origin.X+width {
				x, y, gap = left, y+height, 0
			}
			x += gap
			font, size := noteFont(block.kind, word.bold)
			color := themeU32(themeColText, 0.82)
			if word.bold || block.kind == releasenotes.Heading {
				color = themeU32(themeColText, 1)
			}
			pushThemeFont(font, size)
			dl.AddTextVec2(imgui.Vec2{X: x, Y: y}, color, word.text)
			popThemeFont()
			x += word.width
		}
		y += height
		if block.kind != releasenotes.Bullet || i+1 < len(n.blocks) && n.blocks[i+1].kind != releasenotes.Bullet {
			y += 6 * s
		} else {
			y += 2 * s
		}
	}
	imgui.Dummy(imgui.Vec2{X: width, Y: y - origin.Y})
}
