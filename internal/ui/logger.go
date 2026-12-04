package ui

import (
	"io"
	"os"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/log"
)

var Logger *log.Logger

func InitLogger(verbose bool) {
	// The palette is explicit. Avoid the logger's background-color probe on stderr.
	Logger = log.NewWithOptions(struct{ io.Writer }{os.Stderr}, log.Options{
		ReportTimestamp: true,
		TimeFormat:      time.Kitchen,
		Prefix:          "auriga",
	})
	Logger.SetColorProfile(lipgloss.NewRenderer(os.Stderr).ColorProfile())
	if verbose {
		Logger.SetLevel(log.DebugLevel)
	} else {
		Logger.SetLevel(log.InfoLevel)
	}
}
