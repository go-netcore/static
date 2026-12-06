// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

// Package static provides HTTP middleware for serving static files.
//
// The middleware supports two operating modes. Without FileOptions it serves
// web assets addressed with the framework's "~/" convention. The physical root
// comes from IHttpStaticFileFeature.WebRootPath when available, otherwise from
// <working-directory>/wwwroot. With FileOptions it maps a virtual RequestPath
// to a physical file directory. Relative file roots are resolved from
// IHttpStaticFileFeature.ContentRootPath, or from the working directory when the
// feature is unavailable; absolute roots are used directly.
//
// This module is middleware only. It does not create an HTTP server, host, or
// endpoint; callers must register it in a GO-NETCORE HTTP pipeline.
//
// # Requirements
//
// Go 1.21 or later, github.com/go-netcore/abs v1.0.2 or a compatible version,
// and github.com/go-netcore/core v1.0.2 or a compatible version are required.
//
// # Usage
//
//	static.UseStaticFiles(app)
//
//	static.UseStaticFiles(app, static.FileOptions{
//		RequestPath:  "/files",
//		FileRootPath: "files",
//		DefaultFile:  "index.html",
//		CacheControl: "public, max-age=3600",
//	})
//
// RequestPath matches complete path segments and is normalized to a leading
// slash without a trailing slash. Empty FileRootPath serves the content root;
// empty DefaultFile uses index.html. UseStaticFiles may be called repeatedly to
// register multiple virtual paths.
//
// # HTTP behavior
//
// GET and HEAD are served. Other methods continue to the next middleware. A
// missing file also continues, while a rejected path escape returns 404. File
// content is streamed with a bounded buffer instead of being loaded into memory.
// Responses include ETag, Last-Modified, Accept-Ranges and
// X-Content-Type-Options: nosniff, and support If-None-Match, If-Modified-Since,
// single byte ranges, If-Range, 206 and 416. Cache-Control is emitted only when
// configured. Content type is selected from the file extension, not Accept.
//
// # Security
//
// Parent segments, encoded traversal markers, NUL bytes, backslashes and
// symlinks that resolve outside the configured root are rejected. Files are
// opened before response metadata is taken and checked with os.SameFile to
// detect path replacement after resolution.
//
// # Lifecycle and concurrency
//
// Configure and register static middleware before the pipeline handles traffic.
// A configured middleware instance keeps immutable file-root and response-policy
// state and may serve concurrent requests. Configured roots should not be
// writable by untrusted local users.
//
// # Current limitations
//
// ETag is derived from modification time and size rather than a content hash.
// Multi-range requests fall back to a complete 200 response. Directory requests
// are served with the default file rather than redirected to a trailing slash.
// Precompressed files, directory listings and Content-Disposition are not
// implemented. Filesystem permission errors are logged and passed to the next
// middleware, which may ultimately produce a 404.
//
// # Core Objects
//
//	FileOptions
//	UseStaticFiles
package static
