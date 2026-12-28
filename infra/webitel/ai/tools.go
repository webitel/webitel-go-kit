package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	aipb "buf.build/gen/go/webitel/ai/protocolbuffers/go/v1"

	"github.com/webitel/webitel-go-kit/pkg/errors"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

// DefaultToolRounds is how many times in a row a model may call functions before
// it has to answer.
const DefaultToolRounds = 5

// ErrToolRounds reports a model that keeps calling functions and does not answer.
var ErrToolRounds = errors.FailedPrecondition("the model called functions too many times without an answer",
	errors.WithID("ai.tools.too_many_rounds"))

// Tool is a function that a model may call. Make it with NewTool or
// NewToolWithSchema.
type Tool struct {
	definition *aipb.Tool
	call       func(ctx context.Context, args []byte) (any, error)
	scheduling aipb.ToolScheduling
	finish     bool
	err        error
}

// NewTool describes fn to a model. The arguments are the fields of the struct In:
//
//   - the name comes from the json tag, and the type from the Go type;
//   - the jsonschema tag is the description of the field for the model;
//   - a field without omitempty or omitzero is required;
//   - WithEnum and WithRange narrow the values.
//
// An empty struct means a function without arguments. A mistake in In or in the
// options is returned by NewTools.
//
// The model does not always follow the schema, so fn checks its input.
//
// An error of fn goes to the model, which can then answer without the result. The
// model sees the text of an error from pkg/errors that is about the call: invalid
// argument, not found, already exists, permission denied, failed precondition and
// out of range. Any other error may hold internal details, so it goes to the log of
// the client, and the model learns only about the failure.
func NewTool[In, Out any](
	name, description string, fn func(context.Context, In) (Out, error), opts ...ToolOption,
) Tool {
	schema, err := schemaOf(reflect.TypeFor[In](), opts)
	if len(schema.GetFields()["properties"].GetStructValue().GetFields()) == 0 {
		schema = nil // no arguments
	}

	return makeTool(name, description, schema, err, fn)
}

// NewToolWithSchema is NewTool with a ready JSON Schema of the arguments; an empty
// one means a function without arguments. It is for arguments that are known only at
// run time, where In is map[string]any or json.RawMessage, and for rules that NewTool
// can't express.
func NewToolWithSchema[In, Out any](
	name, description, schema string, fn func(context.Context, In) (Out, error),
) Tool {
	if schema == "" {
		return makeTool(name, description, nil, nil, fn)
	}

	parsed, err := parseSchema([]byte(schema))

	return makeTool(name, description, parsed, err, fn)
}

func makeTool[In, Out any](
	name, description string, schema *structpb.Struct, err error, fn func(context.Context, In) (Out, error),
) Tool {
	t := Tool{definition: &aipb.Tool{Name: name, Description: description, Parameters: schema}, err: err}

	if fn == nil {
		t.err = errors.New("there is no function")

		return t
	}

	t.call = func(ctx context.Context, args []byte) (any, error) {
		var in In
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, errors.InvalidArgument("bad arguments: "+err.Error(), errors.WithCause(err))
		}

		return fn(ctx, in)
	}

	return t
}

// InBackground returns the same function for a model that keeps talking while the
// function runs. when is what the model does with the result: breaks off its speech,
// waits for a pause or says nothing. It is for slow functions of voice sessions;
// GenerateWithTools always waits. AI Hub refuses the session if the model can't do it.
func (t Tool) InBackground(when aipb.ToolScheduling) Tool {
	t.definition = proto.CloneOf(t.definition)
	if t.definition != nil {
		t.definition.Background = true
	}

	t.scheduling = when

	return t
}

// ThenFinish returns the same function, after which a voice session ends politely: the
// model ends its speech and the call is over. If the function returns an error, the
// model has to react to it and the conversation goes on. GenerateWithTools has nothing
// to end.
//
// It is for a function with which the model itself ends the call. Use it together with
// InBackground and TOOL_SCHEDULING_SILENT: the model says goodbye in the turn in which
// it calls the function. An ordinary function makes it speak again after the result,
// so the person may hear the goodbye twice.
func (t Tool) ThenFinish() Tool {
	t.finish = true

	return t
}

// Tools is a set of functions for one model. It is safe for concurrent use if its
// functions are.
type Tools struct {
	definitions []*aipb.Tool
	byName      map[string]Tool
	maxRounds   int
}

// NewTools checks and collects the functions.
func NewTools(tools ...Tool) (*Tools, error) {
	s := &Tools{byName: make(map[string]Tool, len(tools)), maxRounds: DefaultToolRounds}

	for _, t := range tools {
		name := t.definition.GetName()

		if t.err != nil {
			return nil, fmt.Errorf("ai: tool %q: %w", name, t.err)
		}

		if t.call == nil {
			return nil, fmt.Errorf("ai: tool %q is not made with NewTool", name)
		}

		if _, ok := s.byName[name]; ok {
			return nil, fmt.Errorf("ai: tool %q is given twice", name)
		}

		s.byName[name] = t
		s.definitions = append(s.definitions, t.definition)
	}

	return s, nil
}

// WithMaxRounds returns the same functions with another limit than DefaultToolRounds.
func (s *Tools) WithMaxRounds(n int) *Tools {
	limited := *s
	limited.maxRounds = n

	return &limited
}

// Definitions describes the functions in the form of the contract.
func (s *Tools) Definitions() []*aipb.Tool { return s.definitions }

// Call runs the function that the model asked for. The result is always ready to
// be sent to the model: a failure is in its output as {"error": "..."}. The error
// is the same failure for the log of the caller.
//
// An output that is not a JSON object is sent as {"result": ...}.
func (s *Tools) Call(ctx context.Context, call *aipb.ToolCall) (*aipb.ToolResult, error) {
	out, err := s.run(ctx, call)
	if err != nil {
		out = failed(err)
	}

	return &aipb.ToolResult{Id: call.GetId(), Name: call.GetName(), Output: out}, err
}

func (s *Tools) run(ctx context.Context, call *aipb.ToolCall) (*structpb.Struct, error) {
	t, ok := s.byName[call.GetName()]
	if !ok {
		return nil, errors.NotFound(fmt.Sprintf("there is no function %q", call.GetName()))
	}

	args := []byte("{}")

	if call.GetArgs() != nil {
		var err error
		if args, err = call.GetArgs().MarshalJSON(); err != nil {
			return nil, fmt.Errorf("arguments: %w", err)
		}
	}

	res, err := t.call(ctx, args)
	if err != nil {
		return nil, err
	}

	raw, err := json.Marshal(res)
	if err != nil {
		return nil, fmt.Errorf("result: %w", err)
	}

	if !bytes.HasPrefix(raw, []byte("{")) {
		raw = append(append([]byte(`{"result":`), raw...), '}')
	}

	out := &structpb.Struct{}
	if err := out.UnmarshalJSON(raw); err != nil {
		return nil, fmt.Errorf("result: %w", err)
	}

	return out, nil
}

func failed(err error) *structpb.Struct {
	message := "the function failed"
	if aboutTheCall(errors.Code(err)) {
		message = err.Error()
	}

	return &structpb.Struct{Fields: map[string]*structpb.Value{"error": structpb.NewStringValue(message)}}
}

// aboutTheCall reports whether an error with the code tells what is wrong with the
// call, and not with the service behind the function.
func aboutTheCall(code codes.Code) bool {
	return slices.Contains([]codes.Code{
		codes.InvalidArgument, codes.NotFound, codes.AlreadyExists,
		codes.PermissionDenied, codes.FailedPrecondition, codes.OutOfRange,
	}, code)
}

// Answer is the final answer of a model.
type Answer struct {
	*aipb.TextResult

	// Rounds are the function calls that led to the answer, with their results.
	Rounds []*aipb.ToolRound
}

// GenerateWithTools is GenerateText that runs the functions the model calls and
// asks again until the model answers. Functions of one answer run one by one.
//
// tools replace the tools of the request; req itself is not changed. Every round is
// a new paid call. ctx covers all of them, and the timeout of the client covers each.
func (c *Client) GenerateWithTools(
	ctx context.Context, req *aipb.GenerateTextRequest, tools *Tools, opts ...grpc.CallOption,
) (*Answer, error) {
	req = proto.CloneOf(req)

	g := req.GetGeneration()
	if g == nil {
		g = &aipb.TextGeneration{}
		req.Generation = g
	}

	g.Tools = tools.definitions
	earlier := len(g.GetToolRounds())

	for {
		resp, err := c.GenerateText(ctx, req, opts...)
		if err != nil {
			return nil, err
		}

		answer := resp.GetResult()
		rounds := g.GetToolRounds()[earlier:]

		if !callsTools(answer) {
			return &Answer{TextResult: answer, Rounds: rounds}, nil
		}

		if len(rounds) >= tools.maxRounds {
			return nil, ErrToolRounds
		}

		round, err := c.runTools(ctx, tools, answer)
		if err != nil {
			return nil, err
		}

		g.ToolRounds = append(g.ToolRounds, round)
	}
}

// callsTools reports whether the calls of the answer are to be run. An answer that
// was cut may hold a call with a part of its arguments.
func callsTools(answer *aipb.TextResult) bool {
	reason := answer.GetFinishReason()
	cut := reason == aipb.FinishReason_FINISH_REASON_LENGTH || reason == aipb.FinishReason_FINISH_REASON_CONTENT_FILTER

	return !cut && len(answer.GetToolCalls()) > 0
}

func (c *Client) runTools(ctx context.Context, tools *Tools, answer *aipb.TextResult) (*aipb.ToolRound, error) {
	round := &aipb.ToolRound{Answer: answer}

	for _, call := range answer.GetToolCalls() {
		result, err := tools.Call(ctx, call)

		// The caller has left: do not run the rest and do not pay for one more call.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		if err != nil {
			c.logger.WarnCtx(ctx, "a function called by the model failed",
				logging.Str("tool", call.GetName()), logging.Err(err))
		}

		round.Results = append(round.Results, result)
	}

	return round, nil
}
