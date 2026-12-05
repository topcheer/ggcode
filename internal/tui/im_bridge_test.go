package tui

import (
	"context"
	"sync"

	"github.com/topcheer/ggcode/internal/im"
)

type tuiTestSink struct {
	name   string
	mu     sync.Mutex
	events []im.OutboundEvent
}

func (s *tuiTestSink) Name() string { return s.name }

func (s *tuiTestSink) Send(_ context.Context, _ im.ChannelBinding, event im.OutboundEvent) error {
	s.mu.Lock()
	s.events = append(s.events, event)
	s.mu.Unlock()
	return nil
}

func (s *tuiTestSink) Events() []im.OutboundEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]im.OutboundEvent(nil), s.events...)
}
