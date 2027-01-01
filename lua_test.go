package nginxconfig

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// luaCases are Lua block bodies with where lua-nginx-module ends them, checked against nginx 1.24 with the Ubuntu lua module:
// "end" when the body ends at the brace after it, "open" when the lexer reaches the end of the file inside it, and "early" otherwise
var luaCases = map[string]struct {
	body string
	want string
}{
	"long comment holding a brace on the next line": {" --[[ x\n { ]] ", "end"},
	"long comment ended by its own level":           {" --[==[ x\n { ]] ]==] ", "end"},
	"string holding a brace":                        {` local s = "a { b" `, "end"},
	"single quoted string holding a brace":          {` local s = 'a { b' `, "end"},
	"escaped quote inside a string":                 {` local s = "a \" {" `, "end"},
	"line comment holding a brace":                  {" -- { comment\n ", "end"},
	"long string with a shorter closer inside":      {" local s = [==[ { ]=] ]==] ", "end"},
	"dash bracket without a second bracket":         {" --[x {\n ", "end"},
	"long comment opener inside a string":           {` x = "--[[" {} `, "end"},
	"quote inside a long string":                    {` x = [[ " ]] { } `, "end"},
	"string with a raw newline is not a string":     {" local s = \"a {\n b\" ", "early"},
	"backslash newline ends a string match":         {" local s = \"a \\\n {\" ", "early"},
	"unclosed long string":                          {" local s = [[ { ", "open"},
	"long comment closed before a brace":            {" --[[ {\n ]] }", "early"},
	"bare closing brace":                            {" } ", "early"},
}

// luaConfig places a Lua block body where an early end leaves limit_except outside its location, so nginx reports a different error
func luaConfig(dir string, modules string, body string) string {
	return fmt.Sprintf("include %s;\npid %s;\nevents {}\nhttp {\nserver {\nlisten 127.0.0.1:61999;\nlocation / {\ncontent_by_lua_block {%s}\nlimit_except GET { deny all; }\nprobe_after_body;\n}\n}\n}\n",
		modules, filepath.Join(dir, "nginx.pid"), body)
}

// luaEnding parses a Lua block body in luaConfig and reports where the parser ends it:
// "end" when the location holds exactly the Lua block, limit_except and the probe, "open" when the Lua lexer reaches the end of the file, and "early" otherwise
func luaEnding(body string) string {
	statements, err := Parse([]byte(luaConfig("/tmp", "modules.conf", body)), "test.conf")
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "lua code block") {
			return "open"
		}
		return "early"
	}

	if len(statements) != 4 || statements[3].Name() != "http" || len(statements[3].Block) != 1 {
		return "early"
	}

	server := statements[3].Block[0]
	if server.Name() != "server" || len(server.Block) != 2 {
		return "early"
	}

	location := server.Block[1]
	if location.Name() != "location" || len(location.Block) != 3 {
		return "early"
	}

	block := location.Block
	if !block[0].IsLuaBlock || block[1].Name() != "limit_except" || block[2].Name() != "probe_after_body" {
		return "early"
	}

	return "end"
}

func TestLuaBlockEndsWhereTheModuleEndsIt(t *testing.T) {
	for name, tc := range luaCases {
		t.Run(name, func(t *testing.T) {
			if got := luaEnding(tc.body); got != tc.want {
				t.Errorf("got %s, want %s for %q", got, tc.want, tc.body)
			}
		})
	}
}

func TestLuaBlockIsNotParsedAsDirectives(t *testing.T) {
	statements, err := Parse([]byte("content_by_lua_block { error_log /x; ngx.say(\"}\") }\nset $a b;\n"), "test.conf")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if len(statements) != 2 || !statements[0].IsLuaBlock || statements[0].Block != nil || statements[1].Name() != "set" {
		t.Errorf("got %q", names(statements, 0))
	}
}

func TestLuaBlockRefusesStepsPastTheReadBuffer(t *testing.T) {
	long := strings.Repeat("x", luaBlockWindow+1)
	cases := map[string]string{
		"long line comment": "-- " + long + "\n",
		"long string":       `"` + long + `"`,
		"long code":         long,
		"long long string":  "[[" + long + "]]",
	}

	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte("content_by_lua_block {"+body+"}\n"), "test.conf"); err == nil {
				t.Errorf("expected a body with a %d byte step to be refused", luaBlockWindow+1)
			}
		})
	}

	short := strings.Repeat("x = 'a'\n", 1000)
	if _, err := Parse([]byte("content_by_lua_block {"+short+"}\n"), "test.conf"); err != nil {
		t.Errorf("expected a long body made of short steps to parse: %v", err)
	}
}

func TestLuaBlockManyLongStringsParseQuickly(t *testing.T) {
	body := strings.Repeat("x = [==[ab]==]\n", 20000)
	if _, err := Parse([]byte("content_by_lua_block {"+body+"}\n"), "test.conf"); err != nil {
		t.Fatalf("expected many short long strings to parse: %v", err)
	}

	unclosed := "x = [==[" + strings.Repeat("a", luaBlockWindow*4)
	if _, err := Parse([]byte("content_by_lua_block {"+unclosed+"}\n"), "test.conf"); err == nil {
		t.Fatal("expected a long string with no closer inside the window to be refused")
	}
}

func TestLuaBlockUnclosedShortStringsParseQuickly(t *testing.T) {
	patterns := map[string]string{
		"double quoted": `"` + `\"`,
		"single quoted": `'` + `\'`,
	}

	for name, pattern := range patterns {
		for _, size := range []int{1 << 20, 16 << 20} {
			t.Run(fmt.Sprintf("%s %d bytes", name, size), func(t *testing.T) {
				body := pattern[:1] + strings.Repeat(pattern[1:], size/2)
				started := time.Now()
				_, err := Parse([]byte("content_by_lua_block { "+body), "test.conf")
				if elapsed := time.Since(started); elapsed > 5*time.Second {
					t.Errorf("expected an unclosed string of %d bytes to be refused quickly, took %s", size, elapsed)
				}
				if err == nil || !strings.Contains(err.Error(), "longer than") {
					t.Errorf("expected an unclosed string of %d bytes to be refused as too long, got %v", size, err)
				}
			})
		}
	}
}

// TestLuaBlockRefusesAQuoteStillOpenAtTheWindowEnd checks that a quote still open 2048 bytes after the search started is refused.
// lua-nginx-module accepts these bodies, since the quote is not closed before the newline and it skips the quote and counts the braces,
// but the parser cannot tell an unclosed quote from a long string within the window, so it refuses the stretch
func TestLuaBlockRefusesAQuoteStillOpenAtTheWindowEnd(t *testing.T) {
	cases := map[string]string{
		"braces then a newline":             `"` + strings.Repeat("{", luaBlockWindow*2) + "\n" + strings.Repeat("}", luaBlockWindow*2),
		"newline just past the window":      `"` + strings.Repeat("{", luaBlockWindow) + "\n" + strings.Repeat("}", luaBlockWindow),
		"backslash as the last window byte": `"` + strings.Repeat("{", luaBlockWindow-1) + "\\\n" + strings.Repeat("}", luaBlockWindow-1),
	}

	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte("content_by_lua_block {"+body+"}\n"), "test.conf")
			if err == nil || !strings.Contains(err.Error(), "longer than") {
				t.Errorf("expected a quote still open at the end of the window to be refused as too long, got %v", err)
			}
		})
	}

	inside := `"` + strings.Repeat("{", luaBlockWindow-1) + "\n" + strings.Repeat("}", luaBlockWindow-1)
	if _, err := Parse([]byte("content_by_lua_block {"+inside+"}\n"), "test.conf"); err != nil {
		t.Errorf("expected a quote left open by a newline as the last window byte to be skipped as nginx does: %v", err)
	}
}

func TestLuaBlockRefusesALongBracketPastTheReadBuffer(t *testing.T) {
	code := strings.Repeat("x", luaBlockWindow*2)
	for _, long := range []string{"[[a]]", "--[==[a]==]"} {
		_, err := Parse([]byte("content_by_lua_block { "+code+long+" }\n"), "test.conf")
		if err == nil || !strings.Contains(err.Error(), "longer than") {
			t.Errorf("expected %q after a stretch longer than the read buffer to be refused, got %v", long, err)
		}
	}
}
