package agent

import (
	"strings"
	"testing"
)

const issue1171Src = `package sample

type S struct{}

func (s *S) Reg(f func() error) error { return f() }

// var declaration form
var f1171 = func(a, b, c, d, e, g int) {}

// call-argument form
func Reg1171(s *S) {
	s.Reg(func() error { return nil })
	_ = s
}

func Args1171(s *S) {
	s.Reg(func() error { return nil })
}

// go statement form
func Go1171() {
	go func(a, b, c, d, e, g int) {}()
}

// defer statement form
func Defer1171() {
	defer func(a, b, c, d, e, g int) {}()
}

// := assignment form must still be detected (pre-existing coverage)
func Assign1171() {
	h := func(a, b, c, d, e, g int) {}
	_ = h
}
`

func TestIssue1171_FuncLiteralFormsDetected(t *testing.T) {
	insts := findExcessiveParams(issue1171Src, false)
	var forms []string
	for _, inst := range insts {
		forms = append(forms, strings.Join(inst.params, ","))
	}
	want := 4
	if len(insts) != want {
		t.Fatalf("got %d instances, want %d:\n%s", len(insts), want, strings.Join(forms, "\n"))
	}
	for _, inst := range insts {
		if inst.funcName != "<anonymous>" || inst.count != 6 {
			t.Fatalf("unexpected instance: %+v", inst)
		}
	}
}
