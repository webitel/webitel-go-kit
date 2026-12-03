# pkg/obscureid

Opaque public IDs for entities whose primary keys are sequential integers.

A public API that returns `"id": "1042"` lets any caller try `1041`, `1043`, …
`obscureid` turns the integer into a 24-character string that cannot be guessed
or derived from a neighbouring ID without the key, is bound to the entity kind
and the tenant, and decodes back to the integer at the edge of the service:

```
1042  ──Encode(KindFile, domain 1)──►  "<24 URL-safe characters>"  ──Decode──►  1042
```

Databases, internal gRPC, events and logs keep the integers. No migration, no
lookup table, no dependencies beyond the standard library: the conversion is a
single AES block operation (under 100 ns).

It does not replace authorization. Every handler still checks that the caller
may access the row; `obscureid` only removes the ability to enumerate rows.

## Usage

```go
// Once at startup; share the codec.
codec, err := obscureid.FromEnv()
if err != nil {
    return err
}
slog.Info("public ID keys", "fingerprint", codec.Fingerprint())

// Response mapper: integers → public IDs, one error check per response.
// Encode with the row's own domain, never the caller's: an admin reading
// another tenant's row must get the same ID that tenant gets.
ids := codec.Scope(row.DomainID)
out.Id = ids.Encode(obscureid.KindFile, row.ID)
out.ParentId = ids.Encode(obscureid.KindFile, row.ParentID) // 0 → ""
if err := ids.Err(); err != nil {
    return nil, err
}

// Request handler: public ID → integer, checked against the tenant the
// request is scoped to.
id, err := codec.Decode(obscureid.KindFile, session.DomainID, req.GetId())
if err != nil {
    // Every Decode error is ErrInvalid: answer exactly like a missing row.
    return nil, status.Error(codes.NotFound, "file not found")
}
```

- Every `Decode` error matches `ErrInvalid` (check with `errors.Is`, never
  `==`), for anything that is not an ID of that kind in that domain: empty,
  malformed, made up without the key, another tenant's, another kind's, or
  sealed with a key the codec does not have.
  Answer it exactly like a missing row. Every such error has the same text, so
  even a handler that echoes `err.Error()` reveals nothing. `Encode` errors
  mean invalid input (negative ID, zero kind, domain out of range): a server
  fault (Internal).
- In a list filter (`?id=a,b,c`), an invalid ID matches nothing: drop it and
  return what the valid ones match, the same as for a deleted row.
- `Encode(kind, domain, 0)` returns `""`. For an optional reference use
  `DecodeOptional`, which maps `""` back to `0`. Never use it for a required
  ID: a `0` that reaches a query as "no filter" widens the query.
- An API that serves rows of several domains (an admin reading another
  tenant's row with the ID that tenant sees) cannot pass one domain to
  `Decode`. Use `DecodeAnyDomain`, then check that the caller may access the
  returned domain before looking the row up by (domain, id).
- `DecodeAnyDomain(kind, id)` returns the domain stored in the ID, for such
  APIs and for code that has no tenant to scope the request to yet (e.g. the
  tenant of an anonymous link). **It grants no access.** A
  public ID never expires, cannot be revoked per entity and is seen by everyone
  who can list the entity, so serving a row because `DecodeAnyDomain`
  succeeded turns every ID ever shown into a permanent public link. Anonymous
  access needs its own expiring or revocable token (`pkg/presign`) or a
  per-row sharing check. It also checks less: a random string passes with
  probability about 2⁻³³ per attempt (`Decode`: 2⁻⁶⁵) and yields a random
  (domain, id) pair that practically never exists — rate-limit such endpoints.

## Keys

A key is an ID (1..65535, stored in every public ID) and a secret of at least
32 random bytes. The first key is the primary and seals new IDs; every key in
the list decodes.

```
2:<base64 secret>,1:<base64 secret>
```

Entries are separated by commas or whitespace; the secret is standard base64
on one line, e.g. from `openssl rand -base64 32` (longer openssl output wraps
at 64 characters and must be joined).

| Source | |
|---|---|
| `OBSCUREID_KEYS` | the keys inline |
| `OBSCUREID_KEYS_FILE` | a file with the keys, e.g. a mounted secret |

`FromEnv` reads one of them (setting both is an error). Services with their own
config call `ParseKeys` on the configured string, or `NewKey` per key, and pass
the result to `New`. A `Key` prints as `[2]<redacted>` with fmt value verbs and
in slog, marshals to `{}`, and shows at most its ID and a function address
otherwise (e.g. in another struct's unexported field), so its secret never
reaches a log or a JSON dump.

- **Secrets are random, at least 32 bytes**; shorter ones are rejected. Every
  ID a client holds lets it test guessed keys offline, so a memorable phrase is
  breakable. Each environment (dev, stage, every production installation) has
  its own keys.
- **Every service that exchanges public IDs must use the same keys**: an ID
  issued by one service is decoded by another.
- **A key ID never gets a different secret.** A new secret always gets a new
  key ID; otherwise hosts with the old and the new secret issue and accept
  different IDs under the same key ID.
- **Removing** a key invalidates every ID sealed with it, including links and
  IDs stored by clients.
- Keys are read once, when the codec is built. A key change takes effect when
  the service restarts.

### Rotation

Rotation changes the public ID of every entity, so rotate only when a key is
compromised, not on a schedule. Rotate in two phases:

1. **Stage**: add the new key *after* the primary — `1:<old>,2:<new>` — and
   restart every service. All hosts now decode IDs under key 2 while still
   encoding with key 1. Before promoting, check that every instance logs the
   same `Fingerprint()` (it covers all keys, so a host that missed this step
   stands out).
2. **Promote**: move the new key first — `2:<new>,1:<old>` — and restart again.
   New IDs use key 2; IDs under key 1 keep decoding as long as key 1 stays in
   the list.

Promoting in one step makes hosts that have not restarted yet reject the new
IDs (NotFound) until they do.

### Diagnostics

Failures reach clients only as NotFound, so check them from the server side:

- `Codec.Fingerprint()` returns every configured key ID with a short
  fingerprint that does not reveal its secret, primary first
  (`2:1a2b3c4d,1:5e6f7a8b`). Log it at startup: hosts that issue and accept the
  same IDs report the same string.
- `errors.Is(err, obscureid.ErrUnknownKey)` — the ID names a key this host does
  not have. Most random input does too, so to find a host that missed a
  rotation compare `Fingerprint()` across hosts instead.
  `errors.Is(err, obscureid.ErrMismatch)` — a genuine ID of another kind or
  tenant. Both also match `ErrInvalid`; use them for logs and metrics, never to
  change the response.

## Format

```
base64url( kid uint16 || AES-128( kind uint16 || 0x0000 || domain uint32 || id uint64 ) )
```

All integers big-endian. 18 bytes → 24 URL-safe characters, no padding. The
AES key is derived from the secret with HKDF-SHA256 (info
`webitel.obscureid.v1.aes128` followed by the key ID as `uint16`), so one secret
reused under two key IDs still gives two unrelated keys.
`TestEncode_KnownVector` pins the format: changing the layout or the info
string changes every public ID already handed out. `TestFingerprint_KnownVector`
pins the fingerprint, which hosts on different library versions compare.

## Kinds

`Kind` values are part of the format and shared by all services. Add new kinds
at the end of the list in `kind.go`; never renumber or reuse one.

## Migrating an API

1. **The field type changes, and that is a breaking change.** `int64 id` →
   `string id` changes the gRPC wire type (`buf breaking` fails), so internal
   callers of the same proto break too, and every such caller needs the keys.
   A client that sends a JSON number (`"id": 42`) gets a 400 from protojson.
   One that sends the old ID as a JSON string (`"id": "42"`, how `int64` is
   already serialized) passes protojson but gets NotFound, unless the API
   decodes with a legacy codec (step 3). Prefer a new string field or a new
   API version over changing the type in place.
2. Encode in response mappers, decode in request handlers; keep integers
   everywhere else.
3. If clients stored old integer IDs, accept them for a fixed transition period
   with a second codec, used only by the APIs that need it, and count what it
   still accepts:

   ```go
   legacy, err := obscureid.FromEnv(obscureid.WithLegacyDecimal(func(kind obscureid.Kind, domainID int64) {
       legacyIDs.WithLabelValues(strconv.Itoa(int(kind))).Inc()
   }))
   ```

   It accepts `"42"` without kind or domain checks and keeps enumeration
   possible, so remove it when the counter stays at zero.
4. **Services that expose `etag`** (`pkg/etag`: cases, contacts, knowledge
   base, WFM): an etag carries the integer ID in a public, keyless encoding, and
   `etag.EtagOrId` accepts it as input. Converting `id` alone leaves the etag
   enumerable; the etag must be converted too before such an API counts as
   migrated.
