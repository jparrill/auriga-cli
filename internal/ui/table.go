package ui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mattn/go-runewidth"
)

type Column struct {
	Header string
	Width  int
}

type Table struct {
	Title   string
	Columns []Column
	Rows    [][]string
}

func NewTable(title string, headers ...string) *Table {
	cols := make([]Column, len(headers))
	for i, h := range headers {
		cols[i] = Column{Header: h, Width: runewidth.StringWidth(h)}
	}
	return &Table{Title: title, Columns: cols}
}

func (t *Table) AddRow(values ...string) {
	row := make([]string, len(t.Columns))
	for i, v := range values {
		if i >= len(t.Columns) {
			break
		}
		row[i] = v
		w := visibleWidth(v)
		if w > t.Columns[i].Width {
			t.Columns[i].Width = w
		}
	}
	t.Rows = append(t.Rows, row)
}

func (t *Table) Print() {
	_ = t.PrintTo(os.Stdout)
}

func (t *Table) PrintTo(w io.Writer) error {
	var out strings.Builder
	if t.Title != "" {
		fmt.Fprintf(&out, "\n  %s\n", BoldStyle.Render(t.Title))
	}

	totalWidth := 0
	// Print header
	out.WriteString("  ")
	for i, col := range t.Columns {
		if i > 0 {
			out.WriteString("  ")
			totalWidth += 2
		}
		hPad := col.Width - runewidth.StringWidth(col.Header)
		if hPad < 0 {
			hPad = 0
		}
		out.WriteString(col.Header + strings.Repeat(" ", hPad))
		totalWidth += col.Width
	}
	out.WriteString("\n  " + strings.Repeat("─", totalWidth) + "\n")

	// Print rows
	for _, row := range t.Rows {
		out.WriteString("  ")
		for i, col := range t.Columns {
			if i > 0 {
				out.WriteString("  ")
			}
			val := row[i]
			padding := col.Width - visibleWidth(val)
			if padding < 0 {
				padding = 0
			}
			out.WriteString(val + strings.Repeat(" ", padding))
		}
		out.WriteByte('\n')
	}
	out.WriteByte('\n')
	_, err := io.WriteString(w, out.String())
	return err
}

func visibleWidth(s string) int {
	return runewidth.StringWidth(stripANSI(s))
}

func stripANSI(s string) string {
	var result []byte
	inEscape := false
	for i := 0; i < len(s); i++ {
		if s[i] == '\033' {
			inEscape = true
			continue
		}
		if inEscape {
			if s[i] == 'm' {
				inEscape = false
			}
			continue
		}
		result = append(result, s[i])
	}
	return string(result)
}
