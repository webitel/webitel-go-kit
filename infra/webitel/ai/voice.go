package ai

import (
	"context"
	stderrors "errors"
	"io"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	aipb "buf.build/gen/go/webitel/ai/protocolbuffers/go/v1"

	"github.com/webitel/webitel-go-kit/pkg/errors"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

// ErrVoiceStream reports a voice session that breaks the contract.
var ErrVoiceStream = errors.Internal("the voice session does not start with its id",
	errors.WithID("ai.voice.created_missing"))

// VoiceSession is a conversation of a call with a model. The audio does not pass
// here: FreeSWITCH, or whoever has the call, brings it to Connection.
type VoiceSession struct {
	*session

	created *aipb.VoiceSessionCreated
}

// OpenVoice starts a voice session, runs the functions that the model calls and
// watches the silence of the person. handlers replace the tools and the timers of
// the setup; setup itself is not changed.
//
// The session lasts until the call or the model ends it, but not longer than ctx.
// The caller reads it with Next and must Close it.
func (c *Client) OpenVoice(
	ctx context.Context, setup *aipb.VoiceSetup, handlers Handlers, opts ...grpc.CallOption,
) (*VoiceSession, error) {
	s := &VoiceSession{session: newSession(ctx, handlers, c.logger)}

	setup = proto.CloneOf(setup)
	setup.Tools = s.handlers.Tools.definitions
	setup.TimeoutEvents = s.handlers.Timers.definitions

	// The transcripts tell when the silence is over.
	if len(setup.GetTimeoutEvents()) > 0 && !setup.GetReturnTranscript() {
		setup.ReturnTranscript, s.hideTranscripts = true, true
	}

	if err := s.open(c, setup, opts); err != nil {
		s.cancel()

		return nil, err
	}

	s.log = s.log.With(logging.Str("dialog_id", s.DialogID()))

	go s.receive()

	return s, nil
}

func (s *VoiceSession) open(c *Client, setup *aipb.VoiceSetup, opts []grpc.CallOption) error {
	stream, err := c.RunVoiceSession(s.ctx, opts...)
	if err != nil {
		return err
	}

	s.stream = voiceStream{stream}

	err = s.send(func() error {
		return stream.Send(&aipb.RunVoiceSessionRequest{Payload: &aipb.RunVoiceSessionRequest_Setup{Setup: setup}})
	})
	if err != nil {
		return err
	}

	first, err := stream.Recv()
	if err != nil && !stderrors.Is(err, io.EOF) {
		return err
	}

	if s.created = first.GetCreated(); s.created == nil {
		return ErrVoiceStream
	}

	return nil
}

// DialogID names the session: the audio stream has to start with it.
func (s *VoiceSession) DialogID() string { return s.created.GetDialogId() }

// Connection is the address of the AI Hub instance that waits for the audio.
func (s *VoiceSession) Connection() string { return s.created.GetConnection() }

// InputRateHz is the sample rate the audio of the person must have.
func (s *VoiceSession) InputRateHz() int { return int(s.created.GetInputRateHz()) }

type voiceStream struct {
	grpc.BidiStreamingClient[aipb.RunVoiceSessionRequest, aipb.RunVoiceSessionResponse]
}

func (s voiceStream) recv() (Event, error) {
	resp, err := s.Recv()
	if err != nil {
		return Event{}, err
	}

	return Event{
		Transcript: resp.GetTranscript(), Timer: firedTimer(resp.GetTimeout()), ToolCall: resp.GetToolCall(),
	}, nil
}

func (s voiceStream) replyTool(reply *aipb.ToolReply) error {
	return s.Send(&aipb.RunVoiceSessionRequest{Payload: &aipb.RunVoiceSessionRequest_ToolReply{ToolReply: reply}})
}

func (s voiceStream) replyTimer(reply *aipb.TimeoutReply) error {
	return s.Send(&aipb.RunVoiceSessionRequest{Payload: &aipb.RunVoiceSessionRequest_TimeoutReply{TimeoutReply: reply}})
}

// firedTimer returns nil for a message of another kind.
func firedTimer(timeout *aipb.Timeout) *FiredTimer {
	if timeout == nil {
		return nil
	}

	return &FiredTimer{Name: timeout.GetName(), id: timeout.GetId()}
}
