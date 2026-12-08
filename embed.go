// Package newapisynchub 定义项目根级内嵌静态资源。
// 在生产构建时，前端 Vite 编译产物（frontend/dist）将通过 Go embed 机制打包进单一可执行文件中。
package newapisynchub

import "embed"

// FrontendFS 内嵌前端编译后的全部静态文件资源。
//
//go:embed all:frontend/dist
var FrontendFS embed.FS
