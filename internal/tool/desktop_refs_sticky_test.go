package tool

import (
	"strings"
	"testing"
)

// A planner batch re-observes between its lines (click @d26 / type X /
// click @d27). The second ref must still name the element the planner saw -
// not a different element that took over the number, and not "unknown".
func TestStoreDesktopRefsKeepsNumbersAcrossObservations(t *testing.T) {
	resetDesktopRefs()
	defer resetDesktopRefs()

	first := storeDesktopRefs([]desktopElement{
		{Role: "edit", Label: "Name", X: 100, Y: 300, W: 338, H: 47},
		{Role: "edit", Label: "Quantity", X: 100, Y: 390, W: 138, H: 47},
		{Role: "button", Label: "+", X: 101, Y: 741, W: 52, H: 51},
	})
	if first[0].Ref != "@d1" || first[1].Ref != "@d2" || first[2].Ref != "@d3" {
		t.Fatalf("first observation refs: %q %q %q", first[0].Ref, first[1].Ref, first[2].Ref)
	}

	// The browser chrome shifted the list: the same three elements are now the
	// 5th, 6th and 7th entries, and a new element appeared at the top.
	second := storeDesktopRefs([]desktopElement{
		{Role: "button", Label: "Close", X: 1100, Y: 40, W: 46, H: 31},
		{Role: "edit", Label: "Name", X: 100, Y: 300, W: 338, H: 47},
		{Role: "edit", Label: "Quantity", X: 100, Y: 390, W: 138, H: 47},
		{Role: "button", Label: "+", X: 101, Y: 741, W: 52, H: 51},
	})
	if second[1].Ref != "@d1" || second[2].Ref != "@d2" || second[3].Ref != "@d3" {
		t.Fatalf("carried refs: %q %q %q", second[1].Ref, second[2].Ref, second[3].Ref)
	}
	if second[0].Ref != "@d4" {
		t.Fatalf("new element ref = %q, want a fresh @d4 (never a recycled number)", second[0].Ref)
	}
	if e, ok := desktopRefElement("@d2"); !ok || e.Label != "Quantity" {
		t.Fatalf("@d2 after re-observation = %+v ok=%v, want Quantity", e, ok)
	}
}

// A changed element (a counter going 3 -> 4, a button becoming "Submitted") is
// a new identity: it gets a fresh ref and the stale one fails safe.
func TestStoreDesktopRefsChangedElementGetsFreshRef(t *testing.T) {
	resetDesktopRefs()
	defer resetDesktopRefs()

	storeDesktopRefs([]desktopElement{
		{Role: "text", Label: "0", X: 100, Y: 690, W: 28, H: 65},
	})
	next := storeDesktopRefs([]desktopElement{
		{Role: "text", Label: "1", X: 100, Y: 690, W: 28, H: 65},
	})
	if next[0].Ref == "@d1" {
		t.Fatalf("changed element reused @d1: %q", next[0].Ref)
	}
	if _, ok := desktopRefElement("@d1"); ok {
		t.Fatalf("stale @d1 still resolves after the element changed")
	}
}

// Elements whose centre is outside the walked window are scrolled out of view:
// clicking them lands on the desktop, so they must not get a ref.
func TestSplitDesktopOffscreen(t *testing.T) {
	win := desktopWindow{X: 48, Y: 30, W: 1184, H: 861, Valid: true}
	visible, offscreen := splitDesktopOffscreen([]desktopElement{
		{Role: "button", Label: "+", X: 101, Y: 741, W: 52, H: 51},
		{Role: "button", Label: "Beta", X: 207, Y: 957, W: 78, H: 51},
		{Role: "button", Label: "Gamma", X: 297, Y: 957, W: 108, H: 51},
	}, win)
	if len(visible) != 1 || visible[0].Label != "+" {
		t.Fatalf("visible = %+v, want only +", visible)
	}
	if len(offscreen) != 2 || offscreen[0].Label != "Beta" {
		t.Fatalf("offscreen = %+v, want Beta and Gamma", offscreen)
	}
	// An invalid window rect leaves the platform's behaviour untouched.
	if v, o := splitDesktopOffscreen(visible, desktopWindow{}); len(v) != 1 || len(o) != 0 {
		t.Fatalf("invalid window: visible=%d offscreen=%d", len(v), len(o))
	}
	if strings.TrimSpace(desktopLabelQuote("Beta")) != `"Beta"` {
		t.Fatalf("unexpected label quoting: %q", desktopLabelQuote("Beta"))
	}
}
