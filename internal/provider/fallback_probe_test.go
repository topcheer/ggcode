package provider

import (
	"sync/atomic"
)

type failingNProvider struct {
	name  string
	err   error
	failN atomic.Int32
	calls atomic.Int32
}
