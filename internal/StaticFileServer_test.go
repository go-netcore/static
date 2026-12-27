package internal

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	abshttp "github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/features"
	"github.com/go-netcore/abs/http/header"
	"github.com/go-netcore/abs/http/methods"
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/core/threading"
)

func TestStaticFileServerServesFileWithProductionHeaders(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "site.css"), "body { color: red; }")

	ctx := newTestContext(methods.Get(), "/site.css")
	nextCalled := false
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/site.css", func(abshttp.IHttpContext) threading.Task {
		nextCalled = true
		return threading.CompletedTask()
	}).Wait()

	if nextCalled {
		t.Fatal("next handler was called for an existing file")
	}
	if got := ctx.response.statusCodeValue(); got != 200 {
		t.Fatalf("status = %d, want 200", got)
	}
	if got := ctx.response.bodyString(); got != "body { color: red; }" {
		t.Fatalf("body = %q", got)
	}
	if got := ctx.response.contentTypeValue(); !strings.HasPrefix(got, "text/css") {
		t.Fatalf("content type = %q, want text/css", got)
	}
	if got := ctx.response.headers.Get(header.ETag); got == "" {
		t.Fatal("ETag header is missing")
	}
	if got := ctx.response.headers.Get(header.LastModified); got == "" {
		t.Fatal("Last-Modified header is missing")
	}
	if got := ctx.response.headers.Get(header.AcceptRanges); got != "bytes" {
		t.Fatalf("Accept-Ranges = %q, want bytes", got)
	}
	if got := ctx.response.headers.Get(header.XContentTypeOptions); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := ctx.response.eventValue(); got != "start,write,complete" {
		t.Fatalf("response event order = %q, want start,write,complete", got)
	}
}

func TestStaticFileServerCompletesResponseAfterWriteFailure(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "site.css"), "body{}")

	ctx := newTestContext(methods.Get(), "/site.css")
	ctx.response.writeErr = errors.New("connection reset")

	task := newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/site.css", failNext(t))
	task.Wait()

	if !task.IsCanceled() {
		t.Fatal("static response task was not canceled after a write failure")
	}
	if got := ctx.response.eventValue(); got != "start,write,complete" {
		t.Fatalf("response event order = %q, want start,write,complete", got)
	}
	if !ctx.wasAborted() {
		t.Fatal("started response was not aborted after write failure")
	}
}

func TestStaticFileServerUsesOpenedFileMetadata(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "asset.txt")
	writeTestFile(t, filePath, "0123456789")
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte("01234"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx := newTestContext(methods.Get(), "/asset.txt")
	task := newStaticFileServer(nil, defaultStaticFileName, "").writeFile(ctx, testStaticResolution(filePath, info), false)
	task.Wait()
	if task.IsCanceled() {
		t.Fatal("writeFile() rejected an in-place truncation before open")
	}
	if got := ctx.response.contentLengthValue(); got != 5 {
		t.Fatalf("content length = %d, want opened file size 5", got)
	}
	if got := ctx.response.bodyString(); got != "01234" {
		t.Fatalf("body = %q, want opened file contents", got)
	}
}

func TestStaticFileServerRejectsReplacedFileAfterResolution(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "asset.txt")
	writeTestFile(t, filePath, "original")
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(root, "replacement.txt")
	writeTestFile(t, replacement, "replaced")
	if err := os.Rename(replacement, filePath); err != nil {
		t.Fatal(err)
	}

	ctx := newTestContext(methods.Get(), "/asset.txt")
	task := newStaticFileServer(nil, defaultStaticFileName, "").writeFile(ctx, testStaticResolution(filePath, info), false)
	task.Wait()
	if !task.IsCanceled() {
		t.Fatal("writeFile() accepted a file replaced after resolution")
	}
	if got := ctx.response.statusCodeValue(); got != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", got)
	}
	if got := ctx.response.bodyString(); got != "" {
		t.Fatalf("body = %q, want empty", got)
	}
}

func TestStaticFileServerRejectsSymlinkReplacementAfterResolution(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	filePath := filepath.Join(root, "asset.txt")
	writeTestFile(t, filePath, "original")
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.txt")
	writeTestFile(t, secret, "secret")
	if err := os.Remove(filePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filePath); err != nil {
		t.Skipf("symlink is unavailable: %v", err)
	}

	ctx := newTestContext(methods.Get(), "/asset.txt")
	task := newStaticFileServer(nil, defaultStaticFileName, "").writeFile(ctx, testStaticResolution(filePath, info), false)
	task.Wait()
	if !task.IsCanceled() {
		t.Fatal("writeFile() accepted a symlink replaced after resolution")
	}
	if got := ctx.response.statusCodeValue(); got != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", got)
	}
	if got := ctx.response.bodyString(); got != "" {
		t.Fatalf("body = %q, want empty", got)
	}
}

func TestStaticFileServerCopyFileDetectsShortRead(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "asset.txt")
	writeTestFile(t, filePath, "0123456789")
	file, err := os.Open(filePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := os.Truncate(filePath, 5); err != nil {
		t.Fatal(err)
	}

	ctx := newTestContext(methods.Get(), "/asset.txt")
	ctx.response.StartAsync(nil).Wait()
	server := newStaticFileServer(nil, defaultStaticFileName, "")
	server._copyBufferSize = 4
	if err := server.copyFile(file, ctx.response, 10, nil); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("copyFile() error = %v, want io.ErrUnexpectedEOF", err)
	}
	if got := ctx.response.bodyString(); got != "01234" {
		t.Fatalf("body = %q, want partial bytes before short-read detection", got)
	}
}

func TestStaticFileServerCompletesResponseWhenFileDisappearsBeforeOpen(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "gone.txt")
	writeTestFile(t, filePath, "content")
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filePath); err != nil {
		t.Fatal(err)
	}

	ctx := newTestContext(methods.Get(), "/gone.txt")
	task := newStaticFileServer(nil, defaultStaticFileName, "").writeFile(ctx, testStaticResolution(filePath, info), false)
	task.Wait()

	if !task.IsCanceled() {
		t.Fatal("static response task was not canceled after open failure")
	}
	if got := ctx.response.statusCodeValue(); got != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", got)
	}
	if got := ctx.response.contentLengthValue(); got != 0 {
		t.Fatalf("content length = %d, want 0", got)
	}
	if got := ctx.response.eventValue(); got != "start,complete" {
		t.Fatalf("response event order = %q, want start,complete", got)
	}
}

func TestStaticFileContentTypeIgnoresAcceptHeader(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "site.css"), "body{}")

	ctx := newTestContext(methods.Get(), "/site.css")
	ctx.request.headers.Set(header.Accept, "application/json")
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/site.css", failNext(t)).Wait()

	if got := ctx.response.contentTypeValue(); !strings.HasPrefix(got, "text/css") {
		t.Fatalf("content type = %q, want text/css regardless of Accept", got)
	}
}

func TestStaticFileServerHeadWritesHeadersOnly(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "site.js"), "hello")

	ctx := newTestContext(methods.Head(), "/site.js")
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/site.js", failNext(t)).Wait()

	if got := ctx.response.statusCodeValue(); got != 200 {
		t.Fatalf("status = %d, want 200", got)
	}
	if got := ctx.response.contentLengthValue(); got != int64(len("hello")) {
		t.Fatalf("content length = %d, want %d", got, len("hello"))
	}
	if got := ctx.response.bodyString(); got != "" {
		t.Fatalf("HEAD body = %q, want empty", got)
	}
	if !ctx.response.hasStartedValue() {
		t.Fatal("HEAD response was not completed")
	}
}

func TestStaticFileServerDirectoryDefaultFile(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "docs", "index.html"), "<h1>docs</h1>")

	ctx := newTestContext(methods.Get(), "/docs/")
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/docs/", failNext(t)).Wait()

	if got := ctx.response.statusCodeValue(); got != 200 {
		t.Fatalf("status = %d, want 200", got)
	}
	if got := ctx.response.bodyString(); got != "<h1>docs</h1>" {
		t.Fatalf("body = %q", got)
	}
}

func TestStaticFileServerCacheControlOption(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "app.js"), "console.log(1)")

	ctx := newTestContext(methods.Get(), "/app.js")
	newStaticFileServer(nil, defaultStaticFileName, "public, max-age=3600").invoke(ctx, root, "/app.js", failNext(t)).Wait()

	if got := ctx.response.headers.Get(header.CacheControl); got != "public, max-age=3600" {
		t.Fatalf("Cache-Control = %q", got)
	}
}

func TestStaticFileServerNotModified(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "app.js"), "console.log(1)")

	first := newTestContext(methods.Get(), "/app.js")
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(first, root, "/app.js", failNext(t)).Wait()
	etag := first.response.headers.Get(header.ETag)
	if etag == "" {
		t.Fatal("first response did not include ETag")
	}

	second := newTestContext(methods.Get(), "/app.js")
	second.request.headers.Set(header.IfNoneMatch, etag)
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(second, root, "/app.js", failNext(t)).Wait()
	if got := second.response.statusCodeValue(); got != 304 {
		t.Fatalf("status = %d, want 304", got)
	}
	if got := second.response.bodyString(); got != "" {
		t.Fatalf("304 body = %q, want empty", got)
	}
}

func TestStaticFileServerIfModifiedSince(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "app.js"), "console.log(1)")
	info, err := os.Stat(filepath.Join(root, "app.js"))
	if err != nil {
		t.Fatal(err)
	}

	ctx := newTestContext(methods.Get(), "/app.js")
	ctx.request.headers.Set(header.IfModifiedSince, info.ModTime().UTC().Add(time.Minute).Format(http.TimeFormat))
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/app.js", failNext(t)).Wait()
	if got := ctx.response.statusCodeValue(); got != 304 {
		t.Fatalf("status = %d, want 304", got)
	}
}

func TestStaticFileServerNonReadMethodsFallThrough(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "app.js"), "console.log(1)")

	for _, method := range []methods.HttpMethod{methods.POST, methods.PUT, methods.DELETE} {
		ctx := newTestContext(method, "/app.js")
		nextCalled := false
		newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/app.js", func(abshttp.IHttpContext) threading.Task {
			nextCalled = true
			return threading.CompletedTask()
		}).Wait()
		if !nextCalled {
			t.Fatalf("%s request did not fall through", method)
		}
	}
}

func TestStaticFileServerSupportsSpacesAndUnicodeNames(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "hello world.css"), "body{}")
	writeTestFile(t, filepath.Join(root, "你好.css"), "body{color:red}")
	writeTestFile(t, filepath.Join(root, "100%.css"), "body{color:blue}")

	tests := map[string]string{
		"/hello world.css": "body{}",
		"/你好.css":          "body{color:red}",
		"/100%.css":        "body{color:blue}",
	}
	for requestPath, expected := range tests {
		ctx := newTestContext(methods.Get(), requestPath)
		newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, requestPath, failNext(t)).Wait()
		if got := ctx.response.bodyString(); got != expected {
			t.Fatalf("request %q body = %q, want %q", requestPath, got, expected)
		}
	}
}

func TestStaticFileServerRangeRequests(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "hello.txt"), "hello")

	ctx := newTestContext(methods.Get(), "/hello.txt")
	ctx.request.headers.Set(header.Range, "bytes=1-3")
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/hello.txt", failNext(t)).Wait()
	if got := ctx.response.statusCodeValue(); got != 206 {
		t.Fatalf("status = %d, want 206", got)
	}
	if got := ctx.response.bodyString(); got != "ell" {
		t.Fatalf("body = %q, want ell", got)
	}
	if got := ctx.response.headers.Get(header.ContentRange); got != "bytes 1-3/5" {
		t.Fatalf("Content-Range = %q", got)
	}

	invalid := newTestContext(methods.Get(), "/hello.txt")
	invalid.request.headers.Set(header.Range, "bytes=20-30")
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(invalid, root, "/hello.txt", failNext(t)).Wait()
	if got := invalid.response.statusCodeValue(); got != 416 {
		t.Fatalf("unsatisfiable status = %d, want 416", got)
	}
	if got := invalid.response.headers.Get(header.ContentRange); got != "bytes */5" {
		t.Fatalf("unsatisfiable Content-Range = %q", got)
	}
}

func TestStaticFileServerIfRangeMismatchReturnsFullFile(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "hello.txt"), "hello")

	ctx := newTestContext(methods.Get(), "/hello.txt")
	ctx.request.headers.Set(header.Range, "bytes=1-3")
	ctx.request.headers.Set(header.IfRange, `W/"different"`)
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/hello.txt", failNext(t)).Wait()
	if got := ctx.response.statusCodeValue(); got != 200 {
		t.Fatalf("status = %d, want 200", got)
	}
	if got := ctx.response.bodyString(); got != "hello" {
		t.Fatalf("body = %q, want hello", got)
	}
}

func TestStaticFileServerIfRangeMatchReturnsPartialFile(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "hello.txt"), "hello")

	first := newTestContext(methods.Get(), "/hello.txt")
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(first, root, "/hello.txt", failNext(t)).Wait()
	etag := first.response.headers.Get(header.ETag)

	ctx := newTestContext(methods.Get(), "/hello.txt")
	ctx.request.headers.Set(header.Range, "bytes=1-3")
	ctx.request.headers.Set(header.IfRange, etag)
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/hello.txt", failNext(t)).Wait()
	if got := ctx.response.statusCodeValue(); got != 206 {
		t.Fatalf("status = %d, want 206", got)
	}
	if got := ctx.response.bodyString(); got != "ell" {
		t.Fatalf("body = %q, want ell", got)
	}
}

func TestStaticFileServerIfRangeDate(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "hello.txt"), "hello")

	info, err := os.Stat(filepath.Join(root, "hello.txt"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := newTestContext(methods.Get(), "/hello.txt")
	ctx.request.headers.Set(header.Range, "bytes=1-3")
	ctx.request.headers.Set(header.IfRange, info.ModTime().UTC().Add(time.Minute).Format(http.TimeFormat))
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/hello.txt", failNext(t)).Wait()
	if got := ctx.response.statusCodeValue(); got != 206 {
		t.Fatalf("status = %d, want 206", got)
	}
}

func TestStaticFileServerIgnoresMultipleRanges(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "hello.txt"), "hello")

	ctx := newTestContext(methods.Get(), "/hello.txt")
	ctx.request.headers.Set(header.Range, "bytes=0-1,3-4")
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/hello.txt", failNext(t)).Wait()
	if got := ctx.response.statusCodeValue(); got != 200 {
		t.Fatalf("status = %d, want 200 for unsupported multiple ranges", got)
	}
	if got := ctx.response.bodyString(); got != "hello" {
		t.Fatalf("body = %q, want hello", got)
	}
}

func TestStaticFileServerRejectsPathTraversal(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(base, "secret.txt"), "secret")

	for _, requestPath := range []string{"/../secret.txt", "/%2e%2e/secret.txt", `/..\\secret.txt`, "/..%00/secret.txt"} {
		t.Run(requestPath, func(t *testing.T) {
			ctx := newTestContext(methods.Get(), requestPath)
			nextCalled := false
			newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, requestPath, func(abshttp.IHttpContext) threading.Task {
				nextCalled = true
				return threading.CompletedTask()
			}).Wait()
			if nextCalled {
				t.Fatal("traversal request fell through instead of being rejected")
			}
			if got := ctx.response.statusCodeValue(); got != 404 {
				t.Fatalf("status = %d, want 404", got)
			}
			if got := ctx.response.bodyString(); strings.Contains(got, "secret") {
				t.Fatalf("secret content leaked: %q", got)
			}
		})
	}
}

func TestStaticFileServerRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "secret.txt")
	writeTestFile(t, target, "secret")
	if err := os.Symlink(target, filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlink is unavailable: %v", err)
	}

	ctx := newTestContext(methods.Get(), "/link.txt")
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/link.txt", failNext(t)).Wait()
	if got := ctx.response.statusCodeValue(); got != 404 {
		t.Fatalf("status = %d, want 404", got)
	}
	if got := ctx.response.bodyString(); got != "" {
		t.Fatalf("symlink content leaked: %q", got)
	}
}

func TestStaticFileServerUsesLogicalPathForSymlinkContentType(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "asset-without-extension")
	writeTestFile(t, target, "body{}")
	if err := os.Symlink(target, filepath.Join(root, "app.css")); err != nil {
		t.Skipf("symlink is unavailable: %v", err)
	}

	ctx := newTestContext(methods.Get(), "/app.css")
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/app.css", failNext(t)).Wait()

	if got := ctx.response.contentTypeValue(); !strings.HasPrefix(got, "text/css") {
		t.Fatalf("content type = %q, want text/css", got)
	}
}

func TestStaticFileServerUsesLogicalDefaultFileForSymlinkContentType(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "docs")
	if err := os.Mkdir(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "index-source")
	writeTestFile(t, target, "<h1>docs</h1>")
	if err := os.Symlink(target, filepath.Join(docs, defaultStaticFileName)); err != nil {
		t.Skipf("symlink is unavailable: %v", err)
	}

	ctx := newTestContext(methods.Get(), "/docs/")
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/docs/", failNext(t)).Wait()

	if got := ctx.response.statusCodeValue(); got != 200 {
		t.Fatalf("status = %d, want 200", got)
	}
	if got := ctx.response.bodyString(); got != "<h1>docs</h1>" {
		t.Fatalf("body = %q", got)
	}
	if got := ctx.response.contentTypeValue(); !strings.HasPrefix(got, "text/html") {
		t.Fatalf("content type = %q, want text/html", got)
	}
}

func TestStaticFileServerNotFoundFallsThrough(t *testing.T) {
	root := t.TempDir()
	ctx := newTestContext(methods.Get(), "/missing.txt")
	nextCalled := false
	newStaticFileServer(nil, defaultStaticFileName, "").invoke(ctx, root, "/missing.txt", func(abshttp.IHttpContext) threading.Task {
		nextCalled = true
		return threading.CompletedTask()
	}).Wait()
	if !nextCalled {
		t.Fatal("missing file did not fall through to next")
	}
	if got := ctx.response.bodyString(); got != "" {
		t.Fatalf("missing file wrote a body: %q", got)
	}
}

func TestStaticFileServerRootCacheTracksRootChanges(t *testing.T) {
	firstRoot := t.TempDir()
	secondRoot := t.TempDir()
	writeTestFile(t, filepath.Join(firstRoot, "site.txt"), "first")
	writeTestFile(t, filepath.Join(secondRoot, "site.txt"), "second")

	server := newStaticFileServer(nil, defaultStaticFileName, "")
	for _, test := range []struct {
		root string
		body string
	}{
		{root: firstRoot, body: "first"},
		{root: secondRoot, body: "second"},
	} {
		ctx := newTestContext(methods.Get(), "/site.txt")
		server.invoke(ctx, test.root, "/site.txt", failNext(t)).Wait()
		if got := ctx.response.statusCodeValue(); got != 200 {
			t.Fatalf("root %q status = %d, want 200", test.root, got)
		}
		if got := ctx.response.bodyString(); got != test.body {
			t.Fatalf("root %q body = %q, want %q", test.root, got, test.body)
		}
	}
}

func TestStaticFileServerDoesNotCacheMissingRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	server := newStaticFileServer(nil, defaultStaticFileName, "")

	missing := newTestContext(methods.Get(), "/site.txt")
	nextCalled := false
	server.invoke(missing, root, "/site.txt", func(abshttp.IHttpContext) threading.Task {
		nextCalled = true
		return threading.CompletedTask()
	}).Wait()
	if !nextCalled {
		t.Fatal("missing root did not fall through to next")
	}

	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "site.txt"), "created later")
	present := newTestContext(methods.Get(), "/site.txt")
	server.invoke(present, root, "/site.txt", failNext(t)).Wait()
	if got := present.response.statusCodeValue(); got != 200 {
		t.Fatalf("status after root creation = %d, want 200", got)
	}
	if got := present.response.bodyString(); got != "created later" {
		t.Fatalf("body after root creation = %q", got)
	}
}

func TestStaticFileServerConcurrentCopiesUseIndependentBuffers(t *testing.T) {
	root := t.TempDir()
	content := strings.Repeat("0123456789abcdef", 8192)
	writeTestFile(t, filepath.Join(root, "large.txt"), content)

	server := newStaticFileServer(nil, defaultStaticFileName, "")
	const workers = 16
	var wait sync.WaitGroup
	failures := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			ctx := newTestContext(methods.Get(), "/large.txt")
			task := server.invoke(ctx, root, "/large.txt", failNext(t))
			task.Wait()
			if task.IsCanceled() {
				failures <- "static response task failed"
				return
			}
			if got := ctx.response.bodyString(); got != content {
				failures <- "concurrent static response body mismatch"
			}
		}()
	}
	wait.Wait()
	close(failures)
	for failure := range failures {
		t.Error(failure)
	}
}

func TestStaticFileFallbackWorkingDirectoryIsCached(t *testing.T) {
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	firstDir := t.TempDir()
	secondDir := t.TempDir()
	t.Cleanup(func() {
		if err := os.Chdir(original); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	})
	if err := os.Chdir(firstDir); err != nil {
		t.Fatal(err)
	}

	staticMiddleware := core.New[*StaticFileMiddleware]()
	pathMiddleware := &StaticFilePathMiddleware{}
	pathMiddleware.Ctor()
	ctx := newTestContext(methods.Get(), "/~/site.css")

	wantWebRoot := filepath.Join(firstDir, "wwwroot")
	if got := staticMiddleware.webRootPath(ctx); got != wantWebRoot {
		t.Fatalf("web root = %q, want %q", got, wantWebRoot)
	}
	if got := pathMiddleware.contentRootPath(ctx); got != firstDir {
		t.Fatalf("content root = %q, want %q", got, firstDir)
	}

	if err := os.Chdir(secondDir); err != nil {
		t.Fatal(err)
	}
	if got := staticMiddleware.webRootPath(ctx); got != wantWebRoot {
		t.Fatalf("cached web root = %q, want %q", got, wantWebRoot)
	}
	if got := pathMiddleware.contentRootPath(ctx); got != firstDir {
		t.Fatalf("cached content root = %q, want %q", got, firstDir)
	}
}

func TestStaticFilePathMiddlewareMatchesCompleteSegments(t *testing.T) {
	contentRoot := t.TempDir()
	assets := filepath.Join(contentRoot, "assets")
	if err := os.Mkdir(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(assets, "site.css"), "body{}")

	middleware := core.New[*StaticFilePathMiddleware](StaticPathOptions{RequestPath: "/files", FileRootPath: "assets"})

	served := newTestContextWithContentRoot(methods.Get(), "/files/site.css", contentRoot)
	middleware.InvokeAsync(served, failNext(t)).Wait()
	if got := served.response.bodyString(); got != "body{}" {
		t.Fatalf("body = %q", got)
	}

	calls := 0
	next := func(abshttp.IHttpContext) threading.Task {
		calls++
		return threading.CompletedTask()
	}
	middleware.InvokeAsync(newTestContextWithContentRoot(methods.Get(), "/filesx/site.css", contentRoot), next).Wait()
	middleware.InvokeAsync(newTestContextWithContentRoot(methods.Get(), "/files/missing.css", contentRoot), next).Wait()
	if calls != 2 {
		t.Fatalf("fallback calls = %d, want 2", calls)
	}
}

func TestStaticFileMiddlewareServesWebAssets(t *testing.T) {
	webRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(webRoot, "css"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(webRoot, "css", "site.css"), "body{}")

	middleware := core.New[*StaticFileMiddleware]()
	ctx := newTestContextWithWebRoot(methods.Get(), "/module/~/css/site.css", webRoot)
	middleware.InvokeAsync(ctx, failNext(t)).Wait()
	if got := ctx.response.bodyString(); got != "body{}" {
		t.Fatalf("body = %q", got)
	}

	calls := 0
	next := func(abshttp.IHttpContext) threading.Task {
		calls++
		return threading.CompletedTask()
	}
	middleware.InvokeAsync(newTestContext(methods.Get(), "/module/css/site.css"), next).Wait()
	if calls != 1 {
		t.Fatalf("non-asset request did not fall through: %d", calls)
	}
}

func TestStaticFileMiddlewareCtor4LoggerRejectsNil(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Ctor4Logger did not reject a nil logger")
		}
	}()
	middleware := &StaticFileMiddleware{}
	middleware.Ctor4Logger(nil)
}

func TestWebAssetRelativePath(t *testing.T) {
	tests := []struct {
		path     string
		relative string
		ok       bool
	}{
		{"/~/css/site.css", "/css/site.css", true},
		{"/module/~/js/app.js", "/js/app.js", true},
		{"/module/~", "", true},
		{"/module/~bad/app.js", "", false},
		{"/css/site.css", "", false},
	}
	for _, test := range tests {
		relative, ok := WebAssetRelativePath(test.path)
		if relative != test.relative || ok != test.ok {
			t.Fatalf("WebAssetRelativePath(%q) = %q,%v; want %q,%v", test.path, relative, ok, test.relative, test.ok)
		}
	}
}

func TestNormalizeRequestPath(t *testing.T) {
	valid := map[string]string{
		"files":     "/files",
		"/files/":   "/files",
		"/":         "/",
		"/a/./b//c": "/a/b/c",
	}
	for input, expected := range valid {
		got, err := NormalizeRequestPath(input)
		if err != nil || got != expected {
			t.Fatalf("NormalizeRequestPath(%q) = %q,%v; want %q", input, got, err, expected)
		}
	}
	for _, input := range []string{"", "/../files", `\\files`, "/files\x00"} {
		if _, err := NormalizeRequestPath(input); err == nil {
			t.Fatalf("NormalizeRequestPath(%q) unexpectedly succeeded", input)
		}
	}
}

func TestTrimRequestPathPrefixUsesSegmentBoundary(t *testing.T) {
	tests := []struct {
		requestPath string
		prefix      string
		relative    string
		ok          bool
	}{
		{"/files/a.txt", "/files", "/a.txt", true},
		{"/files", "/files", "", true},
		{"/files/", "/files", "/", true},
		{"/filesx/a.txt", "/files", "", false},
		{"/a.txt", "/", "/a.txt", true},
	}
	for _, test := range tests {
		relative, ok := TrimRequestPathPrefix(test.requestPath, test.prefix)
		if relative != test.relative || ok != test.ok {
			t.Fatalf("TrimRequestPathPrefix(%q,%q) = %q,%v; want %q,%v", test.requestPath, test.prefix, relative, ok, test.relative, test.ok)
		}
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func testStaticResolution(filePath string, info os.FileInfo) resolvedStaticFile {
	return resolvedStaticFile{openPath: filePath, contentTypePath: filePath, info: info}
}

func failNext(t *testing.T) abshttp.RequestHandler {
	t.Helper()
	return func(abshttp.IHttpContext) threading.Task {
		t.Error("next handler was called unexpectedly")
		return threading.CompletedTask()
	}
}

type testStaticFileFeature struct {
	contentRoot string
	webRoot     string
}

func (t *testStaticFileFeature) ContentRootPath() string { return t.contentRoot }
func (t *testStaticFileFeature) WebRootPath() string     { return t.webRoot }

type testContext struct {
	abshttp.IHttpContext
	request  *testRequest
	response *testResponse
	features features.IFeatureCollection
	aborted  bool
}

func newTestContext(method methods.HttpMethod, path string) *testContext {
	collection := core.New[*features.FeatureCollection]()
	return &testContext{
		request:  &testRequest{method: method, path: path, headers: header.NewDefaultHeader()},
		response: &testResponse{status: 200, headers: header.NewDefaultHeader()},
		features: collection,
	}
}

func newStaticFileServer(logger logging.ILogger, defaultFile, cacheControl string) *StaticFileServer {
	server := &StaticFileServer{}
	server.Ctor_(logger, defaultFile, cacheControl)
	return server
}

func newTestContextWithContentRoot(method methods.HttpMethod, path, contentRoot string) *testContext {
	ctx := newTestContext(method, path)
	features.Set[features.IHttpStaticFileFeature](&testStaticFileFeature{contentRoot: contentRoot}, ctx.features)
	return ctx
}

func newTestContextWithWebRoot(method methods.HttpMethod, path, webRoot string) *testContext {
	ctx := newTestContext(method, path)
	features.Set[features.IHttpStaticFileFeature](&testStaticFileFeature{webRoot: webRoot}, ctx.features)
	return ctx
}

func (t *testContext) Request() abshttp.IHttpRequest         { return t.request }
func (t *testContext) Response() abshttp.IHttpResponse       { return t.response }
func (t *testContext) Features() features.IFeatureCollection { return t.features }
func (t *testContext) RequestAborted() core.Property[*threading.CancellationToken] {
	return core.PropertyFactory(func() *threading.CancellationToken { return nil }, func(*threading.CancellationToken) {})
}
func (t *testContext) Abort() {
	t.response.mu.Lock()
	t.aborted = true
	t.response.mu.Unlock()
}
func (t *testContext) wasAborted() bool {
	t.response.mu.Lock()
	defer t.response.mu.Unlock()
	return t.aborted
}

type testRequest struct {
	abshttp.IHttpRequest
	method  methods.HttpMethod
	path    string
	headers header.IHeader
}

func (t *testRequest) Method() core.Property[methods.HttpMethod] {
	return core.PropertyFactory(func() methods.HttpMethod { return t.method }, func(value methods.HttpMethod) { t.method = value })
}
func (t *testRequest) Path() core.Property[string] {
	return core.PropertyFactory(func() string { return t.path }, func(value string) { t.path = value })
}
func (t *testRequest) Headers() header.IHeader { return t.headers }
func (t *testRequest) Url() core.Property[*url.URL] {
	return core.PropertyFactory(func() *url.URL { return &url.URL{Path: t.path} }, func(*url.URL) {})
}

type testResponse struct {
	abshttp.IHttpResponse
	mu          sync.Mutex
	status      int
	headers     header.IHeader
	contentType string
	length      int64
	body        bytes.Buffer
	started     bool
	completed   bool
	events      []string
	writeErr    error
}

func (t *testResponse) StatusCode() core.Property[int] {
	return core.PropertyFactory(func() int { return t.status }, func(value int) { t.status = value })
}
func (t *testResponse) Headers() header.IHeader { return t.headers }
func (t *testResponse) WriteBody(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.started || t.completed {
		return 0, io.ErrClosedPipe
	}
	t.events = append(t.events, "write")
	if t.writeErr != nil {
		return 0, t.writeErr
	}
	return t.body.Write(p)
}
func (t *testResponse) ContentLength() core.Property[int64] {
	return core.PropertyFactory(func() int64 { return t.length }, func(value int64) { t.length = value })
}
func (t *testResponse) ContentType() core.Property[string] {
	return core.PropertyFactory(func() string { return t.contentType }, func(value string) { t.contentType = value })
}
func (t *testResponse) StartAsync(*threading.CancellationToken) threading.Task {
	t.mu.Lock()
	if !t.started {
		t.started = true
		t.events = append(t.events, "start")
	}
	t.mu.Unlock()
	return threading.CompletedTask()
}
func (t *testResponse) CompleteAsync() threading.Task {
	t.mu.Lock()
	if !t.completed {
		if !t.started {
			t.started = true
			t.events = append(t.events, "start")
		}
		t.completed = true
		t.events = append(t.events, "complete")
	}
	t.mu.Unlock()
	return threading.CompletedTask()
}
func (t *testResponse) HasStarted() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.started
}
func (t *testResponse) statusCodeValue() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status
}
func (t *testResponse) contentTypeValue() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.contentType
}
func (t *testResponse) contentLengthValue() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.length
}
func (t *testResponse) bodyString() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.body.String()
}
func (t *testResponse) hasStartedValue() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.started && t.completed
}

func (t *testResponse) eventValue() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.events, ",")
}
