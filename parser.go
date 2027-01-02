// Portions of this file are a translation of src/core/ngx_conf_file.c from nginx,
// Copyright (C) 2002-2021 Igor Sysoev and Copyright (C) 2011-2022 Nginx, Inc.,
// used under the BSD 2-clause license reproduced in NOTICE.

// Package nginxconfig parses nginx config files the way nginx itself reads them
package nginxconfig

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Token is one token of an nginx config file, as nginx reads it
type Token struct {
	// Raw is the token exactly as written, including any quotes around it
	Raw string

	// Value is the token after nginx removes its quotes and escapes
	Value string
}

// Statement is one directive of an nginx config file, with the block it opens
type Statement struct {
	// File is the config file the directive is written in
	File string

	// Line is the line the directive starts on
	Line int

	// Tokens are the directive name and its arguments
	Tokens []Token

	// IsBlock is set when the directive opens a block
	IsBlock bool

	// Block holds the directives inside the block
	Block []*Statement

	// IsLuaBlock is set when the block is a body of Lua code read by the lua-nginx-module lexer, which is not parsed as directives
	IsLuaBlock bool
}

// Name returns the directive name, after nginx removes its quotes and escapes
func (s *Statement) Name() string {
	return s.Tokens[0].Value
}

// Args returns the directive arguments, after nginx removes their quotes and escapes
func (s *Statement) Args() []string {
	args := make([]string, 0, len(s.Tokens)-1)
	for _, token := range s.Tokens[1:] {
		args = append(args, token.Value)
	}
	return args
}

// luaBlockWindow is the shortest stretch of a Lua block that lua-nginx-module has in its read buffer at once.
// nginx reads config files through a 4096 byte buffer, and the module refills it whenever less than half is left,
// so each match is only found the same way as in the whole file when it ends within this many bytes of where the search started
const luaBlockWindow = 2048

// valueBlocks are core nginx blocks whose entries nginx reads as values with its own parser instead of as directives.
// nginx follows include inside map, geo and types, but no other entry in these blocks is a directive
var valueBlocks = map[string]bool{
	"charset_map":   true,
	"geo":           true,
	"map":           true,
	"split_clients": true,
	"types":         true,
}

// IsValueBlock returns whether the entries of a block are values that nginx reads with its own parser instead of directives
func IsValueBlock(name string) bool {
	return valueBlocks[name]
}

// IsLuaBlockDirective returns whether a directive that opens a block has a body of Lua code that lua-nginx-module reads with its own lexer
func IsLuaBlockDirective(name string) bool {
	return strings.HasSuffix(name, "_by_lua_block")
}

// DefaultMaxDepth is how deep blocks may nest in one file when ParseOptions.MaxDepth is not set.
// nginx has no limit, but real configs rarely nest more than a few levels, and the parser's stack and memory grow with the depth
const DefaultMaxDepth = 128

// ParseOptions changes how Parse reads a file
type ParseOptions struct {
	// MaxDepth is how deep blocks may nest, counting the outermost block as depth 1 and Lua blocks like any other block.
	// A block nested deeper returns an error before the parser reads into it. Zero or less means DefaultMaxDepth
	MaxDepth int

	// MaxStatements is how many statements the file may hold, blocks, Lua blocks and the statements inside blocks
	// included. Parsing stops with an error wrapping ErrTooManyStatements at the first statement past it, without
	// reading the rest of the file. Zero or less means no limit
	MaxStatements int

	// MaxStatementTokens is how many tokens one statement may hold, its directive name included. Parsing stops with an
	// error wrapping ErrTooManyTokens as soon as a statement's tokens pass it, so memory stays bounded however long the
	// statement is. Statements inside a block are counted on their own. Zero or less means no limit
	MaxStatementTokens int

	// ReadBufferSize, when above zero, makes the parser read the file through a simulated read buffer of this many bytes,
	// refilled where nginx and lua-nginx-module refill theirs, so it accepts and refuses exactly what an nginx built with
	// that buffer does, buffer boundaries included, and returns the errors nginx reports for them. nginx's buffer is
	// NginxReadBufferSize bytes. Zero or less keeps the default lexer, which refuses any parameter, comment or Lua block
	// step whose outcome could depend on where the buffer is refilled
	ReadBufferSize int
}

// NginxReadBufferSize is the size of the buffer nginx reads config files through, NGX_CONF_BUFFER in src/core/ngx_conf_file.c
const NginxReadBufferSize = 4096

// ErrTooManyTokens is wrapped by the error Parse returns when a statement holds more tokens than
// ParseOptions.MaxStatementTokens
var ErrTooManyTokens = errors.New("too many tokens in one statement")

// ErrTooManyStatements is wrapped by the error Parse returns when a file holds more statements than
// ParseOptions.MaxStatements
var ErrTooManyStatements = errors.New("too many statements")

// maxDepth returns the nesting limit the options set
func (o ParseOptions) maxDepth() int {
	if o.MaxDepth <= 0 {
		return DefaultMaxDepth
	}
	return o.MaxDepth
}

// ParseFile reads and parses one nginx config file, without following includes, with the default options
func ParseFile(path string) ([]*Statement, error) {
	return ParseFileWithOptions(path, ParseOptions{})
}

// ParseFileWithOptions reads and parses one nginx config file, without following includes
func ParseFileWithOptions(path string, options ParseOptions) ([]*Statement, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	return ParseWithOptions(data, path, options)
}

// Parse parses one nginx config file the way nginx does, without following includes, with the default options.
// Tokens are read as nginx's ngx_conf_read_token reads them, and the bodies of Lua block directives
// are skipped the way lua-nginx-module's lexer skips them, so the statements match the ones nginx builds.
// Input that nginx rejects while reading the file returns an error, and so do blocks nested deeper than DefaultMaxDepth
func Parse(data []byte, file string) ([]*Statement, error) {
	return ParseWithOptions(data, file, ParseOptions{})
}

// ParseWithOptions parses one nginx config file as Parse does, with the given options.
// The statements it returns nest at most options.MaxDepth blocks deep, so code walking them recursively is bounded by it.
// Statements built or changed by hand have no such bound
func ParseWithOptions(data []byte, file string, options ParseOptions) ([]*Statement, error) {
	if index := bytes.IndexByte(data, 0); index >= 0 {
		line := 1 + bytes.Count(data[:index], []byte("\n"))
		return nil, fmt.Errorf("%s:%d: config contains a NUL byte, which nginx's file calls would read as the end of a path", file, line)
	}

	parser := &parser{data: data, file: file, line: 1, maxDepth: options.maxDepth(), maxStatements: options.MaxStatements, maxTokens: options.MaxStatementTokens}
	if options.ReadBufferSize > 0 {
		parser.bufSize = options.ReadBufferSize
	}
	statements, err := parser.parseBlock(0)
	if err != nil {
		return nil, fmt.Errorf("%s:%d: %w", file, parser.line, err)
	}

	return statements, nil
}

// parser holds the position while parsing one nginx config file
type parser struct {
	data     []byte
	file     string
	pos      int
	line     int
	maxDepth int

	// maxStatements is how many statements the file may hold, or zero or less for no limit, and statements counts them
	maxStatements int
	statements    int

	// maxTokens is how many tokens one statement may hold, or zero or less for no limit
	maxTokens int

	// shortStrings remembers the short string scans in Lua blocks that found no closing quote
	shortStrings shortStringFails

	// bufSize is the size of the simulated read buffer, or zero for the default lexer, and bufLast is where the data
	// the buffer holds ends, which is how far nginx has read the file
	bufSize int
	bufLast int
}

// tokenResult is how a run of ngx_conf_read_token ends
type tokenResult int

const (
	statementDone tokenResult = iota
	blockStart
	blockDone
	fileDone
)

// parseBlock parses statements until the end of the block or file, as ngx_conf_parse does.
// depth is how many blocks enclose the statements, with 0 for the top of the file
func (p *parser) parseBlock(depth int) ([]*Statement, error) {
	inBlock := depth > 0
	statements := []*Statement{}
	for {
		tokens, line, result, err := p.readToken()
		if err != nil {
			return nil, err
		}

		switch result {
		case fileDone:
			if inBlock {
				return nil, errors.New(`unexpected end of file, expecting "}"`)
			}
			return statements, nil
		case blockDone:
			if !inBlock {
				return nil, errors.New(`unexpected "}"`)
			}
			return statements, nil
		}

		p.statements++
		if p.maxStatements > 0 && p.statements > p.maxStatements {
			return nil, fmt.Errorf("%w: more than %d in one file", ErrTooManyStatements, p.maxStatements)
		}

		statement := &Statement{File: p.file, Line: line, Tokens: tokens}
		if result == blockStart {
			if depth >= p.maxDepth {
				return nil, fmt.Errorf("blocks nested more than %d deep", p.maxDepth)
			}

			statement.IsBlock = true
			if IsLuaBlockDirective(statement.Name()) {
				statement.IsLuaBlock = true
				skip := p.skipLuaBlock
				if p.bufSize > 0 {
					skip = p.skipLuaBlockExact
				}
				if err := skip(); err != nil {
					return nil, err
				}
			} else {
				block, err := p.parseBlock(depth + 1)
				if err != nil {
					return nil, err
				}
				statement.Block = block
			}
		}

		statements = append(statements, statement)
	}
}

// isSpace returns whether a byte separates tokens in an nginx config
func isSpace(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n'
}

// maxTokenLength is the longest parameter or comment the default lexer accepts. nginx reads a config in
// 4096-byte buffers and refuses a parameter that does not fit once its buffer is refilled, and lua-nginx-module
// refills the buffer when less than half remains, so the default lexer refuses anything longer than half the buffer.
const maxTokenLength = 2048

// readToken reads the tokens of one statement, following ngx_conf_read_token byte for byte, and returns the line its first token starts on.
// With a read buffer size set, it also refills the simulated buffer where nginx refills its own, and refuses a parameter
// or comment still unfinished when the buffer is full, as nginx does
func (p *parser) readToken() ([]Token, int, tokenResult, error) {
	tokens := []Token{}
	line := p.line
	needSpace := false
	lastSpace := true
	sharpComment := false
	variable := false
	quoted := false
	sQuoted := false
	dQuoted := false
	start := p.pos

	// bufStart and bufStartLine are nginx's start and start_line: where the unfinished part of the statement that
	// nginx keeps in its buffer starts, which skips the opening quote of a quoted token, and the line it is on
	bufStart := p.pos
	bufStartLine := p.line

	for {
		if p.bufSize > 0 && p.pos >= p.bufLast && p.bufLast < len(p.data) {
			if p.pos-bufStart == p.bufSize {
				p.line = bufStartLine
				return nil, 0, 0, tooLongParameter(p.data[bufStart:min(len(p.data), bufStart+10)], dQuoted, sQuoted)
			}
			p.bufLast = min(len(p.data), bufStart+p.bufSize)
		}

		if p.pos >= len(p.data) {
			if len(tokens) > 0 || !lastSpace {
				return nil, 0, 0, errors.New(`unexpected end of file, expecting ";" or "}"`)
			}
			return nil, line, fileDone, nil
		}

		ch := p.data[p.pos]
		p.pos++

		if p.bufSize == 0 && (!lastSpace || sharpComment) && p.pos-start > maxTokenLength {
			return nil, 0, 0, fmt.Errorf("parameter or comment longer than %d bytes, which nginx may refuse depending on where its read buffer is refilled", maxTokenLength)
		}

		if ch == '\n' {
			p.line++
			if sharpComment {
				sharpComment = false
			}
		}

		if sharpComment {
			continue
		}

		if quoted {
			quoted = false
			continue
		}

		if needSpace {
			if isSpace(ch) {
				lastSpace = true
				needSpace = false
				continue
			}

			if ch == ';' {
				return tokens, line, statementDone, nil
			}

			if ch == '{' {
				return tokens, line, blockStart, nil
			}

			if ch == ')' {
				lastSpace = true
				needSpace = false
			} else {
				return nil, 0, 0, fmt.Errorf(`unexpected "%c"`, ch)
			}
		}

		if lastSpace {
			start = p.pos - 1
			bufStart = start
			bufStartLine = p.line
			if ch == '"' || ch == '\'' {
				bufStart++
			}

			if isSpace(ch) {
				continue
			}

			if len(tokens) == 0 && ch != '#' {
				line = p.line
			}

			switch ch {
			case ';', '{':
				if len(tokens) == 0 {
					return nil, 0, 0, fmt.Errorf(`unexpected "%c"`, ch)
				}

				if ch == '{' {
					return tokens, line, blockStart, nil
				}
				return tokens, line, statementDone, nil
			case '}':
				if len(tokens) != 0 {
					return nil, 0, 0, errors.New(`unexpected "}"`)
				}
				return tokens, line, blockDone, nil
			case '#':
				sharpComment = true
				continue
			case '\\':
				quoted = true
				lastSpace = false
				continue
			case '"':
				dQuoted = true
				lastSpace = false
				continue
			case '\'':
				sQuoted = true
				lastSpace = false
				continue
			case '$':
				variable = true
				lastSpace = false
				continue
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
		if dQuoted {
			if ch == '"' {
				dQuoted = false
				needSpace = true
				found = true
			}
		} else if sQuoted {
			if ch == '\'' {
				sQuoted = false
				needSpace = true
				found = true
			}
		} else if isSpace(ch) || ch == ';' || ch == '{' {
			lastSpace = true
			found = true
		}

		if !found {
			continue
		}

		raw := p.data[start : p.pos-1]
		value := raw
		if needSpace {
			raw = p.data[start:p.pos]
			value = p.data[start+1 : p.pos-1]
		}
		if p.maxTokens > 0 && len(tokens) >= p.maxTokens {
			return nil, 0, 0, fmt.Errorf("%w: more than %d", ErrTooManyTokens, p.maxTokens)
		}
		tokens = append(tokens, Token{Raw: string(raw), Value: unescapeToken(value)})

		if ch == ';' {
			return tokens, line, statementDone, nil
		}

		if ch == '{' {
			return tokens, line, blockStart, nil
		}
	}
}

// tooLongParameter returns the error nginx reports for a parameter or comment still unfinished when its read buffer is full,
// given the first bytes of it
func tooLongParameter(started []byte, dQuoted bool, sQuoted bool) error {
	if dQuoted {
		return errors.New(`too long parameter, probably missing terminating """ character`)
	}
	if sQuoted {
		return errors.New(`too long parameter, probably missing terminating "'" character`)
	}
	return fmt.Errorf(`too long parameter "%s..." started`, started)
}

// unescapeToken removes the escapes nginx removes from a token
func unescapeToken(raw []byte) string {
	var value strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			switch raw[i+1] {
			case '"', '\'', '\\':
				i++
			case 't':
				value.WriteByte('\t')
				i++
				continue
			case 'r':
				value.WriteByte('\r')
				i++
				continue
			case 'n':
				value.WriteByte('\n')
				i++
				continue
			}
		}
		value.WriteByte(raw[i])
	}
	return value.String()
}
