// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/features"
	"github.com/go-netcore/core/threading"
	"github.com/go-netcore/logging"
)

// StaticPathOptions 描述虚拟请求路径到物理目录的内部映射配置。
type StaticPathOptions struct {
	// RequestPath 是已完成规范化的虚拟请求路径前缀。
	RequestPath string
	// FileRootPath 是静态文件物理根目录；空值表示内容根目录。
	FileRootPath string
	// DefaultFile 是目录请求使用的默认文件名。
	DefaultFile string
	// CacheControl 是写入 Cache-Control 响应头的值。
	CacheControl string
}

// StaticFilePathMiddleware 把匹配虚拟前缀的请求映射到配置的物理目录。
type StaticFilePathMiddleware struct {
	_server         *StaticFileServer
	_requestPath    string
	_fileRoot       string
	_workingDirOnce sync.Once
	_workingDir     string
}

func (t *StaticFilePathMiddleware) Ctor() {
	t.configure(StaticPathOptions{RequestPath: "/"}, nil)
}

func (t *StaticFilePathMiddleware) Ctor4Options(options StaticPathOptions) {
	t.configure(options, nil)
}

func (t *StaticFilePathMiddleware) Ctor_(options StaticPathOptions, logger *logging.Logger[StaticFileServer]) {
	t.configure(options, logger)
}

// configure 校验并归一化配置，构造内部静态文件服务实例。
func (t *StaticFilePathMiddleware) configure(options StaticPathOptions, logger *logging.Logger[StaticFileServer]) {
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
	server := &StaticFileServer{}
	server.Ctor_(logger, defaultFile, options.CacheControl)
	t._server = server
}

// InvokeAsync 匹配虚拟请求前缀，并将静态文件请求交给内部服务处理。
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
	root := t._fileRoot
	if root == "" || !filepath.IsAbs(root) {
		root = resolveFileRoot(t.contentRootPath(context), root)
	} else {
		root = filepath.Clean(root)
	}
	return t._server.invoke(context, root, relative, next)
}

// contentRootPath 优先返回宿主提供的内容根目录；缺失或为空时返回缓存的工作目录。
func (t *StaticFilePathMiddleware) contentRootPath(context http.IHttpContext) string {
	if fs := features.Get[features.IHttpStaticFileFeature](context.Features()); fs != nil {
		if root := fs.ContentRootPath(); root != "" {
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
		return "."
	}
	return t._workingDir
}

// resolveFileRoot 根据内容根目录与配置值计算最终物理根目录。
func resolveFileRoot(contentRoot, fileRoot string) string {
	if fileRoot == "" {
		return contentRoot
	}
	if filepath.IsAbs(fileRoot) {
		return filepath.Clean(fileRoot)
	}
	return filepath.Join(contentRoot, filepath.FromSlash(strings.TrimLeft(fileRoot, "/\\")))
}
