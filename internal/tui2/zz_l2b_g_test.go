package tui2

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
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
// full stop) against every 해요체 ending, so "...전환했어요. (일부 ...)" and
// "...전환했어요)" are caught as well: sentence closers are trimmed from the
// end of each segment before the suffix check.
func TestKOCatalogUsesFormalImperative(t *testing.T) {
	for _, offence := range koCatalogHaeYoChe(koUIStrings) {
		t.Error(offence)
	}
}

// koHaeYoChe reports whether a Korean UI string ends any of its sentences in
// a 해요체 ending, and returns that segment with the ending. Sentences split
// on ". ! ?". The closers trimmed from a segment's end are the half-width and
// full-width brackets and quotes and the CJK brackets: "...전환했어요)" and
// "...해제했어요）" are offences too (L2b F1 NB5: the cutset lacked the
// full-width ）］｝, so a value ending in a full-width paren evaded the pin).
// The endings are the plain 어요 / 아요 / 여요 / 해요 and the generic -(으)세요,
// which covers 하세요 / 보세요 / 주세요 / 가세요 / 오세요 / 이세요 and any stem the
// old enumerated list did not name ("누르세요"); the 합니다체 forms end in
// 십시오 / 습니다 and never in 세요, so the generic suffix raises no false
// positive.
func koHaeYoChe(v string) (seg, suffix string, found bool) {
	sentenceEnd := func(r rune) bool { return r == '.' || r == '!' || r == '?' }
	const closers = ")]})〕』」》”’\"\\ ）］｝"
	for _, s := range strings.FieldsFunc(v, sentenceEnd) {
		s = strings.TrimRight(strings.TrimSpace(s), closers)
		for _, suffix := range []string{"어요", "아요", "여요", "해요", "세요"} {
			if strings.HasSuffix(s, suffix) {
				return s, suffix, true
			}
		}
	}
	return "", "", false
}

// koCatalogHaeYoChe lists the 해요체 endings in a Korean catalog, one line
// per offending value in the pin's wording, sorted so the report is stable.
func koCatalogHaeYoChe(cat map[string]string) []string {
	var offences []string
	for k, v := range cat {
		if seg, suffix, found := koHaeYoChe(v); found {
			offences = append(offences, fmt.Sprintf("ko %q = %q ends a sentence in the 해요체 %q (%q); use the 합니다체 form", k, v, suffix, seg))
		}
	}
	sort.Strings(offences)
	return offences
}

// TestKOCatalogPinClosersAndSeuyoForms pins the pin itself (L2b F1 NB5): the
// full-width closers ）］｝ are trimmed, every -(으)세요 form is an offence
// through the generic 세요 suffix - the ones the old list named and the ones
// it did not - the plain 어요 / 아요 / 여요 / 해요 stay, and the 합니다체 forms
// pass even behind a full-width closer. Each case runs through the catalog
// loop the real pin uses, so a one-entry catalog stands in for a value that
// slips into koUIStrings. Mutations: drop ）］｝ from the cutset -> the three
// full-width cases RED; replace 세요 with the old enumerated list ->
// "누르세요" RED; drop the 세요 check -> "보세요" and "누르세요" RED.
func TestKOCatalogPinClosersAndSeuyoForms(t *testing.T) {
	for _, tc := range []struct {
		name, value, suffix string
		offence             bool
	}{
		{"full-width paren closer", "설정을 해제했어요）", "어요", true},
		{"full-width bracket closer", "설정을 해제했어요］", "어요", true},
		{"full-width brace closer", "설정을 해제했어요｝", "어요", true},
		{"half-width paren closer", "전환했어요)", "어요", true},
		{"parenthetical after the full stop", "전환했어요. (일부 세션은 제외)", "어요", true},
		{"아요", "취소됐아요", "아요", true},
		{"여요", "그렇게 하여요", "여요", true},
		{"해요", "완료해요", "해요", true},
		{"하세요", "먼저 로그인하세요", "세요", true},
		{"보세요", "도움말을 보세요", "세요", true},
		{"-(으)세요 the old list did not name", "Enter를 누르세요", "세요", true},
		{"-(으)세요 behind a full-width paren", "저장하세요）", "세요", true},
		{"합니다체 imperative", "먼저 세션을 여십시오", "", false},
		{"합니다체 declarative", "전환했습니다", "", false},
		{"합니다체 behind a full-width paren", "해제했습니다）", "", false},
		{"합니다체 with a parenthetical", "전환했습니다. (일부 세션은 제외)", "", false},
		{"noun phrase", "API 키", "", false},
		{"합니다체 in a longer sentence", "변경 사항을 기록합니다", "", false},
	} {
		got := koCatalogHaeYoChe(map[string]string{"k": tc.value})
		switch {
		case tc.offence && len(got) != 1:
			t.Errorf("%s: %q reported %d offences, want one:\n%s", tc.name, tc.value, len(got), strings.Join(got, "\n"))
		case tc.offence && !strings.Contains(got[0], "해요체 "+strconv.Quote(tc.suffix)):
			t.Errorf("%s: %q reported %q, want the ending %q", tc.name, tc.value, got[0], tc.suffix)
		case !tc.offence && len(got) != 0:
			t.Errorf("%s: %q is 합니다체 but reported:\n%s", tc.name, tc.value, strings.Join(got, "\n"))
		}
	}
}
