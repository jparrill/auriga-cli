package ui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	. "github.com/onsi/gomega"
)

func TestPanelLayout(t *testing.T) {
	tests := []struct {
		name  string
		width int
	}{
		{"When the window is narrow, it should wrap wide characters and keep the edges aligned", 48},
		{"When the window is wider, it should preserve the same data and styles", 64},
		{"When there is room for every field, it should still align the entire frame", 120},
	}

	original := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(original) })

	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const model = "模型-e\u0301-" + digest
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			body := FieldLines(PanelBodyWidth(tt.width),
				OrderedParam{Key: "Model", Value: model},
				OrderedParam{Key: "Digest", Value: digest},
				OrderedParam{Key: "Port", Value: "8091"})
			color := renderPanel(tt.width, "Instance details", body, true)
			plain := renderPanel(tt.width, "Instance details", body, false)

			g.Expect(plain).To(Equal(ansi.Strip(color)))
			g.Expect(color).To(ContainSubstring("\x1b[1;97mInstance details\x1b[0m"))
			g.Expect(color).To(ContainSubstring("\x1b[97mModel\x1b[0m"))
			g.Expect(color).To(ContainSubstring(PortStyle.Render("8091")))
			g.Expect(strings.Join(strings.Fields(strings.ReplaceAll(plain, "│", "")), "")).To(ContainSubstring(model))
			expectFrame(t, plain, tt.width)
		})
	}
}

func TestTableLayoutBoundary(t *testing.T) {
	table := NewTable("Profiles", "PROFILE", "STATUS", "MODEL")
	table.AddRow("long-profile-name", "unreachable", "模型-very-long-model-name.gguf")
	boundary := panelOverhead + 4
	for _, column := range table.Columns {
		boundary += column.Width
	}
	tests := []struct {
		name  string
		width int
	}{
		{"When columns barely fit, it should show column headers together", boundary},
		{"When there is one more column, it should keep the table", boundary + 1},
		{"When the last cell needs one additional column, it should wrap that cell", boundary - 1},
		{"When even the first columns do not fit, it should use labeled rows", 40},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			var out bytes.Buffer
			g.Expect(table.PrintWidth(&out, tt.width)).To(Succeed())
			text := out.String()
			expectFrame(t, text, tt.width)
			g.Expect(text).To(ContainSubstring("unreachable"))
			g.Expect(strings.Join(strings.Fields(strings.ReplaceAll(text, "│", "")), "")).To(ContainSubstring("模型-very-long-model-name.gguf"))
			g.Expect(text).NotTo(ContainSubstring("\x1b"))
			if tt.width == 40 {
				g.Expect(text).To(MatchRegexp(`PROFILE +long-profile-name`))
			} else {
				g.Expect(text).To(MatchRegexp(`PROFILE +STATUS +MODEL`))
			}
		})
	}
}

func TestLongPanelTitle(t *testing.T) {
	const title = "Configuration for 模型 with a long title"
	plain := renderPanel(32, title, "No entries.", false)
	expectFrame(t, plain, 32)
	g := NewWithT(t)
	g.Expect(plain).To(ContainSubstring("…"))
	g.Expect(strings.Join(strings.Fields(strings.ReplaceAll(plain, "│", "")), "")).To(ContainSubstring(strings.ReplaceAll(title, " ", "")))
	g.Expect(plain).To(ContainSubstring("No entries."))
}

func TestPanelControlCharacters(t *testing.T) {
	const embedded = "model\x1b[2J\x1b[10C\b-name"
	text := renderPanel(32, "Profile", embedded, true)
	expectFrame(t, ansi.Strip(text), 32)
	g := NewWithT(t)
	g.Expect(text).NotTo(ContainSubstring("\x1b[2J"))
	g.Expect(text).NotTo(ContainSubstring("\x1b[10C"))
	g.Expect(text).To(ContainSubstring("model-name"))
}

func expectFrame(t *testing.T, text string, width int) {
	t.Helper()
	g := NewWithT(t)
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		g.Expect(ansi.StringWidth(line)).To(Equal(width), "%q", line)
		g.Expect(line).To(MatchRegexp("^[╭│╰].*[╮│╯]$"))
	}
}
