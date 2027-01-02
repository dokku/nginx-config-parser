package nginxconfig

import (
	"errors"
	"fmt"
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
// "syntax" for an error reading tokens, "directive" for a directive nginx refuses, and "probe" when every soup statement is accepted.
// bufSize is the read buffer size to simulate, or zero for the default lexer, and the message is the one the parser gives for a syntax error
func predictSoup(config string, bufSize int) (string, int, string) {
	p := &parser{data: []byte(config), file: "test.conf", line: 1, bufSize: bufSize}
	stack := []string{}
	for {
		tokens, _, result, err := p.readToken()
		if err != nil {
			return "syntax", p.line, err.Error()
		}

		switch result {
		case fileDone:
			if len(stack) > 0 {
				return "syntax", p.line, `unexpected end of file, expecting "}"`
			}
			return "none", 0, ""
		case blockDone:
			if len(stack) == 0 {
				return "syntax", p.line, `unexpected "}"`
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
			return "probe", p.line, ""
		default:
			return "directive", p.line, ""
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
		wantKind, wantLine, _ := predictSoup(config, 0)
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

// readBufferRun returns a run of one byte for a read buffer case, as long as a multiple of half of nginx's read buffer,
// give or take a few bytes, or short
func readBufferRun(random *rand.Rand, runs string) string {
	length := random.Intn(8)
	if random.Intn(2) == 0 {
		length = max(0, (1+random.Intn(3))*NginxReadBufferSize/2+random.Intn(13)-6)
	}
	return strings.Repeat(string(runs[random.Intn(len(runs))]), length)
}

// readBufferPadding returns comment lines and blank space that move what follows to a random place in nginx's read buffer
func readBufferPadding(random *rand.Rand) string {
	var padding strings.Builder
	for i := 0; i < random.Intn(4); i++ {
		padding.WriteString("# " + strings.Repeat("p", random.Intn(NginxReadBufferSize)) + "\n")
	}
	padding.WriteString(strings.Repeat(" ", random.Intn(NginxReadBufferSize/2)))
	return padding.String()
}

// readBufferTokenCase returns a soup config with parameters, quoted parameters and comments that end near a buffer boundary
func readBufferTokenCase(random *rand.Rand, dir string) string {
	var soup strings.Builder
	soup.WriteString(readBufferPadding(random))
	for i := 0; i < 1+random.Intn(3); i++ {
		soup.WriteString("charset_types ")
		for j := 0; j < 1+random.Intn(3); j++ {
			run := readBufferRun(random, "x")
			switch random.Intn(5) {
			case 0:
				soup.WriteString("\"" + run + "\"")
			case 1:
				soup.WriteString("'" + run + "'")
			case 2:
				soup.WriteString("#" + run + "\n")
			default:
				soup.WriteString(run)
			}
			soup.WriteString([]string{" ", "\n", "\r\n", "\t", ""}[random.Intn(5)])
		}
		soup.WriteString([]string{";", " a;", "\n;", ";\n"}[random.Intn(4)])
	}
	return soupPrefix(dir) + soup.String() + soupSuffix
}

// readBufferLuaCase returns a config with a Lua block whose strings, comments, long brackets and stretches of code
// reach past half of nginx's read buffer, placed at a random point in the buffer
func readBufferLuaCase(random *rand.Rand, dir string, module string) string {
	var body strings.Builder
	for i := 0; i < 1+random.Intn(12); i++ {
		switch random.Intn(8) {
		case 0:
			body.WriteString("\"" + readBufferRun(random, "x{}'\n") + []string{"\"", "", "\\\n"}[random.Intn(3)])
		case 1:
			body.WriteString("'" + readBufferRun(random, "x{}\"\n") + []string{"'", ""}[random.Intn(2)])
		case 2:
			body.WriteString([]string{"[[", "[=[", "--[[", "--[==["}[random.Intn(4)] + readBufferRun(random, "x{}\n") + []string{"]]", "]=]", "]==]", ""}[random.Intn(4)])
		case 3:
			body.WriteString("--" + readBufferRun(random, "x{}\"") + []string{"\n", "\r\n", ""}[random.Intn(3)])
		case 4:
			body.WriteString(readBufferRun(random, "x\n "))
		case 5:
			body.WriteString("\r\n")
		default:
			body.WriteString(luaPieces[random.Intn(len(luaPieces))])
		}
	}
	return fmt.Sprintf("include %s;\npid %s;\nevents {}\nhttp {\nserver {\nlisten 127.0.0.1:61999;\nlocation / {\n%scontent_by_lua_block {%s}\nlimit_except GET { deny all; }\nprobe_after_body;\n}\n}\n}\n",
		module, filepath.Join(dir, "nginx.pid"), readBufferPadding(random), body.String())
}

// predictLuaConfig reads a config from readBufferLuaCase in the read buffer mode the way nginx handles it statement by
// statement, and returns which error nginx should report first, on which line, and the parser's message for a syntax error.
// nginx names the line a statement ends on, and refuses an empty Lua block as having no runnable Lua code
func predictLuaConfig(config string) (string, int, string) {
	p := &parser{data: []byte(config), file: "test.conf", line: 1, maxDepth: 1 << 30, bufSize: NginxReadBufferSize}
	stack := []string{}
	seen := map[string]bool{}
	for {
		tokens, _, result, err := p.readToken()
		if err != nil {
			return "syntax", p.line, err.Error()
		}

		switch result {
		case fileDone:
			if len(stack) > 0 {
				return "syntax", p.line, `unexpected end of file, expecting "}"`
			}
			return "none", 0, ""
		case blockDone:
			if len(stack) == 0 {
				return "syntax", p.line, `unexpected "}"`
			}
			stack = stack[:len(stack)-1]
			continue
		}

		name := tokens[0].Value
		if name == "probe_after_body" {
			return "probe", p.line, ""
		}

		context := ""
		if len(stack) > 0 {
			context = stack[len(stack)-1]
		}
		args := []string{}
		for _, token := range tokens[1:] {
			args = append(args, token.Value)
		}
		block := result == blockStart
		allowed := false
		switch context + " " + name {
		case " include", " pid":
			allowed = !block && len(args) == 1 && !seen[name]
		case " events", " http", "http server":
			allowed = block && len(args) == 0 && !seen[name]
		case "server listen":
			allowed = !block && len(args) == 1 && args[0] == "127.0.0.1:61999" && !seen[name]
		case "server location":
			allowed = block && len(args) == 1 && args[0] == "/" && !seen[name]
		case "location content_by_lua_block":
			allowed = block && len(args) == 0 && !seen[name]
		case "location limit_except":
			allowed = block && len(args) == 1 && args[0] == "GET" && !seen[name]
		case "limit_except deny":
			allowed = !block && len(args) == 1 && args[0] == "all"
		}
		if !allowed {
			return "directive", p.line, ""
		}
		seen[name] = true

		if !block {
			continue
		}
		if IsLuaBlockDirective(name) {
			bodyStart := p.pos
			if err := p.skipLuaBlockExact(); err != nil {
				return "syntax", p.line, err.Error()
			}
			if p.pos-bodyStart == 1 {
				return "directive", p.line, ""
			}
			continue
		}
		stack = append(stack, name)
	}
}

// compareReadBufferCase fails the test when nginx reports a different first error for a config than predicted
func compareReadBufferCase(t *testing.T, i int, nginx string, dir string, config string, wantKind string, wantLine int, wantMessage string) {
	t.Helper()
	message, line := runNginxTest(t, nginx, dir, config)
	gotKind := classifyNginx(message)
	switch {
	case message == `unknown directive "probe_after_body"`:
		gotKind = "probe"
	case strings.Contains(message, "no runnable Lua code"):
		gotKind = "directive"
	}
	if gotKind != wantKind || line != wantLine || (wantKind == "syntax" && message != wantMessage) {
		t.Errorf("case %d: predicted %s %q on line %d, nginx reported %q on line %d for config %q", i, wantKind, wantMessage, wantLine, message, line, config)
		if failures := os.Getenv("NGINX_DIFFERENTIAL_FAILURES"); failures != "" {
			_ = os.WriteFile(filepath.Join(failures, fmt.Sprintf("case-%d.conf", i)), []byte(config), 0644)
		}
	}
}

// TestDifferentialReadBuffer compares the read buffer mode with nginx on configs whose parameters, comments and Lua
// blocks end near the places nginx refills its read buffer, comparing the line and, for errors reading the file, the message
func TestDifferentialReadBuffer(t *testing.T) {
	nginx := nginxBinary(t)
	dir := t.TempDir()
	module := os.Getenv("NGINX_LUA_MODULE")
	if module != "" {
		modules := os.Getenv("NGINX_MODULES_PATH")
		if modules == "" {
			modules = "/usr/lib/nginx/modules"
		}
		if err := os.Symlink(modules, filepath.Join(dir, "modules")); err != nil {
			t.Fatal(err)
		}
	}

	random := rand.New(rand.NewSource(4))
	outcomes := map[string]int{}
	for i := 0; i < differentialCases(); i++ {
		config, kind, line, message := "", "", 0, ""
		if module == "" || random.Intn(3) == 0 {
			config = readBufferTokenCase(random, dir)
			kind, line, message = predictSoup(config, NginxReadBufferSize)
		} else {
			config = readBufferLuaCase(random, dir, module)
			kind, line, message = predictLuaConfig(config)
		}
		compareReadBufferCase(t, i, nginx, dir, config, kind, line, message)
		outcomes[kind+" "+strings.SplitN(message, `"`, 2)[0]]++
		if _, err := Parse([]byte(config), "test.conf"); kind == "probe" && err != nil {
			outcomes["probe refused by the default lexer"]++
		}
	}
	t.Logf("predicted outcomes: %v", outcomes)
}
