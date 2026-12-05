package agent

import (
	"regexp"
)

var expectLineRe = regexp.MustCompile(`(?im)^EXPECT:\s*([a-z_0-9]+)?\s*(exit=0|exit!=0|tests_pass|>=1_match|applied>=1|success|fail)\s*$`)

var expectSideEffectTools = map[string]bool{
	"run_command":     true,
	"start_command":   true,
	"edit_file":       true,
	"multi_edit_file": true,
	"multi_file_edit": true,
	"write_file":      true,
	"batch_replace":   true,
	"grep":            true,
	"search_files":    true,
	"code_search":     true,
}

type expectDecl struct {
	toolName string
	check    string
}

// #5765: batch_replace expresses failure via IsError=FilesError>0, so an
// all-skipped run (zero matches in every target file) returns success
// with files_changed:0. "Applied at least one" must be checked against
// the structured counters, not just the error bit.
