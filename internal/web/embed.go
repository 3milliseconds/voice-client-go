package web

import "embed"

// StaticFiles contains the default frontend assets bundled with the binary.
//
//go:embed static/*
var StaticFiles embed.FS
