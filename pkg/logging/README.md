# pkg/logging

Structured logger for Webitel services on the OpenTelemetry Logs API. It depends only on the OpenTelemetry API modules (`otel`, `otel/log`, `contrib/bridges/otelslog`); the SDK and exporters are set up by `infra/otel/sdk`.

Requires Go 1.26 or newer (OpenTelemetry v1.47.0).

## Usage

```go
log := logging.New(logging.WithComponent("engine.dialer"))

log.InfoCtx(ctx, "user authenticated",
	logging.Str("user.id", id),
	logging.Str("phone", u.Phone).PII(),
	logging.Str("api_token", tok).Secret(),
)

log.ErrorCtx(ctx, "relay stalled",
	logging.Ev(relayFailed),
	logging.Err(err),
)
```

- Only context methods exist. Pass the request `ctx`: the SDK takes `trace_id`/`span_id` from it, and baggage processors read it.
- Arguments are typed `Field` values. `Any`, `Map` and `Attr` are the explicit escapes for untyped values; they resolve `slog.LogValuer` at any depth.
- `Ev(e)` (here `relayFailed` is any `logging.Event`) makes the record an OpenTelemetry event (`EventName` set). `Emit(ctx, e)` is `InfoCtx(ctx, "", Ev(e))`. Event types come from the generated semantic conventions packages, or implement `Event` by hand.
- `Err(err)` records the group `error` (`type`, `message`, values from `LogValue()` along the chain, `chain`) and sets `Record.Err`.
- `With` fields are rendered for every record, so sensitivity follows the current `redact` policy.
- `Component` is the instrumentation scope name. Use constants only: `<service>.<subsystem>` for application code, the framework name for adapters. Default scope: the module import path.
- The level filter is `LevelHandler` with `WithLevel` (use `*slog.LevelVar` to change it at run time). `OTEL_LOG_LEVEL` does not filter application records.
- `Level` maps 1:1 to the OpenTelemetry severity: `Level.Severity()` and `LevelOf(log.Severity)` convert both ways, and `String()` gives the same `NAME[+N]` text (`INFO+2`).

## Startup

`New` uses `otel.GetLoggerProvider()` by default. A logger created before `infra/otel/sdk.Configure` starts emitting once the provider is installed, but records written before that are dropped. For the earliest phase use `logging.Bootstrap()`: text on stderr, events degrade to an `event.name` attribute.

## Sensitive data

Package `redact` holds the classes and the process policy:

```go
redact.SetPolicy(redact.Policy{Salt: salt})
```

| Class | Recorded as | Without policy |
| --- | --- | --- |
| `.PII()` | `pii:` + 32 hex chars (HMAC-SHA256, 16 bytes) | dropped |
| `.Secret()` | `set` / `empty`, or dropped with `SecretMode: redact.Drop` | `set` / `empty` |

Without a policy or a salt, PII values are dropped and one warning goes to stderr. Pseudonyms are still personal data under GDPR. Domain types can implement `LogValue()` with `redact.Map`/`redact.Value` and `String()` with `redact.Render`. `RedactValue` renders an `attribute.Value` with the same rules as `.PII()`/`.Secret()` fields, for code that sees attributes outside the facade. `redact.Rendered` guesses from its form whether a string is already rendered for a class. `Render` uses the same guess and returns such a string as is, so rendering a value twice is safe; a raw value of that form (`set`, `empty`, `pii:` and 32 hex characters) is kept as well.

### Personal data in bodies and SQL

Tag the fields of a struct and log it with `redact.Struct`:

```go
type Member struct {
	ID        int64             `json:"id"`
	Name      string            `json:"name" redact:"pii"`
	Phone     string            `json:"phone" redact:"pii"`
	Pin       int               `json:"pin" redact:"secret"`
	Variables map[string]string `json:"variables" redact:"pii"`
}

log.DebugCtx(ctx, "publish", logging.Any("body", redact.Struct(member)))
// {"id":5501,"name":"str(4)","phone":"38******4567","pin":"***","variables":{"city":"str(4)"}}
```

For a raw body list the fields in `redact.JSON`, for printed SQL arguments use `redact.ArgsText`:

```go
log.DebugCtx(ctx, "received", logging.Any("body", redact.JSON(body, "name", "phone", "variables")))

log.DebugCtx(ctx, "query", logging.Str("args", redact.ArgsText(`1:"bob@example.com" 2:5`)))
// 1:"***@example.com" 2:5
```

Fields named like secrets (`token`, `password`, `authorization`, see `redact/names.go`) are hidden without a tag or a key. Numbers stay, so a phone in a numeric field is visible.

`redact.String` hides secrets in any text: JSON fields with these names, passwords and tokens in URLs, passwords in PostgreSQL and MySQL connection strings, JWTs, `Bearer` and `Basic` credentials.

### Wrapping another logger

`redact.Scope` masks every message and field of a logger, and the values that become known at run time:

```go
var scope redact.Scope
scope.Hide(redact.ClassSecret, password)

call := scope.Child() // for a derived logger: hides also what scope hides
call.Text("login with " + password)     // login with ***56d976
call.Attr("headers", req.Header)        // {"Authorization":["Bearer ***"]}
```

`Policy.Off` turns off the masking by field name and format in a scope. Values given to `Hide` and tagged fields stay hidden.

## Compatibility surface

`Slog()` returns a `*slog.Logger` over the same handler for third-party code and `slog.SetDefault`. Its `...any` arguments go through otelslog reflection and are not redacted by this package.

## Testing

`logtest.NewRecorder()` is a `log.LoggerProvider` that keeps records in memory:

```go
rec := logtest.NewRecorder()
l := logging.New(logging.WithProvider(rec))
l.InfoCtx(ctx, "hello", logging.Int("n", 1))
r := rec.Records()[0] // r.Severity(), r.EventName(), r.Attributes(), r.Scope.Name
```

## Value conversion

Both emit paths convert fields with the same rules: `time.Time` becomes Unix nanoseconds, `time.Duration` nanoseconds, `uint64` above `math.MaxInt64` a decimal string; maps become attribute maps; `[]string`, `[]bool`, `[]int`, `[]int64`, `[]float64` keep their typed slice kind. `AttrToKeyValue` and `KeyValueToAttr` expose the same conversion.
