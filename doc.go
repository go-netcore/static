// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

// Package static provides middleware to support static file access.
//
// Simple extension of HTTP access to static files implemented in the
// form of middleware.
//
// For security, the static file system is used to avoid unauthorized
// access by obtaining the IHttpStaticFileFeature in the Http context
// and specifying its ContentRootPath and WebRootPath properties as
// accessible root directories.
//
// # How to configure
//
// There are two modes for accessing web assets and accessing static
// files in the specified directory, which are distinguished according
// to whether the FileOptions parameter is configured or not, the
// middleware will retrieve the feature data represented by
// 'features.IHttpStaticFileFeature' in HttpContext and use the value
// of its WebRootPath() attribute as the root path to find the file.
//
//
// When used for web assets, if there is no such feature data instance
// in HttpContext, the '<application_startup_directory>/wwwroot/'
// directory is used as the default path to find the file.
//
// It is recommended not to register any security authentication before
// this middleware to ensure that Web asset files (css, js...) can be
// accessed.
//
//		// no parameter FileOptions, use to Web assets,
//		UseStaticFiles(app)
//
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
//
// When it is used for static file access, if there is no such feature
// data instance in HttpContext, the <application_startup_directory>/<file_root_path>
// directory is used as the default path to find the file.
//
//		// recommended after authorization, like:
//		security.UseAuthentication(app)
//		security.UseAuthorization(app)
//		static.UseStaticFiles(app, static.FileOptions{
//		    // virtual directory, prefix of request path to access files
//		    // the request path must like: http://localhost:8080/<RequestPath>/somefile.xml
//		    RequestPath:  "/files",    # http://localhost:8080/files/xxxx.xxx
//		    // The real path of the directory
//		    FileRootPath: "/myFiles", # file directory is : <application_startup_directory>/myFiles
//		})
//
// The project structure must be:
//
//  root_path/
//     └── myFiles/
//           └── xxxx.xxx
//
// Parameters that can be configured multiple times to access static files.
//
// # Core Object
//
// FileOptions
package static
// @ Create by 18lii 2025-4-16
