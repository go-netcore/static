// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package internal

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/features"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/core/threading"
)

// StaticPathOptions configures a physical directory mapped to a request path.
type StaticPathOptions struct {
	RequestPath  string
	FileRootPath string
	DefaultFile  string
	CacheControl string
}

// StaticFilePathMiddleware serves files from a configured physical directory.
type StaticFilePathMiddleware struct {
	_server      *staticFileServer
	_requestPath string
	_fileRoot    string
}

func (t *StaticFilePathMiddleware) Ctor() {
	t.configure(StaticPathOptions{RequestPath: "/"}, nil)
}

func (t *StaticFilePathMiddleware) Ctor4Options(options StaticPathOptions) {
	t.configure(options, nil)
}

func (t *StaticFilePathMiddleware) Ctor_(options StaticPathOptions, logger logging.ILogger) {
	t.configure(options, logger)
}

func (t *StaticFilePathMiddleware) configure(options StaticPathOptions, logger logging.ILogger) {
	requestPath, err := NormalizeRequestPath(options.RequestPath)
	if err != nil {
		panic("StaticFilePathMiddleware: " + err.Error())
	}
	defaultFile, err := NormalizeDefaultFile(options.DefaultFile)
	if err != nil {
		panic("StaticFilePathMiddleware: " + err.Error())
	}
	if strings.ContainsRune(options.FileRootPath, '\x00') {
		panic("StaticFilePathMiddleware: file root path contains an invalid character")
	}
	t._requestPath = requestPath
	t._fileRoot = options.FileRootPath
	t._server = newStaticFileServer(logger, defaultFile, options.CacheControl)
}

func (t *StaticFilePathMiddleware) server() *staticFileServer {
	if t._server == nil {
		t.Ctor()
	}
	return t._server
}

func (t *StaticFilePathMiddleware) InvokeAsync(context http.IHttpContext, next http.RequestHandler) threading.Task {
	if context == nil {
		panic("static file context cannot be nil")
	}
	if next == nil {
		panic("static file next handler cannot be nil")
	}

	relative, ok := TrimRequestPathPrefix(context.Request().Path().Get(), t._requestPath)
	if !ok {
		return next(context)
	}
	root := resolveFileRoot(contentRootPath(context), t._fileRoot)
	return t.server().invoke(context, root, relative, next)
}

func contentRootPath(context http.IHttpContext) string {
	if fs := features.Get[features.IHttpStaticFileFeature](context.Features()); fs != nil {
		if root := fs.ContentRootPath(); root != "" {
			return root
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

func resolveFileRoot(contentRoot, fileRoot string) string {
	if fileRoot == "" {
		return contentRoot
	}
	if filepath.IsAbs(fileRoot) {
		return filepath.Clean(fileRoot)
	}
	return filepath.Join(contentRoot, filepath.FromSlash(strings.TrimLeft(fileRoot, "/\\")))
}
