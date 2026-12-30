//go:build windows

package proc

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/UserExistsError/conpty"
)

// ConPTY 封装一个 Windows 伪控制台会话（用成熟库 github.com/UserExistsError/conpty）。
// 价值：给子进程一个完整的伪控制台，让 timeout / pause / 彩色输出 / Ctrl+C 等
// 依赖控制台的命令正常工作，同时不弹出真实窗口。
//
// 之前手写 CreatePseudoConsole + 管道管理有句柄继承/输出读取的坑，
// 改用现成库避免重复踩 Windows ConPTY 的系统编程陷阱。

// conPTYSession 封装 conpty 进程。
type conPTYSession struct {
	c          *conpty.ConPty
	writeMu    sync.Mutex
	closeOnce  sync.Once
	closeErr   error
	outputDone chan struct{}
}

// startConPTY 用伪控制台启动一条命令，返回会话与根 PID。
func startConPTY(ctx context.Context, cmd string, args []string, cwd string, env []string, output *lineBuffer, suspended ...bool) (*conPTYSession, int, error) {
	// 拼命令行：给含空格的参数加引号（路径里有空格时必须，否则 cmd.exe 会在空格处截断）
	cmdLine := quoteIfSpace(cmd)
	for _, a := range args {
		cmdLine += " " + quoteIfSpace(a)
	}

	opts := []conpty.ConPtyOption{conpty.ConPtyEnv(env)}
	if len(suspended) > 0 && suspended[0] {
		opts = append(opts, conpty.ConPtySuspended())
	}
	if cwd != "" {
		opts = append(opts, conpty.ConPtyWorkDir(cwd))
	}
	c, err := conpty.Start(cmdLine, opts...)
	if err != nil {
		return nil, 0, fmt.Errorf("conpty start: %w", err)
	}

	pid := c.Pid()

	// 后台读 pty 输出，在读端结束时提交残行
	session := &conPTYSession{c: c, outputDone: make(chan struct{})}
	go func() {
		defer close(session.outputDone)
		if output != nil {
			defer output.finish()
		}
		buf := make([]byte, 16*1024)
		for {
			n, err := c.Read(buf)
			if n > 0 && output != nil {
				output.feed(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	return session, pid, nil
}

// sendCtrlC 通过向 pty 写 Ctrl+C(0x03) 触发优雅停止。
func (s *conPTYSession) sendCtrlC() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.c.Write([]byte{0x03})
	return err
}

// close 释放所有资源。
func (s *conPTYSession) close() error {
	if s == nil || s.c == nil {
		return nil
	}
	s.closeOnce.Do(func() { s.closeErr = s.c.CloseWithDrain(s.outputDone, 2*time.Second) })
	return s.closeErr
}

// wait 等待进程退出，返回退出码。
func (s *conPTYSession) wait() (int, error) {
	if s.c == nil {
		return -1, fmt.Errorf("no process")
	}
	code, err := s.c.Wait(context.Background())
	return int(code), err
}

// StartWithConPTY 在当前用户会话中直接启动隐藏的 ConPTY 命令。
// ConPTY 本身不创建可见控制台，因此无需安装系统服务或请求管理员权限。
// onLine 收到按行切分的输出（pty 不区分 stdout/stderr，统一输出）。
func StartWithConPTY(ctx context.Context, pc *PreparedCommand, onLine func(line string)) (*Handle, error) {
	return startTerminal(ctx, pc, newLineBuffer(onLine))
}

// StartWithOutput groups lines from a single terminal read into bounded batches.
func StartWithOutput(ctx context.Context, pc *PreparedCommand, onLines func([]string)) (*Handle, error) {
	if onLines == nil {
		return startTerminal(ctx, pc, nil)
	}
	return startTerminal(ctx, pc, &lineBuffer{onLines: onLines})
}

func startTerminal(ctx context.Context, pc *PreparedCommand, output *lineBuffer) (*Handle, error) {
	if pc == nil {
		return nil, fmt.Errorf("nil prepared command")
	}
	innerCtx, cancel := context.WithCancel(ctx)
	env := mergeEnv(pc.Env)
	env, cleanupEnv, err := managedNodeEnvironment(env)
	if err != nil {
		cancel()
		return nil, err
	}
	sess, pid, err := startConPTY(innerCtx, pc.Cmd, pc.Args, pc.Cwd, env, output, true)
	if err != nil {
		cleanupEnv()
		cancel()
		return nil, err
	}
	h := &Handle{
		exited:     make(chan struct{}),
		rootPID:    pid,
		cancel:     cancel,
		pty:        sess,
		cleanupEnv: cleanupEnv,
	}
	// 把根进程加入 Job Object，sidecar 退出时整棵进程树仍会被回收。
	h.group, err = newProcessGroup(pid)
	if err != nil {
		_ = sess.close()
		cleanupEnv()
		cancel()
		return nil, fmt.Errorf("无法建立项目进程托管，已取消启动: %w", err)
	}
	h.identityCreated = h.IdentityCreated()
	if err := sess.c.Resume(); err != nil {
		_ = h.Close()
		cancel()
		return nil, fmt.Errorf("无法恢复项目启动: %w", err)
	}
	go func() {
		select {
		case <-h.exited:
			return
		case <-innerCtx.Done():
			select {
			case <-h.exited:
				return
			default:
			}
			// Do not close a handle concurrently with Wait.
			_ = h.Terminate()
		}
	}()
	return h, nil
}

// quoteIfSpace 给含空格的参数加双引号（Windows 命令行要求）。
func quoteIfSpace(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			return "\"" + s + "\""
		}
	}
	return s
}
