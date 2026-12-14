// Package sns is the Go client for SNS, appleby.cloud's push notification
// service (sns-api.appleby.cloud). Not AWS SNS.
//
//	client := sns.New(os.Getenv("SNS_API_KEY"))
//	res, err := client.Send(ctx, sns.Message{
//		Target:  sns.ToUsers("user-1"),
//		Content: sns.Content{Title: "Expense added", Body: "Sam added Dinner", URL: "ledger://expenses/9"},
//	})
package sns

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// DefaultBaseURL is the production API.
const DefaultBaseURL = "https://sns-api.appleby.cloud"

// Version is reported in the User-Agent.
const Version = "0.1.0"

// Sender is what most callers need. *Client implements it; snstest.Recorder
// implements it for tests.
type Sender interface {
	Send(ctx context.Context, m Message) (*SendResult, error)
}

// Client calls the SNS API with an app-scoped sns_ server key.
type Client struct {
	baseURL  string
	key      string
	http     *http.Client
	attempts int
}

type Option func(*Client)

// WithBaseURL points the client somewhere other than production.
func WithBaseURL(u string) Option { return func(c *Client) { c.baseURL = u } }

// WithHTTPClient replaces the HTTP client (default: 10 s timeout).
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.http = h } }

// WithAttempts sets how many times a request is tried on network errors,
// 429 and 5xx (default 3). Every request is safe to retry.
func WithAttempts(n int) Option {
	return func(c *Client) {
		if n > 0 {
			c.attempts = n
		}
	}
}

// New builds a client. key is an sns_ server key.
func New(key string, opts ...Option) *Client {
	c := &Client{baseURL: DefaultBaseURL, key: key, http: &http.Client{Timeout: 10 * time.Second}, attempts: 3}
	for _, o := range opts {
		o(c)
	}
	return c
}

// APIError is a non-2xx answer from SNS.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("sns: %d %s", e.Status, e.Message) }

// IsNotFound reports whether err is SNS's 404.
func IsNotFound(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// Send queues a message. Retries reuse one Idempotency-Key, so a retried
// request never sends twice.
func (c *Client) Send(ctx context.Context, m Message) (*SendResult, error) {
	key := m.IdempotencyKey
	if key == "" {
		key = newID()
	}
	var out SendResult
	err := c.do(ctx, http.MethodPost, "/v1/messages", m, &out, map[string]string{"Idempotency-Key": key})
	return &out, err
}

// GetMessage reports a message's delivery counts and its first deliveries.
func (c *Client) GetMessage(ctx context.Context, id string) (*MessageReport, error) {
	var out MessageReport
	err := c.do(ctx, http.MethodGet, "/v1/messages/"+url.PathEscape(id), nil, &out, nil)
	return &out, err
}

// RegisterSubscription upserts a push token. Registering the same token again
// updates it (and reactivates it if SNS had marked it invalid).
func (c *Client) RegisterSubscription(ctx context.Context, s Subscription) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	err := c.do(ctx, http.MethodPut, "/v1/subscriptions", s, &out, nil)
	return out.ID, err
}

// RegisterSubscriptions upserts up to 1,000 tokens (backfills).
func (c *Client) RegisterSubscriptions(ctx context.Context, subs []Subscription) (*BatchResult, error) {
	var out BatchResult
	err := c.do(ctx, http.MethodPost, "/v1/subscriptions/batch", map[string]any{"subscriptions": subs}, &out, nil)
	return &out, err
}

// GetSubscription looks a subscription up by its id or raw token.
func (c *Client) GetSubscription(ctx context.Context, idOrToken string) (*SubscriptionInfo, error) {
	var out SubscriptionInfo
	err := c.do(ctx, http.MethodGet, "/v1/subscriptions/"+url.PathEscape(idOrToken), nil, &out, nil)
	return &out, err
}

// DeleteSubscription removes a subscription by id or raw token (logout).
// A subscription that doesn't exist is not an error.
func (c *Client) DeleteSubscription(ctx context.Context, idOrToken string) error {
	err := c.do(ctx, http.MethodDelete, "/v1/subscriptions/"+url.PathEscape(idOrToken), nil, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// DeleteUser removes a user with their devices and subscriptions (account
// deletion). A user that doesn't exist is not an error.
func (c *Client) DeleteUser(ctx context.Context, externalID string) error {
	err := c.do(ctx, http.MethodDelete, "/v1/users/"+url.PathEscape(externalID), nil, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// ListUserSubscriptions lists one user's subscriptions.
func (c *Client) ListUserSubscriptions(ctx context.Context, externalID string) ([]SubscriptionInfo, error) {
	var out []SubscriptionInfo
	err := c.do(ctx, http.MethodGet, "/v1/users/"+url.PathEscape(externalID)+"/subscriptions", nil, &out, nil)
	return out, err
}

type envelope struct {
	Success      bool            `json:"success"`
	Data         json.RawMessage `json:"data"`
	ErrorMessage string          `json:"error_message"`
}

func (c *Client) do(ctx context.Context, method, path string, in, out any, headers map[string]string) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return fmt.Errorf("sns: encode request: %w", err)
		}
	}
	var last error
	for attempt := 0; attempt < c.attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(200<<attempt) * time.Millisecond):
			}
		}
		retry, err := c.once(ctx, method, path, body, out, headers)
		if err == nil || !retry {
			return err
		}
		last = err
	}
	return last
}

func (c *Client) once(ctx context.Context, method, path string, body []byte, out any, headers map[string]string) (retry bool, err error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rd)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("User-Agent", "go-sns/"+Version)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return ctx.Err() == nil, fmt.Errorf("sns: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return true, fmt.Errorf("sns: read response: %w", err)
	}
	var env envelope
	_ = json.Unmarshal(raw, &env)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg := env.ErrorMessage
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return retryable, &APIError{Status: resp.StatusCode, Message: msg}
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return false, fmt.Errorf("sns: decode response: %w", err)
		}
	}
	return false, nil
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
