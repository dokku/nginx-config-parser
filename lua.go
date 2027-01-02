// Portions of this file follow the lexer of lua-nginx-module (src/ngx_http_lua_directive.c and
// the patterns in util/gen-lexer-c), Copyright (C) 2009-2017 Xiaozhe Wang and
// Copyright (C) 2009-2025 Yichun Zhang, OpenResty Inc., used under the BSD 2-clause license reproduced in NOTICE.

package nginxconfig

import (
	"bytes"
	"errors"
	"fmt"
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
		token, matchStart, matchEnd, ok := nextLuaToken(p.data, p.pos, limit, limit < len(p.data), &p.shortStrings)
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

		p.line += bytes.Count(p.data[p.pos:matchEnd], []byte("\n"))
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
// When cut is set, a line comment or short string still open at the limit is taken to end at the limit, so the caller refuses it as too long.
// For a short string this is stricter than lua-nginx-module: a quote not closed before the next newline does not match there,
// so the module skips it and counts any braces after it, wherever the buffer ends. Whether the string closes or fails cannot be
// told within the window, so the parser refuses the stretch instead of scanning past the window to find out.
// When cut is not set, the bytes up to limit are matched as if they were all of the data, as lua-nginx-module matches what its buffer holds
//
// fails remembers where earlier short string scans failed, so an opening quote inside a stretch a failed scan of the
// same quote already covered is not scanned again, which keeps a line full of escaped quotes from taking quadratic time
func nextLuaToken(data []byte, pos int, limit int, cut bool, fails *shortStringFails) (luaToken, int, int, bool) {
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
			if i < fails.end(data[i], limit) {
				continue
			}
			end, ok, failed := matchLuaShortString(data, i, cut)
			if !ok {
				fails.set(data[i], failed, limit)
			}
			if ok {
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

// shortStringFails holds, for each quote byte, where the last short string scan that found no closing quote stopped.
// Such a scan stops at a newline or at the end of the data, and any quote of the same kind it passed was escaped, since
// an unescaped one would have closed the string. A scan from that quote starts right after it, where the failed scan
// also read a byte on its own, so it reads the same bytes from there and fails at the same place.
// A scan that stopped at the end of the data only holds while the data ends at the same place, so it is forgotten once the limit moves
type shortStringFails struct {
	double shortStringFail
	single shortStringFail
}

// shortStringFail is where one failed short string scan stopped, and the limit it stopped at when it ran out of data instead of reaching a newline
type shortStringFail struct {
	at    int
	limit int
}

// end returns where the last failed scan for a quote byte stopped, or 0 when there is none that still holds for the limit
func (f *shortStringFails) end(quote byte, limit int) int {
	fail := f.single
	if quote == '"' {
		fail = f.double
	}
	if fail.limit >= 0 && fail.limit != limit {
		return 0
	}
	return fail.at
}

// set records where a failed scan for a quote byte stopped, with the limit of the data it ran in
func (f *shortStringFails) set(quote byte, at int, limit int) {
	fail := shortStringFail{at: at, limit: -1}
	if at >= limit {
		fail.limit = limit
	}
	if quote == '"' {
		f.double = fail
		return
	}
	f.single = fail
}

// matchLuaShortString matches a quoted Lua string that has no raw newline, where a backslash escapes any byte but a newline, returning where it ends.
// When cut is set, data stops short of the real end, and a string still open there is taken to end with the data,
// which refuses it as too long even when lua-nginx-module would go on to find it unclosed and skip the quote.
// When the string does not match, failed is where the scan stopped: the newline that ends it, or the end of the data.
func matchLuaShortString(data []byte, pos int, cut bool) (end int, ok bool, failed int) {
	quote := data[pos]
	for i := pos + 1; i < len(data); i++ {
		switch data[i] {
		case quote:
			return i + 1, true, 0
		case '\n':
			return 0, false, i
		case '\\':
			if i+1 >= len(data) && cut {
				return len(data), true, 0
			}
			if i+1 >= len(data) || data[i+1] == '\n' {
				return 0, false, i + 1
			}
			i++
		}
	}

	if cut {
		return len(data), true, 0
	}

	return 0, false, len(data)
}

// skipLuaBlockExact skips the body of a Lua block up to its closing brace as ngx_http_lua_conf_lua_block_parse and
// ngx_http_lua_conf_read_lua_token do with nginx's read buffer, refills included. The module matches its patterns against
// only what the buffer holds, refilling it whenever less than half is left, so the parser keeps the end of the buffer in
// bufLast and matches up to it, reading the bytes past it only once nginx would have read them
func (p *parser) skipLuaBlockExact() error {
	level := 1
	blockLine := p.line
	for {
		token, err := p.readLuaTokenExact(blockLine)
		if err != nil {
			return err
		}

		switch token {
		case luaLeftCurly:
			level++
			blockLine = p.line
		case luaRightCurly:
			level--
			if level == 0 {
				return nil
			}
		}
	}
}

// readLuaTokenExact reads one token of a Lua block as ngx_http_lua_conf_read_lua_token does, refilling the simulated
// read buffer where the module refills it. blockLine is the line nginx names when the file ends inside the block.
// When nothing in the buffer matches, the module keeps those bytes but goes on matching only from the bytes it reads
// next, so they are skipped, and the newlines in them are not counted in the line nginx reports from then on
func (p *parser) readLuaTokenExact(blockLine int) (luaToken, error) {
	start := p.pos
	startLine := p.line
	half := p.bufSize / 2
	for {
		if p.pos >= p.bufLast || (p.bufLast-p.pos < half && p.bufLast < len(p.data)) {
			if p.bufLast >= len(p.data) {
				p.line = blockLine
				return 0, errors.New("unexpected end of file, expecting terminating characters for lua code block")
			}
			if p.bufLast-start == p.bufSize {
				p.line = startLine
				return 0, errors.New("too long lua code block, probably missing terminating characters")
			}
			p.bufLast = min(len(p.data), start+p.bufSize)
		}

		token, matchStart, matchEnd, ok := nextLuaToken(p.data, p.pos, p.bufLast, false, &p.shortStrings)
		if !ok {
			if p.bufLast >= len(p.data) {
				p.line = blockLine
				return 0, errors.New("unexpected end of file, expecting terminating characters for lua code block")
			}
			if p.bufLast-p.pos == p.bufSize {
				p.line = startLine
				return 0, errors.New("too long lua code block, probably missing terminating characters")
			}
			start = p.pos
			p.pos = p.bufLast
			p.bufLast = min(len(p.data), start+p.bufSize)
			continue
		}

		if token == luaLeftLongBracket || token == luaLeftLongComment {
			p.line += bytes.Count(p.data[p.pos:matchStart], []byte("\n"))
			p.pos = matchStart

			open := matchStart
			if token == luaLeftLongComment {
				open += 2
			}

			closer := []byte("]" + string(p.data[open+1:matchEnd-1]) + "]")
			index := bytes.Index(p.data[matchEnd:p.bufLast], closer)
			if index < 0 {
				return 0, fmt.Errorf(`Lua code block missing the closing long bracket "%s", the inlined Lua code may be too long`, closer)
			}
			matchEnd += index + len(closer)
		}

		p.line += bytes.Count(p.data[p.pos:matchEnd], []byte("\n"))
		p.pos = matchEnd
		return token, nil
	}
}
