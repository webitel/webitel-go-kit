# ai

Client of AI Hub (`webitel-ai-hub`): `InferenceService` and `SessionService` of
[`webitel.ai.v1`](https://buf.build/webitel/ai).

```go
client, err := ai.Dial(discovery, grpcclient.Config{})
if err != nil {
    return err
}
defer client.Close()

resp, err := client.GenerateText(ctx, &aipb.GenerateTextRequest{Generation: generation})
```

## Functions

`GenerateWithTools` lets the model call Go functions and repeats the request until the model answers:

```go
type forecastArgs struct {
    City string `json:"city" jsonschema:"Name of the city, for example Lviv"`
    Unit string `json:"unit,omitempty" jsonschema:"Unit of the temperature"`
    Days int    `json:"days,omitempty" jsonschema:"Days of the forecast"`
}

tools, err := ai.NewTools(
    ai.NewTool("get_weather", "Weather forecast for a city.",
        func(ctx context.Context, in forecastArgs) (Forecast, error) { ... },
        ai.WithEnum("unit", "celsius", "fahrenheit"),
        ai.WithRange("days", 1, 7)),
)

answer, err := client.GenerateWithTools(ctx, req, tools)
fmt.Println(answer.GetText(), len(answer.Rounds))
```

- **Arguments** are described to the model by the struct: the type of a field, its `json` name and its description in
  the `jsonschema` tag. A field without `omitempty` or `omitzero` is required. `WithEnum` and `WithRange` narrow the
  values; a wrong field name in them is an error of `NewTools`.
- **UUID and time** fields are strings for the model. A type with its own `UnmarshalJSON` needs `NewToolWithSchema`.
- **Check the input anyway.** A model may break the schema, and Cohere does not support ranges in it.
- **Arguments known only at run time**, or rules that a struct can't express: `NewToolWithSchema` takes a ready JSON
  Schema, and the function takes `map[string]any` or `json.RawMessage`.
- **Errors.** A failed or unknown function does not stop the call: the model gets `{"error": "..."}` and answers
  without it. It sees the text only of an error from `pkg/errors` about the call, such as `InvalidArgument` or
  `NotFound`; any other error is logged and stays inside.
- **Limit.** After 5 rounds without an answer the call returns `ai.ErrToolRounds`; `tools.WithMaxRounds(n)` changes it.
  Every round is a new paid call.
- **Without the loop.** `tools.Definitions()` and `tools.Call(ctx, call)` do the same for code that runs its own loop.

## Voice

`OpenVoice` starts a conversation of a call with a realtime model and runs the same functions:

```go
session, err := client.OpenVoice(ctx, &aipb.VoiceSetup{
    Profile:          profile,
    UsageContext:     &aipb.UsageContext{Source: "my_service.voice"},
    StartMessage:     "Greet the customer.",
    ReturnTranscript: true,
}, ai.Handlers{Tools: tools, Timers: timers})
if err != nil {
    return err
}
defer session.Close()

// FreeSWITCH brings the audio to session.Connection() and names session.DialogID().

for {
    event, err := session.Next()
    if errors.Is(err, io.EOF) {
        return nil // the conversation is over
    }
    if err != nil {
        return err
    }
    ...
}
```

- **Audio** does not pass through the client. `session.Connection()` is the address of the instance that holds the
  session, and it waits 30 seconds for the audio stream.
- **Events.** An event is a phrase, a timer that has fired, a function call or its result. Read `Next` until an error,
  even if the events are of no interest: the conversation waits for the reader.
- **Functions** run at once, next to each other, so they must be safe for concurrent use. Their context ends with the
  conversation. There is no limit of rounds.
- **Slow functions.** The model is silent until a function returns. `tool.InBackground(when)` lets it go on talking,
  and `when` says what it does with the result: `TOOL_SCHEDULING_INTERRUPT` breaks off its speech,
  `TOOL_SCHEDULING_WHEN_IDLE` waits for a pause, `TOOL_SCHEDULING_SILENT` only remembers it. Timers wait for such a
  function too. AI Hub passes only the data, so the description says what to do with it, such as "When the result comes,
  tell the customer about it". A model that can't do it, such as Gemini 3.1, refuses the session with `InvalidArgument`.
- **The model ends the call** with a function that has `tool.ThenFinish()`: the model ends its speech and the session is
  over. If the function returns an error, the conversation goes on. The description decides when the model calls it:

  ```go
  ai.NewTool("end_call",
      "Ends the call; nothing else ends it. When the customer says goodbye or that there is nothing else, "+
          "say goodbye in one short sentence and call it in the same turn.",
      func(context.Context, struct{}) (string, error) { return "the call is over", nil },
  ).InBackground(aipb.ToolScheduling_TOOL_SCHEDULING_SILENT).ThenFinish()
  ```

  With a silent result the model says goodbye once; after an ordinary function it speaks again. A model that has no
  background functions, such as Gemini 3.1, needs the ordinary one. Repeat the rule in the instructions of the session:
  otherwise a model may answer the goodbye and leave the call open.
- **The end.** `session.Finish()` lets the model finish what it is saying; `session.Close()` breaks off at once.
  An error of `Next` other than `io.EOF` means that the conversation broke.

### Silence

A timer starts when the model stops speaking and calls a function if the person says nothing. The function returns an
instruction for the model:

```go
timers, err := ai.NewTimers(ai.NewTimer("silence", 10*time.Second,
    func(ctx context.Context, fired ai.FiredTimer) (ai.TimerReply, error) {
        if fired.Count > 2 {
            return ai.TimerReply{Say: "Say goodbye.", Finish: true}, nil
        }
        return ai.TimerReply{Say: "Ask whether the customer is still there."}, nil
    }))
```

- **`Count`** is how many times in a row the timer has fired. It starts anew when the person speaks.
- **`Finish`** ends the conversation after the model has said the last words. An empty reply does nothing, and then the
  timer does not start again until the next turn of the model.
- **Several timers** run side by side. Every turn of the model starts all of them anew, also a turn about the silence.
- **Too late.** If the person speaks while the function is running, its reply is dropped.
- **Errors** of the function go to the log, and the conversation goes on.
- `Next` still returns an event for a timer that has fired; there is nothing to answer.

## Behaviour

- **Token.** AI Hub takes the domain from the access token: put `x-webitel-access` into the outgoing
  metadata, or forward the incoming one with `ai.WithClientOptions(grpcclient.WithForwardedToken("x-webitel-access"))`,
  which needs TLS.
- **Timeout.** A unary call without a deadline gets 310 seconds, a little more than AI Hub waits for a provider.
  Set a deadline of your own where a person waits.
- **No retries.** A repeated call is a new paid call to the provider. AI Hub itself passes a failed call to the
  fallback profile.
- **Speech.** `client.Speak` gives `SynthesizeSpeech` as an `io.ReadCloser` with the audio format.
- **Errors** are `pkg/errors` with the id of AI Hub, for example `ai_hub.provider.quota_exceeded`.

A program must have one copy of the `webitel.ai.v1` code. A service that generates `ai/v1` or `general.proto`
itself has to switch to the registry modules first, or it panics at the start.

For fx see [`ai/fx`](fx).
