package tui2

import "strings"

// runDiagnostic executes a read-only/report diagnostic command through the
// root-provided handler and appends its output to the transcript.
func (s *Shell) runDiagnostic(kind, arg string) {
	if s.opts.OnDiagnostic == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Diagnostics are unavailable in this session."}, true)
		s.SetStatus("Diagnostics unavailable")
		return
	}
	out, err := s.opts.OnDiagnostic(kind, strings.TrimSpace(arg))
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: strings.TrimPrefix(kind, "/") + ": " + err.Error()}, true)
		s.SetStatus("Diagnostic failed")
		return
	}
	out = strings.TrimSpace(out)
	if out == "" {
		out = "No output for /" + kind + "."
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: out}, true)
	s.SetStatus("Ran /" + kind)
}
