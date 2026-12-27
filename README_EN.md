# GO-NETCORE Static File Middleware

[![Go Reference](https://pkg.go.dev/badge/github.com/go-netcore/static.svg)](https://pkg.go.dev/github.com/go-netcore/static)
[![Go 1.21+](https://img.shields.io/badge/Go-1.21%2B-00ADD8?logo=go&style=flat-square)](https://go.dev/dl/)
[![Apache-2.0 License](https://img.shields.io/badge/license-Apache--2.0-blue.svg?style=flat-square)](LICENSE)
[![Latest Tag](https://img.shields.io/github/v/tag/go-netcore/static.svg?style=flat-square)](https://github.com/go-netcore/static/tags)

<div align="left">

[中文](README.md) | English

</div>

`static` provides static-file middleware for the GO-NETCORE HTTP pipeline. It serves web assets through the `~/` convention and maps virtual directories to physical file roots, with path-boundary checks, streaming output, MIME resolution, ETag, Last-Modified, conditional requests, single-range responses, and cache headers.

This module is middleware only. It does not create an HTTP server, host, or endpoint. Callers register it in an existing HTTP pipeline, while the host module owns listening and request scheduling.

## Requirements

- Go 1.21 or later.
- `github.com/go-netcore/abs v1.0.8` or a compatible version.
- `github.com/go-netcore/core v1.0.8` or a compatible version.
- `github.com/go-netcore/logging v1.0.6` or a compatible version.
- The quick-start example also uses `github.com/go-netcore/http v1.0.5` and `github.com/go-netcore/ginject v1.0.7` to construct the pipeline.

## Installation

```bash
go get github.com/go-netcore/static@latest
```

## Quick Start

The program below creates an HTTP application builder, registers web assets and a `/files` virtual directory, and builds the pipeline without starting a server:

```go
package main

import (
	"fmt"

	abshttp "github.com/go-netcore/abs/http"
	"github.com/go-netcore/core"
	"github.com/go-netcore/ginject"
	netcorehttp "github.com/go-netcore/http"
	"github.com/go-netcore/static"
)

func main() {
	services := core.New[*ginject.ServiceCollection]()
	ginject.AddSingleton[abshttp.IMiddlewareFactory, *abshttp.MiddlewareFactory](services)
	app := core.New[*netcorehttp.ApplicationBuilder](services.BuildServiceProvider())

	static.UseStaticFiles(app)
	static.UseStaticFiles(app, static.FileOptions{
		RequestPath:  "/files",
		FileRootPath: "files",
		DefaultFile:  "index.html",
		CacheControl: "public, max-age=3600",
	})

	fmt.Printf("static pipeline ready: %T\n", app.Build())
}
```

Without `FileOptions`, request paths containing `/~` are treated as web assets. The physical root comes from `IHttpStaticFileFeature.WebRootPath()` when available and non-empty; otherwise `wwwroot` below the working directory is used. The fallback working directory is resolved once per middleware instance.

In configured mode, an empty or relative `FileRootPath` is resolved from `IHttpStaticFileFeature.ContentRootPath()` when available and non-empty; otherwise it is resolved from the working directory, whose fallback is resolved once per middleware instance. Absolute paths are cleaned and used directly. `RequestPath` must be non-empty and matches complete path segments, so `/files` does not match `/filesx`.

## Capabilities

- `UseStaticFiles(app)` registers web-asset serving for `~/` paths.
- `UseStaticFiles(app, options...)` registers one or more virtual-directory mappings.
- `RequestPath` must be non-empty, gains a leading slash, loses a trailing slash, and rejects `..`, NUL, and backslashes.
- `DefaultFile` is served for directory requests; an empty value uses `index.html`.
- `CacheControl`, after trimming surrounding whitespace, is written as the response header of the same name when non-empty.
- GET and HEAD are handled; other methods continue to the next middleware.
- Missing files continue; rejected path escapes return 404.
- File content is streamed through a fixed-size pooled buffer (32 KiB by default) rather than loaded into memory.
- `ETag`, `Last-Modified`, `If-None-Match`, `If-Modified-Since`, and 304 are supported.
- Single `Range` requests support 206, 416, `Content-Range`, and `If-Range`.
- Responses include `Accept-Ranges: bytes` and `X-Content-Type-Options: nosniff`.
- MIME type is selected from the extension of the logical request path before symlink resolution, independent of the request `Accept` header.

## Security Boundary

The middleware rejects parent segments, encoded traversal markers, NUL bytes, backslashes, and symlinks that resolve outside the configured root. A file is opened before response metadata is generated, and `os.SameFile` detects replacement after path resolution.

**Deployment requirement:** the static root must not be writable by untrusted local users. A short validation-to-open window remains, and writable roots amplify local replacement risk.

## Lifecycle and Concurrency

Register static middleware before the pipeline accepts traffic. A configured middleware instance keeps its configured roots and response policy immutable and can serve concurrent requests. Resolved physical roots are refreshed when the requested root changes; the working-directory fallback is resolved once per instance. Each request opens its own file handle, while copy buffers come from `sync.Pool`: concurrent requests never share a buffer, but buffers are reused across requests.

Response errors follow HTTP task propagation. Open or copy failures are logged and end the response task. If copying fails after response start, the middleware aborts the connection so a response with an incorrect length cannot be reused by keep-alive.

## Current Limitations

- ETag is derived from modification time and size, not a content hash; metadata-preserving content changes may incorrectly produce 304.
- Only single-range requests are implemented; multi-range requests currently return the complete file with 200.
- Directory requests serve the default file instead of redirecting to a trailing-slash URL.
- Directory listings, precompressed files, content-hashed names, and `Content-Disposition` are not provided.
- Filesystem errors during path resolution pass the request to the next middleware and may ultimately produce 404; errors after resolution (open, metadata validation, or copy) are logged and end the response task, producing 500 if the response has not started.

## Documentation

- [API reference](https://pkg.go.dev/github.com/go-netcore/static)
- [Guide](https://doc.go-netcore.net/en/static)
- [Source repository](https://github.com/go-netcore/static)

## License

This project is licensed under the [Apache License 2.0](LICENSE).
