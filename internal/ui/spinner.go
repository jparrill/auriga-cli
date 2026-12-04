package ui

import (
	"os"

	"github.com/charmbracelet/huh/spinner"
)

func WithSpinner(title string, fn func() error) error {
	if !IsTerminal(os.Stdout) || os.Getenv("TERM") == "dumb" {
		Info(title)
		return fn()
	}
	var actionErr error
	if err := spinner.New().
		Title(title).
		Style(MutedStyle).
		Action(func() {
			actionErr = fn()
		}).
		Run(); err != nil {
		return err
	}
	return actionErr
}
