package vllm

import "github.com/jparrill/auriga-cli/internal/config"

// ResolveBinary returns the same native launcher or wrapper for display and launch.
func ResolveBinary(profileBin, defaultBin string) string {
	if profileBin != "" {
		return config.ExpandHome(profileBin)
	}
	if defaultBin != "" {
		return config.ExpandHome(defaultBin)
	}
	return "vllm"
}
