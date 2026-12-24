package tui2

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

// L2b g (#6252): "Switched to <name>" and "Switch failed: <err>" are single
// catalog sentences with a placeholder, so a zh shell reads "已切换到 alpha"
// / "切换失败：boom" - the toast, and the mobile projection line that mirrors
// the toast - in the translator's word order instead of an English label with
// a value glued on.
func TestSwitchedToToastLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	fail := false
	var projected []string
	sh := New(Options{
		App: app, SessionName: "switched-zh", Backend: &fakeBackend{}, Language: "zh",
		OnWorkspaceSelect: func(string) error {
			mu.Lock()
			defer mu.Unlock()
			if fail {
				return errors.New("boom")
			}
			return nil
		},
	})
	sh.SetSystemRowSink(func(text string) {
		mu.Lock()
		defer mu.Unlock()
		projected = append(projected, text)
	})
	startRun(t, app)
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])

	uiEval(t, app, func() bool { sh.switchWorkspace("/ws/alpha"); return true })
	want := fmt.Sprintf(zhUIStrings["Switched to %s"], "alpha")
	if want != "已切换到 alpha" {
		t.Fatalf("zh Switched to %%s drifted from the pinned sentence: %q", want)
	}
	if got := lastToastText(sh); got != want {
		t.Errorf("toast after the switch = %q, want %q", got, want)
	}
	mu.Lock()
	got := append([]string(nil), projected...)
	mu.Unlock()
	if len(got) != 1 || got[0] != want {
		t.Errorf("projected system lines = %q, want [%q]", got, want)
	}

	mu.Lock()
	fail = true
	mu.Unlock()
	uiEval(t, app, func() bool { sh.switchWorkspace("/ws/beta"); return true })
	wantFail := fmt.Sprintf(zhUIStrings["Switch failed: %s"], "boom")
	if wantFail == "Switch failed: boom" {
		t.Fatalf("zh Switch failed: %%s is untranslated: %q", wantFail)
	}
	if got := lastToastText(sh); got != wantFail {
		t.Errorf("toast after the failure = %q, want %q", got, wantFail)
	}
}

// L2b f6: the ko catalog speaks 합니다체 / 하십시오 throughout ("다시
// 시도하십시오", "먼저 세션을 여십시오"); a value ending in a 해요체 ending
// mixes registers on one screen (the login-timeout line and the four "switch
// with /model first" refusals used to end in "하세요"). Every sentence of a
// value is checked (the /lang confirmation carries a parenthetical after its
// full stop) against every 해요체 ending - 어요 / 아요 / 여요 / 해요 / 하세요
// / 보세요 / 주세요 / 가세요 / 오세요 / 이세요 - so "...전환했어요. (일부 ...)"
// and "...전환했어요)" are caught as well: sentence closers (brackets,
// quotes) are trimmed from the end of each segment before the suffix check.
func TestKOCatalogUsesFormalImperative(t *testing.T) {
	sentenceEnd := func(r rune) bool { return r == '.' || r == '!' || r == '?' }
	closers := ")]})〕』」》”’\"\\ "
	for k, v := range koUIStrings {
		for _, seg := range strings.FieldsFunc(v, sentenceEnd) {
			seg = strings.TrimRight(strings.TrimSpace(seg), closers)
			for _, suffix := range []string{"어요", "아요", "여요", "해요", "하세요", "보세요", "주세요", "가세요", "오세요", "이세요"} {
				if strings.HasSuffix(seg, suffix) {
					t.Errorf("ko %q = %q ends a sentence in the 해요체 %q; use the 합니다체 form", k, v, suffix)
					break
				}
			}
		}
	}
}
