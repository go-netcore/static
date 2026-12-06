// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package static

// FileOptions configures a static file request path.
type FileOptions struct {
	// RequestPath is the virtual request path prefix. A request must match a
	// complete path segment, so "/files" does not match "/filesx".
	RequestPath string
	// FileRootPath is the physical directory served for RequestPath. Relative
	// values are resolved from the content root; empty means the content root.
	FileRootPath string
	// DefaultFile is served when the requested path resolves to a directory.
	// Empty uses "index.html".
	DefaultFile string
	// CacheControl sets the Cache-Control response header when non-empty.
	CacheControl string
}
