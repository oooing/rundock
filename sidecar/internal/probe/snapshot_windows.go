//go:build windows

package probe

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func snapshotListenersOS() []PortListener {
	list, _ := SnapshotListenersChecked()
	return list
}

// Unlike the discovery fallback, startup checks must distinguish a failed query
// from an empty list. A timeout must not grant permission to launch a duplicate.
func SnapshotListenersChecked() ([]PortListener, error) {
	v4, err := tcpListeners(windows.AF_INET)
	if err == nil {
		if v6, err := tcpListeners(windows.AF_INET6); err == nil {
			return append(v4, v6...), nil
		}
	}
	// Keep a complete fallback for hosts without the native API or IPv6 support.
	return netstatListeners()
}

var extendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

func tcpListeners(family uintptr) ([]PortListener, error) {
	const ownerPIDListener = 3 // TCP_TABLE_OWNER_PID_LISTENER
	if err := extendedTCPTable.Find(); err != nil {
		return nil, err
	}
	size := uint32(8192)
	for attempt := 0; attempt < 4 && size > 0 && size <= 32<<20; attempt++ {
		buf := make([]byte, size)
		code, _, _ := extendedTCPTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, family, ownerPIDListener, 0)
		if syscall.Errno(code) == windows.ERROR_INSUFFICIENT_BUFFER {
			continue
		}
		if code != 0 {
			return nil, syscall.Errno(code)
		}
		return parseTCPListeners(buf, family)
	}
	return nil, fmt.Errorf("TCP listener table size unstable")
}

// MIB_TCPTABLE_OWNER_PID and MIB_TCP6TABLE_OWNER_PID both begin with a DWORD
// count. Row fields are DWORD aligned. The port is a network-order USHORT.
func parseTCPListeners(buf []byte, family uintptr) ([]PortListener, error) {
	rowSize, addrStart, addrSize, portStart := 24, 4, 4, 8
	if family == windows.AF_INET6 {
		rowSize, addrStart, addrSize, portStart = 56, 0, 16, 20
	}
	if len(buf) < 4 || uint64(binary.LittleEndian.Uint32(buf)) > uint64((len(buf)-4)/rowSize) {
		return nil, fmt.Errorf("incomplete TCP listener table")
	}
	n := int(binary.LittleEndian.Uint32(buf))
	list := make([]PortListener, 0, n)
	for i := 0; i < n; i++ {
		row := buf[4+i*rowSize : 4+(i+1)*rowSize]
		ip := net.IP(row[addrStart : addrStart+addrSize])
		host := ip.String()
		if family == windows.AF_INET6 && ip.IsLinkLocalUnicast() {
			if scope := binary.BigEndian.Uint32(row[16:]); scope != 0 {
				host += "%" + strconv.FormatUint(uint64(scope), 10)
			}
		}
		port := int(binary.BigEndian.Uint16(row[portStart:]))
		pid := int(binary.LittleEndian.Uint32(row[rowSize-4:]))
		list = append(list, PortListener{Port: port, Addr: net.JoinHostPort(host, strconv.Itoa(port)), PID: pid})
	}
	return list, nil
}

var netstatQuery = make(SystemQuery, 1)

func netstatListeners() ([]PortListener, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := netstatQuery.Output(ctx, "netstat", "-ano")
	if err != nil {
		return nil, err
	}
	return parseNetstat(string(out)), nil
}

func parseNetstat(text string) []PortListener {
	var out []PortListener
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "TCP") && !strings.HasPrefix(line, "TCPv6") {
			continue
		}
		fields := strings.Fields(line)
		// TCP  <local> <foreign> <state> [<pid>]
		if len(fields) < 5 {
			continue
		}
		state := fields[3]
		if state != "LISTENING" {
			continue
		}
		local := fields[1]
		port := portFromAddr(local)
		if port <= 0 {
			continue
		}
		pid, _ := strconv.Atoi(fields[4])
		out = append(out, PortListener{Port: port, Addr: local, PID: pid})
	}
	return out
}

// portFromAddr 从 "0.0.0.0:3000" / "[::]:3000" / "127.0.0.1:3000" 抽端口。
func portFromAddr(addr string) int {
	idx := strings.LastIndex(addr, ":")
	if idx < 0 {
		return 0
	}
	p, err := strconv.Atoi(addr[idx+1:])
	if err != nil {
		return 0
	}
	return p
}
