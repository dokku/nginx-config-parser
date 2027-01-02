package nginxconfig

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// This file holds a second, independent reading of how nginx and lua-nginx-module read a config through their read
// buffer, used to check the parser's ReadBufferSize mode. It translates ngx_conf_read_token from src/core/ngx_conf_file.c
// and ngx_http_lua_conf_read_lua_token from lua-nginx-module's src/ngx_http_lua_directive.c statement by statement,
// with a real buffer whose contents are moved and refilled the way the C code moves them, and matches the module's lexer
// patterns with the regexp package instead of the parser's hand written lexer

// referenceLuaPatterns are lua-nginx-module's lexer patterns from util/gen-lexer-c, in order, one group each.
// The regexp package picks the leftmost match and, among matches starting there, the first alternative, as the module does
var referenceLuaPatterns = regexp.MustCompile(`(\{)|(\})|(\[=*\[)|(--\[=*\[)|(\]=*\])|(--[^\n]*)|("(?:\\[^\n]|[^"\n\\])*")|('(?:\\[^\n]|[^'\n\\])*')`)

// the values ngx_conf_read_token returns
const (
	referenceOK = iota
	referenceBlockStart
	referenceBlockDone
	referenceFileDone
)

// referenceReader holds the state nginx keeps while reading one config file
type referenceReader struct {
	data   []byte
	buf    []byte
	pos    int
	last   int
	offset int
	line   int
	args   []string
	trace  strings.Builder
}

// referenceTrace reads a config the way nginx built with a read buffer of size bytes does, and returns the statements it
// reads in the form traceStatements writes them, or the error nginx reports as "file:line: message".
// A NUL byte is refused with the parser's message, since nginx reads it but the parser refuses it on purpose
func referenceTrace(data []byte, file string, size int) string {
	r := &referenceReader{data: data, buf: make([]byte, size), line: 1}
	if index := bytes.IndexByte(data, 0); index >= 0 {
		return fmt.Sprintf("error %s:%d: config contains a NUL byte, which nginx's file calls would read as the end of a path", file, 1+bytes.Count(data[:index], []byte("\n")))
	}

	if err := r.parse(0); err != nil {
		return fmt.Sprintf("error %s:%d: %s", file, r.line, err)
	}
	return r.trace.String()
}

// parse reads statements as ngx_conf_parse does, writing each to the trace
func (r *referenceReader) parse(depth int) error {
	for {
		line, rc, err := r.readToken()
		if err != nil {
			return err
		}

		switch rc {
		case referenceFileDone:
			if depth > 0 {
				return errors.New(`unexpected end of file, expecting "}"`)
			}
			return nil
		case referenceBlockDone:
			if depth == 0 {
				return errors.New(`unexpected "}"`)
			}
			return nil
		}

		r.trace.WriteString(fmt.Sprintf("%d %q", line, r.args))
		if rc == referenceOK {
			r.trace.WriteString(";\n")
			continue
		}

		if strings.HasSuffix(r.args[0], "_by_lua_block") {
			if err := r.skipLuaBlock(); err != nil {
				return err
			}
			r.trace.WriteString(" lua\n")
			continue
		}

		r.trace.WriteString(" {\n")
		if err := r.parse(depth + 1); err != nil {
			return err
		}
		r.trace.WriteString("}\n")
	}
}

// fill moves the len bytes at from to the start of the buffer and reads as much of the file after them as fits, as both
// readers do when they refill the buffer
func (r *referenceReader) fill(from int, length int) {
	copy(r.buf, r.buf[from:from+length])
	size := min(len(r.data)-r.offset, len(r.buf)-length)
	copy(r.buf[length:], r.data[r.offset:r.offset+size])
	r.offset += size
	r.last = length + size
}

// readToken is ngx_conf_read_token. It returns the line the statement's first token starts on, as the parser records it
func (r *referenceReader) readToken() (int, int, error) {
	needSpace, lastSpace, sharpComment, variable := false, true, false, false
	quoted, sQuoted, dQuoted := false, false, false
	r.args = nil
	start := r.pos
	startLine := r.line
	statementLine := r.line

	for {
		if r.pos >= r.last {
			if r.offset >= len(r.data) {
				if len(r.args) > 0 || !lastSpace {
					return 0, 0, errors.New(`unexpected end of file, expecting ";" or "}"`)
				}
				return statementLine, referenceFileDone, nil
			}

			length := r.pos - start
			if length == len(r.buf) {
				r.line = startLine
				if dQuoted {
					return 0, 0, errors.New(`too long parameter, probably missing terminating """ character`)
				}
				if sQuoted {
					return 0, 0, errors.New(`too long parameter, probably missing terminating "'" character`)
				}
				fileStart := r.offset - r.last + start
				return 0, 0, fmt.Errorf(`too long parameter "%s..." started`, r.data[fileStart:min(len(r.data), fileStart+10)])
			}

			r.fill(start, length)
			r.pos = length
			start = 0
		}

		ch := r.buf[r.pos]
		r.pos++

		if ch == '\n' {
			r.line++
			sharpComment = false
		}

		if sharpComment {
			continue
		}

		if quoted {
			quoted = false
			continue
		}

		space := ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n'
		if needSpace {
			if space {
				lastSpace = true
				needSpace = false
				continue
			}
			if ch == ';' {
				return statementLine, referenceOK, nil
			}
			if ch == '{' {
				return statementLine, referenceBlockStart, nil
			}
			if ch != ')' {
				return 0, 0, fmt.Errorf(`unexpected "%c"`, ch)
			}
			lastSpace = true
			needSpace = false
		}

		if lastSpace {
			start = r.pos - 1
			startLine = r.line
			if space {
				continue
			}
			if len(r.args) == 0 && ch != '#' {
				statementLine = r.line
			}

			switch ch {
			case ';', '{':
				if len(r.args) == 0 {
					return 0, 0, fmt.Errorf(`unexpected "%c"`, ch)
				}
				if ch == '{' {
					return statementLine, referenceBlockStart, nil
				}
				return statementLine, referenceOK, nil
			case '}':
				if len(r.args) != 0 {
					return 0, 0, errors.New(`unexpected "}"`)
				}
				return statementLine, referenceBlockDone, nil
			case '#':
				sharpComment = true
			case '\\':
				quoted = true
				lastSpace = false
			case '"':
				start++
				dQuoted = true
				lastSpace = false
			case '\'':
				start++
				sQuoted = true
				lastSpace = false
			case '$':
				variable = true
				lastSpace = false
			default:
				lastSpace = false
			}
			continue
		}

		if ch == '{' && variable {
			continue
		}
		variable = false

		if ch == '\\' {
			quoted = true
			continue
		}
		if ch == '$' {
			variable = true
			continue
		}

		found := false
		switch {
		case dQuoted:
			if ch == '"' {
				dQuoted = false
				needSpace = true
				found = true
			}
		case sQuoted:
			if ch == '\'' {
				sQuoted = false
				needSpace = true
				found = true
			}
		case space || ch == ';' || ch == '{':
			lastSpace = true
			found = true
		}

		if !found {
			continue
		}

		r.args = append(r.args, unescapeToken(r.buf[start:r.pos-1]))
		if ch == ';' {
			return statementLine, referenceOK, nil
		}
		if ch == '{' {
			return statementLine, referenceBlockStart, nil
		}
	}
}

// skipLuaBlock is ngx_http_lua_conf_lua_block_parse, without building the Lua code
func (r *referenceReader) skipLuaBlock() error {
	level := 1
	blockLine := r.line
	for {
		group, err := r.readLuaToken(blockLine)
		if err != nil {
			return err
		}

		switch group {
		case 1:
			blockLine = r.line
			level++
		case 2:
			level--
			if level == 0 {
				return nil
			}
		}
	}
}

// readLuaToken is ngx_http_lua_conf_read_lua_token, returning the number of the pattern that matched, counting from 1
func (r *referenceReader) readLuaToken(blockLine int) (int, error) {
	start := r.pos
	startLine := r.line
	size := len(r.buf)

	for {
		if r.pos >= r.last || (r.last-r.pos < size/2 && r.offset < len(r.data)) {
			if r.offset >= len(r.data) {
				r.line = blockLine
				return 0, errors.New("unexpected end of file, expecting terminating characters for lua code block")
			}

			length := r.last - start
			if length == size {
				r.line = startLine
				return 0, errors.New("too long lua code block, probably missing terminating characters")
			}

			r.fill(start, length)
			r.pos -= start
			start = 0
		}

		match := referenceLuaPatterns.FindSubmatchIndex(r.buf[r.pos:r.last])
		if match == nil {
			if r.offset >= len(r.data) {
				r.line = blockLine
				return 0, errors.New("unexpected end of file, expecting terminating characters for lua code block")
			}

			length := r.last - r.pos
			if length == size {
				r.line = startLine
				return 0, errors.New("too long lua code block, probably missing terminating characters")
			}

			r.fill(r.pos, length)
			r.pos = length
			start = 0
			continue
		}

		group := 1
		for match[2*group] < 0 {
			group++
		}
		matchStart, matchEnd := match[0], match[1]

		if group == 3 || group == 4 {
			r.line += bytes.Count(r.buf[r.pos:r.pos+matchStart], []byte("\n"))
			r.pos += matchStart
			matchEnd -= matchStart

			open := r.pos
			if group == 4 {
				open += 2
			}
			closer := []byte("]" + string(r.buf[open+1:r.pos+matchEnd-1]) + "]")
			index := bytes.Index(r.buf[r.pos+matchEnd:r.last], closer)
			if index < 0 {
				return 0, fmt.Errorf(`Lua code block missing the closing long bracket "%s", the inlined Lua code may be too long`, closer)
			}
			matchEnd += index + len(closer)
		}

		r.line += bytes.Count(r.buf[r.pos:r.pos+matchEnd], []byte("\n"))
		r.pos += matchEnd
		return group, nil
	}
}

// traceStatements writes parsed statements in the form referenceTrace writes them, or the error
func traceStatements(statements []*Statement, err error) string {
	if err != nil {
		return "error " + err.Error()
	}

	var trace strings.Builder
	var write func(statements []*Statement)
	write = func(statements []*Statement) {
		for _, statement := range statements {
			trace.WriteString(fmt.Sprintf("%d %q", statement.Line, tokenValues(statement)))
			switch {
			case statement.IsLuaBlock:
				trace.WriteString(" lua\n")
			case statement.IsBlock:
				trace.WriteString(" {\n")
				write(statement.Block)
				trace.WriteString("}\n")
			default:
				trace.WriteString(";\n")
			}
		}
	}
	write(statements)
	return trace.String()
}

// tokenValues returns every token value of a statement, the directive name included
func tokenValues(s *Statement) []string {
	values := make([]string, 0, len(s.Tokens))
	for _, token := range s.Tokens {
		values = append(values, token.Value)
	}
	return values
}
