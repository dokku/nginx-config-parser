// Portions of this file follow the lexer of lua-nginx-module (src/ngx_http_lua_directive.c and
// the patterns in util/gen-lexer-c), Copyright (C) 2009-2017 Xiaozhe Wang and
// Copyright (C) 2009-2025 Yichun Zhang, OpenResty Inc., used under the BSD 2-clause license reproduced in NOTICE.

package nginxconfig

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
)

// luaToken is a token found by lua-nginx-module's lexer
type luaToken int

const (
	luaLeftCurly luaToken = iota
	luaRightCurly
	luaLeftLongBracket
	luaLeftLongComment
	luaRightLongBracket
	luaCommentLine
	luaDoubleQuoted
	luaSingleQuoted
)

// skipLuaBlock skips the body of a Lua block up to its closing brace, as ngx_http_lua_conf_lua_block_parse does.
// The module's lexer finds the leftmost match of its patterns, taking the first pattern in its list when several match at the same place,
// and only counts braces that are not inside a string or comment
func (p *parser) skipLuaBlock() error {
	level := 1
	for {
		searchStart := p.pos
		limit := min(len(p.data), searchStart+luaBlockWindow+1)
		token, matchStart, matchEnd, ok := nextLuaToken(p.data, p.pos, limit)
		if !ok && limit < len(p.data) {
			return fmt.Errorf("lua code block has a string, comment or stretch of code without braces longer than %d bytes, which cannot be checked", luaBlockWindow)
		}
		if !ok {
			return errors.New("unexpected end of file, expecting terminating characters for lua code block")
		}

		if token == luaLeftLongBracket || token == luaLeftLongComment {
			open := matchStart
			if token == luaLeftLongComment {
				open += 2
			}

			closer := []byte("]" + string(p.data[open+1:matchEnd-1]) + "]")
			searchEnd := min(len(p.data), searchStart+luaBlockWindow+len(closer))
			index := bytes.Index(p.data[matchEnd:searchEnd], closer)
			if index < 0 && searchEnd < len(p.data) {
				return fmt.Errorf("lua code block has a string, comment or stretch of code without braces longer than %d bytes, which cannot be checked", luaBlockWindow)
			}
			if index < 0 {
				return fmt.Errorf(`Lua code block missing the closing long bracket "%s"`, closer)
			}
			matchEnd += index + len(closer)
		}

		if matchEnd-searchStart > luaBlockWindow {
			return fmt.Errorf("lua code block has a string, comment or stretch of code without braces longer than %d bytes, which cannot be checked", luaBlockWindow)
		}

		p.line += strings.Count(string(p.data[p.pos:matchEnd]), "\n")
		p.pos = matchEnd

		switch token {
		case luaLeftCurly:
			level++
		case luaRightCurly:
			level--
			if level == 0 {
				return nil
			}
		}
	}
}

// nextLuaToken finds the leftmost match of lua-nginx-module's lexer patterns at or after pos and before limit, returning the pattern and where the match starts and ends.
// The patterns, in order, are { } \[=*\[ --\[=*\[ \]=*\] --[^\n]* "(?:\\[^\n]|[^"\n\\])*" '(?:\\[^\n]|[^'\n\\])*'
// A line comment or short string still open at a limit before the end of data is taken to end at the limit, so the caller refuses it as too long.
// For a short string this is stricter than lua-nginx-module: a quote not closed before the next newline does not match there,
// so the module skips it and counts any braces after it, wherever the buffer ends. Whether the string closes or fails cannot be
// told within the window, so the parser refuses the stretch instead of scanning past the window to find out
func nextLuaToken(data []byte, pos int, limit int) (luaToken, int, int, bool) {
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
			if end, ok := matchLuaShortString(data, i, cut); ok {
				if data[i] == '"' {
					return luaDoubleQuoted, i, end, true
				}
				return luaSingleQuoted, i, end, true
			}
		}
	}

	return 0, 0, 0, false
}

// matchLuaLongBracket matches a long bracket made of the given bracket byte, any number of = and the bracket byte again, returning where it ends
func matchLuaLongBracket(data []byte, pos int, bracket byte) (int, bool) {
	if pos >= len(data) || data[pos] != bracket {
		return 0, false
	}

	end := pos + 1
	for end < len(data) && data[end] == '=' {
		end++
	}

	if end < len(data) && data[end] == bracket {
		return end + 1, true
	}

	return 0, false
}

// matchLuaShortString matches a quoted Lua string that has no raw newline, where a backslash escapes any byte but a newline, returning where it ends.
// When cut is set, data stops short of the real end, and a string still open there is taken to end with the data,
// which refuses it as too long even when lua-nginx-module would go on to find it unclosed and skip the quote
func matchLuaShortString(data []byte, pos int, cut bool) (int, bool) {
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
