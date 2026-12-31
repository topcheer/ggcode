package tui2

import (
	"reflect"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

// TestUsageProbeFollowsTheWiredSource: UsageProbe is nil for a shell whose
// host wired no usage source (a seat before its wiring showed no vendor usage
// row and refused /usage), answers with the resolver when the host wired one
// - re-resolved on every call, so the probe follows the active session's
// selection - and with the plain provider otherwise.
func TestUsageProbeFollowsTheWiredSource(t *testing.T) {
	viaResolver := []UsageInfo{{Vendor: "zhipu", Balance: "1.00"}}
	viaProvider := []UsageInfo{{Vendor: "volcengine", Balance: "2.00"}}
	tests := []struct {
		name    string
		opts    Options
		wantNil bool
		want    []UsageInfo
	}{
		{name: "no source", opts: Options{}, wantNil: true},
		{name: "resolver wins over provider", opts: Options{
			UsageProvider: func() []UsageInfo { return viaProvider },
			UsageResolver: func() func() []UsageInfo {
				return func() []UsageInfo { return viaResolver }
			},
		}, want: viaResolver},
		{name: "provider alone", opts: Options{
			UsageProvider: func() []UsageInfo { return viaProvider },
		}, want: viaProvider},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sim := newSim(t, 80, 24)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			sh := New(Options{
				App:           app,
				SessionName:   "usage-probe",
				Backend:       &fakeBackend{},
				UsageProvider: tc.opts.UsageProvider,
				UsageResolver: tc.opts.UsageResolver,
			})
			probe := sh.UsageProbe()
			if tc.wantNil {
				if probe != nil {
					t.Fatalf("UsageProbe() = %+v, want nil without a wired source", probe())
				}
				return
			}
			if probe == nil {
				t.Fatal("UsageProbe is nil with a wired source")
			}
			if got := probe(); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("probe() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestUsageProbeNilShell: the host-side checks may run on a shell that was
// never built; the probe must answer nil instead of panicking.
func TestUsageProbeNilShell(t *testing.T) {
	var sh *Shell
	if probe := sh.UsageProbe(); probe != nil {
		t.Fatalf("UsageProbe on a nil shell = %+v, want nil", probe())
	}
	if _, err := sh.DiagnosticProbe("cost", ""); err == nil {
		t.Fatal("DiagnosticProbe on a nil shell must report it is unavailable")
	}
}

// TestDiagnosticProbeRunsTheHostClosure: DiagnosticProbe is the /cost,
// /evidence ... path - it reports an unwired host and runs the host's
// closure with the kind and argument otherwise.
func TestDiagnosticProbeRunsTheHostClosure(t *testing.T) {
	sim := newSim(t, 80, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "diag-probe", Backend: &fakeBackend{}})
	if _, err := sh.DiagnosticProbe("cost", ""); err == nil {
		t.Fatal("DiagnosticProbe must report a host without OnDiagnostic")
	}
	sh.opts.OnDiagnostic = func(kind, arg string) (string, error) {
		return kind + ":" + arg, nil
	}
	out, err := sh.DiagnosticProbe("cost", "all")
	if err != nil || out != "cost:all" {
		t.Fatalf("DiagnosticProbe = %q, %v; want the closure's answer", out, err)
	}
}
