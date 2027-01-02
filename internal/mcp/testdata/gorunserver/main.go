// Command gorunserver is the tiny main package the precompiled-go-run tests
// build (gorun_test.go). It prints one line and exits so the test can prove
// the cached binary runs. It lives under testdata so `go build ./...` and
// `go vet ./...` never compile it.
package main

import "fmt"

func main() {
	fmt.Println("gorun-ok")
}
