# go-sns

> **This is not AWS SNS.** go-sns is the Go client for SNS, appleby.cloud's
> self-hosted push notification service (sns-api.appleby.cloud). It has nothing
> to do with Amazon's Simple Notification Service or the AWS SDK.

Server code lives in `aidenappl/sns-api`; plan in Nexus project **APL-609**
(this client: APL-612; v0 cutover: APL-640).

- Standard library only. Keep it that way: every backend in the estate imports it.
- `Client` wraps `/v1` with an app-scoped `sns_` server key. `Send` always sends
  an `Idempotency-Key` (generated when the caller gives none), which is what
  makes its retries safe.
- `Sender` is the interface callers depend on; `snstest.Recorder` fakes it.
- Types mirror sns-api's `structs.Content`/`Target`. Add a field there first,
  then here. Never remove one: older servers ignore unknown fields, but a
  missing field silently drops data.
- Never log the server key or device tokens.

`dev check` runs gofmt, vet and tests.
