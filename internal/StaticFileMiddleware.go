// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package internal

import (
	"github.com/go-netcore/core/logging"
	"os"
	"regexp"
)
import (
	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/features"
	"github.com/go-netcore/core/threading"
)

const Pattern string = "(/[\\w\\d_]+)?(/~)(/.*\\.(.*))"

type StaticFileMiddleware struct {
	_reg *regexp.Regexp
	_log logging.ILogger
}

func (t *StaticFileMiddleware) Ctor() {
	t._reg = regexp.MustCompile(Pattern)
}

func (t *StaticFileMiddleware) Ctor4Logger(logger logging.ILogger) {
	t.Ctor()
	t._log = logger
}

func (t *StaticFileMiddleware) InvokeAsync(context http.IHttpContext, _ http.RequestHandler) threading.Task {
	sub := t._reg.FindStringSubmatch(context.Request().Path().Get())
	var path string
	if fs := features.Get[features.IHttpStaticFileFeature](context.Features()); fs != nil {
		path = fs.WebRootPath()
	} else {
		wd, _ := os.Getwd()
		path = wd + "/wwwroot"
	}

	response := context.Response()
	if file, err := os.ReadFile(path + sub[3]); err == nil {
		return response.WriteAsync(string(file), context.Items()["__file_mime"].(string), "utf-8", nil)
	} else {
		response.StatusCode().Set(404)
	}
	return response.CompleteAsync()
}
