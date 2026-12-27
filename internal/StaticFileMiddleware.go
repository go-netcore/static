// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"os"
	"path/filepath"
	"sync"
)
import (
	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/features"
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/threading"
	"github.com/go-netcore/logging"
)

// StaticFileMiddleware 提供框架 "~/" 约定路径下的 Web 资源服务。
type StaticFileMiddleware struct {
	_server         *StaticFileServer
	_workingDirOnce sync.Once
	_workingDir     string
}

func (t *StaticFileMiddleware) Ctor() {
	t._server = core.New[*StaticFileServer]()
}

func (t *StaticFileMiddleware) Ctor4Logger(logger *logging.Logger[StaticFileServer]) {
	if logger == nil {
		panic("the argument 'logger' cannot be nil")
	}
	t._server = core.New[*StaticFileServer](logger, defaultStaticFileName, "")
}

// InvokeAsync 识别并处理 Web 资源请求，其他请求直接交给后续中间件。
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
	return t._server.invoke(context, t.webRootPath(context), relative, next)
}

// webRootPath 优先读取宿主提供的 Web 根目录；缺失或为空时回退到缓存的
// 当前工作目录下的 wwwroot。
func (t *StaticFileMiddleware) webRootPath(context http.IHttpContext) string {
	if fs := features.Get[features.IHttpStaticFileFeature](context.Features()); fs != nil {
		if root := fs.WebRootPath(); root != "" {
			return root
		}
	}
	t._workingDirOnce.Do(func() {
		wd, err := os.Getwd()
		if err == nil {
			t._workingDir = wd
		}
	})
	if t._workingDir == "" {
		return "wwwroot"
	}
	return filepath.Join(t._workingDir, "wwwroot")
}
