package agent

import (
	"time"
)

const (
	hubPackageThreshold = 5

	hubPackageFanInBudget = 200 * time.Millisecond
)

var hubSkipDirs = map[string]bool{
	"node_modules": true, "vendor": true, "dist": true, "build": true,
	"out": true, "target": true, "__pycache__": true, "coverage": true,
	"bin": true, ".git": true, ".vscode": true, ".idea": true,
	"testdata": true, "test_data": true, "mocks": true, "fixtures": true,
}

type hubPackageState struct {
	fanIn       map[string]int
	modulePath  string
	checked     map[string]bool
	initialized bool
}

func newHubPackageState() *hubPackageState {
	return &hubPackageState{
		fanIn:   make(map[string]int),
		checked: make(map[string]bool),
	}
}

func (s *hubPackageState) reset() {
	s.checked = make(map[string]bool)

}
