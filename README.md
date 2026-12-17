# go-sns

Go client for SNS, appleby.cloud's push notification service. **Not AWS SNS.**

> **appleby.cloud** · Go SDK · `sns.v1` over Connect / gRPC

---

## Overview

Send push notifications and manage push tokens from a Go backend with an app-scoped
`sns_` server key. Built on the connect-go client generated in
[sns-proto](https://github.com/aidenappl/sns-proto).

```sh
go get github.com/aidenappl/go-sns
```

```go
client := sns.New(os.Getenv("SNS_API_KEY")) // https: the Connect protocol
// On the LAN, straight to sns-api over gRPC (h2c):
// client := sns.New(key, sns.WithBaseURL("http://10.15.10.218:8097"))

res, err := client.Send(ctx, sns.Message{
	Target: sns.ToUsers("user-1", "user-2"),
	Content: sns.Content{
		Title: "Expense added",
		Body:  "Sam added Dinner ($42)",
		URL:   "ledger://expenses/9",
		Media: sns.Image("https://cdn.example.com/receipt.jpg"),
		Actions: []sns.Action{
			sns.Button("view", "View").WithURL("ledger://expenses/9"),
			sns.DestructiveButton("delete", "Delete"),
		},
		ThreadKey: "group-3",
		Badge:     sns.IncrementBadge(1),
		IOS:       &sns.IOSOptions{InterruptionLevel: sns.InterruptionTimeSensitive},
	},
	IdempotencyKey: "expense-9-created", // optional; one is generated otherwise
})

// Tokens and users
info, err := client.Subscriptions.Upsert(ctx, sns.Subscription{Token: hexToken, ExternalID: "user-1"})
subs, err := client.Subscriptions.ListAll(ctx, sns.ListSubscriptionsOptions{ExternalID: "user-1"})
err = client.Subscriptions.Delete(ctx, hexToken) // logout
err = client.Users.Delete(ctx, "user-1")         // account deletion

// Never fail the write that caused a notification:
notifier := sns.NewNotifier(client)
notifier.Notify(ctx, msg) // returns at once; errors go to notifier.OnError
```

### Identity tokens for the device SDK

A device links its install to a user with an identity token the backend
signs (ES256, at most 10 minutes, single use). Make a key pair once,
register the public key in SNS under a kid, keep the private key secret:

```go
priv, pub, _ := sns.GenerateIdentityKey() // PKCS #8 / PKIX PEM
// POST /admin/v1/apps/{app}/identity-keys {"kid":"backend-1","public_key_pem":…}

signer, err := sns.NewIdentitySignerPEM("backend-1", priv)
token, err := signer.Sign(appID, "user-1", &sns.IdentityOptions{
	InstallID: installID, // optional: only this install may use it
})
// return token to the device; the SDK passes it to Identify
```

## Role in the appleby.cloud ecosystem

The server SDK for [SNS](https://github.com/aidenappl/sns-api) (Nexus APL-609). ledger-api
uses it first; any backend that sends push should.

## Tech stack

Go 1.26 · connect-go · sns-proto v0.1.0. No other dependencies.

## Getting started

### Prerequisites

Go 1.26. No Docker or network needed for the tests.

### Setup

```sh
git clone https://github.com/aidenappl/go-sns && cd go-sns && go test ./...
```

## Development

| Command | What it does |
|---|---|
| `dev check` | gofmt, vet and tests |
| `dev test` | `go test ./...` |
| `go test -race ./...` | what review expects |

Behaviour worth knowing:

- Calls retry on Unavailable, ResourceExhausted and network errors (3 attempts by
  default). `Send` reuses one idempotency key across retries, so it never sends twice.
- `Send` validates the message with the server's limits before sending
  (`*sns.ValidationError`; `sns.IsInvalid`).
- Server errors are `*sns.APIError` with an HTTP-style `Status` and the Connect `Code`.

In tests, depend on `sns.Sender` and use `snstest.New()` (a recorder), or run
`snstest.NewServer(t)` (an in-process SNS) and point a real client at it.

## Project structure

`sns.go` (client and transport), `subscriptions.go` (users and subscriptions), `types.go`,
`convert.go`, `validate.go`, `builders.go`, `notifier.go`, `legacy_onesignal.go`,
`snstest/`. See [AGENTS.md](AGENTS.md).

## Deployment

A library: nothing deploys. Callers bump their pin; releases are tags.

## Contributing & further reading

[AGENTS.md](AGENTS.md) has the conventions, the changes from v0.1.0 and the TODO list.
Related: [sns-api](https://github.com/aidenappl/sns-api),
[sns-proto](https://github.com/aidenappl/sns-proto),
[sns-mcp](https://github.com/aidenappl/sns-mcp).
