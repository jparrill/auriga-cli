package ui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Tokyo Night palette
var (
	ColorMuted  = lipgloss.Color("#a9b1d6")
	ColorAccent = lipgloss.Color("#7aa2f7")
	ColorGreen  = lipgloss.Color("#9ece6a")
	ColorYellow = lipgloss.Color("#e0af68")
	ColorRed    = lipgloss.Color("#f7768e")
	ColorPurple = lipgloss.Color("#bb9af7")
	ColorCyan   = lipgloss.Color("#7dcfff")
)

var (
	SuccessStyle = lipgloss.NewStyle().Foreground(ColorGreen)
	ErrorStyle   = lipgloss.NewStyle().Foreground(ColorRed)
	WarningStyle = lipgloss.NewStyle().Foreground(ColorYellow)
	AccentStyle  = lipgloss.NewStyle().Foreground(ColorAccent)
	MutedStyle   = lipgloss.NewStyle().Foreground(ColorMuted)

	fieldStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("15"))
	sectionStyle = fieldStyle.Bold(true)
	borderStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	ModelStyle   = lipgloss.NewStyle().Foreground(ColorCyan)
	PortStyle    = lipgloss.NewStyle().Foreground(ColorAccent)
	RuntimeStyle = lipgloss.NewStyle().Foreground(ColorPurple)
)

func Ok(msg string)   { _ = Message(os.Stdout, "Success", msg) }
func Fail(msg string) { _ = Message(os.Stdout, "Error", msg) }
func Warn(msg string) { _ = Message(os.Stdout, "Warning", msg) }
func Info(msg string) { _ = Message(os.Stdout, "", msg) }

func Message(out io.Writer, label, msg string) error {
	if label != "" {
		msg = statusStyle(label).Render(label+":") + " " + msg
	}
	if !IsTerminal(out) {
		msg = ansi.Strip(msg)
	}
	_, err := fmt.Fprintln(out, msg)
	return err
}

func StatusText(value string) string {
	return statusStyle(value).Render(value)
}

func SectionTitle(title string) string {
	return sectionStyle.Render(title)
}

func statusStyle(value string) lipgloss.Style {
	switch strings.ToLower(value) {
	case "healthy", "active", "pass", "passed", "ok", "success":
		return SuccessStyle
	case "unknown", "degraded", "starting", "warning":
		return WarningStyle
	case "unreachable", "unhealthy", "fail", "failed", "error", "missing":
		return ErrorStyle
	default:
		return lipgloss.NewStyle()
	}
}

func styleFieldValue(key, value string) string {
	if value == "" || value == "-" || value == "(idle)" || strings.Contains(value, "\x1b") {
		return value
	}
	switch strings.ToUpper(key) {
	case "MODEL", "PROFILE", "SLOT-1", "SLOT-2":
		return ModelStyle.Render(value)
	case "BACKEND", "RUNTIME":
		return RuntimeStyle.Render(value)
	case "PORT":
		return PortStyle.Render(value)
	case "STATUS", "HEALTH":
		return StatusText(value)
	default:
		return value
	}
}
