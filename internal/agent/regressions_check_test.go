// check regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"go/parser"
	"go/token"
	"strings"
	"sync"
	"testing"
)

// ---- from zz_issue2881_test.go ----

func TestIssue2881LocalVarNamedCheckNotAssertion(t *testing.T) {

	src := `package foo

import "testing"

func newTestChecker() *testChecker { return nil }
type testChecker struct{}
func (c *testChecker) record(v any) {}

func TestLocalCheck(t *testing.T) {
	check := newTestChecker()
	result := 1 + 1
	check.record(result)
}
`
	got := checkAssertionPresence("foo_test.go", "", src)
	if got == "" {
		t.Fatal("#2881: hollow test using a local variable named `check` escaped detection - check.record was misread as an assertion call")
	}
	if !strings.Contains(got, "TestLocalCheck") {
		t.Fatalf("expected TestLocalCheck to be flagged, got: %q", got)
	}
}

func TestIssue2881ImportedRequireStillCounts(t *testing.T) {

	src := `package foo

import (
	"testing"
	"github.com/stretchr/testify/require"
)

func TestRealRequire(t *testing.T) {
	require.Equal(t, 2, 1+1)
}
`
	if got := checkAssertionPresence("foo_test.go", "", src); got != "" {
		t.Fatalf("test with imported require.Equal must not be flagged hollow, got: %q", got)
	}
}

func TestIssue2881AliasedImportCounts(t *testing.T) {

	src := `package foo

import (
	"testing"
	check "gopkg.in/check.v1"
)

func TestAliasedCheck(t *testing.T) {
	_ = check
	_ = testing.Verbose
}
`

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "foo_test.go", src, 0)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	q := assertionPkgQualifiers(file)
	if !q["check"] {
		t.Fatal("#2881: explicit alias `check` for gopkg.in/check.v1 must be recognized as an assertion-package qualifier")
	}
}

// ---- from zz_issue632_test.go ----

func TestIssue632_ParallelCheckRetryQualityNoRace(t *testing.T) {
	timerHeavy := `package x
import "time"
func f() error {
	for {
		err := do()
		if err != nil {
			t := time.NewTimer(time.Second)
			<-t.C
			continue
		}
		return nil
	}
}
`
	oldTimerHeavy := strings.Replace(timerHeavy, "time.Second", "2*time.Second", 1)

	const n = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	errCh := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			checkRetryQuality("f.go", oldTimerHeavy, timerHeavy)
			checkRetryQuality("g.go", "", timerHeavy)
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Error(e)
	}
}

func TestIssue632_TimerIdentSemanticsPreserved(t *testing.T) {

	good := `package x
import "time"
func f() error {
	for attempt := 0; attempt < 3; attempt++ {
		err := do()
		if err != nil {
			t := time.NewTimer(time.Second)
			<-t.C
			continue
		}
		return nil
	}
	return nil
}
`
	if w := checkRetryQuality("f.go", "", good); len(w) != 0 {
		t.Fatalf("timer receive must count as backoff (#618), got warnings: %v", w)
	}

	bad := `package x
type sub struct{ C chan int }
func f(s *sub) error {
	for attempt := 0; attempt < 3; attempt++ {
		err := do()
		if err != nil {
			<-s.C
			continue
		}
		return nil
	}
	return nil
}
`
	if w := checkRetryQuality("f.go", "", bad); len(w) == 0 {
		t.Fatal("non-timer .C receive must still be flagged as missing backoff (#618)")
	}
}
