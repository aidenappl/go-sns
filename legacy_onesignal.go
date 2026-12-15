package sns

// REST fallback for subscriptions that carry a OneSignal player id.
//
// sns.v1 deliberately has no onesignal_id: OneSignal is going away (APL-662)
// and must not enter the public contract. Until then, sns-api's REST
// PUT /v1/subscriptions and POST /v1/subscriptions/batch still store the link,
// so a Subscription with OneSignalID set is registered here instead of over
// Connect. Everything else in go-sns speaks sns.v1.
//
// Remove this file with APL-662 (OneSignal deletion), along with
// Subscription.OneSignalID and the split in SubscriptionsClient.BatchUpsert.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// legacySubscription is sns-api's REST services.RegisterRequest.
type legacySubscription struct {
	Token         string        `json:"token"`
	Platform      Platform      `json:"platform,omitempty"`
	ExternalID    string        `json:"external_id,omitempty"`
	Environment   Environment   `json:"environment,omitempty"`
	PayloadFormat PayloadFormat `json:"payload_format,omitempty"`
	OptedIn       *bool         `json:"opted_in,omitempty"`
	InstallID     string        `json:"install_id,omitempty"`
	Device        *legacyDevice `json:"device,omitempty"`
	OneSignalID   string        `json:"onesignal_id,omitempty"`
}

type legacyDevice struct {
	Model      string `json:"model,omitempty"`
	OSVersion  string `json:"os_version,omitempty"`
	AppVersion string `json:"app_version,omitempty"`
	Timezone   string `json:"timezone,omitempty"`
}

func toLegacy(s Subscription) legacySubscription {
	out := legacySubscription{
		Token: s.Token, Platform: s.Platform, ExternalID: s.ExternalID, Environment: s.Environment,
		PayloadFormat: s.PayloadFormat, OptedIn: s.OptedIn, InstallID: s.InstallID, OneSignalID: s.OneSignalID,
	}
	if d := s.Device; d != nil {
		out.Device = &legacyDevice{Model: d.Model, OSVersion: d.OSVersion, AppVersion: d.AppVersion, Timezone: d.Timezone}
	}
	return out
}

func (c *Client) legacyUpsert(ctx context.Context, s Subscription) (*SubscriptionInfo, error) {
	var out struct {
		ID string `json:"id"`
	}
	if err := c.legacyDo(ctx, http.MethodPut, "/v1/subscriptions", toLegacy(s), &out); err != nil {
		return nil, err
	}
	// REST answers only the id; the rest is what the caller sent.
	return &SubscriptionInfo{ID: out.ID, Platform: s.Platform, PayloadFormat: s.PayloadFormat}, nil
}

func (c *Client) legacyBatchUpsert(ctx context.Context, subs []Subscription) (*BatchResult, error) {
	body := struct {
		Subscriptions []legacySubscription `json:"subscriptions"`
	}{}
	for _, s := range subs {
		body.Subscriptions = append(body.Subscriptions, toLegacy(s))
	}
	var out BatchResult
	if err := c.legacyDo(ctx, http.MethodPost, "/v1/subscriptions/batch", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// legacyDo is one REST call with the same key, attempts and backoff as the
// Connect calls, retrying network errors, 429 and 5xx.
func (c *Client) legacyDo(ctx context.Context, method, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("sns: encode request: %w", err)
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
		retry, err := c.legacyOnce(ctx, method, path, body, out)
		if err == nil || !retry {
			return err
		}
		last = err
	}
	return last
}

func (c *Client) legacyOnce(ctx context.Context, method, path string, body []byte, out any) (retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("User-Agent", "go-sns/"+Version)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.legacyHTTP().Do(req)
	if err != nil {
		return ctx.Err() == nil, fmt.Errorf("sns: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return true, fmt.Errorf("sns: read response: %w", err)
	}
	var env struct {
		Data         json.RawMessage `json:"data"`
		ErrorMessage string          `json:"error_message"`
	}
	_ = json.Unmarshal(raw, &env)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg := env.ErrorMessage
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500,
			&APIError{Status: resp.StatusCode, Message: msg}
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return false, fmt.Errorf("sns: decode response: %w", err)
		}
	}
	return false, nil
}

// legacyHTTP is an HTTP/1.1-capable client for the REST calls: the client's
// own one may be h2c-only (LAN gRPC), which REST over http:// can't use.
func (c *Client) legacyHTTP() *http.Client {
	if t, ok := c.http.Transport.(*http.Transport); ok && t.Protocols != nil && !t.Protocols.HTTP1() {
		return &http.Client{Timeout: c.http.Timeout}
	}
	return c.http
}
