// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)
import (
	abshttp "github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/header"
	"github.com/go-netcore/abs/http/methods"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/core/threading"
)

// 静态文件处理过程中的内部错误分类。
var (
	errPathTraversal = errors.New("static file path escapes the configured root")
	errNotFound      = errors.New("static file was not found")
	errInvalidRange  = errors.New("invalid byte range")
)

// 默认静态文件名与复制缓冲区大小。
const (
	defaultStaticFileName       = "index.html"
	defaultStaticCopyBufferSize = 32 * 1024
)

// staticFileCopyBufferPool 复用固定大小的静态文件复制缓冲区。
var staticFileCopyBufferPool = sync.Pool{
	New: func() any {
		buffer := make([]byte, defaultStaticCopyBufferSize)
		return &buffer
	},
}

// resolvedStaticFile 保存解析后的打开路径、MIME 逻辑路径和文件元数据。
type resolvedStaticFile struct {
	// openPath 是完成符号链接解析后的真实文件路径，用于打开和安全校验。
	openPath string
	// contentTypePath 是符号链接解析前的逻辑请求路径，用于判定 MIME。
	contentTypePath string
	// info 是解析阶段记录的文件信息，用于打开后通过 os.SameFile 校验替换。
	info os.FileInfo
}

// StaticFileServer 实现静态文件解析、条件请求、Range 与流式响应写入。
type StaticFileServer struct {
	_logger         logging.ILogger
	_defaultFile    string
	_cacheControl   string
	_copyBufferSize int
	_rootMu         sync.RWMutex
	_rootKey        string
	_rootPath       string
}

func (t *StaticFileServer) Ctor() {
	t._logger = nil
	t._defaultFile = defaultStaticFileName
	t._cacheControl = ""
	t._copyBufferSize = defaultStaticCopyBufferSize
	t._rootKey = ""
	t._rootPath = ""
}

func (t *StaticFileServer) Ctor_(logger logging.ILogger, defaultFile, cacheControl string) {
	t.Ctor()
	normalizedDefaultFile, err := NormalizeDefaultFile(defaultFile)
	if err != nil {
		panic("static file server: " + err.Error())
	}
	if strings.ContainsAny(cacheControl, "\r\n") {
		panic("static file server: cache control contains a newline")
	}
	t._logger = logger
	t._defaultFile = normalizedDefaultFile
	t._cacheControl = strings.TrimSpace(cacheControl)
}

// WebAssetRelativePath 从请求路径中提取框架 "~/" 约定标记之后的相对路径。
func WebAssetRelativePath(requestPath string) (string, bool) {
	index := strings.Index(requestPath, "/~")
	if index < 0 {
		return "", false
	}
	relative := requestPath[index+2:]
	if relative != "" && !strings.HasPrefix(relative, "/") {
		return "", false
	}
	return relative, true
}

// NormalizeRequestPath 校验并规范化配置的虚拟请求路径。
func NormalizeRequestPath(value string) (string, error) {
	if value == "" {
		return "", errors.New("request path cannot be empty")
	}
	if strings.ContainsRune(value, '\x00') || strings.Contains(value, "\\") {
		return "", errors.New("request path contains an invalid character")
	}
	if !strings.HasPrefix(value, "/") {
		value = "/" + value
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == ".." {
			return "", errors.New("request path cannot contain '..' segments")
		}
	}
	cleaned := path.Clean(value)
	if cleaned == "/" {
		return cleaned, nil
	}
	return strings.TrimSuffix(cleaned, "/"), nil
}

// TrimRequestPathPrefix 仅在配置前缀结束于完整路径段边界时移除该前缀。
func TrimRequestPathPrefix(requestPath, prefix string) (string, bool) {
	if prefix == "/" || prefix == "" {
		return requestPath, true
	}
	if requestPath == prefix {
		return "", true
	}
	if strings.HasPrefix(requestPath, prefix) && len(requestPath) > len(prefix) && requestPath[len(prefix)] == '/' {
		return requestPath[len(prefix):], true
	}
	return "", false
}

// NormalizeDefaultFile 校验目录默认文件名；空值解析为 "index.html"。
func NormalizeDefaultFile(value string) (string, error) {
	if value == "" {
		return defaultStaticFileName, nil
	}
	if strings.ContainsRune(value, '\x00') || strings.ContainsAny(value, "/\\") || value == "." || value == ".." {
		return "", errors.New("default file must be a file name without path separators")
	}
	return value, nil
}

// invoke 校验请求方法与相对路径，解析文件后写入响应；文件不存在或不可解析时
// 回退到后续中间件。
func (t *StaticFileServer) invoke(ctx abshttp.IHttpContext, root, requestPath string, next abshttp.RequestHandler) threading.Task {
	if ctx == nil {
		panic("static file context cannot be nil")
	}
	if next == nil {
		panic("static file next handler cannot be nil")
	}

	method := ctx.Request().Method().Get()
	if method != methods.GET && method != methods.HEAD {
		return next(ctx)
	}

	relative, err := safeRelativePath(requestPath)
	if err != nil {
		t.logWarning("rejected static file request %q: %v", requestPath, err)
		return complete(contextStatus(ctx, http.StatusNotFound))
	}

	resolved, err := t.resolveStaticFile(root, relative, t._defaultFile)
	if err != nil {
		if errors.Is(err, errPathTraversal) {
			t.logWarning("rejected static file request %q: %v", requestPath, err)
			return complete(contextStatus(ctx, http.StatusNotFound))
		}
		if !errors.Is(err, errNotFound) {
			t.logError("resolve static file %q failed: %v", requestPath, err)
		}
		return next(ctx)
	}

	return t.writeFile(ctx, resolved, method == methods.HEAD)
}

// writeFile 打开并校验目标文件，生成条件请求和 Range 响应头，再按需流式写出正文。
func (t *StaticFileServer) writeFile(ctx abshttp.IHttpContext, resolved resolvedStaticFile, headOnly bool) threading.Task {
	filePath := resolved.openPath
	requestAborted := ctx.RequestAborted().Get()
	return threading.RunTaskWithError(func(...any) (result error) {
		response := ctx.Response()
		defer func() {
			complete := response.CompleteAsync()
			complete.Wait()
			if completeErr := staticResponseTaskError(complete); completeErr != nil && result == nil {
				t.logError("complete static file %q failed: %v", filePath, completeErr)
				result = fmt.Errorf("complete static file %q: %w", filePath, completeErr)
			}
		}()

		file, err := os.Open(filePath)
		if err != nil {
			t.logError("open static file %q failed: %v", filePath, err)
			markStaticResponseFailed(response)
			return fmt.Errorf("open static file %q: %w", filePath, err)
		}
		defer func() {
			if closeErr := file.Close(); closeErr != nil {
				t.logError("close static file %q failed: %v", filePath, closeErr)
			}
		}()

		info, err := file.Stat()
		if err != nil {
			t.logError("stat opened static file %q failed: %v", filePath, err)
			markStaticResponseFailed(response)
			return fmt.Errorf("stat opened static file %q: %w", filePath, err)
		}
		if !info.Mode().IsRegular() {
			t.logError("opened static path %q is not a regular file", filePath)
			markStaticResponseFailed(response)
			return fmt.Errorf("opened static path %q is not a regular file", filePath)
		}
		if resolved.info != nil && !os.SameFile(resolved.info, info) {
			t.logError("static file %q changed after path resolution", filePath)
			markStaticResponseFailed(response)
			return fmt.Errorf("static file %q changed after path resolution", filePath)
		}

		etag := fileETag(info)
		lastModified := info.ModTime().UTC().Truncate(time.Second)
		response.Headers().Set(header.ETag, etag)
		response.Headers().Set(header.LastModified, lastModified.Format(http.TimeFormat))
		response.Headers().Set(header.AcceptRanges, "bytes")
		response.Headers().Set(header.XContentTypeOptions, "nosniff")
		if t._cacheControl != "" {
			response.Headers().Set(header.CacheControl, t._cacheControl)
		}

		if isNotModified(ctx, etag, lastModified) {
			response.StatusCode().Set(http.StatusNotModified)
			return nil
		}

		fileRange, rangeErr := requestedRange(ctx, etag, lastModified, info.Size())
		if rangeErr != nil {
			response.StatusCode().Set(http.StatusRequestedRangeNotSatisfiable)
			response.Headers().Set(header.ContentRange, fmt.Sprintf("bytes */%d", info.Size()))
			response.ContentLength().Set(0)
			return nil
		}

		start := int64(0)
		length := info.Size()
		status := http.StatusOK
		if fileRange != nil {
			start = fileRange.start
			length = fileRange.length
			status = http.StatusPartialContent
			response.Headers().Set(header.ContentRange, fmt.Sprintf("bytes %d-%d/%d", fileRange.start, fileRange.end, info.Size()))
		}

		response.StatusCode().Set(status)
		response.ContentType().Set(ContentTypeForPath(resolved.contentTypePath))
		response.ContentLength().Set(length)
		if headOnly {
			return nil
		}

		if start > 0 {
			if _, err = file.Seek(start, io.SeekStart); err != nil {
				t.logError("seek static file %q failed: %v", filePath, err)
				markStaticResponseFailed(response)
				return fmt.Errorf("seek static file %q: %w", filePath, err)
			}
		}

		started := response.StartAsync(requestAborted)
		started.Wait()
		if err = staticResponseTaskError(started); err != nil {
			t.logError("start static file %q failed: %v", filePath, err)
			return fmt.Errorf("start static file %q: %w", filePath, err)
		}
		if err = t.copyFile(file, response, length, requestAborted); err != nil {
			if response.HasStarted() {
				ctx.Abort()
			}
			t.logError("write static file %q failed: %v", filePath, err)
			return fmt.Errorf("write static file %q: %w", filePath, err)
		}
		return nil
	}, requestAborted)
}

// copyFile 从池中获取缓冲区，按指定长度复制文件内容，并检测取消、短写、提前 EOF
// 和无进展。
func (t *StaticFileServer) copyFile(file io.Reader, response abshttp.IHttpResponse, length int64, requestAborted *threading.CancellationToken) error {
	pooled := staticFileCopyBufferPool.Get().(*[]byte)
	defer staticFileCopyBufferPool.Put(pooled)
	buffer := *pooled
	if len(buffer) < t._copyBufferSize {
		buffer = make([]byte, t._copyBufferSize)
	} else {
		buffer = buffer[:t._copyBufferSize]
	}
	remaining := length
	for remaining > 0 {
		if requestAborted != nil && requestAborted.IsCancel() {
			return errors.New("static file copy canceled")
		}
		chunk := int64(len(buffer))
		if remaining < chunk {
			chunk = remaining
		}
		read, readErr := file.Read(buffer[:chunk])
		if read > 0 {
			written, writeErr := response.WriteBody(buffer[:read])
			if writeErr != nil {
				return writeErr
			}
			if written != read {
				return io.ErrShortWrite
			}
			remaining -= int64(written)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return readErr
		}
		if read == 0 {
			return io.ErrNoProgress
		}
	}
	if remaining != 0 {
		return fmt.Errorf("static file ended %d bytes early: %w", remaining, io.ErrUnexpectedEOF)
	}
	return nil
}

// markStaticResponseFailed 在响应尚未开始时将失败响应标记为 500 且不发送正文。
func markStaticResponseFailed(response abshttp.IHttpResponse) {
	if response == nil || response.HasStarted() {
		return
	}
	response.StatusCode().Set(http.StatusInternalServerError)
	response.ContentLength().Set(0)
}

// staticResponseTaskError 从响应任务中提取错误或取消状态。
func staticResponseTaskError(task threading.Task) error {
	if task == nil {
		return nil
	}
	if failed, ok := task.(threading.TaskWithError); ok {
		if err := failed.Error(); err != nil {
			return err
		}
	}
	if task.IsCanceled() {
		return errors.New("static response task was canceled")
	}
	return nil
}

// contextStatus 设置响应状态码并返回原上下文。
func contextStatus(ctx abshttp.IHttpContext, status int) abshttp.IHttpContext {
	ctx.Response().StatusCode().Set(status)
	return ctx
}

// complete 完成当前响应任务。
func complete(ctx abshttp.IHttpContext) threading.Task {
	return ctx.Response().CompleteAsync()
}

// logWarning 在已配置日志器时输出警告日志。
func (t *StaticFileServer) logWarning(format string, args ...any) {
	if t._logger != nil {
		t._logger.Warning(format, args...)
	}
}

// logError 在已配置日志器时输出错误日志。
func (t *StaticFileServer) logError(format string, args ...any) {
	if t._logger != nil {
		t._logger.Error(format, args...)
	}
}

// resolveRoot 解析物理根目录并按原始根路径缓存；解析失败不写入缓存，
// 以便目录后续创建后仍可恢复。
func (t *StaticFileServer) resolveRoot(root string) (string, error) {
	t._rootMu.RLock()
	if t._rootKey == root && t._rootPath != "" {
		realRoot := t._rootPath
		t._rootMu.RUnlock()
		return realRoot, nil
	}
	t._rootMu.RUnlock()

	rootAbsolute, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(rootAbsolute)
	if err != nil {
		if os.IsNotExist(err) {
			return "", errNotFound
		}
		return "", err
	}
	t._rootMu.Lock()
	t._rootKey = root
	t._rootPath = realRoot
	t._rootMu.Unlock()
	return realRoot, nil
}

// resolveStaticFile 解析候选文件、默认文件和符号链接，执行根目录边界与常规文件
// 校验，并返回打开路径和 MIME 逻辑路径。
func (t *StaticFileServer) resolveStaticFile(root, requestPath, defaultFile string) (resolvedStaticFile, error) {
	realRoot, err := t.resolveRoot(root)
	if err != nil {
		return resolvedStaticFile{}, err
	}
	rootInfo, err := os.Stat(realRoot)
	if err != nil || !rootInfo.IsDir() {
		return resolvedStaticFile{}, errNotFound
	}

	candidate := filepath.Join(realRoot, filepath.FromSlash(requestPath))
	if !isWithinRoot(realRoot, candidate) {
		return resolvedStaticFile{}, errPathTraversal
	}

	info, err := os.Stat(candidate)
	if err != nil {
		if os.IsNotExist(err) {
			return resolvedStaticFile{}, errNotFound
		}
		return resolvedStaticFile{}, err
	}
	if info.IsDir() {
		if defaultFile == "" {
			return resolvedStaticFile{}, errNotFound
		}
		candidate = filepath.Join(candidate, filepath.FromSlash(defaultFile))
		if !isWithinRoot(realRoot, candidate) {
			return resolvedStaticFile{}, errPathTraversal
		}
		info, err = os.Stat(candidate)
		if err != nil {
			if os.IsNotExist(err) {
				return resolvedStaticFile{}, errNotFound
			}
			return resolvedStaticFile{}, err
		}
	}
	if !info.Mode().IsRegular() {
		return resolvedStaticFile{}, errNotFound
	}

	realCandidate, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if os.IsNotExist(err) {
			return resolvedStaticFile{}, errNotFound
		}
		return resolvedStaticFile{}, err
	}
	if !isWithinRoot(realRoot, realCandidate) {
		return resolvedStaticFile{}, errPathTraversal
	}
	info, err = os.Stat(realCandidate)
	if err != nil {
		return resolvedStaticFile{}, err
	}
	if !info.Mode().IsRegular() {
		return resolvedStaticFile{}, errNotFound
	}
	return resolvedStaticFile{openPath: realCandidate, contentTypePath: candidate, info: info}, nil
}

// safeRelativePath 拒绝编码穿越、NUL、反斜杠和父目录段，并返回清理后的相对路径。
func safeRelativePath(requestPath string) (string, error) {
	lower := strings.ToLower(requestPath)
	for _, encoded := range []string{"%2e", "%2f", "%5c", "%00"} {
		if strings.Contains(lower, encoded) {
			return "", errPathTraversal
		}
	}
	if strings.ContainsRune(requestPath, '\x00') || strings.Contains(requestPath, "\\") {
		return "", errPathTraversal
	}
	for _, segment := range strings.Split(requestPath, "/") {
		if segment == ".." {
			return "", errPathTraversal
		}
	}
	cleaned := path.Clean("/" + requestPath)
	return strings.TrimPrefix(cleaned, "/"), nil
}

// isWithinRoot 判断候选路径是否位于根目录内部且没有越界。
func isWithinRoot(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	if err != nil || filepath.IsAbs(relative) {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// ContentTypeForPath 根据传入逻辑路径的扩展名确定响应 MIME 类型；调用方传入
// 符号链接解析前的请求路径，且不根据 Accept 选择类型。
func ContentTypeForPath(filePath string) string {
	extension := strings.ToLower(filepath.Ext(filePath))
	if extension == "" {
		return "application/octet-stream"
	}
	if value := mime.TypeByExtension(extension); value != "" {
		return value
	}
	key := strings.TrimPrefix(extension, ".")
	if candidates, ok := HttpFileContentType[key]; ok {
		if value, ok := candidates["*/*"]; ok && value != "" {
			return value
		}
	}
	return "application/octet-stream"
}

// fileETag 根据修改时间纳秒值和文件大小生成强 ETag。
func fileETag(info os.FileInfo) string {
	return fmt.Sprintf(`"%x-%x"`, info.ModTime().UnixNano(), info.Size())
}

// isNotModified 按条件请求头优先级判断文件是否未修改。
func isNotModified(ctx abshttp.IHttpContext, etag string, lastModified time.Time) bool {
	ifNoneMatch := ctx.Request().Headers().IfNoneMatch().Get()
	if len(ifNoneMatch) > 0 {
		for _, value := range ifNoneMatch {
			if strings.TrimSpace(value) == "*" || weakETagEqual(value, etag) {
				return true
			}
		}
		return false
	}

	ifModifiedSince := strings.TrimSpace(ctx.Request().Headers().Get(header.IfModifiedSince))
	if ifModifiedSince == "" {
		return false
	}
	since, err := http.ParseTime(ifModifiedSince)
	if err != nil {
		return false
	}
	return !lastModified.After(since)
}

// weakETagEqual 按弱比较规则比较两个 ETag。
func weakETagEqual(left, right string) bool {
	return strings.TrimSpace(strings.TrimPrefix(left, "W/")) == strings.TrimSpace(strings.TrimPrefix(right, "W/"))
}

// strongETagEqual 按强比较规则比较两个 ETag；任一弱 ETag 都视为不相等。
func strongETagEqual(left, right string) bool {
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	if strings.HasPrefix(left, "W/") || strings.HasPrefix(right, "W/") {
		return false
	}
	return left == right
}

// byteRange 表示解析后的单段字节范围。
type byteRange struct {
	start  int64 // start 是闭区间起始偏移。
	end    int64 // end 是闭区间结束偏移。
	length int64 // length 是范围字节数。
}

// requestedRange 解析 Range 与 If-Range 请求头，并返回需要发送的字节范围。
func requestedRange(ctx abshttp.IHttpContext, etag string, lastModified time.Time, size int64) (*byteRange, error) {
	value := strings.TrimSpace(ctx.Request().Headers().Get(header.Range))
	if value == "" {
		return nil, nil
	}
	ifRange := strings.TrimSpace(ctx.Request().Headers().Get(header.IfRange))
	if ifRange != "" && !ifRangeMatches(ifRange, etag, lastModified) {
		return nil, nil
	}
	return parseRange(value, size)
}

// ifRangeMatches 判断 If-Range 中的 ETag 或日期是否与当前文件匹配。
func ifRangeMatches(value, etag string, lastModified time.Time) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	if strings.HasPrefix(value, `"`) || strings.HasPrefix(value, "W/") {
		return strongETagEqual(value, etag)
	}
	date, err := http.ParseTime(value)
	if err != nil {
		return false
	}
	return !lastModified.After(date.UTC().Truncate(time.Second))
}

// parseRange 解析单段 bytes Range；多段范围返回 nil 以回退完整响应。
func parseRange(value string, size int64) (*byteRange, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if !strings.HasPrefix(strings.ToLower(value), "bytes=") {
		return nil, nil
	}
	specification := strings.TrimSpace(value[len("bytes="):])
	if specification == "" || size <= 0 {
		return nil, errInvalidRange
	}
	if strings.Contains(specification, ",") {
		return nil, nil
	}
	startText, endText, found := strings.Cut(specification, "-")
	if !found {
		return nil, errInvalidRange
	}

	if startText == "" {
		suffixLength, err := strconv.ParseInt(endText, 10, 64)
		if err != nil || suffixLength <= 0 {
			return nil, errInvalidRange
		}
		if suffixLength > size {
			suffixLength = size
		}
		start := size - suffixLength
		return &byteRange{start: start, end: size - 1, length: suffixLength}, nil
	}

	start, err := strconv.ParseInt(startText, 10, 64)
	if err != nil || start < 0 || start >= size {
		return nil, errInvalidRange
	}
	end := size - 1
	if strings.TrimSpace(endText) != "" {
		end, err = strconv.ParseInt(endText, 10, 64)
		if err != nil || end < start {
			return nil, errInvalidRange
		}
		if end >= size {
			end = size - 1
		}
	}
	return &byteRange{start: start, end: end, length: end - start + 1}, nil
}
