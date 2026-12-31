package nginxconfig

import (
	"errors"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The tests in this file run the nginx binary and compare what it reads with what Parse reads.
// They only run when NGINX_DIFFERENTIAL is set, and the Lua test also needs NGINX_LUA_MODULE set to
// an nginx include pattern for the configs that load lua-nginx-module and what it needs, such as /etc/nginx/modules-enabled/*.conf.
// Relative module paths resolve against NGINX_MODULES_PATH, by default /usr/lib/nginx/modules

// differentialCases returns how many random cases to run, from NGINX_DIFFERENTIAL_CASES or a default
func differentialCases() int {
	if count, err := strconv.Atoi(os.Getenv("NGINX_DIFFERENTIAL_CASES")); err == nil && count > 0 {
		return count
	}
	return 2000
}

// nginxBinary returns the nginx binary to test against, skipping the test when differential tests are off
func nginxBinary(t *testing.T) string {
	t.Helper()
	if os.Getenv("NGINX_DIFFERENTIAL") == "" {
		t.Skip("NGINX_DIFFERENTIAL is not set")
	}

	name := os.Getenv("NGINX_BINARY")
	if name == "" {
		name = "nginx"
	}

	path, err := exec.LookPath(name)
	if err != nil {
		t.Fatalf("nginx is not installed: %v", err)
	}
	return path
}

// nginxSupportsErrorLogFlag returns whether nginx accepts -e, which nginx 1.19.5 added, by reading its help text
func nginxSupportsErrorLogFlag(nginx string) bool {
	output, _ := exec.Command(nginx, "-h").CombinedOutput()
	return strings.Contains(string(output), "-e filename")
}

// runNginxTest runs nginx -t on a config and returns its first error message and line
func runNginxTest(t *testing.T, nginx string, dir string, config string) (string, int) {
	t.Helper()
	path := filepath.Join(dir, "test.conf")
	if err := os.WriteFile(path, []byte(config), 0644); err != nil {
		t.Fatal(err)
	}

	args := []string{"-t", "-q", "-p", dir, "-c", path}
	if nginxSupportsErrorLogFlag(nginx) {
		args = append(args, "-e", "/dev/null")
	}
	output, err := exec.Command(nginx, args...).CombinedOutput()
	pattern := regexp.MustCompile(`(?s)\[(?:emerg|error)\] (.*?) in ` + regexp.QuoteMeta(path) + `:(\d+)\n`)
	match := pattern.FindStringSubmatch(string(output))
	if match == nil {
		var exitErr *exec.ExitError
		if err != nil && !(errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && (strings.Contains(string(output), "[emerg]") || strings.Contains(string(output), "[error]"))) {
			t.Fatalf("nginx -t failed without a config error to compare: %v\n%s", err, output)
		}
		if err != nil {
			t.Fatalf("nginx -t reported an error outside %s:\n%s", path, output)
		}
		return "", 0
	}

	line, _ := strconv.Atoi(match[2])
	return match[1], line
}

// soupPieces are the fragments random configs are built from: every byte nginx's tokenizer treats specially, and directive names
var soupPieces = []string{
	"charset_types", "charset_types", "charset_types", "\"charset_types\"", "probe_soup",
	" ", " ", "\t", "\n", "\r", ";", ";", "{", "}", "\"", "'", "\\", "$", "${", "#", "(", ")", "a", "b", "x",
}

// randomSoup returns a random string of soupPieces
func randomSoup(random *rand.Rand) string {
	var soup strings.Builder
	for i := 0; i < 4+random.Intn(40); i++ {
		soup.WriteString(soupPieces[random.Intn(len(soupPieces))])
	}
	return soup.String()
}

// soupPrefix is the start of every soup config, which leaves the soup inside the http block
func soupPrefix(dir string) string {
	return "pid " + filepath.Join(dir, "nginx.pid") + ";\nevents {}\nhttp {\n"
}

// soupSuffix ends every soup config with a directive nginx does not know, so a config that reads cleanly fails on it
const soupSuffix = "\ncharset_types a;\nprobe_after_soup;\n}\n"

// predictSoup reads a soup config the way nginx handles it statement by statement, and returns which error nginx should report first and on which line:
// "syntax" for an error reading tokens, "directive" for a directive nginx refuses, and "probe" when every soup statement is accepted
func predictSoup(config string) (string, int) {
	p := &parser{data: []byte(config), file: "test.conf", line: 1}
	stack := []string{}
	for {
		tokens, _, result, err := p.readToken()
		if err != nil {
			return "syntax", p.line
		}

		switch result {
		case fileDone:
			if len(stack) > 0 {
				return "syntax", p.line
			}
			return "none", 0
		case blockDone:
			if len(stack) == 0 {
				return "syntax", p.line
			}
			stack = stack[:len(stack)-1]
			continue
		}

		name := tokens[0].Value
		context := ""
		if len(stack) > 0 {
			context = stack[len(stack)-1]
		}

		switch {
		case context == "" && name == "pid" && result == statementDone && len(tokens) == 2:
		case context == "" && (name == "events" || name == "http") && result == blockStart && len(tokens) == 1:
			stack = append(stack, name)
		case context == "http" && name == "charset_types" && result == statementDone && len(tokens) > 1:
		case context == "http" && name == "probe_after_soup":
			return "probe", p.line
		default:
			return "directive", p.line
		}
	}
}

// classifyNginx sorts nginx's first error into the same kinds predictSoup returns
func classifyNginx(message string) string {
	switch {
	case message == "":
		return "none"
	case message == `unknown directive "probe_after_soup"`:
		return "probe"
	case strings.HasPrefix(message, "unknown directive"),
		strings.Contains(message, "is not allowed here"),
		strings.Contains(message, "invalid number of arguments"),
		strings.Contains(message, "is not terminated by"),
		strings.Contains(message, "has no opening"),
		strings.Contains(message, "is duplicate"):
		return "directive"
	default:
		return "syntax"
	}
}

func TestDifferentialTokens(t *testing.T) {
	nginx := nginxBinary(t)
	dir := t.TempDir()
	random := rand.New(rand.NewSource(1))

	for i := 0; i < differentialCases(); i++ {
		soup := randomSoup(random)
		config := soupPrefix(dir) + soup + soupSuffix
		wantKind, wantLine := predictSoup(config)
		message, line := runNginxTest(t, nginx, dir, config)
		gotKind := classifyNginx(message)

		if gotKind != wantKind || line != wantLine {
			t.Errorf("case %d: predicted %s on line %d, nginx reported %q on line %d for soup %q", i, wantKind, wantLine, message, line, soup)
		}
	}
}

// luaPieces are the fragments random Lua block bodies are built from: every byte lua-nginx-module's lexer treats specially
var luaPieces = []string{
	"{", "}", "[", "]", "=", "==", "-", "--", "\"", "'", "\\", "\n", " ", "a", "x", "[[", "]]", "--[[", "[=[", "]=]",
}

// randomLuaBody returns a random string of luaPieces
func randomLuaBody(random *rand.Rand) string {
	var body strings.Builder
	for i := 0; i < 2+random.Intn(30); i++ {
		body.WriteString(luaPieces[random.Intn(len(luaPieces))])
	}
	return body.String()
}

func TestDifferentialLuaBlocks(t *testing.T) {
	nginx := nginxBinary(t)
	module := os.Getenv("NGINX_LUA_MODULE")
	if module == "" {
		t.Skip("NGINX_LUA_MODULE is not set")
	}

	dir := t.TempDir()
	modules := os.Getenv("NGINX_MODULES_PATH")
	if modules == "" {
		modules = "/usr/lib/nginx/modules"
	}
	if err := os.Symlink(modules, filepath.Join(dir, "modules")); err != nil {
		t.Fatal(err)
	}

	bodies := []string{}
	for _, tc := range luaCases {
		bodies = append(bodies, tc.body)
	}

	random := rand.New(rand.NewSource(2))
	for i := 0; i < differentialCases(); i++ {
		bodies = append(bodies, randomLuaBody(random))
	}

	for i, body := range bodies {
		want := luaEnding(body)
		message, _ := runNginxTest(t, nginx, dir, luaConfig(dir, module, body))
		got := "early"
		switch {
		case message == `unknown directive "probe_after_body"`:
			got = "end"
		case strings.Contains(strings.ToLower(message), "lua code block"):
			got = "open"
		}

		if got != want {
			t.Errorf("case %d: predicted %s, nginx reported %q for body %q", i, want, message, body)
		}
	}
}
