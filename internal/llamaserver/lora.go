package llamaserver

import (
	"encoding/csv"
	"fmt"
	"strings"
)

// LoRAArgument encodes one path without losing commas to llama-server's CSV parser.
func LoRAArgument(path string) string {
	if strings.ContainsAny(path, ",\"") {
		return `"` + strings.ReplaceAll(path, `"`, `""`) + `"`
	}
	return path
}

// LoRAPaths returns adapter files from raw llama-server arguments.
func LoRAPaths(args []string) ([]string, error) {
	var paths []string
	for i := 0; i < len(args); i++ {
		flag, value, inline := strings.Cut(args[i], "=")
		if flag != "--lora" && flag != "--lora-scaled" {
			continue
		}
		if !inline && i+1 < len(args) {
			i++
			value = args[i]
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("cannot determine multiline adapter paths in %s", flag)
		}
		files, err := csv.NewReader(strings.NewReader(value)).Read()
		if err != nil {
			return nil, fmt.Errorf("cannot parse %s adapter files: %w", flag, err)
		}
		for _, file := range files {
			if flag == "--lora-scaled" {
				path, scale, ok := strings.Cut(file, ":")
				if !ok || scale == "" || strings.Contains(scale, ":") {
					return nil, fmt.Errorf("cannot determine adapter path in %s", flag)
				}
				file = path
			}
			if file == "" || strings.HasPrefix(file, "--") {
				return nil, fmt.Errorf("missing adapter path in %s", flag)
			}
			paths = append(paths, file)
		}
	}
	return paths, nil
}
