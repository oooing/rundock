// Package proc 负责进程的启动、隐藏窗口托管、停止与进程树回收。
//
// 设计要点（来自调研报告）：
//   - 隐藏窗口：windowsHide / CREATE_NO_WINDOW，不使用 detached（detached 在 Windows 会新开控制台）。
//   - 进程树回收：每个 App run 创建独立 Job Object，设 KILL_ON_JOB_CLOSE，根进程 AssignProcessToObject，
//     子进程自动继承。sidecar 退出时 handle 关闭即全部回收。
//   - 停止分级：Ctrl-Break(grace) -> 等 grace period -> TerminateJobObject -> taskkill /t /f 兜底。
//
// Handle 是跨平台的进程句柄抽象；Job Object 仅在 Windows 生效（非 Windows 退化为普通进程组 kill）。
package proc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
)

type processGroup interface {
	Members() (map[int]uint64, error)
	Active() (bool, error)
	Terminate() error
	Close() error
}

// PreparedCommand 描述一条准备好的、可直接执行的命令。
type PreparedCommand struct {
	Cmd  string            // 可执行程序，例如 cmd.exe
	Args []string          // 参数
	Cwd  string            // 工作目录
	Env  map[string]string // 注入的环境变量（与父进程环境合并）
}

type terminalSession interface {
	wait() (int, error)
	sendCtrlC() error
	close() error
}

// Handle 代表一个被托管的进程句柄。
type Handle struct {
	closeOnce       sync.Once
	closeErr        error
	exited          chan struct{}
	cmd             *exec.Cmd
	rootPID         int
	jobCloser       func() error // Windows: 关闭 Job Object 句柄；其他平台 nil
	group           processGroup
	identityCreated string
	OnRootExit      func(int, bool) // set before Wait; bool means owned children remain
	cancel          context.CancelFunc
	pty             terminalSession // Windows ConPTY 会话（*conPTYSession），非 Windows 或普通模式为 nil
	cleanupEnv      func()
}

// IsConPTY 是否运行在 ConPTY 模式下。
func (h *Handle) IsConPTY() bool { return h.pty != nil }

// PID 返回根进程 PID。
func (h *Handle) PID() int { return h.rootPID }

// Close releases process resources once. Closing the Windows Job also reclaims
// remaining children; normal lifecycle callers close after Wait finishes the run.
func (h *Handle) Close() error {
	h.closeOnce.Do(func() {
		if h.group != nil {
			h.closeErr = h.group.Close()
		}
		if h.jobCloser != nil {
			h.closeErr = h.jobCloser()
		}
		if h.pty != nil {
			if err := h.pty.close(); h.closeErr == nil {
				h.closeErr = err
			}
		}
		if h.cleanupEnv != nil {
			h.cleanupEnv()
		}
	})
	return h.closeErr
}

// Start 启动 PreparedCommand，隐藏窗口，把进程加入 Job Object，返回 Handle。
//
// onStdout/onStderr 收到的是按行切分后的输出（已去除换行），由 logbus 接管。
// 调用方负责在收到输出后自行做事件解析与落库。
func Start(ctx context.Context, pc *PreparedCommand, onStdout, onStderr func(line string)) (*Handle, error) {
	if pc == nil {
		return nil, fmt.Errorf("nil prepared command")
	}
	innerCtx, cancel := context.WithCancel(ctx)

	cmd := exec.CommandContext(innerCtx, pc.Cmd, pc.Args...)
	cmd.Dir = pc.Cwd
	cmd.Env = mergeEnv(pc.Env)
	configureHidden(cmd) // 平台相关：隐藏窗口 + CREATE_NO_WINDOW
	attachPipes(cmd, onStdout, onStderr)

	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start process: %w", err)
	}

	h := &Handle{
		exited:  make(chan struct{}),
		cmd:     cmd,
		rootPID: cmd.Process.Pid,
		cancel:  cancel,
	}

	// Windows：把根进程加入 Job Object，确保整棵树可被统一回收。
	group, err := newProcessGroup(h.rootPID)
	h.group = group
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		cancel()
		return nil, fmt.Errorf("无法建立项目进程托管，已取消启动: %w", err)
	}
	h.identityCreated = h.IdentityCreated()

	return h, nil
}

// Wait 等待本次运行结束。入口正常退出后，继续等待 Windows Job 中的后台进程。
// 入口启动失败时保留其退出码，由调用方 Close 回收剩余进程。
func (h *Handle) Wait() (int, error) {
	if h.exited != nil {
		defer close(h.exited)
	}
	var code int
	var err error
	if h.pty != nil {
		// ConPTY 模式
		code, err = h.pty.wait()
	} else {
		err = h.cmd.Wait()
		code = -1
		if h.cmd.ProcessState != nil {
			code = h.cmd.ProcessState.ExitCode()
		}
	}
	active := false
	if h.group != nil {
		var queryErr error
		active, queryErr = h.group.Active()
		if queryErr != nil {
			return -1, fmt.Errorf("无法确认后台进程状态: %w", queryErr)
		}
	}
	if h.pty != nil && !active {
		// Finish the terminal reader before reporting a completed command.
		_ = h.pty.close()
	}
	if h.OnRootExit != nil {
		h.OnRootExit(code, active)
	}
	// A failing launcher is a failed run; Close cleans up its owned children.
	if code != 0 || err != nil || h.group == nil {
		return code, err
	}
	for active {
		time.Sleep(100 * time.Millisecond)
		active, err = h.group.Active()
		if err != nil {
			return -1, fmt.Errorf("无法确认后台进程状态: %w", err)
		}
	}
	return code, err
}

// Members is authoritative Job membership, independent of a surviving parent.
// supported=false retains the existing non-Windows process-tree fallback.
func (h *Handle) Members() (members map[int]uint64, supported bool, err error) {
	if h.group == nil {
		return nil, false, nil
	}
	members, err = h.group.Members()
	return members, true, err
}

// GracefulStop 发送 Ctrl-Break（普通模式）或 Ctrl+C（ConPTY 模式），给应用自行清理的机会。
func (h *Handle) GracefulStop() error {
	if h.pty != nil {
		// ConPTY 模式：向 pty 输入写 Ctrl+C，等价于用户按 Ctrl+C
		return h.pty.sendCtrlC()
	}
	return sendCtrlBreak(h)
}

// Terminate kills the owned Windows Job even after its entry process exits.
// Other platforms retain their process-tree fallback. Wait/Close release resources.
func (h *Handle) Terminate() error {
	if h.group != nil {
		return h.group.Terminate()
	}
	return terminateTree(h)
}

// mergeEnv 把注入变量合并到父进程环境。注入变量覆盖同名父进程变量。
func mergeEnv(extra map[string]string) []string {
	merged := make(map[string]string, len(extra)+64)
	for _, kv := range os.Environ() {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				merged[kv[:i]] = kv[i+1:]
				break
			}
		}
	}
	for k, v := range extra {
		merged[k] = v
	}
	out := make([]string, 0, len(merged))
	for k, v := range merged {
		out = append(out, k+"="+v)
	}
	return out
}
