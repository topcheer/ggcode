package agent

import (
	"regexp"
)

const maxDuplicateWarnings = 3

type dupDecl struct {
	kind  string
	name  string
	count int
}

type goDeclKey struct {
	kind string
	name string
}

var pythonFuncRe = regexp.MustCompile(`(?m)^(\s*)(async\s+)?def\s+(\w+)\s*\(`)

var pythonClassRe = regexp.MustCompile(`(?m)^class\s+(\w+)\s*[\(:]`)

var jsFuncRe = regexp.MustCompile(`(?m)^(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s+(\w+)\s*\((?:[^;{}()]|\([^()]*\))*\)\s*(?::\s*[^;{=]+)?\s*\{`)

var jsClassRe = regexp.MustCompile(`(?m)^(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+(\w+)(?:\s+extends\s+[\w.<>[\]]+)?(?:\s+implements\s+[\w.<>[\],\s]+)?\s*[\{<]`)

var jsConstFuncRe = regexp.MustCompile(`(?m)^(?:export\s+)?const\s+(\w+)\s*=\s*(?:async\s*)?\(?`)

type regexDeclPattern struct {
	re    *regexp.Regexp
	kind  string
	group int
}

type regexDeclKey struct {
	kind string
	name string
}
