//go:build windows

package recovery

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"
	"unsafe"

	"github.com/launcher-sidecar/internal/probe"
	"golang.org/x/sys/windows"
)

func commandArgs(line string) []string { args, _ := windows.DecomposeCommandLine(line); return args }

// Revalidate after reading listeners too, so a reused PID cannot inherit the
// command line captured by the earlier process snapshot.
func SameProcess(p Process) bool {
	if p.Created == "" || p.Executable == "" || p.PID <= 4 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(p.PID))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	return verifyIdentity(h, p) == nil
}

func liveCreation(h windows.Handle) uint64 {
	var created, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exit, &kernel, &user) != nil || exit.HighDateTime != 0 || exit.LowDateTime != 0 {
		return 0
	}
	return uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime)
}

func imagePath(h windows.Handle) string {
	var buf [512]uint16
	n := uint32(len(buf))
	err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n)
	if err == nil {
		return windows.UTF16ToString(buf[:n])
	}
	if err == windows.ERROR_INSUFFICIENT_BUFFER {
		long := make([]uint16, 32768)
		n = uint32(len(long))
		if windows.QueryFullProcessImageName(h, 0, &long[0], &n) == nil {
			return windows.UTF16ToString(long[:n])
		}
	}
	return ""
}

func Snapshot() ([]Process, error) {
	if list, err := nativeSnapshot(); err == nil {
		return list, nil
	}
	return cimSnapshot()
}

// The Toolhelp snapshot enumerates PIDs, not authority. All identity fields
// for an accessible process come from the same query-only handle. Parent PID
// must still match the enumeration, and ownership checks also compare times.
func nativeSnapshot() ([]Process, error) {
	list, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(list)
	var row windows.ProcessEntry32
	row.Size = uint32(unsafe.Sizeof(row))
	var out []Process
	var command [32768 + 16]uint16
	var self bool
	for err = windows.Process32First(list, &row); err == nil; err = windows.Process32Next(list, &row) {
		p := Process{PID: int(row.ProcessID), ParentPID: int(row.ParentProcessID)}
		if p.PID > 4 {
			if h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, row.ProcessID); e == nil {
				readProcess(h, &p, command[:])
				windows.CloseHandle(h)
			}
		}
		if p.PID == os.Getpid() {
			self = p.Created != "" && p.Executable != "" && p.CommandLine != "" && p.ParentPID == os.Getppid()
		}
		out = append(out, p)
	}
	if err != windows.ERROR_NO_MORE_FILES {
		return nil, err
	}
	if !self {
		return nil, fmt.Errorf("系统进程信息不可用")
	}
	return out, nil
}

func readProcess(h windows.Handle, p *Process, buf []uint16) {
	var basic windows.PROCESS_BASIC_INFORMATION
	var n uint32
	if windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&basic), uint32(unsafe.Sizeof(basic)), &n) != nil ||
		n != uint32(unsafe.Sizeof(basic)) || int(basic.UniqueProcessId) != p.PID || int(basic.InheritedFromUniqueProcessId) != p.ParentPID {
		return
	}
	stamp := liveCreation(h)
	if stamp == 0 {
		return
	}
	image := imagePath(h)
	if image == "" {
		return
	}
	// Query the command line into a local buffer. Treat unavailable, partial
	// or incompatible output as missing evidence. Never dereference a pointer
	// supplied by the system without validating it against this buffer.
	header := (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0]))
	sz := uint32(unsafe.Sizeof(*header))
	if windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(header), uint32(len(buf)*2), &n) != nil ||
		n < sz || n > uint32(len(buf)*2) || header.Length%2 != 0 || uint32(header.Length) > n-sz ||
		header.Buffer != &buf[sz/2] {
		return
	}
	p.CommandLine = windows.UTF16ToString(buf[sz/2 : (sz+uint32(header.Length))/2])
	p.Created, p.Executable = strconv.FormatUint(stamp, 10), image
}

var cimQuery = make(probe.SystemQuery, 1)

func cimSnapshot() ([]Process, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	// Constant script; no user paths or log text are interpolated into PowerShell.
	out, err := cimQuery.Output(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", `$ErrorActionPreference='Stop'; [Console]::OutputEncoding=[Text.UTF8Encoding]::new(); $items=@(Get-CimInstance -Query "SELECT ProcessId, ParentProcessId, CreationDate, ExecutablePath, CommandLine FROM Win32_Process" | ForEach-Object { @{pid=[int]$_.ProcessId;parentPid=[int]$_.ParentProcessId;created=if($_.CreationDate){$_.CreationDate.ToFileTimeUtc().ToString()}else{''};executable=[string]$_.ExecutablePath;commandLine=[string]$_.CommandLine} }); ConvertTo-Json -InputObject $items -Compress`)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("进程查询超时: %w", ctx.Err())
		}
		return nil, fmt.Errorf("无法读取占用进程: %w", err)
	}
	var result []Process
	if err = json.Unmarshal(out, &result); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("进程查询结果为空")
	}
	// WMI timestamps lose sub-microsecond precision. Use the same native clock
	// as Terminate, and refuse recovery if the exact identity cannot be read.
	for i := range result {
		wmiCreated, _ := strconv.ParseUint(result[i].Created, 10, 64)
		result[i].Created = ""
		h, openErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(result[i].PID))
		if openErr != nil {
			continue
		}
		// A reused process ID must not inherit the CIM command line.
		if stamp := liveCreation(h); stamp > 0 && stamp/10 == wmiCreated/10 {
			// CIM and Win32 can use different prefixes for the same executable.
			// Use the path read from this handle, as in the later identity check.
			result[i].Executable = imagePath(h)
			result[i].Created = strconv.FormatUint(stamp, 10)
		}
		windows.CloseHandle(h)
	}
	return result, nil
}

// Open a handle and verify creation time before terminating: PID reuse cannot hit a new process.
func Terminate(p Process) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(p.PID))
	if err != nil {
		return fmt.Errorf("无法结束占用进程（PID %d），请检查权限", p.PID)
	}
	defer windows.CloseHandle(h)
	if err = verifyIdentity(h, p); err != nil {
		return err
	}
	if err = windows.TerminateProcess(h, 1); err != nil {
		return err
	}
	state, err := windows.WaitForSingleObject(h, 3000)
	if err != nil {
		return err
	}
	if state != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("等待进程退出超时，请重新检查")
	}
	return nil
}
