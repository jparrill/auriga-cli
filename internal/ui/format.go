package ui

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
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

func FormatContext(tokens int) string {
	if tokens >= 1024 && tokens%1024 == 0 {
		return strconv.Itoa(tokens/1024) + "K"
	}
	return FormatPort(tokens)
}

// StyleEndpoint highlights an explicit port without altering the endpoint text.
func StyleEndpoint(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Port() == "" {
		return endpoint
	}
	scheme, rest, ok := strings.Cut(endpoint, "://")
	if !ok {
		return endpoint
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	port := u.Port()
	start := len(scheme) + 3 + end - len(port)
	return endpoint[:start] + PortStyle.Render(port) + endpoint[start+len(port):]
}

// FormatPublication styles just the two port numbers of a Podman publication.
func FormatPublication(publication string) string {
	containerEnd := strings.LastIndexByte(publication, ':')
	if containerEnd < 0 {
		return publication
	}
	hostEnd := strings.LastIndexByte(publication[:containerEnd], ':')
	containerPort, protocol, ok := strings.Cut(publication[containerEnd+1:], "/")
	if hostEnd < 0 || !ok {
		return publication
	}
	return publication[:hostEnd+1] + PortStyle.Render(publication[hostEnd+1:containerEnd]) + ":" +
		PortStyle.Render(containerPort) + "/" + protocol
}
