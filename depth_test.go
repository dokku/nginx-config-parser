package nginxconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// nestedConfig returns a config with blocks nested depth deep, one block opening per line, with inner as the innermost content
func nestedConfig(depth int, inner string) string {
	return strings.Repeat("a {\n", depth) + inner + strings.Repeat("}\n", depth)
}

func TestParseRefusesBlocksPastTheDepthLimit(t *testing.T) {
	if _, err := Parse([]byte(nestedConfig(DefaultMaxDepth, "b;\n")), "test.conf"); err != nil {
		t.Fatalf("expected blocks nested %d deep to parse: %v", DefaultMaxDepth, err)
	}

	_, err := Parse([]byte(nestedConfig(DefaultMaxDepth+1, "b;\n")), "test.conf")
	want := fmt.Sprintf("test.conf:%d: blocks nested more than %d deep", DefaultMaxDepth+1, DefaultMaxDepth)
	if err == nil || err.Error() != want {
		t.Fatalf("expected %q, got %v", want, err)
	}
}

func TestParseCountsLuaBlocksTowardTheDepthLimit(t *testing.T) {
	lua := "content_by_lua_block { ngx.say('{') }\n"
	if _, err := Parse([]byte(nestedConfig(DefaultMaxDepth-1, lua)), "test.conf"); err != nil {
		t.Fatalf("expected a Lua block at depth %d to parse: %v", DefaultMaxDepth, err)
	}

	if _, err := Parse([]byte(nestedConfig(DefaultMaxDepth, lua)), "test.conf"); err == nil {
		t.Fatalf("expected a Lua block at depth %d to be refused", DefaultMaxDepth+1)
	}
}

func TestParseWithOptionsSetsTheDepthLimit(t *testing.T) {
	options := ParseOptions{MaxDepth: 3}
	if _, err := ParseWithOptions([]byte(nestedConfig(3, "b;\n")), "test.conf", options); err != nil {
		t.Fatalf("expected blocks nested 3 deep to parse: %v", err)
	}

	_, err := ParseWithOptions([]byte(nestedConfig(4, "b;\n")), "test.conf", options)
	if err == nil || err.Error() != "test.conf:4: blocks nested more than 3 deep" {
		t.Fatalf("expected blocks nested 4 deep to be refused on line 4, got %v", err)
	}

	deeper := ParseOptions{MaxDepth: DefaultMaxDepth + 10}
	if _, err := ParseWithOptions([]byte(nestedConfig(DefaultMaxDepth+10, "b;\n")), "test.conf", deeper); err != nil {
		t.Fatalf("expected a raised limit to allow deeper blocks: %v", err)
	}

	for _, unset := range []int{0, -1} {
		if _, err := ParseWithOptions([]byte(nestedConfig(DefaultMaxDepth, "b;\n")), "test.conf", ParseOptions{MaxDepth: unset}); err != nil {
			t.Errorf("expected MaxDepth %d to allow blocks nested %d deep: %v", unset, DefaultMaxDepth, err)
		}

		_, err := ParseWithOptions([]byte(nestedConfig(DefaultMaxDepth+1, "b;\n")), "test.conf", ParseOptions{MaxDepth: unset})
		if err == nil {
			t.Errorf("expected MaxDepth %d to use the default limit", unset)
		}
	}
}

func TestParseFileWithOptionsSetsTheDepthLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.conf")
	if err := os.WriteFile(path, []byte(nestedConfig(3, "b;\n")), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := ParseFile(path); err != nil {
		t.Fatalf("ParseFile: %v", err)
	}

	_, err := ParseFileWithOptions(path, ParseOptions{MaxDepth: 2})
	if err == nil || err.Error() != path+":3: blocks nested more than 2 deep" {
		t.Fatalf("expected blocks nested 3 deep to be refused on line 3, got %v", err)
	}
}

func TestParseDeeplyNestedInputUsesBoundedMemory(t *testing.T) {
	deep := []byte(strings.Repeat("a{", 4<<20))
	justPast := []byte(strings.Repeat("a{", DefaultMaxDepth+1))

	if _, err := Parse(deep, "test.conf"); err == nil {
		t.Fatal("expected blocks nested 4 Mi deep to be refused")
	}

	deepAllocs := testing.AllocsPerRun(5, func() {
		_, _ = Parse(deep, "test.conf")
	})
	justPastAllocs := testing.AllocsPerRun(5, func() {
		_, _ = Parse(justPast, "test.conf")
	})
	tolerance := 0.0
	if raceEnabled {
		tolerance = 8
	}
	if deepAllocs > justPastAllocs+tolerance {
		t.Errorf("expected refusing %d bytes of nesting to make no more allocations than refusing %d bytes, got %.0f and %.0f allocations", len(deep), len(justPast), deepAllocs, justPastAllocs)
	}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, _ = Parse(deep, "test.conf")
	runtime.ReadMemStats(&after)
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 1<<20 {
		t.Errorf("expected refusing %d bytes of nesting to allocate under 1 MiB, allocated %d bytes", len(deep), allocated)
	}
}
