package main

import (
	"fmt"
	"os"
)

// infoLog 将正常业务信息写到 stdout：宿主把插件 stdout 记为 INFO，stderr 一律记为 ERROR。
// Go 标准库 log.Printf 默认输出到 stderr，因此信息类日志必须走 infoLog，避免被标成 ERROR。
func infoLog(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stdout, format+"\n", args...)
}
