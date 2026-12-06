// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package internal

import (
	"os"
	"path/filepath"

	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/features"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/core/threading"
)

// StaticFileMiddleware serves web assets addressed with the "~/" convention.
type StaticFileMiddleware struct {
	_server *staticFileServer
}

func (t *StaticFileMiddleware) Ctor() {
	t._server = newStaticFileServer(nil, defaultStaticFileName, "")
}

func (t *StaticFileMiddleware) Ctor4Logger(logger logging.ILogger) {
	t._server = newStaticFileServer(logger, defaultStaticFileName, "")
}

func (t *StaticFileMiddleware) server() *staticFileServer {
	if t._server == nil {
		t.Ctor()
	}
	return t._server
}

func (t *StaticFileMiddleware) InvokeAsync(context http.IHttpContext, next http.RequestHandler) threading.Task {
	if context == nil {
		panic("static file context cannot be nil")
	}
	if next == nil {
		panic("static file next handler cannot be nil")
	}

	relative, ok := WebAssetRelativePath(context.Request().Path().Get())
	if !ok {
		return next(context)
	}
	return t.server().invoke(context, webRootPath(context), relative, next)
}

func webRootPath(context http.IHttpContext) string {
	if fs := features.Get[features.IHttpStaticFileFeature](context.Features()); fs != nil {
		if root := fs.WebRootPath(); root != "" {
			return root
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		return "wwwroot"
	}
	return filepath.Join(wd, "wwwroot")
}
