package tool

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

// DevServerEvent is emitted once per (job, port) when a background command's
// output reveals a local dev server that answers GET / with HTML. The
// desktop Preview panel listens (docs/design/desktop-preview-panel.md §5.1)
// and opens the URL; other runtimes install no hook and are unaffected.
type DevServerEvent struct {
	URL    string `json:"url"`
	Port   int    `json:"port"`
	JobID  string `json:"jobId"`
	Source string `json:"source"`
}

var devServerHook atomic.Pointer[func(DevServerEvent)]

// SetDevServerHook installs the (single) dev-server listener; nil disables.
func SetDevServerHook(fn func(DevServerEvent)) {
	if fn == nil {
		devServerHook.Store(nil)
		return
	}
	devServerHook.Store(&fn)
}

func emitDevServer(ev DevServerEvent) {
	if fn := devServerHook.Load(); fn != nil {
		(*fn)(ev)
	}
}

// devServerURLRe matches the "Local: http://localhost:5173/" style lines
// Vite, Next, CRA, uvicorn, Rails, Flask (with --host) and friends print
// when they start listening. Wildcard bind addresses are included so the
// event can normalise them to 127.0.0.1.
var devServerURLRe = regexp.MustCompile(`https?://(localhost|127\.0\.0\.1|0\.0\.0\.0|(?:\d{1,3}\.){3}\d{1,3}|[A-Za-z0-9-]+\.local|\[[0-9A-Fa-f:]+\]):(\d{1,5})(?:/|[^\w.]|$)`)

// devServerPortRe matches servers that announce a port without a URL:
// "Serving HTTP on 0.0.0.0 port 8000", "listening on port 3000",
// "Server running at http://... "-style banners already match above. The
// HTML probe is the backstop, so a loose match here costs one dial at most.
var devServerPortRe = regexp.MustCompile(`(?i)\b(?:listening|serving|running|started|server).*?\bport[ :]+(\d{2,5})\b|(?i)\bport[ :]+(\d{2,5})\b.*\b(?:listening|serving|running|started)`)

// devServerMinPort / devServerMaxPort bound the port-N form (ephemeral and
// privileged ports are never a dev server banner).
const (
	devServerMinPort = 1024
	devServerMaxPort = 65535
)

const devServerProbeTimeout = 2 * time.Second

// Probe pacing; package vars for test injection.
var (
	devServerProbeAttempts = 10
	devServerProbeEvery    = time.Second
)

// devServerProbeTarget normalises a host printed by a dev-server banner to
// the loopback address the preview may probe, or "" when the host is not
// loopback and must not be probed at all. Only loopback is probed: a
// background job's output is untrusted text (a build tool, a test fixture, a
// fetched page echoed to stdout), and sending GET / to whatever address it
// mentions would let that text point the user's machine at arbitrary LAN
// hosts. Wildcard and IPv6 loopback bind addresses are reached on 127.0.0.1;
// "localhost" is the one name kept, as it resolves to loopback by convention.
func devServerProbeTarget(host string) string {
	h := strings.Trim(host, "[]")
	if ip := net.ParseIP(h); ip != nil {
		switch {
		case ip.IsUnspecified(): // 0.0.0.0, ::, [::]: every interface, loopback included
			return "127.0.0.1"
		case ip.IsLoopback() && ip.To4() == nil: // ::1
			return "127.0.0.1"
		case ip.IsLoopback(): // 127.0.0.0/8: probe the address the server bound
			return ip.String()
		}
		return ""
	}
	if strings.EqualFold(h, "localhost") {
		return "localhost"
	}
	return ""
}

// extractDevServerURLs returns the candidate dev-server URLs on one output
// line, normalised (wildcard hosts become 127.0.0.1), one per port with the
// loopback form preferred when a banner prints several hosts for the same
// port (Vite prints Local + Network). Non-loopback hosts are dropped, not
// ranked: see devServerProbeTarget.
func extractDevServerURLs(line string) []string {
	type cand struct {
		url  string
		rank int
	}
	byPort := map[int]cand{}
	add := func(host string, port int) {
		if port < 1 || port > 65535 {
			return
		}
		host = devServerProbeTarget(host)
		if host == "" {
			return
		}
		u := fmt.Sprintf("http://%s:%d", host, port)
		rank := 1
		if host == "localhost" {
			rank = 0
		}
		if cur, ok := byPort[port]; !ok || rank < cur.rank {
			byPort[port] = cand{url: u, rank: rank}
		}
	}
	for _, m := range devServerURLRe.FindAllStringSubmatch(line, -1) {
		n, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		add(m[1], n)
	}
	for _, m := range devServerPortRe.FindAllStringSubmatch(line, -1) {
		digits := m[1]
		if digits == "" {
			digits = m[2]
		}
		n, err := strconv.Atoi(digits)
		if err != nil || n < devServerMinPort || n > devServerMaxPort {
			continue
		}
		add("127.0.0.1", n)
	}
	ports := make([]int, 0, len(byPort))
	for p := range byPort {
		ports = append(ports, p)
	}
	sort.Ints(ports)
	out := make([]string, 0, len(ports))
	for _, p := range ports {
		out = append(out, byPort[p].url)
	}
	return out
}

// devServerPort returns the TCP port of a candidate URL.
func devServerPort(url string) int {
	i := strings.LastIndex(url, ":")
	if i < 0 {
		return 0
	}
	n, err := strconv.Atoi(url[i+1:])
	if err != nil {
		return 0
	}
	return n
}

// sniffDevServers records new candidate ports for the job (once each) and,
// when a listener is installed, verifies them asynchronously: the port must
// accept TCP and GET / must answer with text/html - a JSON API on the same
// box is not something to preview. Only jobs started through
// start_command are sniffed (dev servers are started in the background by
// intent); run_command output - tests, curl results, grep hits - never
// triggers a preview. Called with lines already appended to the job buffer;
// never blocks the output path.
func (j *CommandJob) sniffDevServers(lines []string) {
	if fn := devServerHook.Load(); fn == nil {
		return
	}
	if !j.sniffDev {
		return
	}
	var fresh []string
	j.mu.Lock()
	if j.devPorts == nil {
		j.devPorts = make(map[int]bool)
	}
	for _, line := range lines {
		for _, u := range extractDevServerURLs(line) {
			p := devServerPort(u)
			if p == 0 || j.devPorts[p] {
				continue
			}
			j.devPorts[p] = true
			fresh = append(fresh, u)
		}
	}
	j.mu.Unlock()
	for _, u := range fresh {
		url := u
		safego.Go("command.devServerProbe", func() {
			if probeDevServer(url) {
				emitDevServer(DevServerEvent{URL: url, Port: devServerPort(url), JobID: j.ID, Source: truncateJobLine(j.Command)})
			}
		})
	}
}

// devServerDial is the TCP dial probeDevServer uses to wait for the listener;
// a package var so a test can count dials and prove a non-loopback URL
// causes none.
var devServerDial = net.DialTimeout

// probeDevServer retries briefly (servers print their URL right before they
// listen) and accepts only an HTML root document. Only loopback targets are
// probed (devServerProbeTarget): the gate sits here as well as in
// extraction so no caller can hand it a LAN address.
func probeDevServer(url string) bool {
	client := &http.Client{Timeout: devServerProbeTimeout}
	hostPort := strings.TrimPrefix(strings.TrimPrefix(url, "http://"), "https://")
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil || devServerProbeTarget(host) == "" {
		return false
	}
	for i := 0; i < devServerProbeAttempts; i++ {
		if i > 0 {
			time.Sleep(devServerProbeEvery)
		}
		conn, err := devServerDial("tcp", hostPort, devServerProbeTimeout)
		if err != nil {
			continue
		}
		_ = conn.Close()
		resp, err := client.Get(url)
		if err != nil {
			continue
		}
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		if resp.StatusCode < 500 && strings.Contains(ct, "text/html") {
			debug.Log("command", "dev server detected at %s", url)
			return true
		}
		return false // answers, but not a page: stop probing
	}
	return false
}
