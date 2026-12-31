package nginxconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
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
