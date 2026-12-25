//go:build goolm

package a2a

import "strings"

// containsStr is the substring helper the tag-gated test files share: the
// integration (a2e2e_test.go) and integration_local (a2a_test.go's contains)
// builds never compile together, so it lives in a file both see. Without it
// `go vet -tags goolm,integration` fails with "undefined: containsStr".
func containsStr(s, substr string) bool {
	return strings.Contains(s, substr)
}
