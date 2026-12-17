# go-sns

> **This is not AWS SNS.** go-sns is the Go client for SNS, appleby.cloud's
> self-hosted push notification service (sns-api.appleby.cloud). It has nothing
> to do with Amazon's Simple Notification Service or the AWS SDK.

## 1. What this repo is

The Go client that app backends (ledger-api first, Trailblaze services later) use to send
push notifications and manage push tokens through SNS. It owns the client side of the
`sns.v1` contract: transport choice, auth, retries, client-side validation, message
builders, a fire-and-forget notifier and a test fake. It does not own the contract (that
is `aidenappl/sns-proto`) or any server logic (`aidenappl/sns-api`). Plan: Nexus project
**APL-609**; this client is **APL-612**.

## 2. Stack & dependencies

- Go 1.26 (`go.mod`), library only, no `main`.
- `github.com/aidenappl/sns-proto` **v0.1.0**: generated `sns.v1` messages and the
  connect-go clients (`gen/go/sns/v1`, `snsv1connect`).
- `connectrpc.com/connect` v1.21.1, `google.golang.org/protobuf` (pulled in by sns-proto).
- Everything else is the standard library. Keep it that way: every backend imports this.

## 3. Project structure

```text
sns.go               Client, options, transport choice, Send/GetMessage, v0 wrappers,
                     auth + retry interceptors, APIError and Connect→HTTP status mapping
subscriptions.go     UsersClient (Delete) and SubscriptionsClient (Upsert, BatchUpsert,
                     Get, List, ListAll, Delete)
types.go             Public types and the typed enums (Platform, Provider, TokenKind, …)
convert.go           go-sns types ↔ sns.v1 proto messages and enums
validate.go          Client-side validation with the server's limits (ValidationError)
builders.go          Image/GIF/Audio/Video, Button + variants, From (sender), TTL
notifier.go          Notifier: background sends that never fail the caller
identity.go          IdentitySigner: ES256 identity tokens for the device SDK's Identify
                     (APL-612), GenerateIdentityKey, ParseIdentityPrivateKey
legacy_onesignal.go  REST fallback for subscriptions carrying a OneSignal id (APL-662)
snstest/recorder.go  Recorder: a fake sns.Sender
snstest/server.go    Server: an in-process sns.v1 server (Connect, gRPC h2c, gRPC-Web)
                     plus the two REST routes the OneSignal fallback uses
sns_test.go          Tests (package sns_test), against snstest.Server
identity_test.go     Identity tokens checked by a port of sns-api's verifier
```

## 4. Running, building & testing

```sh
dev check            # gofmt -w -s . && go vet ./... && go test ./...
go test -race ./...  # what review expects
```

No Docker, no network, no secrets: tests run against `snstest.Server` in process, on both
transports (gRPC over h2c and Connect over HTTPS).

CI (`.github/workflows/ci.yml`, on every PR into `main` and every push to `main`) runs
`gofmt -s -l`, `go mod tidy -diff`, `go vet ./...` and `go test -race ./...` on
`ubuntu-latest`. It stays GitHub-hosted: the repo is public, and fork pull requests must never
reach the estate's self-hosted runners.

## 5. How code is written here

- **Transport.** `New` picks the protocol from the base URL: `http://` → native gRPC over
  cleartext HTTP/2 with prior knowledge (h2c), which is how LAN callers reach sns-api
  directly (e.g. `http://10.15.10.218:8097`); `https://` → the Connect protocol, because
  Cloudflare speaks HTTP/1.1 to the origin. `WithProtocol` overrides it. A caller-supplied
  `WithHTTPClient` for an `http://` URL must speak h2c itself.
- **Auth.** Every call carries `Authorization: Bearer <sns_ key>` and
  `User-Agent: go-sns/<Version>` (interceptor). Never log the key or a device token.
- **Retries.** A unary interceptor retries `Unavailable`, `ResourceExhausted`, `Aborted`,
  `Internal` and status-less network failures, `WithAttempts` times (default 3), backing
  off 400 ms, 800 ms, …. It reuses the request, so `Send`'s idempotency key (the caller's,
  or one generated per `Send` call) is the same on every attempt.
- **Errors.** Connect errors become `*APIError{Status, Code, Message}`, where `Status` is
  the HTTP status REST would have answered (NotFound → 404), so v0 checks like
  `IsNotFound` keep working. Client-side refusals are `*ValidationError` (`IsInvalid`
  matches both). Deletes treat NotFound as success.
- **Enums** are typed strings in REST spelling (`"ios"`, `"time-sensitive"`); `convert.go`
  maps them to proto enums by name. An unknown value is an error, never a silent
  UNSPECIFIED.
- **Validation** mirrors `sns-api structs.Content.Validate` and `Target.Validate`. When the
  server's rules change, change `validate.go` in step. The server stays the authority; the
  rendered payload size (4 KB on APNs) is only checked there.
- **Message shape.** `Content` is the platform-neutral core plus per-platform blocks
  (`IOS` today). Android and Web go in as new `*AndroidOptions` / `*WebOptions` fields
  beside `IOS`; never reshape the core.
- **Types follow the contract.** Add a field to sns-proto first, then here. Never remove one.

## 6. Domain & architecture

`Client` → `snsv1connect.{Messages,Subscriptions,Users}ServiceClient` → sns-api, which
authenticates the `sns_` key to one app and runs the same services/ operation as its REST
twin. What sns-api serves over sns.v1 today: MessagesService `SendMessage`/`GetMessage`;
SubscriptionsService `RegisterSubscription`, `BatchRegisterSubscriptions`,
`GetSubscription`, `ListSubscriptions` (by external id only), `DeleteSubscription`;
UsersService `DeleteUser`. Everything else answers Unimplemented.

`Notifier` wraps any `Sender` and sends on a goroutine detached from the request's
cancellation (with a 15 s timeout), reporting failures to `OnError` (default: a slog warn
without user data). It never returns an error to the caller.

### OneSignal fallback — remove with APL-662 (OneSignal deletion)

sns.v1 deliberately has no `onesignal_id`: OneSignal is going away and must not enter the
public contract. sns-api's REST `PUT /v1/subscriptions` and `POST /v1/subscriptions/batch`
still store the link, so a `Subscription` with `OneSignalID` set is registered over REST
(`legacy_onesignal.go`). `BatchUpsert` splits a batch: OneSignal rows over REST, the rest
over sns.v1, failures reported at the caller's indices in ascending order. On APL-662:
delete `legacy_onesignal.go`, `Subscription.OneSignalID`, the split in `BatchUpsert`, and
the REST routes in `snstest/server.go`.

### Changes from v0.1.0 (REST) — ledger-api builds unchanged

Every v0.1.0 export still exists: `New`, `WithBaseURL`, `WithHTTPClient`, `WithAttempts`,
`Send`, `GetMessage`, `RegisterSubscription(s)`, `GetSubscription`, `DeleteSubscription`,
`DeleteUser`, `ListUserSubscriptions`, `APIError`, `IsNotFound`, `Sender`, `snstest.Recorder`.
Source-level differences a caller can notice:

- **String fields became typed strings** (`Content.Priority`, `Content.Kind`,
  `Media.Type`, `Action.Type`, `IOSOptions.InterruptionLevel`, `Subscription.Platform`,
  `.Environment`, `.PayloadFormat`, `SubscriptionInfo.Platform`, `.Provider`,
  `.Environment`, `.Status`). Constants and string literals still compile; assigning a
  `string` *variable* needs a conversion (`sns.Platform(p)`).
- `KindAlert`, `KindBackground`, `PriorityHigh`, `PriorityNormal` are typed constants.
- `BatchResult.Failed` is `[]BatchFailure` (it was an anonymous struct slice with the same
  fields).
- `MessageReport.Deliveries` is always empty: sns.v1 has no per-delivery listing yet
  (ListDeliveries is Unimplemented). `Counts` has `queued`, `sending`, `sent`, `failed`.
- `Send` now validates client-side first (`WithoutValidation` turns it off), so some bad
  messages fail before the network with `*ValidationError` instead of a 400 `*APIError`.
- `GetSubscription`/`DeleteSubscription` send a UUID-shaped ref as the id and anything else
  as the token (sns-api treats both the same today).
- `Version` is `0.2.0` (User-Agent only; no tag yet).

### TODO — waits on sns-api (out of scope for APL-612's first slice)

- `WatchMessage` (streaming delivery progress)
- `Outcomes.Track` (server-side conversions by external id)
- Analytics reads (message and app)
- `Users.Get` (profile, engagement, reachability, devices) and `Users.Export`
- `Subscriptions` Import / Export
- `webhook.Verify` (SNS webhook signatures: timestamp tolerance, constant-time compare)
- a `DryRun` option
- `EventType` constants (with the events API)
- `Content.Sender` renders: the field and `From` exist, but sns-api answers
  InvalidArgument when it is set

### Identity tokens (APL-612)

`IdentitySigner` makes the token an app's backend hands a device so the SNS
device SDK's `Identify` can link the install to a user. The format is
sns-api's (AGENTS.md "Device API" there): compact JWS, header
`{"alg":"ES256","kid":…,"typ":"JWT"}`, claims `aud` (app id), `sub`
(external id, 1-255), `iat`, `exp` (exp - iat ≤ 600 s; default 300 s),
`jti` (random 16 bytes hex unless `IdentityOptions.JTI`; single use per
app), optional `install_id` (a UUID, lowercased). Signature is P-256 SHA-256
in JOSE form (r ‖ s, 64 bytes). Keys must be P-256 (others are refused);
`kid` 1-64 of `[A-Za-z0-9._-]`. PEM keys: PKCS #8 or SEC 1.
`GenerateIdentityKey` returns a private PKCS #8 PEM and the public PKIX PEM
to register (`POST /admin/v1/apps/{app}/identity-keys`). Standard library
only. `identity_test.go` ports sns-api's verifier (96fceb68,
`services/identitytoken.service.go`): change both together if the format
moves.

## 7. Ecosystem & related repos

- `aidenappl/sns-proto`: the `sns.v1` contract and generated clients this builds on.
- `aidenappl/sns-api`: the server (REST + Connect/gRPC/gRPC-Web on one port, h2c on the LAN).
- `aidenappl/sns-mcp`: the agent-facing MCP server for SNS.
- Callers: `ledger-api` (pins a go-sns commit; mirrors push tokens and sends through
  `sns.Sender`).

## 8. Operations

A library: nothing deploys when it merges. Callers pick up a change by bumping their
pin. Releases are tags (`vX.Y.Z`) and are Aiden's call.

## 9. Rules & guardrails

- Not AWS SNS: never add AWS SDK dependencies or naming.
- Never log the server key, device tokens or message content (user data).
- Never remove an exported name or field without listing it under *Changes* above.
- Keep validation in step with sns-api; don't invent limits the server doesn't have.
- Keep the OneSignal fallback confined to `legacy_onesignal.go`.

### Nexus

Work for this repo lives in Nexus namespace `appleby`, tag `repo:go-sns`. Check it before
starting; record pain points and follow-ups there.

## 10. Verification

```sh
gofmt -l .            # prints nothing
go vet ./...
go test -race ./...
```

Before changing an exported API, also build ledger-api against the branch
(`replace github.com/aidenappl/go-sns => <worktree>` in a scratch modfile).

## 11. Keeping this file updated

Any change to structure, dependencies, the transport, exported API or the supported RPC set
updates this file in the same change, including *Changes from v0.1.0* and the TODO list.
