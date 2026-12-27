// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package static

// FileOptions configures a static file request path.
type FileOptions struct {
	// RequestPath is the non-empty virtual request path prefix. It is normalized
	// to a leading slash without a trailing slash and rejects NUL, backslashes,
	// and ".." segments. A request must match a complete path segment, so
	// "/files" does not match "/filesx".
	RequestPath string
	// FileRootPath is the physical directory served for RequestPath. Empty means
	// the content root. Relative values are resolved from the content root, or
	// from the working directory when that feature is unavailable or empty;
	// absolute values are cleaned and used directly.
	FileRootPath string
	// DefaultFile is served when the requested path resolves to a directory.
	// Empty uses "index.html". Path separators, NUL, "." and ".." are rejected.
	DefaultFile string
	// CacheControl sets the Cache-Control response header after surrounding
	// whitespace is trimmed, when the result is non-empty.
	CacheControl string
}
