package sns

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func respond(w http.ResponseWriter, status int, data any, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status >= 300 {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error_message": msg, "error_code": status})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "message": "ok", "data": data})
}

func TestSendRetriesWithOneIdempotencyKey(t *testing.T) {
	var calls atomic.Int32
	keys := make(chan string, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Method != http.MethodPost {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer sns_test" || !strings.HasPrefix(r.Header.Get("User-Agent"), "go-sns/") {
			t.Errorf("headers: %v", r.Header)
		}
		keys <- r.Header.Get("Idempotency-Key")
		var m Message
		_ = json.NewDecoder(r.Body).Decode(&m)
		if m.Content.Title != "Hi" || len(m.Target.ExternalIDs) != 1 || *m.Content.Badge.Increment != 1 {
			t.Errorf("body: %+v", m)
		}
		if calls.Add(1) == 1 {
			respond(w, 503, nil, "busy")
			return
		}
		respond(w, 200, SendResult{ID: "m-1", Recipients: 2}, "")
	}))
	defer srv.Close()
	c := New("sns_test", WithBaseURL(srv.URL))
	res, err := c.Send(context.Background(), Message{Target: ToUsers("u1"), Content: Content{Title: "Hi", Badge: IncrementBadge(1)}})
	if err != nil || res.ID != "m-1" || res.Recipients != 2 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	k1, k2 := <-keys, <-keys
	if k1 == "" || k1 != k2 {
		t.Fatalf("retry must reuse the generated Idempotency-Key: %q vs %q", k1, k2)
	}
}

func TestClientErrorsAreNotRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		respond(w, 400, nil, "content: an alert needs a title or a body")
	}))
	defer srv.Close()
	_, err := New("sns_test", WithBaseURL(srv.URL)).Send(context.Background(), Message{Target: ToUsers("u1")})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 400 || !strings.Contains(apiErr.Message, "title or a body") {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("a 400 was retried %d times", calls.Load())
	}
}

func TestDeletesTolerateNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("method %s", r.Method)
		}
		respond(w, 404, nil, "not found")
	}))
	defer srv.Close()
	c := New("sns_test", WithBaseURL(srv.URL))
	if err := c.DeleteUser(context.Background(), "u/1"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteSubscription(context.Background(), "abc"); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterSubscription(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var s Subscription
		_ = json.NewDecoder(r.Body).Decode(&s)
		if r.Method != http.MethodPut || s.Token != "ab" || s.ExternalID != "u1" || s.Environment != "" {
			t.Errorf("%s %+v", r.Method, s)
		}
		respond(w, 200, map[string]string{"id": "sub-1"}, "")
	}))
	defer srv.Close()
	id, err := New("sns_test", WithBaseURL(srv.URL)).RegisterSubscription(context.Background(), Subscription{Token: "ab", ExternalID: "u1"})
	if err != nil || id != "sub-1" {
		t.Fatalf("id=%q err=%v", id, err)
	}
}

func TestNetworkErrorGivesUp(t *testing.T) {
	c := New("sns_test", WithBaseURL("http://127.0.0.1:1"), WithAttempts(2))
	if _, err := c.Send(context.Background(), Message{Target: ToUsers("u1"), Content: Content{Title: "x"}}); err == nil {
		t.Fatal("expected an error")
	}
}
