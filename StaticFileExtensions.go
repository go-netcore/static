// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package static

import (
	"regexp"
	"strings"
)
import (
	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/static/internal"
)

var reg = regexp.MustCompile(internal.Pattern)

// UseStaticFiles register static file middleware to HTTP pipeline for
// support access to static files.
func UseStaticFiles(app http.IApplicationBuilder, options ...FileOptions) {
	if (len(options)) > 0 {
		for _, o := range options {
			if !strings.HasPrefix(o.RequestPath, "/") {
				o.RequestPath = "/" + o.RequestPath
			}
			if strings.HasSuffix(o.FileRootPath, "/") {
				o.FileRootPath, _ = strings.CutSuffix(o.FileRootPath, "/")
			}
			app.MapWhen(func(context http.IHttpContext) bool {
				return strings.HasPrefix(context.Request().Path().Get(), o.RequestPath)
			}, func(scope http.IApplicationBuilder) {
				scope.UseMiddleware(&internal.StaticFilePathMiddleware{}, o.FileRootPath)
			})
		}
	} else {
		app.MapWhen(func(context http.IHttpContext) bool {
			path := context.Request().Path().Get()
			sub := reg.FindStringSubmatch(path)
			accepts := context.Request().Headers().Accept().Get()
			if reg.Match([]byte(path)) {
				for _, v := range accepts {
					mime, ok := internal.HttpFileContentType[sub[4]][v]
					if  ok {
						context.Items()["__file_mime"] = mime
						return ok
					}
				}
			}
			return false
		}, func(scope http.IApplicationBuilder) {
			scope.UseMiddleware(&internal.StaticFileMiddleware{})
		})
	}
}
