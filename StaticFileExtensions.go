// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package static

import (
	"fmt"

	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/static/internal"
)

// UseStaticFiles register static file middleware to HTTP pipeline for
// support access to static files.
func UseStaticFiles(app http.IApplicationBuilder, options ...FileOptions) {
	if app == nil {
		panic("UseStaticFiles: application builder cannot be nil")
	}
	if len(options) == 0 {
		app.UseMiddleware(&internal.StaticFileMiddleware{})
		return
	}
	for i := range options {
		option := options[i]
		requestPath, err := internal.NormalizeRequestPath(option.RequestPath)
		if err != nil {
			panic(fmt.Sprintf("UseStaticFiles: options[%d].RequestPath is invalid: %v", i, err))
		}
		defaultFile, err := internal.NormalizeDefaultFile(option.DefaultFile)
		if err != nil {
			panic(fmt.Sprintf("UseStaticFiles: options[%d].DefaultFile is invalid: %v", i, err))
		}
		app.UseMiddleware(&internal.StaticFilePathMiddleware{}, internal.StaticPathOptions{
			RequestPath:  requestPath,
			FileRootPath: option.FileRootPath,
			DefaultFile:  defaultFile,
			CacheControl: option.CacheControl,
		})
	}
}
