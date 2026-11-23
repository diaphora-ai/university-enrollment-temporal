package main

import (
	"embed"
	"io/fs"
	"net/http"
)

// The staff console: plain HTML, CSS and JS, compiled into the binary, no build step.
//
//go:embed web
var webFiles embed.FS

func staticFiles() http.Handler {
	sub, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic(err) // the embed path is fixed at compile time
	}
	return http.FileServerFS(sub)
}
