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
- A Lua block body with a single string, comment or stretch of code longer than 2048 bytes is refused, since lua-nginx-module only sees part of such a body at a time.
- `IsValueBlock` reports the core blocks, such as `map` and `types`, whose entries nginx reads as values instead of directives.

## Testing

```shell
go test ./...
```

The differential tests compare the parser with a real nginx binary on random input. They need nginx and lua-nginx-module installed:

```shell
NGINX_DIFFERENTIAL=1 NGINX_LUA_MODULE='/etc/nginx/modules-enabled/*.conf' go test -run TestDifferential -v ./
```

`NGINX_LUA_MODULE` is a file to include that loads lua-nginx-module. Leave it unset to skip the Lua tests, or point it at an empty file for an nginx with the module built in, such as OpenResty. `NGINX_BINARY` names another nginx binary to test against.

CI runs them against nginx 1.18.0 on Ubuntu 22.04, which has no lua-nginx-module package, nginx 1.24.0 on Ubuntu 24.04, nginx 1.28.3 on Ubuntu 26.04, the latest nginx mainline release, and the latest OpenResty release.

## License

MIT, see [LICENSE](LICENSE). Parts of the parser are translated from nginx and follow lua-nginx-module, both BSD licensed; their notices are in [NOTICE](NOTICE).
