// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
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
	"time"

	abshttp "github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/header"
	"github.com/go-netcore/abs/http/methods"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/core/threading"
)

var (
	errPathTraversal = errors.New("static file path escapes the configured root")
	errNotFound      = errors.New("static file was not found")
	errInvalidRange  = errors.New("invalid byte range")
)

const defaultStaticFileName = "index.html"

type staticFileServer struct {
	_logger         logging.ILogger
	_defaultFile    string
	_cacheControl   string
	_copyBufferSize int
}

func newStaticFileServer(logger logging.ILogger, defaultFile, cacheControl string) *staticFileServer {
	normalizedDefaultFile, err := NormalizeDefaultFile(defaultFile)
	if err != nil {
		panic("static file server: " + err.Error())
	}
	if strings.ContainsAny(cacheControl, "\r\n") {
		panic("static file server: cache control contains a newline")
	}
	return &staticFileServer{
		_logger:         logger,
		_defaultFile:    normalizedDefaultFile,
		_cacheControl:   strings.TrimSpace(cacheControl),
		_copyBufferSize: 32 * 1024,
	}
}

// WebAssetRelativePath extracts the relative path after the '~/' marker used
// by the framework's web asset convention.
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

// NormalizeRequestPath validates and normalizes a configured request path.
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

// TrimRequestPathPrefix removes a configured request path prefix only when the
// prefix ends on a complete path-segment boundary.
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

// NormalizeDefaultFile validates a directory default file name. Empty values
// resolve to "index.html".
func NormalizeDefaultFile(value string) (string, error) {
	if value == "" {
		return defaultStaticFileName, nil
	}
	if strings.ContainsRune(value, '\x00') || strings.ContainsAny(value, "/\\") || value == "." || value == ".." {
		return "", errors.New("default file must be a file name without path separators")
	}
	return value, nil
}

func (t *staticFileServer) invoke(ctx abshttp.IHttpContext, root, requestPath string, next abshttp.RequestHandler) threading.Task {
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

	filePath, info, err := resolveStaticFile(root, relative, t._defaultFile)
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

	return t.writeFile(ctx, filePath, info, method == methods.HEAD)
}

func (t *staticFileServer) writeFile(ctx abshttp.IHttpContext, filePath string, expectedInfo os.FileInfo, headOnly bool) threading.Task {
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
		if expectedInfo != nil && !os.SameFile(expectedInfo, info) {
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
		response.ContentType().Set(ContentTypeForPath(filePath))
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

func (t *staticFileServer) copyFile(file io.Reader, response abshttp.IHttpResponse, length int64, requestAborted *threading.CancellationToken) error {
	buffer := make([]byte, t._copyBufferSize)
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

func markStaticResponseFailed(response abshttp.IHttpResponse) {
	if response == nil || response.HasStarted() {
		return
	}
	response.StatusCode().Set(http.StatusInternalServerError)
	response.ContentLength().Set(0)
}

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

func contextStatus(ctx abshttp.IHttpContext, status int) abshttp.IHttpContext {
	ctx.Response().StatusCode().Set(status)
	return ctx
}

func complete(ctx abshttp.IHttpContext) threading.Task {
	return ctx.Response().CompleteAsync()
}

func (t *staticFileServer) logWarning(format string, args ...any) {
	if t._logger != nil {
		t._logger.Warning(format, args...)
	}
}

func (t *staticFileServer) logError(format string, args ...any) {
	if t._logger != nil {
		t._logger.Error(format, args...)
	}
}

func resolveStaticFile(root, requestPath, defaultFile string) (string, os.FileInfo, error) {
	rootAbsolute, err := filepath.Abs(root)
	if err != nil {
		return "", nil, err
	}
	realRoot, err := filepath.EvalSymlinks(rootAbsolute)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, errNotFound
		}
		return "", nil, err
	}
	rootInfo, err := os.Stat(realRoot)
	if err != nil || !rootInfo.IsDir() {
		return "", nil, errNotFound
	}

	candidate := filepath.Join(realRoot, filepath.FromSlash(requestPath))
	if !isWithinRoot(realRoot, candidate) {
		return "", nil, errPathTraversal
	}

	info, err := os.Stat(candidate)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, errNotFound
		}
		return "", nil, err
	}
	if info.IsDir() {
		if defaultFile == "" {
			return "", nil, errNotFound
		}
		candidate = filepath.Join(candidate, filepath.FromSlash(defaultFile))
		if !isWithinRoot(realRoot, candidate) {
			return "", nil, errPathTraversal
		}
		info, err = os.Stat(candidate)
		if err != nil {
			if os.IsNotExist(err) {
				return "", nil, errNotFound
			}
			return "", nil, err
		}
	}
	if !info.Mode().IsRegular() {
		return "", nil, errNotFound
	}

	realCandidate, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, errNotFound
		}
		return "", nil, err
	}
	if !isWithinRoot(realRoot, realCandidate) {
		return "", nil, errPathTraversal
	}
	info, err = os.Stat(realCandidate)
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() {
		return "", nil, errNotFound
	}
	return realCandidate, info, nil
}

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

func isWithinRoot(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	if err != nil || filepath.IsAbs(relative) {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// ContentTypeForPath resolves a deterministic response content type from the
// file extension. The request Accept header does not select a file's type.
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

func fileETag(info os.FileInfo) string {
	return fmt.Sprintf(`"%x-%x"`, info.ModTime().UnixNano(), info.Size())
}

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

func weakETagEqual(left, right string) bool {
	return strings.TrimSpace(strings.TrimPrefix(left, "W/")) == strings.TrimSpace(strings.TrimPrefix(right, "W/"))
}

func strongETagEqual(left, right string) bool {
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	if strings.HasPrefix(left, "W/") || strings.HasPrefix(right, "W/") {
		return false
	}
	return left == right
}

type byteRange struct {
	start  int64
	end    int64
	length int64
}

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
