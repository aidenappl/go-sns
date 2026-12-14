# go-sns

Go client for SNS, appleby.cloud's push notification service. **Not AWS SNS.**

```sh
go get github.com/aidenappl/go-sns
```

```go
client := sns.New(os.Getenv("SNS_API_KEY")) // an sns_ server key

res, err := client.Send(ctx, sns.Message{
	Target: sns.ToUsers("user-1", "user-2"),
	Content: sns.Content{
		Title:   "Expense added",
		Body:    "Sam added Dinner ($42)",
		URL:     "ledger://expenses/9",
		Media:   &sns.Media{Type: "image", URL: "https://cdn.example.com/receipt.jpg"},
		Actions: []sns.Action{{ID: "confirm", Title: "Confirm"}},
		Badge:   sns.IncrementBadge(1),
	},
	IdempotencyKey: "expense-9-created", // optional; one is generated otherwise
})

// Tokens
id, err := client.RegisterSubscription(ctx, sns.Subscription{Token: hexToken, ExternalID: "user-1"})
err = client.DeleteSubscription(ctx, hexToken) // logout
err = client.DeleteUser(ctx, "user-1")          // account deletion
```

Requests retry on network errors, 429 and 5xx (3 attempts by default), always
with one Idempotency-Key, so a retried send never sends twice.

In tests, depend on `sns.Sender` and use `snstest.New()`.
