package api

import _ "embed"

// indexHTML 内置演示页面（单文件、原生 JS、无外部依赖）。
//
//go:embed static/index.html
var indexHTML []byte
