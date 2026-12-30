//go:build !windows

package proc

import (
	"context"
)

// StartWithConPTY 非 Windows：不支持 ConPTY，回退到普通 Start。
// 调用方无需感知平台差异，统一调这个入口。
func StartWithConPTY(ctx context.Context, pc *PreparedCommand, onLine func(line string)) (*Handle, error) {
	// 非 Windows 没有 stdout/stderr 区分，统一走 onLine
	return Start(ctx, pc, onLine, onLine)
}

// StartWithOutput keeps the non-Windows stdout/stderr fallback.
func StartWithOutput(ctx context.Context, pc *PreparedCommand, onLines func([]string)) (*Handle, error) {
	if onLines == nil {
		return StartWithConPTY(ctx, pc, nil)
	}
	return StartWithConPTY(ctx, pc, func(line string) { onLines([]string{line}) })
}
