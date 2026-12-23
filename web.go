package main

import "embed"

// WebFS embeds the existing frontend unchanged (PHP echoes removed from
// index.html). Only app assets are embedded — no Go/PHP sources or database.
//
//go:embed index.html css js favicon.svg
var WebFS embed.FS
