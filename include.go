package nginxconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// IncludeFiles returns the files an include directive reads, in the order nginx reads them.
// A relative path is resolved against confRoot, and a path with * or ? is matched the way glob(3) matches it:
// names starting with a dot only match a pattern part that starts with a dot, no match is not an error, and matches are sorted bytewise.
// Patterns with [, ? or a backslash are refused, since glob(3) reads them differently from filepath.Match, and so are
// paths with an empty, . or .. segment or a trailing slash, which filepath.Join and filepath.Glob would clean up
// while glob(3) and open(2) follow them through symlinks
func IncludeFiles(value string, confRoot string) ([]string, error) {
	if err := checkIncludePath(value); err != nil {
		return nil, err
	}

	pattern := value
	if !filepath.IsAbs(pattern) {
		pattern = filepath.Join(confRoot, pattern)
	}

	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}, nil
	}

	if strings.ContainsAny(pattern, `[?\`) {
		return nil, fmt.Errorf("include path %s may not use [, ? or \\", value)
	}

	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil, fmt.Errorf("include path %s is invalid: %w", value, err)
	}

	patternParts := strings.Split(filepath.Clean(pattern), string(os.PathSeparator))
	files := []string{}
	for _, match := range matches {
		parts := strings.Split(match, string(os.PathSeparator))
		hidden := false
		for i, part := range parts {
			if i < len(patternParts) && strings.HasPrefix(part, ".") && !strings.HasPrefix(patternParts[i], ".") {
				hidden = true
				break
			}
		}

		if !hidden {
			files = append(files, match)
		}
	}

	sort.Strings(files)
	return files, nil
}

// checkIncludePath refuses include paths whose meaning filepath.Join and filepath.Glob would change
func checkIncludePath(value string) error {
	if value == "" || strings.HasSuffix(value, "/") {
		return fmt.Errorf("include path %q may not be empty or end in a slash", value)
	}

	for i, segment := range strings.Split(value, "/") {
		if segment == "" && i == 0 {
			continue
		}
		if segment == "" || segment == "." || segment == ".." {
			return fmt.Errorf("include path %s may not have an empty, . or .. segment", value)
		}
	}

	return nil
}
