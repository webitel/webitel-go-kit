package ai

import (
	"context"
	"io"

	"google.golang.org/grpc"

	aipb "buf.build/gen/go/webitel/ai/protocolbuffers/go/v1"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

// ErrSpeechStream reports a speech stream that breaks the contract.
var ErrSpeechStream = errors.Internal("the speech does not start with its audio format",
	errors.WithID("ai.speech.format_missing"))

// Speech is synthesized audio, read as it arrives. The caller must Close it.
type Speech struct {
	format *aipb.AudioFormat
	stream grpc.ServerStreamingClient[aipb.SynthesizeSpeechResponse]
	cancel context.CancelFunc
	audio  []byte
}

// Speak is SynthesizeSpeech as a reader. It returns when the audio starts, so an
// error of the provider comes from here. ctx covers the whole speech.
func (c *Client) Speak(
	ctx context.Context, req *aipb.SynthesizeSpeechRequest, opts ...grpc.CallOption,
) (*Speech, error) {
	ctx, cancel := context.WithCancel(ctx)

	stream, err := c.SynthesizeSpeech(ctx, req, opts...)
	if err != nil {
		cancel()

		return nil, err
	}

	first, err := stream.Recv()
	if err == nil && first.GetAudioFormat() == nil || err == io.EOF {
		err = ErrSpeechStream
	}

	if err != nil {
		cancel()

		return nil, err
	}

	return &Speech{format: first.GetAudioFormat(), stream: stream, cancel: cancel}, nil
}

// Format is what the audio is encoded as.
func (s *Speech) Format() *aipb.AudioFormat { return s.format }

// Read implements io.Reader. It returns io.EOF after the last audio; any other
// error means that the speech is not complete.
func (s *Speech) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	for len(s.audio) == 0 {
		m, err := s.stream.Recv()
		if err != nil {
			return 0, err
		}

		s.audio = m.GetAudio()
	}

	n := copy(p, s.audio)
	s.audio = s.audio[n:]

	return n, nil
}

// Close ends the call; closing before io.EOF stops the synthesis.
func (s *Speech) Close() error {
	s.cancel()

	return nil
}
