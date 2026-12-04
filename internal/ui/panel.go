package ui

import (
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
)

const (
	defaultWidth  = 100
	minPanelWidth = 8
	panelOverhead = 4 // Two borders and one space on each side.
)

func IsTerminal(w io.Writer) bool {
	file, ok := w.(interface{ Fd() uintptr })
	return ok && term.IsTerminal(file.Fd())
}

func TerminalWidth(w io.Writer) int {
	if file, ok := w.(interface{ Fd() uintptr }); ok {
		if width, _, err := term.GetSize(file.Fd()); err == nil && width > 0 {
			return width
		}
	}
	return defaultWidth
}

func PanelBodyWidth(width int) int {
	if width < minPanelWidth {
		return max(width, 2)
	}
	return width - panelOverhead
}

func PrintPanel(w io.Writer, width int, title, body string) error {
	color := IsTerminal(w) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	_, err := io.WriteString(w, renderPanel(width, title, body, color))
	return err
}

func PrintFields(w io.Writer, title string, fields ...OrderedParam) error {
	width := TerminalWidth(w)
	return PrintPanel(w, width, title, FieldLines(PanelBodyWidth(width), fields...))
}

func renderPanel(width int, title, body string, color bool) string {
	bodyWidth := PanelBodyWidth(width)
	title = strings.Join(strings.Fields(ansi.Strip(title)), " ")
	var out strings.Builder
	if width < minPanelWidth {
		// At this size the frame would leave too little room to carry the data.
		for _, line := range wrapLines(strings.TrimPrefix(title+"\n"+ansi.Strip(body), "\n"), bodyWidth) {
			out.WriteString(line + "\n")
		}
		return out.String()
	}

	border := borderStyle.Render
	if title == "" {
		out.WriteString(border("╭"+strings.Repeat("─", width-2)+"╮") + "\n")
	} else {
		heading := ansi.Truncate(title, width-6, "…")
		if heading != title {
			body = title + "\n" + body
		}
		out.WriteString(border("╭─ ") + SectionTitle(heading) +
			border(" "+strings.Repeat("─", width-5-VisibleWidth(heading))+"╮") + "\n")
	}
	for _, line := range wrapLines(body, bodyWidth) {
		out.WriteString(border("│") + " " + padRight(line, bodyWidth) + " " + border("│") + "\n")
	}
	out.WriteString(border("╰"+strings.Repeat("─", width-2)+"╯") + "\n")
	if !color {
		return ansi.Strip(out.String())
	}
	return out.String()
}

func VisibleWidth(s string) int { return ansi.StringWidth(s) }

func padRight(s string, width int) string {
	return s + strings.Repeat(" ", max(width-VisibleWidth(s), 0))
}

var layoutWhitespace = strings.NewReplacer("\t", "    ", "\r\n", "\n", "\r", "")

func wrapLines(text string, width int) []string {
	var lines []string
	for line := range strings.SplitSeq(layoutWhitespace.Replace(text), "\n") {
		line = drawingText(line)
		plain := ansi.Strip(line)
		if VisibleWidth(plain) <= width {
			lines = append(lines, line)
			continue
		}
		offset := 0
		for part := range strings.SplitSeq(ansi.Hardwrap(plain, width, true), "\n") {
			if line != plain {
				// Slice the original so color resumes on each line and resets before the border.
				end := offset + VisibleWidth(part)
				part = ansi.Cut(line, offset, end)
				offset = end
			}
			lines = append(lines, part)
		}
	}
	return lines
}

// Keep style sequences, but do not let an embedded control move the cursor or clear a panel.
func drawingText(line string) string {
	if strings.IndexFunc(line, unicode.IsControl) < 0 {
		return line
	}
	var out strings.Builder
	var state byte
	for len(line) > 0 {
		seq, _, n, next := ansi.DecodeSequence(line, state, nil)
		if n == 0 {
			break
		}
		r, _ := utf8.DecodeRuneInString(seq)
		if !unicode.IsControl(r) || (strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m")) {
			out.WriteString(seq)
		}
		line, state = line[n:], next
	}
	return out.String()
}

// FieldLines aligns short fields and gives long values a separate line with room to wrap.
func FieldLines(width int, fields ...OrderedParam) string {
	keyWidth := 0
	for _, field := range fields {
		keyWidth = max(keyWidth, VisibleWidth(field.Key))
	}
	var lines []string
	for _, field := range fields {
		key := fieldStyle.Render(field.Key)
		value := styleFieldValue(field.Key, field.Value)
		if !strings.ContainsAny(value, "\r\n\t") && keyWidth+2+VisibleWidth(value) <= width {
			lines = append(lines, padRight(key, keyWidth+2)+value)
			continue
		}
		lines = append(lines, key)
		indent := min(2, max(width-2, 0))
		for _, line := range wrapLines(value, width-indent) {
			lines = append(lines, strings.Repeat(" ", indent)+line)
		}
	}
	return strings.Join(lines, "\n")
}
