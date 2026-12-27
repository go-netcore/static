package static

import (
	"testing"

	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/static/internal"
)

func TestUseStaticFilesRegistersWebAssetsByDefault(t *testing.T) {
	app := &recordingApplicationBuilder{}
	UseStaticFiles(app)
	if len(app.calls) != 1 {
		t.Fatalf("middleware registrations = %d, want 1", len(app.calls))
	}
	if _, ok := app.calls[0].middleware.(*internal.StaticFileMiddleware); !ok {
		t.Fatalf("middleware type = %T, want *internal.StaticFileMiddleware", app.calls[0].middleware)
	}
}

func TestUseStaticFilesRegistersConfiguredPath(t *testing.T) {
	app := &recordingApplicationBuilder{}
	UseStaticFiles(app, FileOptions{
		RequestPath:  "files/",
		FileRootPath: "assets",
		DefaultFile:  "home.html",
		CacheControl: "public, max-age=60",
	})

	if len(app.calls) != 1 {
		t.Fatalf("middleware registrations = %d, want 1", len(app.calls))
	}
	if _, ok := app.calls[0].middleware.(*internal.StaticFilePathMiddleware); !ok {
		t.Fatalf("middleware type = %T, want *internal.StaticFilePathMiddleware", app.calls[0].middleware)
	}
	options, ok := app.calls[0].args[0].(internal.StaticPathOptions)
	if !ok {
		t.Fatalf("constructor argument type = %T", app.calls[0].args[0])
	}
	if options.RequestPath != "/files" {
		t.Fatalf("RequestPath = %q, want /files", options.RequestPath)
	}
	if options.FileRootPath != "assets" || options.DefaultFile != "home.html" || options.CacheControl != "public, max-age=60" {
		t.Fatalf("unexpected options: %+v", options)
	}
}

func TestUseStaticFilesRejectsInvalidArguments(t *testing.T) {
	tests := []struct {
		name    string
		app     http.IApplicationBuilder
		options []FileOptions
	}{
		{name: "nil app"},
		{name: "empty request path", app: &recordingApplicationBuilder{}, options: []FileOptions{{}}},
		{name: "parent request path", app: &recordingApplicationBuilder{}, options: []FileOptions{{RequestPath: "/../files"}}},
		{name: "invalid default file", app: &recordingApplicationBuilder{}, options: []FileOptions{{RequestPath: "/files", DefaultFile: "../index.html"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("UseStaticFiles did not panic")
				}
			}()
			UseStaticFiles(test.app, test.options...)
		})
	}
}

type middlewareCall struct {
	middleware http.IMiddleware
	args       []any
}

type recordingApplicationBuilder struct {
	http.IApplicationBuilder
	calls []middlewareCall
}

func (t *recordingApplicationBuilder) UseMiddleware(middleware http.IMiddleware, args ...any) {
	t.calls = append(t.calls, middlewareCall{middleware: middleware, args: args})
}
