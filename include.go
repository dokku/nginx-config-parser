package nginxconfig

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
)

// IncludeFiles returns the files an include directive reads, in the order nginx reads them, from the OS filesystem.
// It is IncludeFilesFS over os.DirFS("/"), so confRoot must be absolute
func IncludeFiles(value string, confRoot string) ([]string, error) {
	return IncludeFilesFS(os.DirFS("/"), value, confRoot)
}

// IncludeFilesFS returns the files an include directive reads, in the order nginx reads them, with fsys rooted at /.
// It takes and returns absolute nginx paths. A relative path is resolved against confRoot, which must be absolute, and a
// path with * is matched the way glob(3) matches it: names starting with a dot only match a pattern part that starts with
// a dot, no match is not an error, and matches are sorted bytewise.
// Patterns with [, ? or a backslash are refused, since glob(3) reads them differently from path.Match, and so are
// paths with an empty, . or .. segment or a trailing slash, which path.Join and fs.Glob would clean up
// while glob(3) and open(2) follow them through symlinks
func IncludeFilesFS(fsys fs.FS, value string, confRoot string) ([]string, error) {
	if err := checkIncludePath(value); err != nil {
		return nil, err
	}

	pattern := value
	if !strings.HasPrefix(pattern, "/") {
		if !strings.HasPrefix(confRoot, "/") {
			return nil, fmt.Errorf("include path %s is relative and the conf root %q is not absolute", value, confRoot)
		}
		pattern = path.Join(confRoot, pattern)
	}

	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}, nil
	}

	if strings.ContainsAny(pattern, `[?\`) {
		return nil, fmt.Errorf("include path %s may not use [, ? or \\", value)
	}

	fsPattern, err := FSPath(pattern)
	if err != nil {
		return nil, err
	}

	matches, err := fs.Glob(fsys, fsPattern)
	if err != nil {
		return nil, fmt.Errorf("include path %s is invalid: %w", value, err)
	}

	patternParts := strings.Split(pattern, "/")
	files := []string{}
	for _, match := range matches {
		rooted := "/" + match
		parts := strings.Split(rooted, "/")
		hidden := false
		for i, part := range parts {
			if i < len(patternParts) && strings.HasPrefix(part, ".") && !strings.HasPrefix(patternParts[i], ".") {
				hidden = true
				break
			}
		}

		if !hidden {
			files = append(files, rooted)
		}
	}

	sort.Strings(files)
	return files, nil
}

// FSPath converts an absolute nginx path to an io/fs path for a filesystem rooted at /, refusing one that io/fs cannot represent
func FSPath(value string) (string, error) {
	fsPath := strings.TrimPrefix(value, "/")
	if fsPath == "" {
		fsPath = "."
	}
	if !fs.ValidPath(fsPath) {
		return "", fmt.Errorf("path %s cannot be read through io/fs", value)
	}
	return fsPath, nil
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
