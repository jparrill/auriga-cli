package ui

import (
	"fmt"
	"strconv"
)

func FormatGiB(bytes int64) string {
	return fmt.Sprintf("%.1f GiB", float64(bytes)/(1<<30))
}

func ValueOrDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func FormatPort(port int) string {
	if port <= 0 {
		return "-"
	}
	return strconv.Itoa(port)
}

func FormatVision(enabled *bool) string {
	switch {
	case enabled == nil:
		return "-"
	case *enabled:
		return "yes"
	default:
		return "no"
	}
}
