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
