package ai

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	aipb "buf.build/gen/go/webitel/ai/protocolbuffers/go/v1"

	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
	kiterrors "github.com/webitel/webitel-go-kit/pkg/errors"
)

type hubVoiceStream = grpc.BidiStreamingServer[aipb.RunVoiceSessionRequest, aipb.RunVoiceSessionResponse]

// RunVoiceSession lets a test play the hub in a voice session.
func (h *hub) RunVoiceSession(stream hubVoiceStream) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}

	return h.voice(first.GetSetup(), stream)
}

func voiceClient(t *testing.T, run func(setup *aipb.VoiceSetup, stream hubVoiceStream) error) *Client {
	t.Helper()

	return connect(t, &hub{voice: run}, grpcclient.Config{})
}

func voiceContext(t *testing.T) context.Context {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)

	return ctx
}

func created() *aipb.RunVoiceSessionResponse {
	return &aipb.RunVoiceSessionResponse{Payload: &aipb.RunVoiceSessionResponse_Created{
		Created: &aipb.VoiceSessionCreated{DialogId: "d1", Connection: "10.0.0.1:8082", InputRateHz: 16000},
	}}
}

func voiceCall(id, name, args string) *aipb.RunVoiceSessionResponse {
	call := toolCall(name, args)
	call.Id = id

	return &aipb.RunVoiceSessionResponse{Payload: &aipb.RunVoiceSessionResponse_ToolCall{ToolCall: call}}
}

func mustOpen(t *testing.T, c *Client, handlers Handlers) *VoiceSession {
	t.Helper()

	s, err := c.OpenVoice(voiceContext(t), &aipb.VoiceSetup{StartMessage: "hello"}, handlers)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	return s
}

func TestVoiceSession(t *testing.T) {
	tools := mustTools(t, weatherTool())

	c := voiceClient(t, func(setup *aipb.VoiceSetup, stream hubVoiceStream) error {
		assert.Equal(t, "hello", setup.GetStartMessage())
		assert.Len(t, setup.GetTools(), 1)

		_ = stream.Send(created())
		_ = stream.Send(voiceCall("c1", "get_weather", `{"city":"Lviv"}`))

		reply, err := stream.Recv()
		if err != nil {
			return err
		}

		assert.Equal(t, "c1", reply.GetToolReply().GetResult().GetId())
		assert.NotEmpty(t, reply.GetToolReply().GetResult().GetOutput().GetFields())
		assert.NotContains(t, reply.GetToolReply().GetResult().GetOutput().GetFields(), "error")

		_ = stream.Send(&aipb.RunVoiceSessionResponse{Payload: &aipb.RunVoiceSessionResponse_Transcript{
			Transcript: &aipb.Transcript{Speaker: aipb.Transcript_SPEAKER_MODEL, Text: "It is warm."},
		}})
		_, err = stream.Recv()
		assert.ErrorIs(t, err, io.EOF, "Finish closes the sending side")

		return nil
	})

	s := mustOpen(t, c, Handlers{Tools: tools})
	assert.Equal(t, "d1", s.DialogID())
	assert.Equal(t, "10.0.0.1:8082", s.Connection())
	assert.Equal(t, 16000, s.InputRateHz())

	event, err := s.Next()
	require.NoError(t, err)
	assert.Equal(t, "get_weather", event.ToolCall.GetName())

	event, err = s.Next()
	require.NoError(t, err)
	assert.Equal(t, "c1", event.ToolResult.GetId())

	event, err = s.Next()
	require.NoError(t, err)
	assert.Equal(t, "It is warm.", event.Transcript.GetText())

	require.NoError(t, s.Finish())
	require.NoError(t, s.Finish())

	for range 2 {
		_, err = s.Next()
		require.ErrorIs(t, err, io.EOF)
	}
}

// A slow function must not hold back the conversation or the other functions.
func TestVoiceFunctionsRunAtOnce(t *testing.T) {
	release := make(chan struct{})
	tools := mustTools(t,
		NewTool("slow", "", func(ctx context.Context, _ struct{}) (string, error) {
			select {
			case <-release:
			case <-ctx.Done():
			}

			return "slow", nil
		}),
		NewTool("fast", "", func(context.Context, struct{}) (string, error) { return "fast", nil }),
	)

	c := voiceClient(t, func(_ *aipb.VoiceSetup, stream hubVoiceStream) error {
		_ = stream.Send(created())
		_ = stream.Send(voiceCall("c1", "slow", `{}`))
		_ = stream.Send(voiceCall("c2", "fast", `{}`))

		for _, id := range []string{"c2", "c1"} {
			reply, err := stream.Recv()
			if err != nil {
				return err
			}

			assert.Equal(t, id, reply.GetToolReply().GetResult().GetId())
		}

		return nil
	})

	s := mustOpen(t, c, Handlers{Tools: tools})

	var results []string

	for {
		event, err := s.Next()
		if err != nil {
			require.ErrorIs(t, err, io.EOF)

			break
		}

		if event.ToolResult != nil {
			results = append(results, event.ToolResult.GetId())

			if event.ToolResult.GetId() == "c2" {
				close(release)
			}
		}
	}

	// The hub may end the stream before the last result is reported here.
	assert.Equal(t, "c2", results[0])
}

func TestVoiceFunctionInBackground(t *testing.T) {
	report := NewTool("report", "", func(context.Context, struct{}) (string, error) { return "sent", nil })
	silent := aipb.ToolScheduling_TOOL_SCHEDULING_SILENT

	for _, tt := range []struct {
		tool       Tool
		background bool
		scheduling aipb.ToolScheduling
	}{
		{report.InBackground(silent), true, silent},
		{report, false, aipb.ToolScheduling_TOOL_SCHEDULING_UNSPECIFIED}, // InBackground has not changed it
	} {
		c := voiceClient(t, func(setup *aipb.VoiceSetup, stream hubVoiceStream) error {
			assert.Equal(t, tt.background, setup.GetTools()[0].GetBackground())

			_ = stream.Send(created())
			_ = stream.Send(voiceCall("c1", "report", `{}`))

			reply, err := stream.Recv()
			assert.Equal(t, tt.scheduling, reply.GetToolReply().GetScheduling())

			return err
		})

		s := mustOpen(t, c, Handlers{Tools: mustTools(t, tt.tool)})

		var err error
		for err == nil {
			_, err = s.Next()
		}

		require.ErrorIs(t, err, io.EOF)
	}
}

// The hub gets the result first and only then learns that the conversation is over.
func TestVoiceFunctionEndsTheCall(t *testing.T) {
	refuse := true
	end := NewTool("end_call", "", func(context.Context, struct{}) (string, error) {
		if refuse {
			refuse = false

			return "", kiterrors.FailedPrecondition("the order is not confirmed")
		}

		return "the call is over", nil
	}).InBackground(aipb.ToolScheduling_TOOL_SCHEDULING_SILENT).ThenFinish()

	c := voiceClient(t, func(_ *aipb.VoiceSetup, stream hubVoiceStream) error {
		_ = stream.Send(created())

		for _, want := range []struct {
			field string
			when  aipb.ToolScheduling
		}{
			{"error", aipb.ToolScheduling_TOOL_SCHEDULING_WHEN_IDLE},
			{"result", aipb.ToolScheduling_TOOL_SCHEDULING_SILENT},
		} {
			_ = stream.Send(voiceCall("c1", "end_call", `{}`))

			reply, err := stream.Recv()
			if !assert.NoError(t, err, "a refused end does not end the call") {
				return err
			}

			assert.Contains(t, reply.GetToolReply().GetResult().GetOutput().GetFields(), want.field)
			assert.Equal(t, want.when, reply.GetToolReply().GetScheduling())
		}

		_, err := stream.Recv()
		assert.ErrorIs(t, err, io.EOF)

		return stream.Send(&aipb.RunVoiceSessionResponse{Payload: &aipb.RunVoiceSessionResponse_Transcript{
			Transcript: &aipb.Transcript{Speaker: aipb.Transcript_SPEAKER_MODEL, Text: "Goodbye."},
		}})
	})

	s := mustOpen(t, c, Handlers{Tools: mustTools(t, end)})

	var said string

	for {
		event, err := s.Next()
		if err != nil {
			require.ErrorIs(t, err, io.EOF)

			break
		}

		said += event.Transcript.GetText()
	}

	assert.Equal(t, "Goodbye.", said)
}

func TestVoiceFunctionStopsWithTheConversation(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	tools := mustTools(t, NewTool("wait", "", func(ctx context.Context, _ struct{}) (string, error) {
		close(started)
		<-ctx.Done()
		close(stopped)

		return "", ctx.Err()
	}))

	c := voiceClient(t, func(_ *aipb.VoiceSetup, stream hubVoiceStream) error {
		_ = stream.Send(created())
		_ = stream.Send(voiceCall("c1", "wait", `{}`))

		<-started

		return status.Error(codes.ResourceExhausted, "quota")
	})

	s := mustOpen(t, c, Handlers{Tools: tools})

	event, err := s.Next()
	require.NoError(t, err)
	assert.Equal(t, "c1", event.ToolCall.GetId())

	_, err = s.Next()
	assert.Equal(t, codes.ResourceExhausted, kiterrors.Code(err))

	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the function still runs")
	}
}

func TestVoiceCloseBreaksOff(t *testing.T) {
	canceled := make(chan struct{})

	c := voiceClient(t, func(_ *aipb.VoiceSetup, stream hubVoiceStream) error {
		_ = stream.Send(created())
		<-stream.Context().Done()
		close(canceled)

		return nil
	})

	s := mustOpen(t, c, Handlers{})
	require.NoError(t, s.Close())
	require.NoError(t, s.Close())

	_, err := s.Next()
	assert.Equal(t, codes.Canceled, kiterrors.Code(err))

	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("the hub was not told")
	}
}

func TestOpenVoiceFailures(t *testing.T) {
	t.Run("the hub refuses", func(t *testing.T) {
		c := voiceClient(t, func(*aipb.VoiceSetup, hubVoiceStream) error {
			return status.Error(codes.ResourceExhausted, "no room")
		})

		_, err := c.OpenVoice(voiceContext(t), &aipb.VoiceSetup{}, Handlers{})
		assert.Equal(t, codes.ResourceExhausted, kiterrors.Code(err))
	})

	t.Run("no id of the session", func(t *testing.T) {
		c := voiceClient(t, func(_ *aipb.VoiceSetup, stream hubVoiceStream) error {
			return stream.Send(voiceCall("c1", "x", `{}`))
		})

		_, err := c.OpenVoice(voiceContext(t), &aipb.VoiceSetup{}, Handlers{})
		assert.ErrorIs(t, err, ErrVoiceStream)
	})

	t.Run("the hub ends at once", func(t *testing.T) {
		c := voiceClient(t, func(*aipb.VoiceSetup, hubVoiceStream) error { return nil })

		_, err := c.OpenVoice(voiceContext(t), &aipb.VoiceSetup{}, Handlers{})
		assert.ErrorIs(t, err, ErrVoiceStream)
	})
}
