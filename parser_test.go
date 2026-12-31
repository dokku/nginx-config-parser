package nginxconfig

import (
	"reflect"
	"strings"
	"testing"
)

// names returns the directive names and arguments of statements and their blocks, one line per statement, indented by depth
// statementShape is a statement's token values and block structure, without source positions or Lua bodies
type statementShape struct {
	Values  []string
	IsBlock bool
	IsLua   bool
	Block   []statementShape
}

// shapes returns the token values and block structure of statements, for comparing two parses
func shapes(statements []*Statement) []statementShape {
	result := []statementShape{}
	for _, statement := range statements {
		values := []string{}
		for _, token := range statement.Tokens {
			values = append(values, token.Value)
		}
		result = append(result, statementShape{Values: values, IsBlock: statement.IsBlock, IsLua: statement.IsLuaBlock, Block: shapes(statement.Block)})
	}
	return result
}

func names(statements []*Statement, depth int) []string {
	lines := []string{}
	for _, statement := range statements {
		line := strings.Repeat("  ", depth) + strings.Join(append([]string{statement.Name()}, statement.Args()...), "|")
		if statement.IsLuaBlock {
			line += " {lua}"
		} else if statement.IsBlock {
			line += " {"
		}
		lines = append(lines, line)
		lines = append(lines, names(statement.Block, depth+1)...)
	}
	return lines
}

func TestParseSplitsLikeNginx(t *testing.T) {
	cases := map[string]struct {
		input string
		want  []string
	}{
		"semicolon after dollar brace ends the statement": {
			input: "default_type ${;error_log /some/path;\n",
			want:  []string{"default_type|${", "error_log|/some/path"},
		},
		"brace after dollar stays in the word": {
			input: "set $a ${b}c;\n",
			want:  []string{"set|$a|${b}c"},
		},
		"closing brace inside a word stays in the word": {
			input: "default_type a};\n",
			want:  []string{"default_type|a}"},
		},
		"quotes only count at the start of a token": {
			input: "add_header a\"b c\";\n",
			want:  []string{"add_header|a\"b|c\""},
		},
		"hash only starts a comment at the start of a token": {
			input: "set $a b#c; # comment ; error_log x;\nset $d e;\n",
			want:  []string{"set|$a|b#c", "set|$d|e"},
		},
		"backslash escapes the next byte in a word": {
			input: "set $a b\\;c\\ d;\n",
			want:  []string{"set|$a|b\\;c\\ d"},
		},
		"quoted values are unescaped": {
			input: "set $a \"x\\\"y\\\\z\\tw\\q\";\n",
			want:  []string{"set|$a|x\"y\\z\tw\\q"},
		},
		"single quoted values are unescaped": {
			input: "set $a 'x\\'y';\n",
			want:  []string{"set|$a|x'y"},
		},
		"a closing paren may follow a quote": {
			input: "if ($a = \"b\") { return 204; }\n",
			want:  []string{"if|($a|=|b|) {", "  return|204"},
		},
		"a word may follow a closing paren after a quote": {
			input: "if ($a = \"b\")x { }\n",
			want:  []string{"if|($a|=|b|)x {"},
		},
		"blocks open without a space": {
			input: "events{}\nhttp{server{listen 80;}}\n",
			want:  []string{"events {", "http {", "  server {", "    listen|80"},
		},
		"quoted directive names are unescaped": {
			input: "\"error_log\" /x;\n",
			want:  []string{"error_log|/x"},
		},
		"a comment at the end of the file needs no newline": {
			input: "events {}\n# end",
			want:  []string{"events {"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			statements, err := Parse([]byte(tc.input), "test.conf")
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}

			if got := names(statements, 0); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseKeepsRawTokens(t *testing.T) {
	input := "add_header  \"X-A\"   'b\\'c'  d\\ e ;\n"
	statements, err := Parse([]byte(input), "test.conf")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	want := []Token{{Raw: "add_header", Value: "add_header"}, {Raw: `"X-A"`, Value: "X-A"}, {Raw: `'b\'c'`, Value: "b'c"}, {Raw: `d\ e`, Value: `d\ e`}}
	if !reflect.DeepEqual(statements[0].Tokens, want) {
		t.Errorf("got %#v, want %#v", statements[0].Tokens, want)
	}
}

func TestParseRejectsWhatNginxRejects(t *testing.T) {
	cases := map[string]string{
		"empty statement":              "a;;\n",
		"semicolon with no directive":  ";\n",
		"brace with no directive":      "{ }\n",
		"closing brace mid statement":  "a b }\n",
		"closing brace at top level":   "}\n",
		"unterminated statement":       "a b",
		"unterminated quote":           "a \"b;\n",
		"unterminated block":           "http {\n",
		"text right after a quote":     "a \"b\"c;\n",
		"hash right after a quote":     "a \"b\"#c\n;\n",
		"backslash at the end of file": "a \\",
	}

	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(input), "test.conf"); err == nil {
				t.Errorf("expected %q to fail to parse", input)
			}
		})
	}
}

func TestParseReportsTheLine(t *testing.T) {
	_, err := Parse([]byte("events {}\n\nhttp {\n  a;;\n}\n"), "test.conf")
	if err == nil || !strings.HasPrefix(err.Error(), "test.conf:4: ") {
		t.Errorf("expected an error on line 4, got %v", err)
	}
}

func TestStatementLines(t *testing.T) {
	statements, err := Parse([]byte("events {}\n\nhttp {\n  default_type\n    a;\n}\n"), "test.conf")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if statements[1].Line != 3 || statements[1].Block[0].Line != 4 {
		t.Errorf("got lines %d and %d, want 3 and 4", statements[1].Line, statements[1].Block[0].Line)
	}
}

func TestIsValueBlock(t *testing.T) {
	for _, name := range []string{"map", "geo", "types", "split_clients", "charset_map"} {
		if !IsValueBlock(name) {
			t.Errorf("expected %s to be a value block", name)
		}
	}

	for _, name := range []string{"server", "location", "match", "geoip2", "otel_exporter"} {
		if IsValueBlock(name) {
			t.Errorf("expected %s not to be a value block", name)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte("http { server { listen 80; location / { content_by_lua_block { ngx.say('}') } } } }\n"))
	f.Add([]byte("default_type ${;error_log /x;\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		statements, err := Parse(data, "fuzz.conf")
		if err != nil {
			return
		}

		var rebuilt strings.Builder
		writeStatements(&rebuilt, statements)
		again, err := Parse([]byte(rebuilt.String()), "fuzz.conf")
		if err != nil {
			t.Fatalf("rebuilt config failed to parse: %v\n%s", err, rebuilt.String())
		}

		if !reflect.DeepEqual(shapes(again), shapes(statements)) {
			t.Fatalf("rebuilt config parsed differently:\n%q\n%q", names(statements, 0), names(again, 0))
		}
	})
}

// writeStatements writes statements back from their raw tokens, with Lua block bodies emptied
func writeStatements(output *strings.Builder, statements []*Statement) {
	for _, statement := range statements {
		raw := []string{}
		for _, token := range statement.Tokens {
			raw = append(raw, token.Raw)
		}
		output.WriteString(strings.Join(raw, " "))
		if !statement.IsBlock {
			output.WriteString(";\n")
			continue
		}

		output.WriteString(" {\n")
		writeStatements(output, statement.Block)
		output.WriteString("}\n")
	}
}

func TestParseRejectsNULBytes(t *testing.T) {
	cases := map[string]string{
		"quoted log path":   "error_log \"/etc/cron.d/x\x00/../../../var/log/nginx/a\";\n",
		"bare log path":     "access_log /etc/cron.d/x\x00/../../../var/log/nginx/a;\n",
		"include glob":      "include \"/any/file\x00*\";\n",
		"comment":           "# a\x00b\nadd_header X 1;\n",
		"lua block":         "content_by_lua_block { ngx.say(\"\x00\") }\n",
		"after other lines": "a;\nb;\nc \x00;\n",
	}

	for name, config := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(config), "test.conf"); err == nil {
				t.Fatalf("expected a config with a NUL byte to be rejected: %q", config)
			}
		})
	}

	_, err := Parse([]byte("a;\nb;\nc \x00;\n"), "test.conf")
	if err == nil || !strings.Contains(err.Error(), "test.conf:3:") {
		t.Fatalf("expected the error to name line 3, got %v", err)
	}
}

func TestParseRefusesParametersPastTheReadBuffer(t *testing.T) {
	long := strings.Repeat("x", maxTokenLength+1)
	cases := map[string]string{
		"bare parameter":   "a " + long + ";\n",
		"quoted parameter": "a \"" + long + "\";\n",
		"directive name":   long + ";\n",
		"comment":          "# " + long + "\na;\n",
	}

	for name, config := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(config), "test.conf"); err == nil {
				t.Errorf("expected a %d byte token to be refused", maxTokenLength+1)
			}
		})
	}

	fits := strings.Repeat("x", maxTokenLength-10)
	if _, err := Parse([]byte("a "+fits+";\n# "+fits+"\n"), "test.conf"); err != nil {
		t.Errorf("expected tokens shorter than the limit to parse: %v", err)
	}
}
