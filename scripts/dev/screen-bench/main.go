// Command screen-bench measures the screen-control primitives on this Mac and
// asserts the per-step budgets of docs/design/screen-control-go.md (M4 "bench
// report").
//
//	go run ./scripts/dev/screen-bench [-n 10] [-budget=false]
//
// Only harmless primitives run: screen grabs with the cursor hidden, cursor
// reads, event planning, and a mouse-move posted to the cursor's own
// position - nothing is clicked or typed. Without Screen Recording
// permission (or on another OS) it reports that there is nothing to measure.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

type sample struct {
	name   string
	budget time.Duration
	times  []time.Duration
}

func (s *sample) add(d time.Duration) { s.times = append(s.times, d) }

func ptr(m screen.Mapping) *screen.Mapping { return &m }

func (s *sample) stats() (median, max time.Duration) {
	sorted := append([]time.Duration(nil), s.times...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[len(sorted)/2], sorted[len(sorted)-1]
}

func main() {
	n := flag.Int("n", 10, "samples per measurement")
	checkBudget := flag.Bool("budget", true, "exit 1 when a budget is exceeded")
	flag.Parse()
	if *n < 1 {
		*n = 1
	}

	if !mac.CapturePathSafe() {
		fmt.Println("screen-bench: in-process ScreenCaptureKit is off for this executable's location (mac.CapturePathSafe); build onto the boot disk or run with GGCODE_SCREEN_SCK=1 - nothing to measure")
		return
	}
	if !mac.Permissions().ScreenCapture {
		fmt.Println("screen-bench: Screen Recording permission not granted (or unsupported platform) - nothing to measure")
		return
	}
	ctx := context.Background()
	d, err := mac.MainDisplay()
	if err != nil {
		fmt.Fprintf(os.Stderr, "screen-bench: main display: %v\n", err)
		os.Exit(2)
	}
	grab := &mac.Grabber{HideCursor: true}
	input := mac.NewInput()

	grab1280 := &sample{name: "grab 1280px long edge (SCK)", budget: 150 * time.Millisecond}
	thumb := &sample{name: "thumbnail 96x60 of the grab", budget: 5 * time.Millisecond}
	probe := &sample{name: "probe grab 320px (wait_change poll)", budget: 120 * time.Millisecond}
	cursor := &sample{name: "cursor read", budget: 1 * time.Millisecond}
	plan := &sample{name: "plan click (pure Go)", budget: 1 * time.Millisecond}
	post := &sample{name: "mouse move post (to its own position)", budget: 5 * time.Millisecond}

	// Warm up the capture path once (the first SCK grab pays the one-time
	// setup that the tools amortise over a session).
	_, _ = grab.Grab(ctx, d, 1280)

	for i := 0; i < *n; i++ {
		start := time.Now()
		img, err := grab.Grab(ctx, d, 1280)
		grab1280.add(time.Since(start))
		if err != nil {
			fmt.Fprintf(os.Stderr, "screen-bench: grab: %v\n", err)
			os.Exit(2)
		}
		start = time.Now()
		screen.Thumbnail(img)
		thumb.add(time.Since(start))

		start = time.Now()
		_, _ = grab.Grab(ctx, d, 320)
		probe.add(time.Since(start))

		start = time.Now()
		x, y, err := mac.CursorPosition()
		cursor.add(time.Since(start))
		if err != nil {
			fmt.Fprintf(os.Stderr, "screen-bench: cursor: %v\n", err)
			os.Exit(2)
		}

		start = time.Now()
		evs, err := screen.PlanEvents(screen.Command{Verb: "move", X: x, Y: y}, ptr(screen.DirectMapping(d.WidthPt, d.HeightPt)), &screen.HeldState{})
		if err != nil || len(evs) != 1 {
			fmt.Fprintf(os.Stderr, "screen-bench: plan move: err=%v events=%d\n", err, len(evs))
			os.Exit(2)
		}
		plan.add(time.Since(start))
		start = time.Now()
		if err := input.Post(evs[0]); err != nil {
			fmt.Fprintf(os.Stderr, "screen-bench: post: %v\n", err)
			os.Exit(2)
		}
		post.add(time.Since(start))
	}

	fmt.Printf("screen-bench: %s %dx%d pt, %d sample(s) each\n", grab.Name(), int(d.WidthPt), int(d.HeightPt), *n)
	fmt.Println("measurement                              median      max     budget")
	over := false
	for _, s := range []*sample{grab1280, thumb, probe, cursor, plan, post} {
		median, max := s.stats()
		verdict := "ok"
		if median > s.budget {
			verdict = "OVER BUDGET"
			over = true
		}
		fmt.Printf("%-40s %8s %8s %10s  %s\n", s.name, median.Round(time.Microsecond*100), max.Round(time.Microsecond*100), s.budget, verdict)
	}
	if over && *checkBudget {
		os.Exit(1)
	}
}
