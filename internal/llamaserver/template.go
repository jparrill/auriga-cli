package llamaserver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// VerifyChatTemplates checks local Jinja files in the server's working directory.
// Sync can supply both managed launch directories when the mode is not selected.
func VerifyChatTemplates(flags []string, workingDirs ...string) ([]string, error) {
	const option = "--chat-template-file"
	var verified []string
	for i := 0; i < len(flags); i++ {
		flag, path, inline := strings.Cut(flags[i], "=")
		if flag != option {
			continue
		}
		if !inline && i+1 < len(flags) {
			i++
			path = flags[i]
		}
		if strings.TrimSpace(path) == "" || strings.HasPrefix(path, "--") {
			return nil, fmt.Errorf("%s requires a local Jinja template path", option)
		}
		resolved, err := verifyChatTemplate(path, workingDirs)
		if err != nil {
			return nil, fmt.Errorf("Jinja chat template (%s): %w", option, err)
		}
		verified = append(verified, resolved)
	}
	return verified, nil
}

func verifyChatTemplate(path string, workingDirs []string) (string, error) {
	if filepath.IsAbs(path) {
		return path, readableTemplate(path)
	}
	var checked error
	for _, dir := range workingDirs {
		if dir == "" {
			continue
		}
		resolved := dir + string(os.PathSeparator) + path
		err := readableTemplate(resolved)
		if err == nil {
			return resolved, nil
		}
		checked = errors.Join(checked, err)
	}
	return "", errors.Join(fmt.Errorf("cannot resolve relative file %q from the server's working directory; use an absolute path", path), checked)
}

func readableTemplate(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("%q must be a non-empty regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	return file.Close()
}
