# GO-NETCORE 静态文件中间件

[![Go Reference](https://pkg.go.dev/badge/github.com/go-netcore/static.svg)](https://pkg.go.dev/github.com/go-netcore/static)
[![Go 1.21+](https://img.shields.io/badge/Go-1.21%2B-00ADD8?logo=go&style=flat-square)](https://go.dev/dl/)
[![Apache-2.0 License](https://img.shields.io/badge/license-Apache--2.0-blue.svg?style=flat-square)](LICENSE)
[![Latest Tag](https://img.shields.io/github/v/tag/go-netcore/static.svg?style=flat-square)](https://github.com/go-netcore/static/tags)

<div align="left">

中文 | [English](README_EN.md)

</div>

`static` 为 GO-NETCORE HTTP 管线提供静态文件中间件。它支持 Web 资源 `~/` 路径和虚拟目录到物理目录的映射，提供路径边界校验、流式输出、MIME、ETag、Last-Modified、条件请求、单段 Range 和缓存响应头。

本模块只提供中间件，不创建 HTTP 服务器、主机或端点。调用方必须把它注册到现有 HTTP 管线，并由宿主模块负责监听和请求调度。

## 使用要求

- Go 1.21 或更高版本。
- `github.com/go-netcore/abs v1.0.8` 或兼容版本。
- `github.com/go-netcore/core v1.0.8` 或兼容版本。
- `github.com/go-netcore/logging v1.0.6` 或兼容版本。
- 快速开始示例还使用 `github.com/go-netcore/http v1.0.5` 和 `github.com/go-netcore/ginject v1.0.7` 构建管线。

## 安装

```bash
go get github.com/go-netcore/static@latest
```

## 快速开始

下面的程序创建 HTTP 应用构建器，注册 Web 资源中间件和一个 `/files` 虚拟目录，最后构建处理管线；它不会启动服务器：

```go
package main

import (
	"fmt"

	abshttp "github.com/go-netcore/abs/http"
	"github.com/go-netcore/core"
	"github.com/go-netcore/ginject"
	netcorehttp "github.com/go-netcore/http"
	"github.com/go-netcore/static"
)

func main() {
	services := core.New[*ginject.ServiceCollection]()
	ginject.AddSingleton[abshttp.IMiddlewareFactory, *abshttp.MiddlewareFactory](services)
	app := core.New[*netcorehttp.ApplicationBuilder](services.BuildServiceProvider())

	static.UseStaticFiles(app)
	static.UseStaticFiles(app, static.FileOptions{
		RequestPath:  "/files",
		FileRootPath: "files",
		DefaultFile:  "index.html",
		CacheControl: "public, max-age=3600",
	})

	fmt.Printf("static pipeline ready: %T\n", app.Build())
}
```

无 `FileOptions` 时，请求路径中包含 `/~` 的部分按 Web 资源处理。物理根优先取 `IHttpStaticFileFeature.WebRootPath()`；该特征不可用或返回空值时，使用当前工作目录下的 `wwwroot`，回退工作目录在中间件实例内只解析一次。

配置模式下，空值或相对 `FileRootPath` 优先相对 `IHttpStaticFileFeature.ContentRootPath()` 解析；该特征不可用或返回空值时相对工作目录解析，回退工作目录在中间件实例内只解析一次。绝对路径经清理后直接使用。`RequestPath` 必须非空并按完整路径段匹配，`/files` 不会匹配 `/filesx`。

## 主要能力

- `UseStaticFiles(app)` 注册 `~/` Web 资源服务。
- `UseStaticFiles(app, options...)` 注册一个或多个虚拟目录映射。
- `RequestPath` 必须非空，自动补前导 `/`、移除尾 `/`，并拒绝 `..`、NUL 和反斜杠。
- `DefaultFile` 在目录请求时服务默认文件，空值使用 `index.html`。
- `CacheControl` 去除首尾空白后非空时写入同名响应头。
- GET 与 HEAD 由中间件处理；其他方法继续后续管线。
- 文件不存在时继续后续管线；越界路径返回 404。
- 文件内容按固定大小（默认 32 KiB）的池化缓冲区流式写出，不整体读入内存。
- 支持 `ETag`、`Last-Modified`、`If-None-Match`、`If-Modified-Since` 与 304。
- 支持单段 `Range`、206、416、`Content-Range` 和 `If-Range`。
- 响应包含 `Accept-Ranges: bytes` 和 `X-Content-Type-Options: nosniff`。
- MIME 由请求逻辑路径（符号链接解析前）的扩展名决定，不受请求 `Accept` 影响。

## 安全边界

中间件拒绝父目录段、编码穿越标记、NUL、反斜杠，以及解析后越过配置根目录的符号链接。文件先打开，再使用打开句柄的元数据生成响应，并通过 `os.SameFile` 检测路径解析后的替换。

**部署要求：** 静态根目录不应授予不可信本地用户写权限。仍有极短的校验到打开窗口，根目录写权限会放大本地替换风险。

## 生命周期与并发

静态中间件必须在管线开始处理流量前注册。已完成配置的中间件实例保持配置根目录和响应策略不变，可并发服务请求。已解析的真实根路径会在请求根路径变化时刷新；缺少宿主特征时，回退工作目录每实例只解析一次。文件句柄按请求独立打开；复制缓冲区来自 `sync.Pool`，并发请求不会共享同一缓冲区，但缓冲区会跨请求复用。

响应错误遵循 HTTP 任务错误传播：打开或复制失败会记录日志并结束响应任务；如果响应已经开始且复制短读，中间件会中止连接，避免错误长度的响应被 keep-alive 复用。

## 当前限制

- ETag 由修改时间和文件大小生成，不是内容哈希；内容变化但元数据不变时可能错误返回 304。
- 只实现单段 Range；多段 Range 当前返回完整 200。
- 目录请求直接服务默认文件，不重定向到带尾斜杠 URL。
- 不提供目录列表、预压缩文件、内容哈希文件名或 `Content-Disposition`。
- 路径解析阶段的文件系统错误会使请求回退后续管线，最终可能表现为 404；解析成功后，打开、元数据校验或复制错误会记录日志并结束响应任务，响应尚未开始时状态为 500。

## 文档

- [API 参考](https://pkg.go.dev/github.com/go-netcore/static)
- [指南](https://doc.go-netcore.net/cn/static)
- [源码仓库](https://github.com/go-netcore/static)

## 许可证

本项目使用 [Apache License 2.0](LICENSE)。
