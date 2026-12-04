package ui

import (
	"io"
	"os"
	"strings"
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
		cols[i] = Column{Header: h, Width: VisibleWidth(h)}
	}
	return &Table{Title: title, Columns: cols}
}

func (t *Table) AddRow(values ...string) {
	row := make([]string, len(t.Columns))
	for i, v := range values {
		if i >= len(t.Columns) {
			break
		}
		v = styleFieldValue(t.Columns[i].Header, layoutWhitespace.Replace(v))
		row[i] = v
		w := VisibleWidth(v)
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
	return t.PrintWidth(w, TerminalWidth(w))
}

func (t *Table) PrintWidth(w io.Writer, width int) error {
	return PrintPanel(w, width, t.Title, t.body(PanelBodyWidth(width)))
}

func (t *Table) Fits(width int) bool {
	needed := 2 * max(len(t.Columns)-1, 0)
	for _, column := range t.Columns {
		needed += column.Width
	}
	if needed > width {
		return false
	}
	for _, row := range t.Rows {
		for _, value := range row {
			if strings.Contains(value, "\n") {
				return false
			}
		}
	}
	return true
}

func (t *Table) body(width int) string {
	if len(t.Rows) == 0 {
		return "No entries."
	}
	if t.Fits(width) {
		return t.tabularBody(width, false)
	}
	if t.canWrapLastColumn(width) {
		return t.tabularBody(width, true)
	}
	var blocks []string
	for _, row := range t.Rows {
		var fields []OrderedParam
		for i, value := range row {
			if value != "" {
				fields = append(fields, OrderedParam{Key: t.Columns[i].Header, Value: value})
			}
		}
		blocks = append(blocks, FieldLines(width, fields...))
	}
	return strings.Join(blocks, "\n\n")
}

func (t *Table) canWrapLastColumn(width int) bool {
	if len(t.Columns) == 0 || width-t.lastColumnOffset() < max(16, VisibleWidth(t.Columns[len(t.Columns)-1].Header)) {
		return false
	}
	for _, row := range t.Rows {
		for _, value := range row[:len(row)-1] {
			if strings.Contains(value, "\n") {
				return false
			}
		}
	}
	return true
}

func (t *Table) lastColumnOffset() int {
	offset := 0
	for _, col := range t.Columns[:len(t.Columns)-1] {
		offset += col.Width + 2
	}
	return offset
}

func (t *Table) tabularBody(width int, wrapLast bool) string {
	header := make([]string, len(t.Columns))
	for i, col := range t.Columns {
		header[i] = fieldStyle.Render(col.Header)
	}
	lines := []string{t.rowLine(header)}
	for _, row := range t.Rows {
		if !wrapLast {
			lines = append(lines, t.rowLine(row))
			continue
		}
		offset := t.lastColumnOffset()
		index := len(row) - 1
		parts := wrapLines(row[index], width-offset)
		prefix := t.rowLine(row[:index])
		lines = append(lines, prefix+strings.Repeat(" ", offset-VisibleWidth(prefix))+parts[0])
		for _, part := range parts[1:] {
			lines = append(lines, strings.Repeat(" ", offset)+part)
		}
	}
	return strings.Join(lines, "\n")
}

func (t *Table) rowLine(row []string) string {
	cells := make([]string, len(row))
	for i, value := range row {
		cells[i] = value
		if i < len(row)-1 {
			cells[i] = padRight(value, t.Columns[i].Width)
		}
	}
	return strings.Join(cells, "  ")
}
