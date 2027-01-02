package nginxconfig

import (
	"errors"
	"fmt"
	"math/rand"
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
	alphabet := []byte("\"'\\\n{}a")
	rng := rand.New(rand.NewSource(1))
	for n := 0; n < 20000; n++ {
		data := make([]byte, 1+rng.Intn(40))
		for i := range data {
			data[i] = alphabet[rng.Intn(len(alphabet))]
		}
		remembered, fresh := luaTokens(data, false), luaTokens(data, true)
		if strings.Join(remembered, " ") != strings.Join(fresh, " ") {
			t.Fatalf("%q: tokens %v with failed scans remembered, %v without", data, remembered, fresh)
		}
	}
}

// luaTokens returns every token nextLuaToken finds in data, as start:end pairs, remembering failed short string scans
// across calls unless fresh is set
func luaTokens(data []byte, fresh bool) []string {
	tokens := []string{}
	fails := shortStringFails{}
	for pos := 0; pos < len(data); {
		if fresh {
			fails = shortStringFails{}
		}
		token, start, end, ok := nextLuaToken(data, pos, len(data), &fails)
		if !ok {
			break
		}
		tokens = append(tokens, fmt.Sprintf("%d@%d:%d", token, start, end))
		pos = end
	}
	return tokens
}
