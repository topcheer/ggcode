package agent

import (
	"regexp"
	"sync"
)

var compileMissingFileRe = regexp.MustCompile(`open \S+\.go: no such file or directory`)

type ErrorClassifier struct {
	mu sync.Mutex

	fired map[string]bool
}

type ErrorCategory struct {
	Name     string
	Guidance string
}

func NewErrorClassifier() *ErrorClassifier {
	return &ErrorClassifier{
		fired: make(map[string]bool),
	}
}

func (ec *ErrorClassifier) reset() {
	ec.mu.Lock()
	defer ec.mu.Unlock()
	ec.fired = make(map[string]bool)
}

func (ec *ErrorClassifier) firedCategories() []string {
	ec.mu.Lock()
	defer ec.mu.Unlock()
	out := make([]string, 0, len(ec.fired))
	for name := range ec.fired {
		out = append(out, name)
	}
	return out
}
