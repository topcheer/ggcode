package safego

import (
	"errors"
	"testing"
	"time"
)

func TestRunRecoversPanic(t *testing.T) {

	Run("test-panic", func() {
		panic("boom")
	})
}

func TestGoRecoversPanic(t *testing.T) {
	done := make(chan struct{})
	Go("test-go-panic", func() {
		defer close(done)
		panic(errors.New("boom"))
	})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("goroutine did not finish")
	}
}

func TestRecoverDefer(t *testing.T) {
	func() {
		defer Recover("inline")
		panic("inline boom")
	}()
}

func TestRunNoPanic(t *testing.T) {
	called := false
	Run("ok", func() { called = true })
	if !called {
		t.Fatal("fn not called")
	}
}
