//go:build leakprobe

// malloc-attr attributes native (malloc-zone) growth to a call path: it runs
// each candidate N times and prints the malloc nodes/bytes each call leaves
// behind (#6162's probe generalised from ScreenCaptureKit grabs to every
// path a long-running TUI exercises). Native memory never shows in a Go heap
// profile, so a path whose number here is positive and large is a leak.
//
//	CGO_ENABLED=1 go build -tags goolm,leakprobe -o /tmp/malloc-attr ./scripts/dev/malloc-attr/
//	/tmp/malloc-attr 200            # iterations per path
package main

/*
#cgo CFLAGS: -x objective-c
#include <malloc/malloc.h>
#include <stddef.h>
#include <ApplicationServices/ApplicationServices.h>
static size_t probe_malloc_nodes(void) {
	malloc_statistics_t s;
	malloc_zone_statistics(NULL, &s);
	return (size_t)s.blocks_in_use;
}
static size_t probe_malloc_bytes(void) {
	malloc_statistics_t s;
	malloc_zone_statistics(NULL, &s);
	return (size_t)s.size_in_use;
}
// The two permission checks behind mac.Permissions(), each bare and inside a
// pool, so a per-call native leftover can be attributed to one of them.
static int probe_preflight(void) { return CGPreflightScreenCaptureAccess(); }
static int probe_preflight_pooled(void) {
	@autoreleasepool { return CGPreflightScreenCaptureAccess(); }
}
static int probe_ax_trusted(void) { return AXIsProcessTrusted(); }
static int probe_ax_trusted_pooled(void) {
	@autoreleasepool { return AXIsProcessTrusted(); }
}
*/
import "C"

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"syscall"
	"time"

	"github.com/topcheer/ggcode/internal/screen/mac"
)

func measure(name string, warm, n int, fn func(i int) error) {
	for i := 0; i < warm; i++ {
		_ = fn(i)
	}
	runtime.GC()
	n0, b0 := C.probe_malloc_nodes(), C.probe_malloc_bytes()
	var firstErr error
	for i := 0; i < n; i++ {
		if err := fn(i); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	runtime.GC()
	n1, b1 := C.probe_malloc_nodes(), C.probe_malloc_bytes()
	dn, db := int64(n1)-int64(n0), int64(b1)-int64(b0)
	note := ""
	if firstErr != nil {
		note = "  err: " + firstErr.Error()
	}
	fmt.Printf("%-34s nodes/call %8.1f  bytes/call %9.1f  (total %d nodes, %d bytes)%s\n",
		name, float64(dn)/float64(n), float64(db)/float64(n), dn, db, note)
}

// Defaults for the per-path budgets (iterations per path, grab edge, stream
// rate and window); the positional argument overrides iterations.
const (
	defaultIterations = 200
	grabMaxEdge       = 1024
	streamFPS         = 4
	streamWindow      = 30 * time.Second
	finderQuery       = "Finder"
)

func main() {
	n := defaultIterations
	if len(os.Args) > 1 {
		fmt.Sscanf(os.Args[1], "%d", &n)
	}
	if len(os.Args) > 2 && (os.Args[2] == "stream" || os.Args[2] == "grab" || os.Args[2] == "linger") && !mac.CapturePathSafe() {
		// Every SCK path below refuses with ErrCapturePathUnsafe; say how to
		// force the native path for a probe run before the numbers mislead.
		fmt.Println("note: in-process ScreenCaptureKit is off for this executable's location (mac.CapturePathSafe); build the probe onto the boot disk or run with GGCODE_SCREEN_SCK=1")
	}
	if len(os.Args) > 2 && os.Args[2] == "stream" { // the ring's SCStream: native nodes left per DELIVERED frame
		d, err := mac.MainDisplay()
		if err != nil {
			fmt.Println("main display:", err)
			os.Exit(2)
		}
		g := &mac.StreamGrabber{HideCursor: true, FPS: streamFPS}
		defer g.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = g.Grab(ctx, d, grabMaxEdge) // start the stream and let it warm up
		cancel()
		time.Sleep(3 * time.Second)
		frames := 0
		measure("SCStream (4 fps, per Grab)", 0, int(streamWindow/time.Second)*streamFPS, func(int) error {
			ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
			defer cancel()
			_, err := g.Grab(ctx, d, grabMaxEdge)
			if err == nil {
				frames++
			}
			return nil
		})
		fmt.Printf("frames delivered: %d\n", frames)
		return
	}
	if len(os.Args) > 2 && os.Args[2] == "runtime" { // runtime-level paths a long-running seat exercises
		measure("runtime.GC + FreeOSMemory", 2, n/4, func(int) error { runtime.GC(); debug.FreeOSMemory(); return nil })
		measure("pprof heap WriteTo", 2, n/10, func(int) error {
			var buf bytes.Buffer
			return pprof.Lookup("heap").WriteTo(&buf, 1)
		})
		measure("pprof goroutine WriteTo", 2, n/10, func(int) error {
			var buf bytes.Buffer
			return pprof.Lookup("goroutine").WriteTo(&buf, 1)
		})
		measure("exec sh -c (Setpgid, Cancel, output)", 2, n, func(i int) error {
			ctx, cancel := context.WithCancel(context.Background())
			c := exec.CommandContext(ctx, "/bin/sh", "-c", "seq 1 2000")
			c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			out, err := c.Output()
			cancel()
			_ = out
			return err
		})
		measure("exec killed mid-run", 2, n/4, func(int) error {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			c := exec.CommandContext(ctx, "/bin/sh", "-c", "sleep 5")
			c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			return c.Run()
		})
		measure("signal.Notify/Ignite", 2, n/10, func(int) error {
			ch := make(chan os.Signal, 1)
			signal.Notify(ch, syscall.SIGWINCH)
			signal.Stop(ch)
			return nil
		})
		measure("net.Interfaces + Addrs", 2, n/2, func(int) error {
			ifs, err := net.Interfaces()
			if err != nil {
				return err
			}
			for i := range ifs {
				_, _ = ifs[i].Addrs()
			}
			return nil
		})
		measure("UDP multicast listen+write", 2, n/2, func(int) error {
			conn, err := net.ListenMulticastUDP("udp4", nil, &net.UDPAddr{IP: net.ParseIP("239.255.77.77"), Port: 50101})
			if err != nil {
				return err
			}
			_, _ = conn.WriteTo([]byte("hi"), &net.UDPAddr{IP: net.ParseIP("239.255.77.77"), Port: 50101})
			return conn.Close()
		})
		measure("cgo call on a new OS thread", 2, n/2, func(int) error {
			done := make(chan struct{})
			go func() {
				runtime.LockOSThread()
				C.probe_ax_trusted()
				close(done)
			}()
			<-done
			return nil
		})
		measure("time.Sleep 1ms", 2, n, func(int) error { time.Sleep(time.Millisecond); return nil })
		return
	}
	if len(os.Args) > 2 && os.Args[2] == "churn" { // one stream per cycle: start, one frame, stop (what a ring re-acquire costs)
		d, err := mac.MainDisplay()
		if err != nil {
			fmt.Println("main display:", err)
			os.Exit(2)
		}
		measure("SCStream start+1 frame+stop", 1, 15, func(int) error {
			g := &mac.StreamGrabber{HideCursor: true, FPS: streamFPS}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, err := g.Grab(ctx, d, grabMaxEdge)
			cancel()
			g.Close()
			return err
		})
		measure("SCStream start (varying edge)+stop", 1, 15, func(i int) error {
			g := &mac.StreamGrabber{HideCursor: true, FPS: streamFPS}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, err := g.Grab(ctx, d, grabMaxEdge+i)
			cancel()
			g.Close()
			return err
		})
		fmt.Printf("streams still running: %d\n", mac.StreamsRunning())
		return
	}
	fmt.Printf("pid %d, %d iterations per path\n", os.Getpid(), n)
	if len(os.Args) > 2 && os.Args[2] == "grab" { // grab-only: residual nodes AND bytes per grab over a long run
		measure("screen grab (SCK)", 2, n, func(int) error {
			g := &mac.Grabber{}
			d, err := mac.MainDisplay()
			if err != nil {
				return err
			}
			_, err = g.Grab(context.Background(), d, 1024)
			return err
		})
		return
	}
	if len(os.Args) > 2 && os.Args[2] == "linger" { // one SCK grab, then idle: native nodes/s left behind by background machinery (the replayd reconnect loop)
		g := &mac.Grabber{}
		d, err := mac.MainDisplay()
		if err != nil {
			fmt.Println("main display:", err)
			os.Exit(2)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, gerr := g.Grab(ctx, d, 1024)
		cancel()
		fmt.Printf("pid %d, grab err: %v; watching %d s\n", os.Getpid(), gerr, n)
		start := time.Now()
		n0 := int64(C.probe_malloc_nodes())
		for i := 0; i < n; i += 5 {
			time.Sleep(5 * time.Second)
			cur := int64(C.probe_malloc_nodes())
			fmt.Printf("%4ds nodes=%d  (%+.0f/s since start)\n", int(time.Since(start).Seconds()), cur, float64(cur-n0)/time.Since(start).Seconds())
		}
		return
	}

	measure("exec /usr/bin/true", 3, n, func(int) error { return exec.Command("/usr/bin/true").Run() })
	measure("exec sh -c true", 3, n, func(int) error { return exec.Command("/bin/sh", "-c", "true").Run() })
	measure("exec true + Stdout pipe", 3, n, func(int) error {
		var out bytes.Buffer
		c := exec.Command("/bin/sh", "-c", "echo hi")
		c.Stdout = &out
		return c.Run()
	})
	measure("exec with explicit Env", 3, n, func(int) error {
		c := exec.Command("/usr/bin/true")
		c.Env = os.Environ()
		return c.Run()
	})
	measure("exec LookPath only", 3, n, func(int) error { _, err := exec.LookPath("git"); return err })
	measure("pbcopy + pbpaste", 2, 20, func(int) error {
		c := exec.Command("pbcopy")
		c.Stdin = bytes.NewBufferString("x")
		if err := c.Run(); err != nil {
			return err
		}
		return exec.Command("pbpaste").Run()
	})
	measure("os.Hostname", 3, n, func(int) error { _, err := os.Hostname(); return err })
	measure("syscall.Sysctl kern.hostname", 3, n, func(int) error { _, err := syscall.Sysctl("kern.hostname"); return err })
	measure("syscall.Sysctl kern.procargs2", 3, n, func(int) error {
		_, err := syscall.Sysctl("kern.procargs2")
		return err
	})
	measure("os.Getwd", 3, n, func(int) error { _, err := os.Getwd(); return err })
	measure("net.LookupHost (apple.com)", 2, 20, func(int) error { _, err := net.LookupHost("www.apple.com"); return err })
	measure("http.Get (apple, keep-alive)", 2, 20, func(int) error {
		resp, err := http.Get("https://www.apple.com/library/test/success.html")
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	})
	measure("http.Get (apple, new client)", 2, 20, func(int) error {
		resp, err := (&http.Client{}).Get("https://www.apple.com/library/test/success.html")
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	})
	measure("time.LoadLocation", 3, n, func(int) error { _, err := time.LoadLocation("Asia/Shanghai"); return err })
	measure("png encode+decode 256x256", 3, n, func(int) error {
		img := image.NewNRGBA(image.Rect(0, 0, 256, 256))
		for i := range img.Pix {
			img.Pix[i] = uint8(i)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return err
		}
		_, err := png.Decode(&buf)
		return err
	})
	_ = color.NRGBA{}
	measure("screen grab (SCK)", 2, 10, func(int) error {
		g := &mac.Grabber{}
		d, err := mac.MainDisplay()
		if err != nil {
			return err
		}
		_, err = g.Grab(context.Background(), d, grabMaxEdge)
		return err
	})
	measure("mac.Permissions", 2, 20, func(int) error { mac.Permissions(); return nil })
	measure("CGPreflightScreenCaptureAccess", 2, n, func(int) error { C.probe_preflight(); return nil })
	measure("  same inside autoreleasepool", 2, n, func(int) error { C.probe_preflight_pooled(); return nil })
	measure("AXIsProcessTrusted", 2, n, func(int) error { C.probe_ax_trusted(); return nil })
	measure("  same inside autoreleasepool", 2, n, func(int) error { C.probe_ax_trusted_pooled(); return nil })
	finder := mac.FindPID(finderQuery)
	fmt.Printf("(%s pid %d)\n", finderQuery, finder)
	measure("AXTreeSnapshot default+Close", 2, n/4, func(int) error {
		snap, err := mac.AXTreeSnapshot(finder, mac.AXOptions{})
		if err != nil {
			return err
		}
		snap.Close()
		return nil
	})
	measure("AXTreeSnapshot deep (no Close)", 2, n/10, func(int) error {
		_, err := mac.AXTreeSnapshot(finder, mac.AXOptions{MaxDepth: 12, MaxNodes: 2000, ChildCap: 200})
		return err
	})
	measure("FindPID "+finderQuery, 2, n, func(int) error { mac.FindPID(finderQuery); return nil })
	measure("Displays + MainDisplay", 2, n, func(int) error {
		_, _ = mac.Displays()
		_, err := mac.MainDisplay()
		return err
	})
	measure("CursorPosition", 2, n, func(int) error {
		_, _, err := mac.CursorPosition()
		return err
	})
}
