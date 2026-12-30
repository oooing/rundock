package importer

import (
	"bufio"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/launcher-sidecar/internal/entry"
)

// Directives describe local endpoints only. Opening a page does not make
// it a readiness requirement. Ports retains declaration order for import.
type Directives struct {
	OpenURL string
	Ready   map[int]string
	Ports   []int
}

func ParseDirectives(text string) (Directives, error) {
	r := Directives{Ready: map[int]string{}}
	scan := bufio.NewScanner(strings.NewReader(text))
	scan.Buffer(make([]byte, 4096), entry.MaxSize+1)
	for scan.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(scan.Text(), "\ufeff"))
		switch {
		case strings.HasPrefix(line, "#"):
			line = strings.TrimSpace(line[1:])
		case strings.HasPrefix(line, "::"):
			line = strings.TrimSpace(line[2:])
		case strings.HasPrefix(strings.ToLower(line), "rem "):
			line = strings.TrimSpace(line[4:])
		default:
			continue
		}
		if !strings.HasPrefix(strings.ToLower(line), "rundock:") {
			continue
		}
		fields := strings.Fields(line)
		switch strings.ToLower(fields[0]) {
		case "rundock:ready", "rundock:open":
			if len(fields) != 2 {
				return Directives{}, fmt.Errorf("%s 每行需要一个本机 HTTP 地址", fields[0])
			}
			u, err := url.Parse(fields[1])
			if err != nil {
				return Directives{}, fmt.Errorf("无效就绪地址: %s", fields[1])
			}
			host := u.Hostname()
			ip := net.ParseIP(host)
			if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" || (host != "localhost" && (ip == nil || !ip.IsLoopback())) {
				return Directives{}, fmt.Errorf("就绪地址必须为本机 HTTP/HTTPS 地址: %s", fields[1])
			}
			port, err := strconv.Atoi(u.Port())
			if err != nil || port < 1 || port > 65535 {
				return Directives{}, fmt.Errorf("就绪地址需要明确端口: %s", fields[1])
			}
			r.Ports = append(r.Ports, port)
			if strings.EqualFold(fields[0], "rundock:open") {
				if r.OpenURL != "" {
					return Directives{}, fmt.Errorf("主打开地址只能声明一次")
				}
				r.OpenURL = fields[1]
				continue
			}
			if _, ok := r.Ready[port]; ok {
				return Directives{}, fmt.Errorf("就绪端口 %d 重复声明", port)
			}
			r.Ready[port] = fields[1]
		case "rundock:timeout":
			if len(fields) != 2 {
				return Directives{}, fmt.Errorf("rundock:timeout 需要 1–600 秒")
			}
			secs, err := strconv.Atoi(fields[1])
			if err != nil || secs < 1 || secs > 600 {
				return Directives{}, fmt.Errorf("rundock:timeout 需要 1–600 秒")
			}
			// Validate old declarations for compatibility, but elapsed time alone
			// cannot distinguish a slow build from a failed startup.
		default:
			return Directives{}, fmt.Errorf("未知启动声明: %s", fields[0])
		}
	}
	if err := scan.Err(); err != nil {
		return Directives{}, fmt.Errorf("读取启动声明: %w", err)
	}
	return r, nil
}
