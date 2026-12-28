package ai

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	aipb "buf.build/gen/go/webitel/ai/protocolbuffers/go/v1"
)

func phrase(speaker aipb.Transcript_Speaker, text string) *aipb.RunVoiceSessionResponse {
	return &aipb.RunVoiceSessionResponse{Payload: &aipb.RunVoiceSessionResponse_Transcript{
		Transcript: &aipb.Transcript{Speaker: speaker, Text: text},
	}}
}

func timeout(id, name string) *aipb.RunVoiceSessionResponse {
	return &aipb.RunVoiceSessionResponse{Payload: &aipb.RunVoiceSessionResponse_Timeout{
		Timeout: &aipb.Timeout{Id: id, Name: name},
	}}
}

func mustTimers(t *testing.T, timers ...Timer) *Timers {
	t.Helper()

	s, err := NewTimers(timers...)
	require.NoError(t, err)

	return s
}

// The usual scenario: ask twice, then say goodbye and hang up.
func TestTimerAsksTwiceAndEndsTheConversation(t *testing.T) {
	silence := NewTimer("silence", 7*time.Second, func(_ context.Context, fired FiredTimer) (TimerReply, error) {
		if fired.Count > 2 {
			return TimerReply{Say: "bye", Finish: true}, nil
		}

		return TimerReply{Say: "ask"}, nil
	})

	c := voiceClient(t, func(setup *aipb.VoiceSetup, stream hubVoiceStream) error {
		if assert.Len(t, setup.GetTimeoutEvents(), 1) {
			timer := setup.GetTimeoutEvents()[0]
			assert.Equal(t, "silence", timer.GetName())
			assert.EqualValues(t, 7, timer.GetTimeoutSec())
			assert.Equal(t, aipb.TimeoutEvent_TRIGGER_TURN_COMPLETE, timer.GetTrigger())
		}

		assert.True(t, setup.GetReturnTranscript(), "the client needs to know when the person speaks")

		_ = stream.Send(created())

		wants := func(id, text string) {
			_ = stream.Send(timeout(id, "silence"))

			reply, err := stream.Recv()
			assert.NoError(t, err)
			assert.Equal(t, id, reply.GetTimeoutReply().GetId())
			assert.Equal(t, text, reply.GetTimeoutReply().GetOutput())
		}

		wants("t1", "ask")
		wants("t2", "ask")

		// The model speaks about the silence, which does not end it; the person does.
		_ = stream.Send(phrase(aipb.Transcript_SPEAKER_PERSON, "I am here"))

		wants("t3", "ask")

		_ = stream.Send(phrase(aipb.Transcript_SPEAKER_MODEL, "Are you there?"))

		wants("t4", "ask")
		wants("t5", "bye")

		_, err := stream.Recv()
		assert.ErrorIs(t, err, io.EOF, "the conversation is finished politely")

		return nil
	})

	s := mustOpen(t, c, Handlers{Timers: mustTimers(t, silence)})

	var counts []int

	for {
		event, err := s.Next()
		if err != nil {
			require.ErrorIs(t, err, io.EOF)

			break
		}

		require.Nil(t, event.Transcript, "the setup does not ask for transcripts")
		assert.Equal(t, "silence", event.Timer.Name)

		counts = append(counts, event.Timer.Count)
	}

	assert.Equal(t, []int{1, 2, 1, 2, 3}, counts)
}

// Neither an empty reply, an error, nor a reply that came too late reaches the model.
func TestTimerSaysNothing(t *testing.T) {
	late := make(chan struct{})
	timers := mustTimers(t,
		NewTimer("empty", time.Second, func(context.Context, FiredTimer) (TimerReply, error) {
			return TimerReply{}, nil
		}),
		NewTimer("broken", time.Second, func(context.Context, FiredTimer) (TimerReply, error) {
			return TimerReply{Say: "x", Finish: true}, errors.New("no database")
		}),
		NewTimer("slow", time.Second, func(context.Context, FiredTimer) (TimerReply, error) {
			<-late

			return TimerReply{Say: "x", Finish: true}, nil
		}),
		NewTimer("last", time.Second, func(context.Context, FiredTimer) (TimerReply, error) {
			return TimerReply{Say: "last"}, nil
		}),
	)

	c := voiceClient(t, func(_ *aipb.VoiceSetup, stream hubVoiceStream) error {
		_ = stream.Send(created())

		for _, name := range []string{"empty", "broken", "unknown", "slow"} {
			_ = stream.Send(timeout(name, name))
		}

		_ = stream.Send(phrase(aipb.Transcript_SPEAKER_PERSON, "I am here"))

		<-late
		time.Sleep(50 * time.Millisecond)

		_ = stream.Send(timeout("last", "last"))

		reply, err := stream.Recv()
		assert.NoError(t, err)
		assert.Equal(t, "last", reply.GetTimeoutReply().GetId())

		return nil
	})

	s, err := c.OpenVoice(voiceContext(t), &aipb.VoiceSetup{ReturnTranscript: true}, Handlers{Timers: timers})
	require.NoError(t, err)

	defer s.Close()

	for {
		event, err := s.Next()
		if err != nil {
			require.ErrorIs(t, err, io.EOF)

			return
		}

		if event.Transcript != nil {
			assert.Equal(t, "I am here", event.Transcript.GetText())
			close(late)
		}
	}
}

func TestNewTimersRefuses(t *testing.T) {
	fn := func(context.Context, FiredTimer) (TimerReply, error) { return TimerReply{}, nil }

	for name, timers := range map[string][]Timer{
		"no function":     {NewTimer("a", time.Second, nil)},
		"the zero timer":  {{}},
		"no time":         {NewTimer("a", 0, fn)},
		"negative":        {NewTimer("a", -time.Second, fn)},
		"half a second":   {NewTimer("a", 1500*time.Millisecond, fn)},
		"too long":        {NewTimer("a", 100*365*24*time.Hour, fn)},
		"two of one name": {NewTimer("a", time.Second, fn), NewTimer("a", 2*time.Second, fn)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewTimers(timers...)
			assert.ErrorContains(t, err, "ai: timer")
		})
	}
}
