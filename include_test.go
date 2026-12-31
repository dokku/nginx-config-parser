package nginxconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
)

func TestIncludeFiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"conf.d/b.conf", "conf.d/a.conf", "conf.d/.hidden.conf", "conf.d/a-b/x.conf", "conf.d/a/x.conf"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0644); err != nil {
			t.Fatal(err)
		}
	}

	cases := map[string]struct {
		value string
		want  []string
	}{
		"relative path":            {"conf.d/a.conf", []string{filepath.Join(root, "conf.d/a.conf")}},
		"absolute path":            {filepath.Join(root, "conf.d/missing.conf"), []string{filepath.Join(root, "conf.d/missing.conf")}},
		"star skips dot files":     {"conf.d/*.conf", []string{filepath.Join(root, "conf.d/a.conf"), filepath.Join(root, "conf.d/b.conf")}},
		"dot pattern matches dots": {"conf.d/.*.conf", []string{filepath.Join(root, "conf.d/.hidden.conf")}},
		"sorted bytewise":          {"conf.d/a*/x.conf", []string{filepath.Join(root, "conf.d/a-b/x.conf"), filepath.Join(root, "conf.d/a/x.conf")}},
		"no match":                 {"conf.d/*.missing", []string{}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := IncludeFiles(tc.value, root)
			if err != nil {
				t.Fatalf("IncludeFiles: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIncludeFilesRefusesPatternsGlobReadsDifferently(t *testing.T) {
	for _, value := range []string{"conf.d/[ab].conf", "conf.d/[!a].conf", `conf.d/\*.conf`, "conf.d/?.conf", "conf.d/a?.conf"} {
		if _, err := IncludeFiles(value, "/etc/nginx"); err == nil {
			t.Errorf("expected %q to be refused", value)
		}
	}
}

func TestIncludeFilesRefusesPathsGoWouldClean(t *testing.T) {
	for _, value := range []string{"", "conf.d/", "/etc/nginx/conf.d/", "link/../mime.types", "./mime.types", "conf.d//a.conf", "/etc//nginx/*.conf", "/etc/nginx/conf.d/../x.conf"} {
		if _, err := IncludeFiles(value, "/etc/nginx"); err == nil {
			t.Errorf("expected %q to be refused", value)
		}
	}

	for _, value := range []string{"mime.types", "/etc/nginx/mime.types", "conf.d/*.conf"} {
		if _, err := IncludeFiles(value, "/etc/nginx"); err != nil {
			t.Errorf("expected %q to be accepted, got %v", value, err)
		}
	}
}

// legacyIncludeFiles is IncludeFiles as it was before IncludeFilesFS, kept to check that both read the same files
func legacyIncludeFiles(value string, confRoot string) ([]string, error) {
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
		return nil, err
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

func TestIncludeFilesFSMatchesTheOSGlob(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"conf.d/b.conf", "conf.d/a.conf", "conf.d/.hidden.conf", "conf.d/a-b/x.conf", "conf.d/a/x.conf", ".dot/x.conf", "real/y.conf", "real/.z.conf"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]string{
		"conf.d/link.conf":     filepath.Join(root, "real/y.conf"),
		"conf.d/dangling.conf": filepath.Join(root, "missing.conf"),
		"linkdir":              filepath.Join(root, "real"),
		"conf.d/loop.conf":     filepath.Join(root, "conf.d/loop.conf"),
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(root, "conf.d/pipe.conf"), 0o644); err != nil {
		t.Fatal(err)
	}

	values := []string{
		"conf.d/*.conf", "conf.d/.*.conf", "conf.d/a*/x.conf", "conf.d/*", "*/x.conf", ".*/x.conf", "linkdir/*.conf",
		"linkdir/.*", "*/*.conf", "missing/*.conf", "conf.d/a.conf", "conf.d/missing.conf",
		filepath.Join(root, "conf.d/*.conf"), "conf.d/[ab].conf", "conf.d/?.conf", "conf.d//a.conf", "conf.d/../a.conf", "conf.d/",
	}
	for _, value := range values {
		want, wantErr := legacyIncludeFiles(value, root)
		got, gotErr := IncludeFiles(value, root)
		if (wantErr == nil) != (gotErr == nil) {
			t.Errorf("%q: errors differ: legacy %v, fs %v", value, wantErr, gotErr)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", value, got, want)
		}
	}
}

func TestIncludeFilesFSReadsTheGivenFilesystem(t *testing.T) {
	fsys := fstest.MapFS{
		"etc/nginx/conf.d/a.conf":       {},
		"etc/nginx/conf.d/b.conf":       {},
		"etc/nginx/conf.d/.hidden.conf": {},
	}

	got, err := IncludeFilesFS(fsys, "conf.d/*.conf", "/etc/nginx")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/etc/nginx/conf.d/a.conf", "/etc/nginx/conf.d/b.conf"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	if _, err := IncludeFilesFS(fsys, "conf.d/*.conf", "etc/nginx"); err == nil {
		t.Error("expected a relative conf root to be refused")
	}
}

func TestFSPath(t *testing.T) {
	cases := map[string]string{"/etc/nginx/nginx.conf": "etc/nginx/nginx.conf", "/": "."}
	for in, want := range cases {
		got, err := FSPath(in)
		if err != nil || got != want {
			t.Errorf("FSPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"/etc/../x", "/etc//x", "/etc/x/"} {
		if _, err := FSPath(in); err == nil {
			t.Errorf("expected FSPath(%q) to be refused", in)
		}
	}
}
