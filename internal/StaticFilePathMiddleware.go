// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package internal

import (
	"github.com/go-netcore/abs/http/features"
	"github.com/go-netcore/core/logging"
	"os"
	"regexp"
	"strings"
)
import (
	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/core/threading"
)

type StaticFilePathMiddleware struct {
	_reg 	*regexp.Regexp
	_root	string
	_log	logging.ILogger
}

func (t *StaticFilePathMiddleware) Ctor() {
	t._reg = regexp.MustCompile("(/[\\w\\d_]+)?(/.*\\.(.*))")
}
func (t *StaticFilePathMiddleware) Ctor_(logger logging.ILogger, root string) {
	t.Ctor()
	t._root = "/" + strings.TrimPrefix(root, "/")
	t._log = logger
}

func (t *StaticFilePathMiddleware) InvokeAsync(context http.IHttpContext, _ http.RequestHandler) threading.Task {
	sub := t._reg.FindStringSubmatch(context.Request().Path().Get())
	var path string
	if fs := features.Get[features.IHttpStaticFileFeature](context.Features()); fs != nil {
		path = "/" + strings.TrimPrefix(fs.ContentRootPath(), "/")
	} else {
		path, _ = os.Getwd()
	}

	response := context.Response()
	if file, err := os.ReadFile(path + t._root + sub[2]); err == nil {
		accepts := context.Request().Headers().Accept().Get()
		for _, v := range accepts {
			if mime, ok := HttpFileContentType[sub[3]][v]; ok {
				return response.WriteAsync(string(file), mime, "utf-8", nil)
			}
		}
		return response.WriteAsync(string(file), "text/plain", "utf-8", nil)
	} else {
		response.StatusCode().Set(404)
	}
	return response.CompleteAsync()
}
