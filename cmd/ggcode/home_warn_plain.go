package main

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"github.com/topcheer/ggcode/internal/uilang"
)

// confirmHomeDirPlain is the line-oriented form of the HOME-directory warning
// for the plain / dumb-terminal paths (the opentui frontend has its own dialog,
// tui2.ConfirmHomeDir). It prints the catalogued title and message, then asks
// once; EOF counts as "continue" exactly like the removed Bubble Tea prompt did.
func confirmHomeDirPlain(lang uilang.Language) bool {
	return askHomeDirWarning(plainTr(lang, "home.warn.title"), plainTr(lang, "home.warn.message"), plainOnboardStdin, plainOnboardStdout)
}

func askHomeDirWarning(title, message string, in io.Reader, out io.Writer) bool {
	fmt.Fprintln(out, title)
	fmt.Fprintln(out, message)
	fmt.Fprint(out, "Continue in HOME directory? [y/N]: ")
	sc := bufio.NewScanner(in)
	if !sc.Scan() {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(sc.Text())) {
	case "y", "yes":
		return true
	default:
		return false
	}
}
