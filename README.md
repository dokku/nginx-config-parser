# nginx-config-parser

A Go package that parses nginx config files the way nginx itself reads them.

Tools that check an nginx config before nginx loads it are only as good as their parser. When the checker and nginx split a file into directives differently, a config can pass the check while nginx reads a directive the checker never saw. This package exists to close that gap: its tokenizer is a byte-for-byte translation of nginx's `ngx_conf_read_token`, and the bodies of `*_by_lua_block` directives are skipped the way lua-nginx-module's lexer skips them.

## Usage

```go
import nginxconfig "github.com/dokku/nginx-config-parser"

statements, err := nginxconfig.ParseFile("/etc/nginx/nginx.conf")
if err != nil {
	return err
}

for _, statement := range statements {
	fmt.Println(statement.Name(), statement.Args())
}
```

Each `Statement` keeps its tokens both as written (`Token.Raw`, including quotes) and as nginx reads them (`Token.Value`, with quotes and escapes removed). Includes are not followed; `IncludeFiles` returns the files an `include` directive reads, in the order nginx reads them. `IncludeFilesFS` does the same through an `io/fs.FS` rooted at `/`, taking and returning absolute nginx paths, and `FSPath` converts such a path for that filesystem. `IncludeFiles` is `IncludeFilesFS` over `os.DirFS("/")`, so a relative include path needs an absolute conf root.

## Behavior

- Input that nginx rejects while reading a file, such as an empty statement, a stray `}` or an unterminated quote, returns an error.
- `include` patterns are matched the way glob(3) matches them. Patterns using `[` or a backslash are refused, since Go's `filepath.Match` reads them differently.
- A parameter or comment longer than 2048 bytes is refused. nginx refuses one that fills its 4096 byte read buffer, which depends on how the parameter ends, so the parser stops well short of it.
- A Lua block body with a single string, comment or stretch of code longer than 2048 bytes is refused, since lua-nginx-module only sees part of such a body at a time. This includes a quote left open for more than 2048 bytes on one line, such as a string continued with a backslash at the end of the line, which nginx accepts by skipping the unclosed quote and reading the braces after it.
- `ParseOptions.ReadBufferSize` turns on a mode that reads the file through a simulated copy of nginx's read buffer of that many bytes, refilled where nginx and lua-nginx-module refill theirs, so the parser accepts and refuses exactly what nginx does, buffer boundaries included, instead of refusing the two cases above. `NginxReadBufferSize` is the size nginx uses (`NGX_CONF_BUFFER`, 4096 bytes). In this mode a parameter or comment is refused once it fills the buffer, with nginx's `too long parameter` error, and a Lua block is read with the module's buffer, so a body the module reads differently depending on where the buffer ends is read the way the module reads it, and its errors are the module's. When nothing in the buffer matches a Lua token, the module skips those bytes without counting their newlines, so after such a block the lines in statements and errors are the lines nginx reports, which can be lower than the real ones. Zero or less keeps the default lexer. `MaxDepth`, `MaxStatements` and `MaxStatementTokens` apply in both modes, and both take linear time.
- A NUL byte is refused in both modes, though nginx reads it, since nginx's file calls would read it as the end of a path.
- Blocks nested more than 128 levels deep in one file (`DefaultMaxDepth`) return an error naming the file and line where the limit was crossed, before the parser reads into them. nginx has no such limit, but the parser's stack and memory grow with the depth. Lua blocks count like any other block. `ParseWithOptions` and `ParseFileWithOptions` take a `ParseOptions` whose `MaxDepth` sets another limit; zero or less means the default. The limit is per file, so includes are not counted.
- `ParseOptions.MaxStatements` limits how many statements one file may hold, blocks and the statements inside them included. Parsing stops at the first statement past it, without reading the rest of the file, and returns an error wrapping `ErrTooManyStatements`. Zero or less means no limit.
- `ParseOptions.MaxStatementTokens` limits how many tokens one statement may hold, its directive name included. Parsing stops as soon as a statement's tokens pass it, so memory stays bounded however long the statement is, and returns an error wrapping `ErrTooManyTokens`. Each statement inside a block, such as each entry of a `map`, is counted on its own. Zero or less means no limit.
- Statements returned by the parser nest no deeper than the limit, so code that walks them recursively is bounded by it. Statements built or changed by hand have no such bound, and code walking them must bound itself.
- `IsValueBlock` reports the core blocks, such as `map` and `types`, whose entries nginx reads as values instead of directives.

## Testing

```shell
go test ./...
```

The differential tests compare the parser with a real nginx binary on random input. They need nginx and lua-nginx-module installed:

```shell
NGINX_DIFFERENTIAL=1 NGINX_LUA_MODULE='/etc/nginx/modules-enabled/*.conf' go test -run TestDifferential -v ./
```

`NGINX_LUA_MODULE` is a file to include that loads lua-nginx-module. Leave it unset to skip the Lua tests, or point it at an empty file for an nginx with the module built in, such as OpenResty. `NGINX_BINARY` names another nginx binary to test against. `TestDifferentialReadBuffer` checks the `ReadBufferSize` mode on configs that reach past the read buffer, comparing the error message and line too, and `NGINX_DIFFERENTIAL_FAILURES` names a directory to write the configs it disagrees on to.

CI runs them against nginx 1.18.0 on Ubuntu 22.04, which has no lua-nginx-module package, nginx 1.24.0 on Ubuntu 24.04, nginx 1.28.3 on Ubuntu 26.04, the latest nginx mainline release, and the latest OpenResty release.

## License

MIT, see [LICENSE](LICENSE). Parts of the parser are translated from nginx and follow lua-nginx-module, both BSD licensed; their notices are in [NOTICE](NOTICE).
