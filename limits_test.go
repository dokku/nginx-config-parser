package nginxconfig

import (
	"errors"
	"fmt"
	"math/rand"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseStopsAtTheStatementLimit(t *testing.T) {
	config := "a;\nb {\n  c;\n  content_by_lua_block { ngx.say(1) }\n}\nd;\n"
	if _, err := ParseWithOptions([]byte(config), "test.conf", ParseOptions{MaxStatements: 5}); err != nil {
		t.Fatalf("five statements should parse with a limit of five: %v", err)
	}
	_, err := ParseWithOptions([]byte(config), "test.conf", ParseOptions{MaxStatements: 4})
	if !errors.Is(err, ErrTooManyStatements) || err.Error() != "test.conf:6: too many statements: more than 4 in one file" {
		t.Fatalf("a fifth statement should pass the limit of four, got %v", err)
	}
	if _, err := ParseWithOptions([]byte(config), "test.conf", ParseOptions{}); err != nil {
		t.Fatalf("no limit should parse: %v", err)
	}
}

func TestParseStatementLimitStopsPartway(t *testing.T) {
	data := []byte(strings.Repeat("x;\n", 1<<20))
	_, err := ParseWithOptions(data, "test.conf", ParseOptions{MaxStatements: 100})
	if !errors.Is(err, ErrTooManyStatements) || !strings.HasPrefix(err.Error(), "test.conf:101: ") {
		t.Fatalf("parsing should stop at the 101st statement, got %v", err)
	}
}

func TestLuaShortStringsWithEscapedQuotesStayLinear(t *testing.T) {
	for _, quote := range []string{`"`, `'`} {
		line := "x=" + quote + strings.Repeat(`\`+quote, 1000) + "\n{}\n"
		var b strings.Builder
		b.WriteString("content_by_lua_block {\n")
		for b.Len() < 16<<20 {
			b.WriteString(line)
		}
		b.WriteString("}\n")
		start := time.Now()
		statements, err := Parse([]byte(b.String()), "test.conf")
		if err != nil || len(statements) != 1 {
			t.Fatalf("%s: got %d statements, %v", quote, len(statements), err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Errorf("%s: 16 MiB of lines of escaped quotes took %v", quote, elapsed)
		}
	}
}

func TestLuaShortStringFailuresDoNotChangeTokens(t *testing.T) {
	alphabet := []byte("\"'\\\n{}a-[]=")
	rng := rand.New(rand.NewSource(1))
	for n := 0; n < 50000; n++ {
		data := make([]byte, 1+rng.Intn(40))
		for i := range data {
			data[i] = alphabet[rng.Intn(len(alphabet))]
		}
		if got, want := luaTokens(data, rand.New(rand.NewSource(int64(n))), false), luaTokens(data, rand.New(rand.NewSource(int64(n))), true); got != want {
			t.Fatalf("%q: tokens %s, the base lexer finds %s", data, got, want)
		}
	}
}

// luaTokens returns every token the lexer finds in data, as kind@start:end, with the window end moved forward by a
// random small step for each call, never back, as skipLuaBlock moves it. base uses a copy of the lexer as it was before
// it remembered failed short string scans.
func luaTokens(data []byte, rng *rand.Rand, base bool) string {
	tokens := []string{}
	fails := shortStringFails{}
	limit := 0
	for pos := 0; pos < len(data); {
		limit = min(len(data), max(limit, pos+1+rng.Intn(12)))
		var token luaToken
		var start, end int
		var ok bool
		if base {
			token, start, end, ok = baseNextLuaToken(data, pos, limit)
		} else {
			token, start, end, ok = nextLuaToken(data, pos, limit, limit < len(data), &fails)
		}
		if !ok {
			tokens = append(tokens, fmt.Sprintf("none@%d:%d", pos, limit))
			break
		}
		tokens = append(tokens, fmt.Sprintf("%d@%d:%d", token, start, end))
		pos = end
	}
	return strings.Join(tokens, " ")
}

// baseNextLuaToken and baseMatchLuaShortString are nextLuaToken and matchLuaShortString as they were before failed
// short string scans were remembered
func baseNextLuaToken(data []byte, pos int, limit int) (luaToken, int, int, bool) {
	cut := limit < len(data)
	data = data[:limit]
	for i := pos; i < len(data); i++ {
		switch data[i] {
		case '{':
			return luaLeftCurly, i, i + 1, true
		case '}':
			return luaRightCurly, i, i + 1, true
		case '[':
			if end, ok := matchLuaLongBracket(data, i, '['); ok {
				return luaLeftLongBracket, i, end, true
			}
		case ']':
			if end, ok := matchLuaLongBracket(data, i, ']'); ok {
				return luaRightLongBracket, i, end, true
			}
		case '-':
			if i+1 < len(data) && data[i+1] == '-' {
				if end, ok := matchLuaLongBracket(data, i+2, '['); ok {
					return luaLeftLongComment, i, end, true
				}

				end := i + 2
				for end < len(data) && data[end] != '\n' {
					end++
				}
				return luaCommentLine, i, end, true
			}
		case '"', '\'':
			if end, ok := baseMatchLuaShortString(data, i, cut); ok {
				if data[i] == '"' {
					return luaDoubleQuoted, i, end, true
				}
				return luaSingleQuoted, i, end, true
			}
		}
	}

	return 0, 0, 0, false
}
func baseMatchLuaShortString(data []byte, pos int, cut bool) (int, bool) {
	quote := data[pos]
	for i := pos + 1; i < len(data); i++ {
		switch data[i] {
		case quote:
			return i + 1, true
		case '\n':
			return 0, false
		case '\\':
			if i+1 >= len(data) && cut {
				return len(data), true
			}
			if i+1 >= len(data) || data[i+1] == '\n' {
				return 0, false
			}
			i++
		}
	}

	if cut {
		return len(data), true
	}

	return 0, false
}

func TestParseStopsAtTheTokenLimit(t *testing.T) {
	config := "a b c;\nmap $x $y {\n  k 1;\n  l 2;\n}\ncontent_by_lua_block { ngx.say(1, 2, 3) }\n"
	if _, err := ParseWithOptions([]byte(config), "test.conf", ParseOptions{MaxStatementTokens: 3}); err != nil {
		t.Fatalf("statements of at most three tokens should parse with a limit of three: %v", err)
	}
	_, err := ParseWithOptions([]byte(config), "test.conf", ParseOptions{MaxStatementTokens: 2})
	if !errors.Is(err, ErrTooManyTokens) || err.Error() != "test.conf:1: too many tokens in one statement: more than 2" {
		t.Fatalf("a third token should pass the limit of two, got %v", err)
	}
	if _, err := ParseWithOptions([]byte("a "+strings.Repeat("b ", 100000)+";\n"), "test.conf", ParseOptions{}); err != nil {
		t.Fatalf("no limit should parse: %v", err)
	}
}

func TestParseTokenLimitBoundsMemory(t *testing.T) {
	data := []byte(strings.Repeat("a ", 8<<20) + ";\n")
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := ParseWithOptions(data, "test.conf", ParseOptions{MaxStatements: 1, MaxStatementTokens: 100})
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrTooManyTokens) {
		t.Fatalf("a statement of 8 Mi tokens should pass the limit, got %v", err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 1<<20 {
		t.Errorf("refusing a statement of 8 Mi tokens should allocate under 1 MiB, allocated %d bytes", allocated)
	}
}
