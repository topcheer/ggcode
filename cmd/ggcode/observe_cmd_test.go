package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/observe"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/runfile"
	"github.com/topcheer/ggcode/internal/webui"
)

func TestParseBytes(t *testing.T) {
	cases := map[string]int64{
		"4GiB": 4 << 30, "512MiB": 512 << 20, "2KiB": 2 << 10,
		"1000": 1000, "1GB": 1000 * 1000 * 1000, "-1": -1, "-2GiB": -(2 << 30),
		" 8MiB ": 8 << 20,
	}
	for in, want := range cases {
		got, err := parseBytes(in)
		if err != nil || got != want {
			t.Fatalf("parseBytes(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "lots", "4Gi"} {
		if _, err := parseBytes(bad); err == nil {
			t.Fatalf("parseBytes(%q) accepted", bad)
		}
	}
}

func TestResolveInstanceByPIDAndWorkspace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alive := os.Getpid()
	writeRunFile(t, runfile.PortFile{Addr: "127.0.0.1:1", Token: "t1", PID: alive, SessionID: "s-alpha", Workspace: "/work/alpha"})
	writeRunFile(t, runfile.PortFile{Addr: "127.0.0.1:2", Token: "t2", PID: alive + 1000000, SessionID: "s-dead", Workspace: "/work/dead"}) // dead PID
	writeRunFile(t, runfile.PortFile{Addr: "127.0.0.1:3", Token: "t3", PID: os.Getppid(), SessionID: "s-beta", Workspace: "/work/beta"})

	in, err := resolveInstance("/work/al")
	if err != nil || in.SessionID != "s-alpha" || in.Addr != "127.0.0.1:1" {
		t.Fatalf("workspace prefix: %+v %v", in, err)
	}
	if _, err := resolveInstance(""); err == nil || !strings.Contains(err.Error(), "2 instances") {
		t.Fatalf("two live instances without a cwd match must be ambiguous: %v", err)
	}
	if _, err := resolveInstance("/work"); err == nil || !strings.Contains(err.Error(), "2 instances") {
		t.Fatalf("ambiguous prefix not reported: %v", err)
	}
	runfile.Remove("s-beta")
	in, err = resolveInstance("")
	if err != nil || in.SessionID != "s-alpha" {
		t.Fatalf("only-one resolution: %+v %v", in, err)
	}
	if _, err := resolveInstance("/work/nope"); err == nil {
		t.Fatalf("unknown workspace resolved")
	}
	if _, err := resolveInstance("999999"); err == nil {
		t.Fatalf("dead pid resolved")
	}
	ins, err := instances()
	if err != nil || len(ins) != 1 { // the dead PID and the removed file are both gone
		t.Fatalf("alive instances = %d %v", len(ins), err)
	}
}

func writeRunFile(t *testing.T, pf runfile.PortFile) {
	t.Helper()
	if err := runfile.Write(pf); err != nil {
		t.Fatal(err)
	}
}

func TestPeerHostObserveSeatsSizesHomeAndMembers(t *testing.T) {
	fleet, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: "/work/host"})
	if err != nil {
		t.Fatal(err)
	}
	ring := peers.NewRing(10)
	home := &peers.Agent{Name: homeAgentName, Role: "main", Workspace: "/work/host", SessionID: "s-home", Model: "m-home", Home: true, Status: peers.StatusIdle, Ring: ring}
	if err := fleet.Add(home, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	ringBeta := peers.NewRing(10)
	ringBeta.Add(provider.StreamEvent{Type: provider.StreamEventText, Text: "hi"})
	member := &peers.Agent{Name: "beta", Role: "dev", Workspace: "/work/beta", SessionID: "s-beta", Model: "m-beta", Status: peers.StatusIdle, Ring: ringBeta}
	if err := fleet.Add(member, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	host := &peerHost{fleet: fleet}
	host.rememberSeat("beta", &peerSeat{spec: peers.AgentSpec{Name: "beta", Role: "dev", Workspace: "/work/beta", Model: "m-spec"}})
	host.rememberSeat("alpha", &peerSeat{spec: peers.AgentSpec{Name: "alpha", Role: "qa", Workspace: "/work/alpha"}})
	seats := host.observeSeats()
	if len(seats) != 3 {
		t.Fatalf("seats = %d, want home + 2: %+v", len(seats), seats)
	}
	if seats[0].Name != homeAgentName || seats[0].Role != "main" || seats[0].SessionID != "s-home" || seats[0].Status != string(peers.StatusIdle) || seats[0].Busy {
		t.Fatalf("home seat: %+v", seats[0])
	}
	if seats[1].Name != "alpha" || seats[2].Name != "beta" {
		t.Fatalf("members not in name order: %+v", seats)
	}
	beta := seats[2]
	// The fleet record (what the agent actually runs) wins over the spec.
	if beta.Model != "m-beta" || beta.Workspace != "/work/beta" || beta.SessionID != "s-beta" || beta.Ring.Items != 1 {
		t.Fatalf("beta seat: %+v", beta)
	}
	if seats[1].Model != "" || seats[1].Role != "qa" {
		t.Fatalf("alpha (spec only): %+v", seats[1])
	}
	// A nil host and a nil seat are safe.
	var nilHost *peerHost
	if got := nilHost.observeSeats(); len(got) != 0 {
		t.Fatalf("nil host seats: %+v", got)
	}
	empty := &peerHost{fleet: fleet}
	empty.rememberSeat("gone", nil)
	if got := empty.observeSeats(); len(got) != 2 || got[1].Status != "gone" {
		t.Fatalf("nil seat: %+v", got)
	}
}

// startObserveTestServer runs a real WebUI server with one seat on a
// loopback port; the CLI's client reads it exactly as it reads a live
// instance.
func startObserveTestServer(t *testing.T) (addr, token string) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.FilePath = filepath.Join(t.TempDir(), "ggcode.yaml")
	s := webui.NewServer(cfg)
	s.SetObserveSeatsFn(func() []observe.Seat { return []observe.Seat{{Name: "home", Role: "main", Status: "idle"}} })
	addr, err := s.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return addr, s.Token()
}

func TestPrintSnapshotLineAndSeats(t *testing.T) {
	snap := observe.Snapshot{PID: 42, At: time.Now(), Build: "dev", GoVersion: "go1.27"}
	snap.Mem.GC.GOGC = 100
	snap.Mem.GC.MemLimitBytes = 1 << 30
	snap.Mem.MemStats.HeapAlloc = 50 << 20
	snap.Mem.MemStats.HeapInuse = 60 << 20
	snap.Mem.MemStats.Sys = 300 << 20
	snap.Mem.Goroutines = 77
	snap.Seats = []observe.Seat{{Name: "home", Status: "working", Busy: true, Goroutines: 3, Context: observe.SeatContext{UsedTokens: 50000, WindowTokens: 200000}}}
	var buf bytes.Buffer
	printSnapshotLine(&buf, &snap)
	line := buf.String()
	for _, want := range []string{"heap 50 MB", "inuse 60 MB", "sys 300 MB", "goroutines 77", "gc #0", "gogc 100", "home:working g3"} {
		if !strings.Contains(line, want) {
			t.Fatalf("line lacks %q: %s", want, line)
		}
	}
	buf.Reset()
	printSnapshot(&buf, &instance{PortFile: runfile.PortFile{Workspace: "/w"}}, &snap)
	out := buf.String()
	for _, want := range []string{"PID:            42", "GOGC          100", "MemLimit      1.00 GB", "Seats (1):", "50/200k (25%)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("snapshot lacks %q:\n%s", want, out)
		}
	}
	snap.Mem.GC.GOGC = -1
	snap.Mem.GC.GCOff = true
	buf.Reset()
	printSnapshotLine(&buf, &snap)
	if !strings.Contains(buf.String(), "gogc off") {
		t.Fatalf("gc off not shown: %s", buf.String())
	}
}

// TestObserveCommandsHitTheLiveServer: the CLI reads what a real server
// serves - end to end through the mux, token included.
func TestObserveCommandsHitTheLiveServer(t *testing.T) {
	addr, token := startObserveTestServer(t)
	in := &instance{PortFile: runfile.PortFile{Addr: addr, Token: token, PID: os.Getpid(), Workspace: "/w"}}
	var snap observe.Snapshot
	if err := in.observeJSON("/api/observe/snapshot?goroutines=1", &snap); err != nil {
		t.Fatal(err)
	}
	if snap.PID != os.Getpid() || snap.Goroutine == nil || len(snap.Seats) != 1 {
		t.Fatalf("snapshot via CLI client: %+v", snap)
	}
	var mem observe.Mem
	if err := in.observeJSON("/api/observe/mem?top=2", &mem); err != nil || mem.HeapSites == nil {
		t.Fatalf("mem via CLI client: %v %+v", err, mem.HeapSites == nil)
	}
	var ml struct {
		Previous      int64 `json:"previous"`
		MemLimitBytes int64 `json:"memLimitBytes"`
	}
	if err := in.observePostJSON(fmt.Sprintf("/api/observe/memlimit?bytes=%d", 2<<30), &ml); err != nil || ml.MemLimitBytes != 2<<30 {
		t.Fatalf("memlimit via CLI client: %v %+v", err, ml)
	}
	var gc struct {
		Before struct{ HeapAlloc uint64 } `json:"before"`
		After  struct{ HeapAlloc uint64 } `json:"after"`
	}
	if err := in.observePostJSON("/api/observe/gc", &gc); err != nil {
		t.Fatalf("gc via CLI client: %v", err)
	}
	// The stream yields one snapshot per tick until stopped.
	events, stop, err := in.stream(streamOpts{interval: 250 * time.Millisecond, metrics: true})
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	deadline := time.After(5 * time.Second)
	for seen < 2 {
		select {
		case ev := <-events:
			if ev.err != nil {
				t.Fatalf("stream event: %v", ev.err)
			}
			var buf bytes.Buffer
			printSnapshotLine(&buf, &ev.snap)
			if !strings.Contains(buf.String(), "heap ") {
				t.Fatalf("tick line: %s", buf.String())
			}
			seen++
		case <-deadline:
			t.Fatalf("only %d ticks in 5s", seen)
		}
	}
	stop()
	if _, _, err := in.stream(streamOpts{interval: 10 * time.Millisecond}); err == nil {
		t.Fatalf("tiny interval accepted")
	}
	// The lightest reading: no metrics series, still the heap and GC.
	var light observe.Snapshot
	if err := in.observeJSON("/api/observe/snapshot?goroutines=0&metrics=0", &light); err != nil || light.Mem.Metrics != nil || light.Mem.MemStats.Sys == 0 || light.Goroutine != nil {
		t.Fatalf("light snapshot: %v metrics=%v sys=%d", err, light.Mem.Metrics != nil, light.Mem.MemStats.Sys)
	}
	var full observe.Snapshot
	if err := in.observeJSON("/api/observe/snapshot?goroutines=0", &full); err != nil || len(full.Mem.Metrics) == 0 {
		t.Fatalf("default snapshot lost the metrics series: %v %d", err, len(full.Mem.Metrics))
	}
}
