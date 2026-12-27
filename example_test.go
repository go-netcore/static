package static

import (
	"fmt"

	"github.com/go-netcore/abs/http"
)

type exampleApplicationBuilder struct {
	http.IApplicationBuilder
	registered int
}

func (t *exampleApplicationBuilder) UseMiddleware(http.IMiddleware, ...any) {
	t.registered++
}

func ExampleUseStaticFiles() {
	app := &exampleApplicationBuilder{}
	// In the HTML document, when setting the static file reference path, using
	// the '~' character as a prefix can be recognized by middleware.
	//
	//		<!DOCTYPE html>
	//		<html lang="en">
	//		<head>
	//		    <meta charset="UTF-8">
	//		    <title>welcome</title>
	//		    <link rel="stylesheet" type="text/css" href="~/css/style.css">
	//		    <link rel="icon" type="image/png" href="~/image/favicon-32x32.png" sizes="32x32" />
	//		    <link rel="icon" type="image/png" href="~/image/favicon-16x16.png" sizes="16x16" />
	//		    <script src="~/js/ui.js"></script>
	//		</head>
	//		...
	UseStaticFiles(app)

	// configure static files access path
	UseStaticFiles(app, FileOptions{
		// the request path must be: http://www.example.com/files/xxxx.xxx
		RequestPath: "/files",
		// the project structure must be:
		//
		//  root_path/
		//    └── myFiles/
		//            └── xxxx.xxx
		FileRootPath: "/myFiles",
		DefaultFile:  "index.html",
		CacheControl: "public, max-age=3600",
	})

	fmt.Println(app.registered)
	// Output: 2
}
