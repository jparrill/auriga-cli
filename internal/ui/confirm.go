package ui

import (
	"os"

	"github.com/charmbracelet/huh"
	"github.com/jparrill/auriga-cli/internal/config"
)

type OrderedParam struct {
	Key   string
	Value string
}

func ConfirmOperationOrdered(title string, params []OrderedParam, command string, skipConfirm bool) (bool, error) {
	if command != "" {
		params = append(params, OrderedParam{Key: "Command", Value: command})
	}
	if err := PrintFields(os.Stdout, title, params...); err != nil {
		return false, err
	}

	if skipConfirm || config.Yes {
		return true, nil
	}

	var confirmed bool
	prompt := huh.NewConfirm().
		Title("Proceed?").
		Value(&confirmed)
	prompt.WithTheme(PromptTheme())
	err := prompt.Run()
	return confirmed, err
}

// PromptTheme keeps interactive questions and selections in the same palette as reports.
func PromptTheme() *huh.Theme {
	theme := huh.ThemeBase()
	theme.Focused.Title = fieldStyle
	theme.Blurred.Title = fieldStyle
	theme.Focused.ErrorMessage = ErrorStyle
	theme.Focused.FocusedButton = fieldStyle.Reverse(true).Padding(0, 1).MarginRight(1)
	theme.Focused.BlurredButton = fieldStyle.Padding(0, 1).MarginRight(1)
	return theme
}
