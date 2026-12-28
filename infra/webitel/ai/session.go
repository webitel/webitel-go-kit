package ai

import (
	"context"
	stderrors "errors"
	"io"
	"sync"

	aipb "buf.build/gen/go/webitel/ai/protocolbuffers/go/v1"

	"github.com/webitel/webitel-go-kit/pkg/logging"
)

// Handlers is what the caller does for the model during a conversation. Both sets
// may be nil and may serve many conversations at once.
type Handlers struct {
	// Tools are the functions the model may call.
	Tools *Tools
	// Timers say what to do when the person is silent.
	Timers *Timers
}

// Event is something that happened in a conversation. Exactly one field is set.
type Event struct {
	// Transcript is a finished phrase, if the setup asks for transcripts.
	Transcript *aipb.Transcript
	// Timer has fired. The session is already running its function.
	Timer *FiredTimer
	// ToolCall is a function the model called. The session is already running it.
	ToolCall *aipb.ToolCall
	// ToolResult is what the function returned.
	ToolResult *aipb.ToolResult
}

// sessionStream is the stream of one kind of conversation.
type sessionStream interface {
	// recv returns an empty event for a message this version does not know.
	recv() (Event, error)
	replyTool(reply *aipb.ToolReply) error
	replyTimer(reply *aipb.TimeoutReply) error
	CloseSend() error
}

// session runs the handlers of a conversation, whatever kind it is.
type session struct {
	stream   sessionStream
	handlers Handlers
	log      *logging.Logger

	// hideTranscripts is set when only the session itself needs them.
	hideTranscripts bool
	silence         silence

	ctx    context.Context //nolint:containedctx // the life of the session, ended by Close
	cancel context.CancelFunc

	events chan Event
	ended  chan struct{} // closed after the last event
	err    error         // why, set before ended is closed

	sending  sync.Mutex // guards the sending side of stream
	finished bool
}

func newSession(ctx context.Context, handlers Handlers, log *logging.Logger) *session {
	if handlers.Tools == nil {
		handlers.Tools = &Tools{}
	}

	if handlers.Timers == nil {
		handlers.Timers = &Timers{}
	}

	s := &session{handlers: handlers, log: log, events: make(chan Event), ended: make(chan struct{})}
	s.ctx, s.cancel = context.WithCancel(ctx)

	return s
}

// Next waits for the next event. It returns io.EOF when the conversation has ended
// normally, and any other error when it broke.
func (s *session) Next() (Event, error) {
	select {
	case event := <-s.events:
		return event, nil
	case <-s.ended:
		return Event{}, s.err
	}
}

// Finish ends the conversation politely: the person is no longer heard, and the
// model finishes what it is saying. Read Next until io.EOF after it. Results of
// functions that are still running are not sent.
func (s *session) Finish() error {
	s.sending.Lock()
	defer s.sending.Unlock()

	if s.finished {
		return nil
	}

	s.finished = true

	return s.stream.CloseSend()
}

// Close releases the session and may be repeated. Before the end of the
// conversation it breaks it off at once.
func (s *session) Close() error {
	s.cancel()

	return nil
}

// send returns nil when the session is over: Next tells how it ended.
func (s *session) send(message func() error) error {
	s.sending.Lock()
	defer s.sending.Unlock()

	if s.finished {
		return nil
	}

	if err := message(); !stderrors.Is(err, io.EOF) {
		return err
	}

	return nil
}

// receive reads the stream to its end and starts the handlers.
func (s *session) receive() {
	// The handlers are of no use to a conversation that has ended.
	ctx, stop := context.WithCancel(s.ctx)
	defer stop()

	for {
		event, err := s.stream.recv()
		if err != nil {
			s.err = err
			close(s.ended)

			return
		}

		s.handle(ctx, event)
	}
}

func (s *session) handle(ctx context.Context, event Event) {
	switch {
	case event == (Event{}):
		return // of a newer contract
	case event.Transcript != nil:
		if event.Transcript.GetSpeaker() == aipb.Transcript_SPEAKER_PERSON {
			s.silence.end()
		}

		if s.hideTranscripts {
			return
		}
	case event.Timer != nil:
		event.Timer.Count, event.Timer.silence = s.silence.fired(event.Timer.Name)
	}

	s.emit(ctx, event)

	if event.ToolCall != nil {
		go s.runTool(ctx, event.ToolCall)
	}

	if event.Timer != nil {
		go s.runTimer(ctx, *event.Timer)
	}
}

func (s *session) runTool(ctx context.Context, call *aipb.ToolCall) {
	result, err := s.handlers.Tools.Call(ctx, call)
	if ctx.Err() != nil {
		return
	}

	if err != nil {
		s.log.WarnCtx(ctx, "a function called by the model failed",
			logging.Str("tool", call.GetName()), logging.Err(err))
	}

	tool := s.handlers.Tools.byName[call.GetName()]
	reply := &aipb.ToolReply{Result: result, Scheduling: tool.scheduling}
	finish := tool.finish && err == nil

	// A call that goes on needs an answer of the model, also from a silent function.
	if tool.finish && !finish && tool.scheduling == aipb.ToolScheduling_TOOL_SCHEDULING_SILENT {
		reply.Scheduling = aipb.ToolScheduling_TOOL_SCHEDULING_WHEN_IDLE
	}

	// Finish comes after the result: nothing can be sent once it is called.
	err = s.send(func() error { return s.stream.replyTool(reply) })
	if err == nil && finish {
		err = s.Finish()
	}

	if err != nil {
		s.log.ErrorCtx(ctx, "the result of a function was not sent",
			logging.Str("tool", call.GetName()), logging.Err(err))
	}

	s.emit(ctx, Event{ToolResult: result})
}

func (s *session) runTimer(ctx context.Context, fired FiredTimer) {
	reply, err := s.handlers.Timers.call(ctx, fired)
	if ctx.Err() != nil {
		return
	}

	if err != nil {
		s.log.WarnCtx(ctx, "the function of a timer failed", logging.Str("timer", fired.Name), logging.Err(err))

		return
	}

	// The person has spoken while the function was running.
	if !s.silence.lasts(fired.silence) {
		return
	}

	if reply.Say != "" {
		err = s.send(func() error {
			return s.stream.replyTimer(&aipb.TimeoutReply{Id: fired.id, Output: reply.Say})
		})
	}

	if err == nil && reply.Finish {
		err = s.Finish()
	}

	if err != nil {
		s.log.ErrorCtx(ctx, "the reply to a timer was not sent", logging.Str("timer", fired.Name), logging.Err(err))
	}
}

func (s *session) emit(ctx context.Context, event Event) {
	select {
	case s.events <- event:
	case <-ctx.Done():
	}
}
