package nginxconfig

import (
	"errors"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// exactOptions returns options for the read buffer mode with a buffer of size bytes, with a depth limit high enough
// that the reference, which has none, reads the same statements
func exactOptions(size int) ParseOptions {
	return ParseOptions{ReadBufferSize: size, MaxDepth: 1 << 30}
}

// exactPieces are the fragments random configs for the read buffer mode are built from: the bytes both tokenizers treat
// specially, the Lua block directive, and long stretches that reach past the buffer
var exactPieces = []string{
	"a", "b", " ", "\t", "\n", "\r\n", ";", "{", "}", "\"", "'", "\\", "$", "${", "#", "(", ")", "[", "]", "=", "-", "--",
	"[[", "]]", "[=[", "]=]", "--[[", "content_by_lua_block {", "content_by_lua_block {", "x;\n",
}

// randomExactConfig returns a random config, with long runs of one byte whose length is near a multiple of half of size
func randomExactConfig(random *rand.Rand, size int) string {
	var config strings.Builder
	for i := 0; i < 1+random.Intn(40); i++ {
		if random.Intn(6) == 0 {
			length := max(0, (1+random.Intn(4))*size/2+random.Intn(9)-4)
			runs := "x\"'{}-[=\n "
			config.WriteString(strings.Repeat(string(runs[random.Intn(len(runs))]), length))
			continue
		}
		config.WriteString(exactPieces[random.Intn(len(exactPieces))])
	}
	return config.String()
}

// checkAgainstReference fails the test when the read buffer mode reads a config differently from the reference
func checkAgainstReference(t *testing.T, data []byte, size int) {
	t.Helper()
	statements, err := ParseWithOptions(data, "test.conf", exactOptions(size))
	got := traceStatements(statements, err)
	want := referenceTrace(data, "test.conf", size)
	if got != want {
		t.Fatalf("buffer of %d bytes, config %q:\ngot  %s\nwant %s", size, data, got, want)
	}
}

// stringRefillPieces are the fragments of random Lua bodies for small buffers, made to leave a string open at the end of
// one buffer with a quote escaped inside it, and to close it after the refill
var stringRefillPieces = []string{"'", "\\'", "{", "}", "x", "xxxx", "\n", " "}

func TestReadBufferMatchesTheReference(t *testing.T) {
	random := rand.New(rand.NewSource(3))
	for i := 0; i < 20000; i++ {
		size := []int{2, 3, 7, 8, 16, 31, 64, 100, NginxReadBufferSize}[random.Intn(9)]
		checkAgainstReference(t, []byte(randomExactConfig(random, size)), size)
	}

	for i := 0; i < 100000; i++ {
		size := 4 + random.Intn(40)
		var config strings.Builder
		config.WriteString("l_by_lua_block {")
		for j := 0; j < 4+random.Intn(60); j++ {
			config.WriteString(stringRefillPieces[random.Intn(len(stringRefillPieces))])
		}
		config.WriteString("\n}\n")
		checkAgainstReference(t, []byte(config.String()), size)
	}
}

// TestReadBufferRescansStringsAfterARefill checks strings left open at the end of one buffer with an escaped quote in
// them, which close once the buffer is refilled. A scan that ran out of data only holds until the buffer end moves, so
// the escaped quote must be scanned again as the start of a string after the refill
func TestReadBufferRescansStringsAfterARefill(t *testing.T) {
	cases := []struct {
		size   int
		config string
		want   string
	}{
		{37, "l_by_lua_block {x'xxxx\nxxxx'{xxxx\\' {''}\n}\n", ""},
		{33, "l_by_lua_block {x\\'{\\'}xxxx}}xxxx  \\'{}{' \n}\n", "test.conf:1: unexpected end of file, expecting terminating characters for lua code block"},
		{16, "l_by_lua_block {'{\n\nx{'x {}\\' a}}'\n}\n", "test.conf:3: unexpected end of file, expecting terminating characters for lua code block"},
	}

	for _, tc := range cases {
		_, err := ParseWithOptions([]byte(tc.config), "test.conf", ParseOptions{ReadBufferSize: tc.size})
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != tc.want {
			t.Errorf("buffer of %d bytes, config %q: got %q, want %q", tc.size, tc.config, got, tc.want)
		}
		checkAgainstReference(t, []byte(tc.config), tc.size)
	}
}

func TestReadBufferRefusesParametersWhereNginxDoes(t *testing.T) {
	cases := []struct {
		name   string
		config string
		want   string
	}{
		{"bare parameter that fits", "a " + strings.Repeat("x", 4095) + ";\n", ""},
		{"bare parameter that fills the buffer", "a " + strings.Repeat("x", 4096) + ";\n", `test.conf:1: too long parameter "xxxxxxxxxx..." started`},
		{"bare parameter ended by a space", "a " + strings.Repeat("x", 4094) + " b;\n", ""},
		{"bare parameter whose space fills the buffer", "a " + strings.Repeat("x", 4095) + " b;\n", `test.conf:1: too long parameter "xxxxxxxxxx..." started`},
		{"quoted parameter that fits", "a \"" + strings.Repeat("x", 4094) + "\";\n", ""},
		{"quoted parameter whose end fills the buffer", "a \"" + strings.Repeat("x", 4095) + "\";\n", `test.conf:1: too long parameter "xxxxxxxxxx..." started`},
		{"quoted parameter that fills the buffer", "a\n\"" + strings.Repeat("x", 4096) + "\";\n", `test.conf:2: too long parameter, probably missing terminating """ character`},
		{"single quoted parameter that fills the buffer", "a '" + strings.Repeat("x", 4096) + "';\n", `test.conf:1: too long parameter, probably missing terminating "'" character`},
		{"comment that fits", "# " + strings.Repeat("x", 4093) + "\na;\n", ""},
		{"comment that fills the buffer", "a;\n# " + strings.Repeat("x", 4094) + "\na;\n", `test.conf:2: too long parameter "# xxxxxxxx..." started`},
		{"comment that fills the buffer at the end of the file", "# " + strings.Repeat("x", 4094), ""},
		{"parameter that fills the buffer at the end of the file", "a " + strings.Repeat("x", 4096), `test.conf:1: unexpected end of file, expecting ";" or "}"`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseWithOptions([]byte(tc.config), "test.conf", ParseOptions{ReadBufferSize: NginxReadBufferSize})
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			checkAgainstReference(t, []byte(tc.config), NginxReadBufferSize)
		})
	}
}

func TestReadBufferAcceptsLuaBlocksTheDefaultRefuses(t *testing.T) {
	padding := "# " + strings.Repeat("p", 3000) + "\n"
	cases := map[string]string{
		"quote open past the window then braces":  padding + "content_by_lua_block {\n\"" + strings.Repeat("{", 3000) + "\n" + strings.Repeat("}", 3000) + "}\nx;\n",
		"long string longer than half the buffer": padding + "content_by_lua_block {\nlocal s = [[" + strings.Repeat("a", 3000) + "]]\n}\nx;\n",
		"code longer than half the buffer":        padding + "content_by_lua_block {\n" + strings.Repeat("a", 3000) + "\n}\nx;\n",
	}

	for name, config := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(config), "test.conf"); err == nil {
				t.Fatal("expected the default lexer to refuse the body")
			}
			statements, err := ParseWithOptions([]byte(config), "test.conf", ParseOptions{ReadBufferSize: NginxReadBufferSize})
			if err != nil {
				t.Fatalf("expected the read buffer mode to accept the body: %v", err)
			}
			if len(statements) != 2 || !statements[0].IsLuaBlock || statements[1].Name() != "x" {
				t.Errorf("got %q", names(statements, 0))
			}
			checkAgainstReference(t, []byte(config), NginxReadBufferSize)
		})
	}
}

func TestReadBufferSkipsUnmatchedBytesAsTheModuleDoes(t *testing.T) {
	// Nothing in the buffer after the brace matches a Lua token, so the module skips to the bytes it reads next without
	// counting the 2017 newlines it skipped, and OpenResty reports the unknown directive x on line 2046 as on line 29
	config := "events {}\nhttp {\nserver {\nlocation / {\ncontent_by_lua_block {" + strings.Repeat("a\n", 2040) + "}\nx;\n}\n}\n}\n"
	checkAgainstReference(t, []byte(config), NginxReadBufferSize)

	statements, err := ParseWithOptions([]byte(config), "test.conf", ParseOptions{ReadBufferSize: NginxReadBufferSize})
	if err != nil {
		t.Fatal(err)
	}
	location := statements[1].Block[0].Block[0].Block
	if len(location) != 2 || !location[0].IsLuaBlock || location[1].Name() != "x" || location[1].Line != 29 {
		t.Fatalf("expected the Lua block and x on line 29, got %q", names(statements, 0))
	}
}

func TestReadBufferKeepsTheLimits(t *testing.T) {
	options := ParseOptions{ReadBufferSize: NginxReadBufferSize, MaxStatements: 3}
	_, err := ParseWithOptions([]byte("a;\nb { content_by_lua_block { } }\nc;\nd;\n"), "test.conf", options)
	if !errors.Is(err, ErrTooManyStatements) {
		t.Errorf("expected the statement limit to hold, got %v", err)
	}

	options = ParseOptions{ReadBufferSize: NginxReadBufferSize, MaxStatementTokens: 2}
	_, err = ParseWithOptions([]byte("a b c;\n"), "test.conf", options)
	if !errors.Is(err, ErrTooManyTokens) {
		t.Errorf("expected the token limit to hold, got %v", err)
	}

	options = ParseOptions{ReadBufferSize: NginxReadBufferSize, MaxDepth: 2}
	_, err = ParseWithOptions([]byte(nestedConfig(3, "b;\n")), "test.conf", options)
	if err == nil || err.Error() != "test.conf:3: blocks nested more than 2 deep" {
		t.Errorf("expected the depth limit to hold, got %v", err)
	}
}

// readBufferWorstCases returns 16 MiB configs that make the read buffer mode do the most work per byte, most of them read
// to the end without an error
func readBufferWorstCases() map[string]string {
	size := 16 << 20
	lua := func(body string) string {
		return "content_by_lua_block {" + body + "\n}\n"
	}
	return map[string]string{
		"quote open to the window end": lua("\"" + strings.Repeat(`{}\"`, size/4)),
		"lines of escaped quotes":      lua(strings.Repeat("x=\""+strings.Repeat(`\"`, 1000)+"\n{}\n", size/2006)),
		"short strings":                lua(strings.Repeat("\"a\"{}'b'\n", size/10)),
		"braces":                       lua(strings.Repeat("{}", size/2)),
		"line comments":                lua(strings.Repeat("--"+strings.Repeat("x", 2000)+"\n", size/2003)),
		"long strings near the window": lua(strings.Repeat("[==["+strings.Repeat("x", 2030)+"]==]", size/2038)),
		"open long brackets":           lua(strings.Repeat("[=x{}", size/5)),
		"lua blocks":                   strings.Repeat("content_by_lua_block { } ", size/25),
		"parameters near the buffer":   strings.Repeat("a "+strings.Repeat("x", 4000)+";\n", size/4004),
		"comments near the buffer":     strings.Repeat("#"+strings.Repeat("x", 4000)+"\n", size/4002),
		"short parameters":             strings.Repeat("a b;", size/4),
		"quoted parameters":            strings.Repeat("a \"\\\"\";", size/8),
	}
}

func TestReadBufferStaysLinear(t *testing.T) {
	limit := 5 * time.Second
	if raceEnabled {
		limit = 60 * time.Second
	}
	for name, config := range readBufferWorstCases() {
		t.Run(name, func(t *testing.T) {
			data := []byte(config)
			started := time.Now()
			_, err := ParseWithOptions(data, "test.conf", ParseOptions{ReadBufferSize: NginxReadBufferSize})
			elapsed := time.Since(started)
			t.Logf("%d bytes in %s, %v", len(data), elapsed, err)
			if elapsed > limit {
				t.Errorf("expected %d bytes to be read quickly, took %s", len(data), elapsed)
			}
		})
	}
}

// exactLimitErrors are the parts of the default lexer's errors for steps it refuses because their outcome could depend on
// the read buffer, and for Lua blocks, whose errors the read buffer mode reports on nginx's line instead
var exactLimitErrors = []string{"longer than", "lua code block", "Lua code block"}

func FuzzReadBuffer(f *testing.F) {
	f.Add([]byte("http { server { content_by_lua_block { ngx.say('}') } } }\n"), uint16(0))
	f.Add([]byte("l_by_lua_block {\"aaaaaaaaaaaaaaaa\"}\n}\n"), uint16(16))
	f.Add([]byte("a \"xxxxxxxx\" b;\n# comment\n"), uint16(8))
	f.Add([]byte("l_by_lua_block {x'xxxx\nxxxx'{xxxx\\' {''}\n}\n"), uint16(37))
	f.Fuzz(func(t *testing.T, data []byte, sizeSeed uint16) {
		size := NginxReadBufferSize
		if sizeSeed%4 != 0 {
			size = 1 + int(sizeSeed%200)
		}
		checkAgainstReference(t, data, size)

		base, baseErr := Parse(data, "fuzz.conf")
		exact, exactErr := ParseWithOptions(data, "fuzz.conf", ParseOptions{ReadBufferSize: NginxReadBufferSize})
		if baseErr == nil {
			if got, want := traceStatements(exact, exactErr), traceStatements(base, nil); got != want {
				t.Fatalf("the read buffer mode reads a config the default lexer accepts differently:\ngot  %s\nwant %s", got, want)
			}
			return
		}
		for _, limit := range exactLimitErrors {
			if strings.Contains(baseErr.Error(), limit) {
				return
			}
		}
		if exactErr == nil || exactErr.Error() != baseErr.Error() {
			t.Fatalf("the default lexer refuses the config with %q, the read buffer mode with %v", baseErr, exactErr)
		}
	})
}
