// Package web holds the dashboard: a SolidJS app in src/, built by Vite into
// dist/ (`make web`), which is embedded into the binary.
package web

import (
	"embed"
	"io/fs"
)

// all: keeps files whose names start with "_" or "."; dist/.gitkeep lets the
// Go code build before the dashboard has been built.
//
//go:embed all:dist
var dist embed.FS

// Dist returns the built dashboard: index.html and assets/. Without a build,
// it holds no index.html and the control server says how to build it.
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // "dist" is a valid path, so this cannot happen
	}
	return sub
}
