package im

import (
	"sync"
)

type okBridge967 struct{}

type countingSink967 struct {
	mu     sync.Mutex
	closed int
}
