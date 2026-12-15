// Package sns is the Go client for SNS, appleby.cloud's push notification
// service (sns-api.appleby.cloud). Not AWS SNS.
//
//	client := sns.New(os.Getenv("SNS_API_KEY"))
//	res, err := client.Send(ctx, sns.Message{
//		Target:  sns.ToUsers("user-1"),
//		Content: sns.Content{Title: "Expense added", Body: "Sam added Dinner", URL: "ledger://expenses/9"},
//	})
//
// It speaks sns.v1 (github.com/aidenappl/sns-proto) through connect-go:
// native gRPC over cleartext HTTP/2 (h2c) when the base URL is http:// (on the
// LAN, straight to sns-api), and the Connect protocol over HTTPS everywhere
// else (Cloudflare speaks HTTP/1.1 to the origin).
package sns

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	snsv1 "github.com/aidenappl/sns-proto/gen/go/sns/v1"
	"github.com/aidenappl/sns-proto/gen/go/sns/v1/snsv1connect"
)

// DefaultBaseURL is the production API.
const DefaultBaseURL = "https://sns-api.appleby.cloud"

// Version is reported in the User-Agent.
const Version = "0.2.0"

// Sender is what most callers need. *Client implements it; snstest.Recorder
// implements it for tests.
type Sender interface {
	Send(ctx context.Context, m Message) (*SendResult, error)
}

// Protocol is the wire protocol the client speaks.
type Protocol int

const (
	// ProtocolAuto (the default) picks gRPC over h2c for an http:// base URL
	// and Connect for https://.
	ProtocolAuto Protocol = iota
	// ProtocolConnect is the Connect protocol: HTTP/1.1 or HTTP/2, works
	// through any proxy.
	ProtocolConnect
	// ProtocolGRPC is native gRPC. Over http:// it needs a server that speaks
	// h2c with prior knowledge, which sns-api does.
	ProtocolGRPC
)

// Client calls SNS with an app-scoped sns_ server key. Use its Users and
// Subscriptions fields for those resources; Send is on the client itself.
type Client struct {
	baseURL  string
	key      string
	http     *http.Client
	protocol Protocol
	attempts int
	// validate checks messages client-side with the server's rules before
	// sending (default true).
	validate bool

	messages snsv1connect.MessagesServiceClient

	Users         *UsersClient
	Subscriptions *SubscriptionsClient
}

type Option func(*Client)

// WithBaseURL points the client somewhere other than production, e.g.
// http://10.15.10.218:8097 on the LAN (gRPC over h2c).
func WithBaseURL(u string) Option { return func(c *Client) { c.baseURL = strings.TrimRight(u, "/") } }

// WithHTTPClient replaces the HTTP client (default: 10 s timeout, with an
// h2c transport for http:// base URLs). A replacement for an http:// URL
// must speak h2c itself, or pair it with WithProtocol(ProtocolConnect).
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.http = h } }

// WithProtocol overrides the protocol ProtocolAuto would pick.
func WithProtocol(p Protocol) Option { return func(c *Client) { c.protocol = p } }

// WithAttempts sets how many times a call is tried on Unavailable,
// ResourceExhausted and other transient errors (default 3). Every call is
// safe to retry; Send reuses its idempotency key.
func WithAttempts(n int) Option {
	return func(c *Client) {
		if n > 0 {
			c.attempts = n
		}
	}
}

// WithoutValidation skips the client-side checks on Send (the server checks
// anyway). For callers that want the server's error, not ours.
func WithoutValidation() Option { return func(c *Client) { c.validate = false } }

// New builds a client. key is an sns_ server key.
func New(key string, opts ...Option) *Client {
	c := &Client{baseURL: DefaultBaseURL, key: key, attempts: 3, validate: true}
	for _, o := range opts {
		o(c)
	}
	grpc := c.protocol == ProtocolGRPC ||
		(c.protocol == ProtocolAuto && strings.HasPrefix(c.baseURL, "http://"))
	if c.http == nil {
		c.http = defaultHTTPClient(grpc && strings.HasPrefix(c.baseURL, "http://"))
	}
	copts := []connect.ClientOption{
		connect.WithInterceptors(c.authInterceptor(), c.retryInterceptor()),
	}
	if grpc {
		copts = append(copts, connect.WithGRPC())
	}
	c.messages = snsv1connect.NewMessagesServiceClient(c.http, c.baseURL, copts...)
	c.Users = &UsersClient{c: c, rpc: snsv1connect.NewUsersServiceClient(c.http, c.baseURL, copts...)}
	c.Subscriptions = &SubscriptionsClient{c: c, rpc: snsv1connect.NewSubscriptionsServiceClient(c.http, c.baseURL, copts...)}
	return c
}

// defaultHTTPClient speaks HTTP/1.1 and HTTP/2 over TLS, or, for h2c, only
// HTTP/2 over cleartext with prior knowledge (what gRPC needs).
func defaultHTTPClient(h2c bool) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if h2c {
		p := new(http.Protocols)
		p.SetUnencryptedHTTP2(true)
		t.Protocols = p
	}
	return &http.Client{Timeout: 10 * time.Second, Transport: t}
}

// Send queues a message. Retries reuse one idempotency key, so a retried
// request never sends twice.
func (c *Client) Send(ctx context.Context, m Message) (*SendResult, error) {
	if c.validate {
		if err := m.Validate(); err != nil {
			return nil, err
		}
	}
	req, err := messageToProto(m)
	if err != nil {
		return nil, err
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = newID()
	}
	res, err := c.messages.SendMessage(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, wrapErr(err)
	}
	return &SendResult{
		ID:                              res.Msg.GetId(),
		Recipients:                      int(res.Msg.GetRecipients()),
		ExternalIDsWithoutSubscriptions: int(res.Msg.GetExternalIdsWithoutSubscriptions()),
		Duplicate:                       res.Msg.GetDuplicate(),
	}, nil
}

// GetMessage reports a message's delivery counts. Deliveries stays empty:
// sns-api does not list them over sns.v1 yet.
func (c *Client) GetMessage(ctx context.Context, id string) (*MessageReport, error) {
	res, err := c.messages.GetMessage(ctx, connect.NewRequest(&snsv1.GetMessageRequest{Id: id}))
	if err != nil {
		return nil, wrapErr(err)
	}
	return messageReportFromProto(res.Msg.GetMessage()), nil
}

// RegisterSubscription upserts a push token and returns its id. It is
// Subscriptions.Upsert, kept for v0 callers.
func (c *Client) RegisterSubscription(ctx context.Context, s Subscription) (string, error) {
	info, err := c.Subscriptions.Upsert(ctx, s)
	if err != nil {
		return "", err
	}
	return info.ID, nil
}

// RegisterSubscriptions upserts up to 1,000 tokens. It is
// Subscriptions.BatchUpsert, kept for v0 callers.
func (c *Client) RegisterSubscriptions(ctx context.Context, subs []Subscription) (*BatchResult, error) {
	return c.Subscriptions.BatchUpsert(ctx, subs)
}

// GetSubscription is Subscriptions.Get, kept for v0 callers.
func (c *Client) GetSubscription(ctx context.Context, idOrToken string) (*SubscriptionInfo, error) {
	return c.Subscriptions.Get(ctx, idOrToken)
}

// DeleteSubscription is Subscriptions.Delete, kept for v0 callers.
func (c *Client) DeleteSubscription(ctx context.Context, idOrToken string) error {
	return c.Subscriptions.Delete(ctx, idOrToken)
}

// DeleteUser is Users.Delete, kept for v0 callers.
func (c *Client) DeleteUser(ctx context.Context, externalID string) error {
	return c.Users.Delete(ctx, externalID)
}

// ListUserSubscriptions lists every one of a user's subscriptions. It is
// Subscriptions.ListAll, kept for v0 callers.
func (c *Client) ListUserSubscriptions(ctx context.Context, externalID string) ([]SubscriptionInfo, error) {
	return c.Subscriptions.ListAll(ctx, ListSubscriptionsOptions{ExternalID: externalID})
}

// authInterceptor adds the server key and the User-Agent to every call.
func (c *Client) authInterceptor() connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			req.Header().Set("Authorization", "Bearer "+c.key)
			req.Header().Set("User-Agent", "go-sns/"+Version)
			return next(ctx, req)
		}
	}
}

// retryInterceptor retries transient failures with backoff. It reuses the
// request, so SendMessage keeps its idempotency key across attempts.
func (c *Client) retryInterceptor() connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			var last error
			for attempt := 0; attempt < c.attempts; attempt++ {
				if attempt > 0 {
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-time.After(time.Duration(200<<attempt) * time.Millisecond):
					}
				}
				res, err := next(ctx, req)
				if err == nil || !retryable(ctx, err) {
					return res, err
				}
				last = err
			}
			return nil, last
		}
	}
}

func retryable(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	switch connect.CodeOf(err) {
	case connect.CodeUnavailable, connect.CodeResourceExhausted, connect.CodeAborted, connect.CodeInternal:
		return true
	case connect.CodeUnknown:
		// A transport failure without a status (connection reset mid-call).
		var ne net.Error
		return errors.As(err, &ne) || errors.Is(err, net.ErrClosed)
	}
	return false
}

// APIError is an error answer from SNS. Status is the HTTP status REST would
// have answered (404 for NotFound, and so on), so v0 checks keep working.
type APIError struct {
	Status int
	// Code is the sns.v1 (Connect/gRPC) error code, e.g. "not_found".
	Code    string
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("sns: %d %s", e.Status, e.Message) }

// IsNotFound reports whether err is SNS's NotFound.
func IsNotFound(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// IsInvalid reports whether SNS (or the client's own validation) refused the
// request's content.
func IsInvalid(err error) bool {
	var v *ValidationError
	if errors.As(err, &v) {
		return true
	}
	var e *APIError
	return errors.As(err, &e) && e.Status == http.StatusBadRequest
}

var codeStatus = map[connect.Code]int{
	connect.CodeCanceled:           499,
	connect.CodeInvalidArgument:    http.StatusBadRequest,
	connect.CodeOutOfRange:         http.StatusBadRequest,
	connect.CodeFailedPrecondition: http.StatusConflict,
	connect.CodeAlreadyExists:      http.StatusConflict,
	connect.CodeAborted:            http.StatusConflict,
	connect.CodeUnauthenticated:    http.StatusUnauthorized,
	connect.CodePermissionDenied:   http.StatusForbidden,
	connect.CodeNotFound:           http.StatusNotFound,
	connect.CodeResourceExhausted:  http.StatusTooManyRequests,
	connect.CodeUnimplemented:      http.StatusNotImplemented,
	connect.CodeUnavailable:        http.StatusServiceUnavailable,
	connect.CodeDeadlineExceeded:   http.StatusGatewayTimeout,
}

// wrapErr turns a Connect error into an *APIError; context errors pass
// through unchanged.
func wrapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return fmt.Errorf("sns: %w", err)
	}
	status, ok := codeStatus[ce.Code()]
	if !ok {
		status = http.StatusInternalServerError
	}
	return &APIError{Status: status, Code: ce.Code().String(), Message: ce.Message()}
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
