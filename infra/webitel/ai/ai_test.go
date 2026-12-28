package ai

import (
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	aigrpc "buf.build/gen/go/webitel/ai/grpc/go/v1/aiv1grpc"
	aipb "buf.build/gen/go/webitel/ai/protocolbuffers/go/v1"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
	kiterrors "github.com/webitel/webitel-go-kit/pkg/errors"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// hub is a test AI Hub.
type hub struct {
	aigrpc.UnimplementedInferenceServiceServer
	aigrpc.UnimplementedSessionServiceServer

	calls    atomic.Int32
	deadline atomic.Int64 // seconds left when the call arrived
	generate error
	answer   func(call int) *aipb.TextResult // nil echoes the input
	requests []*aipb.GenerateTextRequest
	speech   []*aipb.SynthesizeSpeechResponse
	speakErr error
	canceled chan struct{}
	voice    func(setup *aipb.VoiceSetup, stream hubVoiceStream) error
}

func (h *hub) GenerateText(ctx context.Context, req *aipb.GenerateTextRequest) (*aipb.GenerateTextResponse, error) {
	call := int(h.calls.Add(1))
	h.requests = append(h.requests, req)

	if d, ok := ctx.Deadline(); ok {
		h.deadline.Store(int64(time.Until(d).Seconds()))
	}

	if h.generate != nil {
		return nil, h.generate
	}

	if h.answer != nil {
		return &aipb.GenerateTextResponse{Result: h.answer(call)}, nil
	}

	return &aipb.GenerateTextResponse{Result: &aipb.TextResult{Text: "echo " + req.GetGeneration().GetInput()}}, nil
}

func (h *hub) SynthesizeSpeech(
	_ *aipb.SynthesizeSpeechRequest, stream grpc.ServerStreamingServer[aipb.SynthesizeSpeechResponse],
) error {
	for _, m := range h.speech {
		if err := stream.Send(m); err != nil {
			return err
		}
	}

	if h.canceled != nil {
		<-stream.Context().Done()
		close(h.canceled)
	}

	return h.speakErr
}

func format() *aipb.SynthesizeSpeechResponse {
	return &aipb.SynthesizeSpeechResponse{Payload: &aipb.SynthesizeSpeechResponse_AudioFormat{
		AudioFormat: &aipb.AudioFormat{MimeType: "audio/pcm", SampleRateHz: 24000},
	}}
}

func audio(data string) *aipb.SynthesizeSpeechResponse {
	return &aipb.SynthesizeSpeechResponse{Payload: &aipb.SynthesizeSpeechResponse_Audio{Audio: []byte(data)}}
}

// oneInstance is a discovery with one instance of one service.
type oneInstance struct {
	discovery.Discovery

	service, addr string
}

func (d oneInstance) GetWatcher(_ context.Context, name string) (discovery.Watcher, error) {
	w := &watcher{stop: make(chan struct{})}
	if name == d.service {
		w.instances = []*discovery.ServiceInstance{{Id: "1", Name: name, Endpoints: []string{"grpc://" + d.addr}}}
	}

	return w, nil
}

type watcher struct {
	instances []*discovery.ServiceInstance
	sent      bool
	stop      chan struct{}
}

func (w *watcher) Next() ([]*discovery.ServiceInstance, error) {
	if !w.sent {
		w.sent = true

		return w.instances, nil
	}

	<-w.stop

	return nil, context.Canceled
}

func (w *watcher) Stop() error {
	close(w.stop)

	return nil
}

func serve(t *testing.T, h *hub) string {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := grpc.NewServer()
	aigrpc.RegisterInferenceServiceServer(srv, h)
	aigrpc.RegisterSessionServiceServer(srv, h)

	go func() { _ = srv.Serve(lis) }()

	t.Cleanup(srv.Stop)

	return lis.Addr().String()
}

func connect(t *testing.T, h *hub, cfg grpcclient.Config, opts ...Option) *Client {
	t.Helper()

	c, err := Dial(oneInstance{service: DefaultService, addr: serve(t, h)}, cfg, opts...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })

	return c
}

func request() *aipb.GenerateTextRequest {
	return &aipb.GenerateTextRequest{Generation: &aipb.TextGeneration{Input: "hi"}}
}

func TestGenerateText(t *testing.T) {
	h := &hub{}
	c := connect(t, h, grpcclient.Config{})

	resp, err := c.GenerateText(t.Context(), request())
	require.NoError(t, err)
	assert.Equal(t, "echo hi", resp.GetResult().GetText())
	assert.InDelta(t, DefaultTimeout.Seconds(), h.deadline.Load(), 5, "an answer of a model takes long")
}

func TestTimeoutOfTheConfigWins(t *testing.T) {
	h := &hub{}
	c := connect(t, h, grpcclient.Config{Timeout: 20 * time.Second})

	_, err := c.GenerateText(t.Context(), request())
	require.NoError(t, err)
	assert.LessOrEqual(t, h.deadline.Load(), int64(20))
}

func TestCallsAreNotRepeated(t *testing.T) {
	h := &hub{generate: status.Error(codes.Unavailable, "provider request failed")}
	c := connect(t, h, grpcclient.Config{}, WithClientOptions(grpcclient.WithRetry(grpcclient.RetryPolicy{
		MaxAttempts: 4, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, BackoffMultiplier: 1,
		Codes: []codes.Code{codes.Unavailable},
	})))

	_, err := c.GenerateText(t.Context(), request())
	assert.Equal(t, codes.Unavailable, kiterrors.Code(err))
	assert.EqualValues(t, 1, h.calls.Load())
}

func TestDialFailures(t *testing.T) {
	_, err := Dial(nil, grpcclient.Config{})
	require.ErrorContains(t, err, DefaultService)

	_, err = Dial(oneInstance{}, grpcclient.Config{TLS: grpcclient.TLS{Enabled: true}}, WithService("other"))
	require.ErrorContains(t, err, "ai: dial other:")
}

func TestNewDoesNotCloseCallerConn(t *testing.T) {
	conn, err := grpc.NewClient(serve(t, &hub{}), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, New(conn).Close())

	_, err = New(conn).GenerateText(t.Context(), request())
	require.NoError(t, err)
}

func TestSpeak(t *testing.T) {
	c := connect(t, &hub{speech: []*aipb.SynthesizeSpeechResponse{format(), audio("abc"), audio(""), audio("de")}}, grpcclient.Config{})

	speech, err := c.Speak(t.Context(), &aipb.SynthesizeSpeechRequest{})
	require.NoError(t, err)

	defer speech.Close()

	assert.EqualValues(t, 24000, speech.Format().GetSampleRateHz())

	buf := make([]byte, 2)
	n, err := speech.Read(buf)
	require.NoError(t, err)

	rest, err := io.ReadAll(speech)
	require.NoError(t, err)
	assert.Equal(t, "abcde", string(buf[:n])+string(rest))
}

func TestSpeakFailures(t *testing.T) {
	failed := status.Error(codes.Unavailable, "provider request failed")

	t.Run("before the audio", func(t *testing.T) {
		_, err := connect(t, &hub{speakErr: failed}, grpcclient.Config{}).Speak(t.Context(), &aipb.SynthesizeSpeechRequest{})
		assert.Equal(t, codes.Unavailable, kiterrors.Code(err))
	})

	t.Run("in the middle", func(t *testing.T) {
		h := &hub{speech: []*aipb.SynthesizeSpeechResponse{format(), audio("abc")}, speakErr: failed}

		speech, err := connect(t, h, grpcclient.Config{}).Speak(t.Context(), &aipb.SynthesizeSpeechRequest{})
		require.NoError(t, err)

		defer speech.Close()

		got, err := io.ReadAll(speech)
		assert.Equal(t, "abc", string(got))
		assert.Equal(t, codes.Unavailable, kiterrors.Code(err))
	})

	t.Run("without a format", func(t *testing.T) {
		for _, messages := range [][]*aipb.SynthesizeSpeechResponse{nil, {audio("abc")}} {
			_, err := connect(t, &hub{speech: messages}, grpcclient.Config{}).Speak(t.Context(), &aipb.SynthesizeSpeechRequest{})
			assert.True(t, errors.Is(err, ErrSpeechStream), "%v", err)
		}
	})
}

func TestSpeechCloseStopsTheCall(t *testing.T) {
	h := &hub{speech: []*aipb.SynthesizeSpeechResponse{format()}, canceled: make(chan struct{})}

	speech, err := connect(t, h, grpcclient.Config{}).Speak(t.Context(), &aipb.SynthesizeSpeechRequest{})
	require.NoError(t, err)
	require.NoError(t, speech.Close())

	select {
	case <-h.canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("the call goes on")
	}
}
