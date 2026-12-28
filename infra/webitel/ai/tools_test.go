package ai

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	aipb "buf.build/gen/go/webitel/ai/protocolbuffers/go/v1"

	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
	kiterrors "github.com/webitel/webitel-go-kit/pkg/errors"
)

type city struct {
	City string `json:"city"`
}

type weather struct {
	Degrees int `json:"degrees"`
}

func weatherTool() Tool {
	return NewTool("get_weather", "Current weather in a city.",
		func(_ context.Context, in city) (weather, error) {
			switch in.City {
			case "Lviv":
				return weather{Degrees: 21}, nil
			case "":
				return weather{}, kiterrors.InvalidArgument("city is empty", kiterrors.WithCause(errors.New("secret")))
			case "down":
				return weather{}, kiterrors.Unavailable("10.0.0.5 is down")
			default:
				return weather{}, errors.New("dial 10.0.0.5: refused")
			}
		})
}

func toolCall(name, args string) *aipb.ToolCall {
	in := &structpb.Struct{}
	if err := in.UnmarshalJSON([]byte(args)); err != nil {
		panic(err)
	}

	return &aipb.ToolCall{Id: "call-1", Name: name, Args: in}
}

func mustTools(t *testing.T, tools ...Tool) *Tools {
	t.Helper()

	s, err := NewTools(tools...)
	require.NoError(t, err)

	return s
}

func TestToolsCall(t *testing.T) {
	tools := mustTools(t,
		weatherTool(),
		NewTool("no_args", "", func(context.Context, struct{}) (string, error) { return "done", nil }),
		NewToolWithSchema("any", "", "", func(_ context.Context, in map[string]any) (map[string]any, error) { return in, nil }),
		NewToolWithSchema("raw", "", "", func(_ context.Context, in json.RawMessage) (json.RawMessage, error) { return in, nil }),
		NewTool("list", "", func(context.Context, struct{}) ([]int, error) { return []int{1, 2}, nil }),
		NewTool("broken", "", func(context.Context, struct{}) (chan int, error) { return make(chan int), nil }),
	)

	for name, tt := range map[string]struct {
		call *aipb.ToolCall
		want string
		fail bool
	}{
		"typed":             {call: toolCall("get_weather", `{"city":"Lviv"}`), want: `{"degrees":21}`},
		"not an object":     {call: toolCall("list", `{}`), want: `{"result":[1,2]}`},
		"no arguments":      {call: &aipb.ToolCall{Id: "call-1", Name: "no_args"}, want: `{"result":"done"}`},
		"map":               {call: toolCall("any", `{"a":{"b":1}}`), want: `{"a":{"b":1}}`},
		"raw":               {call: toolCall("raw", `{"a":1}`), want: `{"a":1}`},
		"kit error":         {call: toolCall("get_weather", `{}`), want: `{"error":"city is empty"}`, fail: true},
		"internal error":    {call: toolCall("get_weather", `{"city":"X"}`), want: `{"error":"the function failed"}`, fail: true},
		"service is down":   {call: toolCall("get_weather", `{"city":"down"}`), want: `{"error":"the function failed"}`, fail: true},
		"unknown function":  {call: toolCall("other", `{}`), want: `{"error":"there is no function \"other\""}`, fail: true},
		"result not a JSON": {call: toolCall("broken", `{}`), want: `{"error":"the function failed"}`, fail: true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := tools.Call(t.Context(), tt.call)
			assert.Equal(t, tt.fail, err != nil, "%v", err)
			assert.Equal(t, "call-1", got.GetId())
			assert.Equal(t, tt.call.GetName(), got.GetName())

			out, err := got.GetOutput().MarshalJSON()
			require.NoError(t, err)
			assert.JSONEq(t, tt.want, string(out))
		})
	}

	got, err := tools.Call(t.Context(), toolCall("get_weather", `{"city":5}`))
	assert.Equal(t, codes.InvalidArgument, kiterrors.Code(err))
	assert.Contains(t, got.GetOutput().GetFields()["error"].GetStringValue(), "bad arguments")
}

func TestNewToolsFailures(t *testing.T) {
	_, err := NewTools(weatherTool(), weatherTool())
	require.ErrorContains(t, err, "twice")

	_, err = NewTools(NewToolWithSchema("f", "", "{", func(context.Context, struct{}) (int, error) { return 0, nil }))
	require.ErrorContains(t, err, `tool "f": schema`)

	_, err = NewTools(NewTool[struct{}, int]("f", "", nil))
	require.ErrorContains(t, err, "no function")

	_, err = NewTools(Tool{})
	require.ErrorContains(t, err, "not made with NewTool")
}

// script answers call n with its n-th result and repeats the last one.
func script(results ...*aipb.TextResult) *hub {
	return &hub{answer: func(n int) *aipb.TextResult { return results[min(n, len(results))-1] }}
}

func calling(calls ...*aipb.ToolCall) *aipb.TextResult {
	return &aipb.TextResult{
		FinishReason: aipb.FinishReason_FINISH_REASON_TOOL_CALLS, ToolCalls: calls, State: []byte("signature"),
	}
}

func TestGenerateWithTools(t *testing.T) {
	final := &aipb.TextResult{Text: "21 degrees", FinishReason: aipb.FinishReason_FINISH_REASON_STOP}
	first := calling(toolCall("get_weather", `{"city":"Lviv"}`), toolCall("other", `{}`))
	h := script(first, final)
	c := connect(t, h, grpcclient.Config{})
	req := request()
	before := proto.CloneOf(req)

	got, err := c.GenerateWithTools(t.Context(), req, mustTools(t, weatherTool()))
	require.NoError(t, err)
	assert.Equal(t, "21 degrees", got.GetText())
	assert.True(t, proto.Equal(before, req), "the request of the caller is not changed")

	require.Len(t, got.Rounds, 1)
	assert.True(t, proto.Equal(first, got.Rounds[0].GetAnswer()), "the answer goes back unchanged")
	require.Len(t, got.Rounds[0].GetResults(), 2, "every call has a result")

	require.Len(t, h.requests, 2)
	assert.Equal(t, "get_weather", h.requests[0].GetGeneration().GetTools()[0].GetName())
	assert.Empty(t, h.requests[0].GetGeneration().GetToolRounds())
	assert.True(t, proto.Equal(got.Rounds[0], h.requests[1].GetGeneration().GetToolRounds()[0]))
}

func TestGenerateWithToolsLimitsRounds(t *testing.T) {
	h := script(calling(toolCall("get_weather", `{"city":"Lviv"}`)))
	c := connect(t, h, grpcclient.Config{})
	tools := mustTools(t, weatherTool())

	_, err := c.GenerateWithTools(t.Context(), request(), tools)
	require.ErrorIs(t, err, ErrToolRounds)
	assert.EqualValues(t, DefaultToolRounds+1, h.calls.Load())

	h.calls.Store(0)

	_, err = c.GenerateWithTools(t.Context(), request(), tools.WithMaxRounds(1))
	require.ErrorIs(t, err, ErrToolRounds)
	assert.EqualValues(t, 2, h.calls.Load())
}

func TestGenerateWithToolsKeepsEarlierRounds(t *testing.T) {
	h := script(&aipb.TextResult{Text: "ok"})
	req := request()
	req.Generation.ToolRounds = []*aipb.ToolRound{{Answer: &aipb.TextResult{Text: "earlier"}}}

	got, err := connect(t, h, grpcclient.Config{}).GenerateWithTools(t.Context(), req, mustTools(t))
	require.NoError(t, err)
	assert.Empty(t, got.Rounds, "only the new rounds are returned")
	assert.Len(t, h.requests[0].GetGeneration().GetToolRounds(), 1)
}

func TestGenerateWithToolsDoesNotRunACutCall(t *testing.T) {
	cut := calling(toolCall("get_weather", `{}`))
	cut.FinishReason = aipb.FinishReason_FINISH_REASON_LENGTH
	h := script(cut)

	got, err := connect(t, h, grpcclient.Config{}).GenerateWithTools(t.Context(), request(), mustTools(t, weatherTool()))
	require.NoError(t, err)
	assert.Equal(t, aipb.FinishReason_FINISH_REASON_LENGTH, got.GetFinishReason())
	assert.EqualValues(t, 1, h.calls.Load())
}

func TestGenerateWithToolsStopsWithTheCaller(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	runs := 0
	leave := NewTool("leave", "", func(context.Context, struct{}) (int, error) {
		runs++

		cancel()

		return 0, nil
	})
	h := script(calling(toolCall("leave", `{}`), toolCall("leave", `{}`)))

	_, err := connect(t, h, grpcclient.Config{}).GenerateWithTools(ctx, request(), mustTools(t, leave))
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, runs)
	assert.EqualValues(t, 1, h.calls.Load())
}
