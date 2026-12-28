package ai

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	aipb "buf.build/gen/go/webitel/ai/protocolbuffers/go/v1"
)

// Timer is what to do when the person is silent for some time. Make it with NewTimer.
type Timer struct {
	definition *aipb.TimeoutEvent
	after      time.Duration
	call       func(ctx context.Context, fired FiredTimer) (TimerReply, error)
}

// FiredTimer is a timer that has fired.
type FiredTimer struct {
	Name string
	// Count is how many times in a row the timer has fired, from 1. It starts anew
	// when the person speaks.
	Count int

	id      string
	silence int
}

// TimerReply is what to do about the silence. The empty one means nothing.
type TimerReply struct {
	// Say is an instruction for the model, for example "Ask whether the customer is
	// still there." The person does not hear it as it is.
	Say string
	// Finish ends the conversation, after the model has done what Say asks.
	Finish bool
}

// NewTimer calls fn when the person is silent for the given time after the model has
// finished its turn. The time is in whole seconds.
//
// If the model says something about the silence, the timer starts again after it, so
// fn is called again and sees a greater Count. A reply that comes after the person has
// spoken is dropped. An error of fn goes to the log, and the conversation goes on.
func NewTimer(
	name string, after time.Duration, fn func(ctx context.Context, fired FiredTimer) (TimerReply, error),
) Timer {
	return Timer{
		definition: &aipb.TimeoutEvent{
			Name: name, Trigger: aipb.TimeoutEvent_TRIGGER_TURN_COMPLETE, TimeoutSec: int32(after / time.Second),
		},
		after: after, call: fn,
	}
}

// Timers is a set of timers for a conversation.
type Timers struct {
	definitions []*aipb.TimeoutEvent
	byName      map[string]Timer
}

// NewTimers checks and collects the timers.
func NewTimers(timers ...Timer) (*Timers, error) {
	s := &Timers{byName: make(map[string]Timer, len(timers))}

	for _, t := range timers {
		name := t.definition.GetName()

		if t.call == nil {
			return nil, fmt.Errorf("ai: timer %q has no function", name)
		}

		if seconds := time.Duration(t.definition.GetTimeoutSec()) * time.Second; seconds != t.after || seconds <= 0 {
			return nil, fmt.Errorf("ai: timer %q: %s is not a number of seconds", name, t.after)
		}

		if _, ok := s.byName[name]; ok {
			return nil, fmt.Errorf("ai: timer %q is given twice", name)
		}

		s.byName[name] = t
		s.definitions = append(s.definitions, t.definition)
	}

	return s, nil
}

func (s *Timers) call(ctx context.Context, fired FiredTimer) (TimerReply, error) {
	t, ok := s.byName[fired.Name]
	if !ok {
		return TimerReply{}, errors.New("there is no such timer")
	}

	return t.call(ctx, fired)
}

// silence counts the timers that have fired since the person spoke.
type silence struct {
	mu     sync.Mutex
	number int // of the silence, to tell it from the next one
	counts map[string]int
}

func (s *silence) fired(name string) (count, number int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.counts == nil {
		s.counts = make(map[string]int)
	}

	s.counts[name]++

	return s.counts[name], s.number
}

func (s *silence) end() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.number++
	s.counts = nil
}

func (s *silence) lasts(number int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.number == number
}
