package snstest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"connectrpc.com/connect"
	snsv1 "github.com/aidenappl/sns-proto/gen/go/sns/v1"
	"github.com/aidenappl/sns-proto/gen/go/sns/v1/snsv1connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Server is an in-process SNS: the sns.v1 MessagesService,
// SubscriptionsService and UsersService RPCs go-sns calls, over Connect, gRPC
// (h2c) and gRPC-Web, plus the REST routes the OneSignal fallback uses. It
// keeps state in memory and records every request.
//
//	srv := snstest.NewServer(t)
//	client := sns.New(snstest.Key, sns.WithBaseURL(srv.URL)) // gRPC over h2c
//
// Use NewTLSServer and sns.WithHTTPClient(srv.Client()) for the Connect
// protocol over HTTPS.
type Server struct {
	*httptest.Server

	mu       sync.Mutex
	sends    []*snsv1.SendMessageRequest
	attempts map[string]int // Send attempts per idempotency key
	byKey    map[string]*snsv1.SendMessageResponse
	messages map[string]*snsv1.Message
	subs     map[string]*snsv1.Subscription // by token
	legacy   []LegacyRegistration
	headers  []http.Header
	seq      int

	// FailNext makes the next n calls (any RPC) answer Unavailable before
	// they are handled, to exercise retries.
	failNext int
}

// Key is the server key the fake accepts.
const Key = "sns_test_key"

// LegacyRegistration is a subscription registered through the REST fallback.
type LegacyRegistration struct {
	Token       string `json:"token"`
	ExternalID  string `json:"external_id"`
	OneSignalID string `json:"onesignal_id"`
}

type tb interface {
	Helper()
	Cleanup(func())
}

// NewServer starts a cleartext server speaking HTTP/1.1 and h2c (prior
// knowledge), like sns-api on the LAN.
func NewServer(t tb) *Server {
	t.Helper()
	s := newServer()
	s.Server = httptest.NewUnstartedServer(s.handler())
	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	s.Config.Protocols = p
	s.Start()
	t.Cleanup(s.Close)
	return s
}

// NewTLSServer starts an HTTPS server (HTTP/1.1 and HTTP/2), like sns-api
// behind its proxy. Pair it with sns.WithHTTPClient(srv.Client()).
func NewTLSServer(t tb) *Server {
	t.Helper()
	s := newServer()
	s.Server = httptest.NewUnstartedServer(s.handler())
	s.EnableHTTP2 = true
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

func newServer() *Server {
	return &Server{
		attempts: map[string]int{},
		byKey:    map[string]*snsv1.SendMessageResponse{},
		messages: map[string]*snsv1.Message{},
		subs:     map[string]*snsv1.Subscription{},
	}
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	opts := connect.WithInterceptors(s.interceptor())
	h := &handlers{s: s}
	mux.Handle(snsv1connect.NewMessagesServiceHandler(h, opts))
	mux.Handle(snsv1connect.NewSubscriptionsServiceHandler(h, opts))
	mux.Handle(snsv1connect.NewUsersServiceHandler(h, opts))
	mux.HandleFunc("PUT /v1/subscriptions", s.restRegister)
	mux.HandleFunc("POST /v1/subscriptions/batch", s.restBatch)
	return mux
}

// FailNext makes the next n calls answer Unavailable.
func (s *Server) FailNext(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext = n
}

// Sends returns every SendMessage request that was handled, retries included.
func (s *Server) Sends() []*snsv1.SendMessageRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*snsv1.SendMessageRequest, len(s.sends))
	for i, r := range s.sends {
		out[i] = proto.Clone(r).(*snsv1.SendMessageRequest)
	}
	return out
}

// Subscription returns the registered subscription for token, if any.
func (s *Server) Subscription(token string) (*snsv1.Subscription, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subs[token]
	return sub, ok
}

// Legacy returns the subscriptions registered through REST.
func (s *Server) Legacy() []LegacyRegistration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]LegacyRegistration(nil), s.legacy...)
}

// Headers returns the headers of every RPC call, in order.
func (s *Server) Headers() []http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]http.Header(nil), s.headers...)
}

func (s *Server) interceptor() connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			s.mu.Lock()
			s.headers = append(s.headers, req.Header().Clone())
			fail := s.failNext > 0
			if fail {
				s.failNext--
			}
			s.mu.Unlock()
			if req.Header().Get("Authorization") != "Bearer "+Key {
				return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("bad key"))
			}
			if fail {
				return nil, connect.NewError(connect.CodeUnavailable, errors.New("snstest: injected failure"))
			}
			return next(ctx, req)
		}
	}
}

func (s *Server) nextID() string {
	s.seq++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", s.seq)
}

type handlers struct {
	snsv1connect.UnimplementedMessagesServiceHandler
	snsv1connect.UnimplementedSubscriptionsServiceHandler
	snsv1connect.UnimplementedUsersServiceHandler
	s *Server
}

func (h *handlers) SendMessage(_ context.Context, req *connect.Request[snsv1.SendMessageRequest]) (*connect.Response[snsv1.SendMessageResponse], error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	m := req.Msg
	s.sends = append(s.sends, proto.Clone(m).(*snsv1.SendMessageRequest))
	if m.GetContent().GetSender() != nil {
		// As sns-api does today.
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("content.sender is not supported yet"))
	}
	if key := m.GetIdempotencyKey(); key != "" {
		if prev, ok := s.byKey[key]; ok {
			dup := proto.Clone(prev).(*snsv1.SendMessageResponse)
			dup.Duplicate = true
			return connect.NewResponse(dup), nil
		}
	}
	n := len(m.GetTarget().GetExternalIds()) + len(m.GetTarget().GetSubscriptionIds())
	res := &snsv1.SendMessageResponse{Id: s.nextID(), Recipients: int32(n)}
	s.messages[res.Id] = &snsv1.Message{
		Id: res.Id, Content: m.GetContent(), Recipients: int32(n),
		Counts: &snsv1.DeliveryCounts{Queued: int32(n)}, CreatedAt: timestamppb.Now(),
	}
	if key := m.GetIdempotencyKey(); key != "" {
		s.byKey[key] = res
	}
	return connect.NewResponse(res), nil
}

func (h *handlers) GetMessage(_ context.Context, req *connect.Request[snsv1.GetMessageRequest]) (*connect.Response[snsv1.GetMessageResponse], error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	m, ok := h.s.messages[req.Msg.GetId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("not found"))
	}
	return connect.NewResponse(&snsv1.GetMessageResponse{Message: m}), nil
}

func (h *handlers) register(r *snsv1.RegisterSubscriptionRequest) (*snsv1.Subscription, error) {
	if strings.TrimSpace(r.GetToken()) == "" {
		return nil, errors.New("token is required")
	}
	sub, ok := h.s.subs[r.GetToken()]
	if !ok {
		sub = &snsv1.Subscription{Id: h.s.nextID(), Status: snsv1.SubscriptionStatus_SUBSCRIPTION_STATUS_ACTIVE,
			OptedIn: true, Source: snsv1.Source_SOURCE_API, RegisteredAt: timestamppb.Now()}
		h.s.subs[r.GetToken()] = sub
	}
	sub.Platform = r.GetPlatform()
	if sub.Platform == snsv1.Platform_PLATFORM_UNSPECIFIED {
		sub.Platform = snsv1.Platform_PLATFORM_IOS
	}
	sub.Provider = snsv1.Provider_PROVIDER_APNS
	sub.TokenKind = snsv1.TokenKind_TOKEN_KIND_APNS_DEVICE
	if r.ExternalId != nil {
		sub.ExternalId = r.GetExternalId()
	}
	sub.Environment = r.GetEnvironment()
	sub.PayloadFormat = r.GetPayloadFormat()
	if r.OptedIn != nil {
		sub.OptedIn = r.GetOptedIn()
	}
	sub.UpdatedAt = timestamppb.Now()
	return sub, nil
}

func (h *handlers) RegisterSubscription(_ context.Context, req *connect.Request[snsv1.RegisterSubscriptionRequest]) (*connect.Response[snsv1.RegisterSubscriptionResponse], error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	sub, err := h.register(req.Msg)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	return connect.NewResponse(&snsv1.RegisterSubscriptionResponse{Subscription: sub}), nil
}

func (h *handlers) BatchRegisterSubscriptions(_ context.Context, req *connect.Request[snsv1.BatchRegisterSubscriptionsRequest]) (*connect.Response[snsv1.BatchRegisterSubscriptionsResponse], error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	out := &snsv1.BatchRegisterSubscriptionsResponse{}
	for i, r := range req.Msg.GetSubscriptions() {
		if _, err := h.register(r); err != nil {
			out.Failed = append(out.Failed, &snsv1.BatchRegisterFailure{Index: int32(i), Error: err.Error()})
			continue
		}
		out.Registered++
	}
	return connect.NewResponse(out), nil
}

func (h *handlers) find(id, token string) (string, bool) {
	if token != "" {
		_, ok := h.s.subs[token]
		return token, ok
	}
	for tok, sub := range h.s.subs {
		if sub.GetId() == id {
			return tok, true
		}
	}
	return "", false
}

func (h *handlers) GetSubscription(_ context.Context, req *connect.Request[snsv1.GetSubscriptionRequest]) (*connect.Response[snsv1.GetSubscriptionResponse], error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	tok, ok := h.find(req.Msg.GetId(), req.Msg.GetToken())
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("not found"))
	}
	return connect.NewResponse(&snsv1.GetSubscriptionResponse{Subscription: h.s.subs[tok]}), nil
}

func (h *handlers) DeleteSubscription(_ context.Context, req *connect.Request[snsv1.DeleteSubscriptionRequest]) (*connect.Response[snsv1.DeleteSubscriptionResponse], error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	tok, ok := h.find(req.Msg.GetId(), req.Msg.GetToken())
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("not found"))
	}
	delete(h.s.subs, tok)
	return connect.NewResponse(&snsv1.DeleteSubscriptionResponse{}), nil
}

// ListSubscriptions pages by one subscription per page when page_size is 1,
// so callers' paging is exercised; otherwise it returns everything at once.
func (h *handlers) ListSubscriptions(_ context.Context, req *connect.Request[snsv1.ListSubscriptionsRequest]) (*connect.Response[snsv1.ListSubscriptionsResponse], error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	m := req.Msg
	if m.GetExternalId() == "" {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("list subscriptions by external_id"))
	}
	var all []*snsv1.Subscription
	for _, sub := range h.s.subs {
		if sub.GetExternalId() == m.GetExternalId() {
			all = append(all, sub)
		}
	}
	sortByID(all)
	start := 0
	if m.GetPageToken() != "" {
		_, _ = fmt.Sscan(m.GetPageToken(), &start)
	}
	end, next := len(all), ""
	if m.GetPageSize() > 0 && start+int(m.GetPageSize()) < len(all) {
		end = start + int(m.GetPageSize())
		next = fmt.Sprint(end)
	}
	if start > len(all) {
		start = len(all)
	}
	return connect.NewResponse(&snsv1.ListSubscriptionsResponse{Subscriptions: all[start:end], NextPageToken: next}), nil
}

func sortByID(subs []*snsv1.Subscription) {
	for i := 1; i < len(subs); i++ {
		for j := i; j > 0 && subs[j].GetId() < subs[j-1].GetId(); j-- {
			subs[j], subs[j-1] = subs[j-1], subs[j]
		}
	}
}

func (h *handlers) DeleteUser(_ context.Context, req *connect.Request[snsv1.DeleteUserRequest]) (*connect.Response[snsv1.DeleteUserResponse], error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	id := req.Msg.GetExternalId()
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("external_id is required"))
	}
	found := false
	for tok, sub := range h.s.subs {
		if sub.GetExternalId() == id {
			delete(h.s.subs, tok)
			found = true
		}
	}
	if !found {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("not found"))
	}
	return connect.NewResponse(&snsv1.DeleteUserResponse{}), nil
}

// REST routes for go-sns's OneSignal fallback (remove with APL-662).

func (s *Server) restAuth(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") != "Bearer "+Key {
		restRespond(w, http.StatusUnauthorized, nil, "bad key")
		return false
	}
	return true
}

func (s *Server) restRegister(w http.ResponseWriter, r *http.Request) {
	if !s.restAuth(w, r) {
		return
	}
	var in LegacyRegistration
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Token == "" {
		restRespond(w, http.StatusBadRequest, nil, "token is required")
		return
	}
	s.mu.Lock()
	s.legacy = append(s.legacy, in)
	id := s.nextID()
	s.mu.Unlock()
	restRespond(w, http.StatusOK, map[string]string{"id": id}, "")
}

func (s *Server) restBatch(w http.ResponseWriter, r *http.Request) {
	if !s.restAuth(w, r) {
		return
	}
	var in struct {
		Subscriptions []LegacyRegistration `json:"subscriptions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		restRespond(w, http.StatusBadRequest, nil, "bad body")
		return
	}
	type failure struct {
		Index int    `json:"index"`
		Error string `json:"error"`
	}
	out := struct {
		Registered int       `json:"registered"`
		Failed     []failure `json:"failed"`
	}{Failed: []failure{}}
	s.mu.Lock()
	for i, sub := range in.Subscriptions {
		if sub.Token == "" {
			out.Failed = append(out.Failed, failure{Index: i, Error: "token is required"})
			continue
		}
		s.legacy = append(s.legacy, sub)
		out.Registered++
	}
	s.mu.Unlock()
	restRespond(w, http.StatusOK, out, "")
}

func restRespond(w http.ResponseWriter, status int, data any, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status >= 300 {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error_message": msg, "error_code": status})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "message": "ok", "data": data})
}
