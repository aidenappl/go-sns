package sns_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	sns "github.com/aidenappl/go-sns"
	"github.com/aidenappl/go-sns/snstest"
	snsv1 "github.com/aidenappl/sns-proto/gen/go/sns/v1"
)

// clients returns a client per transport: gRPC over h2c (LAN) and Connect
// over HTTPS. Every behaviour test runs on both.
func clients(t *testing.T, opts ...sns.Option) map[string]struct {
	srv *snstest.Server
	c   *sns.Client
} {
	t.Helper()
	h2c := snstest.NewServer(t)
	tls := snstest.NewTLSServer(t)
	return map[string]struct {
		srv *snstest.Server
		c   *sns.Client
	}{
		"grpc-h2c": {h2c, sns.New(snstest.Key, append([]sns.Option{sns.WithBaseURL(h2c.URL)}, opts...)...)},
		"connect-https": {tls, sns.New(snstest.Key, append([]sns.Option{
			sns.WithBaseURL(tls.URL), sns.WithHTTPClient(tls.Client()),
		}, opts...)...)},
	}
}

func alert() sns.Message {
	return sns.Message{
		Target:  sns.ToUsers("user-1"),
		Content: sns.Content{Title: "Hi", Body: "Sam added Dinner", Badge: sns.IncrementBadge(1)},
	}
}

func TestProtocolPerScheme(t *testing.T) {
	for name, tc := range clients(t) {
		t.Run(name, func(t *testing.T) {
			if _, err := tc.c.Send(context.Background(), alert()); err != nil {
				t.Fatal(err)
			}
			h := tc.srv.Headers()[0]
			ct := h.Get("Content-Type")
			want := map[string]string{"grpc-h2c": "application/grpc", "connect-https": "application/proto"}[name]
			if !strings.HasPrefix(ct, want) {
				t.Errorf("content-type %q, want %s", ct, want)
			}
			if !strings.HasPrefix(h.Get("User-Agent"), "go-sns/") {
				t.Errorf("user-agent %q", h.Get("User-Agent"))
			}
		})
	}
}

func TestSendRetriesWithOneIdempotencyKey(t *testing.T) {
	for name, tc := range clients(t) {
		t.Run(name, func(t *testing.T) {
			tc.srv.FailNext(2)
			res, err := tc.c.Send(context.Background(), alert())
			if err != nil {
				t.Fatal(err)
			}
			if res.ID == "" || res.Recipients != 1 || res.Duplicate {
				t.Errorf("result %+v", res)
			}
			// 2 injected failures happen before the handler; 1 handled send.
			sends := tc.srv.Sends()
			if len(sends) != 1 || sends[0].GetIdempotencyKey() == "" {
				t.Fatalf("sends %v", sends)
			}
			if n := len(tc.srv.Headers()); n != 3 {
				t.Errorf("attempts = %d, want 3", n)
			}
			c := sends[0].GetContent()
			if c.GetTitle() != "Hi" || c.GetBadge().GetIncrement() != 1 {
				t.Errorf("content %v", c)
			}
		})
	}
}

func TestCallerIdempotencyKeyIsKept(t *testing.T) {
	srv := snstest.NewServer(t)
	c := sns.New(snstest.Key, sns.WithBaseURL(srv.URL))
	m := alert()
	m.IdempotencyKey = "expense-9-created"
	first, err := c.Send(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.Send(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Duplicate || again.ID != first.ID {
		t.Errorf("second send %+v, want duplicate of %s", again, first.ID)
	}
	for _, s := range srv.Sends() {
		if s.GetIdempotencyKey() != "expense-9-created" {
			t.Errorf("key %q", s.GetIdempotencyKey())
		}
	}
}

func TestRetriesGiveUp(t *testing.T) {
	srv := snstest.NewServer(t)
	c := sns.New(snstest.Key, sns.WithBaseURL(srv.URL), sns.WithAttempts(2))
	srv.FailNext(5)
	_, err := c.Send(context.Background(), alert())
	var apiErr *sns.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 503 || apiErr.Code != "unavailable" {
		t.Fatalf("err %v", err)
	}
	if n := len(srv.Headers()); n != 2 {
		t.Errorf("attempts = %d, want 2", n)
	}
}

func TestClientErrorsAreNotRetried(t *testing.T) {
	srv := snstest.NewServer(t)
	c := sns.New("sns_wrong", sns.WithBaseURL(srv.URL))
	_, err := c.Send(context.Background(), alert())
	var apiErr *sns.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 401 {
		t.Fatalf("err %v", err)
	}
	if n := len(srv.Headers()); n != 1 {
		t.Errorf("attempts = %d, want 1", n)
	}
}

func TestNetworkErrorGivesUp(t *testing.T) {
	c := sns.New(snstest.Key, sns.WithBaseURL("http://127.0.0.1:1"), sns.WithAttempts(2))
	start := time.Now()
	if _, err := c.Send(context.Background(), alert()); err == nil {
		t.Fatal("want an error")
	}
	if time.Since(start) > 5*time.Second {
		t.Error("took too long")
	}
}

func TestRichMessageRoundTrip(t *testing.T) {
	srv := snstest.NewServer(t)
	c := sns.New(snstest.Key, sns.WithBaseURL(srv.URL))
	score := 0.8
	m := sns.Message{
		Target: sns.ToSubscriptions("00000000-0000-4000-8000-000000000001"),
		Content: sns.Content{
			Title: "Sam", Body: "Dinner is $42", URL: "ledger://expenses/9",
			Media: sns.Image("https://cdn.example.com/r.jpg"),
			Actions: []sns.Action{
				sns.Button("view", "View").WithURL("ledger://expenses/9"),
				sns.DestructiveButton("delete", "Delete"),
				sns.TextInputButton("reply", "Reply"),
			},
			ThreadKey: "group-3", CollapseKey: "exp-9", TTLSeconds: sns.TTL(3600),
			Priority: sns.PriorityNormal, Data: map[string]any{"expense_id": 9, "tags": []string{"a"}},
			IOS: &sns.IOSOptions{InterruptionLevel: sns.InterruptionTimeSensitive, RelevanceScore: &score, Sound: "default"},
		},
		Platforms: []sns.Platform{sns.PlatformIOS},
	}
	res, err := c.Send(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	got := srv.Sends()[0]
	pc := got.GetContent()
	if pc.GetMedia().GetType() != snsv1.MediaType_MEDIA_TYPE_IMAGE ||
		pc.GetActions()[1].GetType() != snsv1.ActionType_ACTION_TYPE_DESTRUCTIVE ||
		pc.GetActions()[2].GetType() != snsv1.ActionType_ACTION_TYPE_TEXT_INPUT ||
		pc.GetIos().GetInterruptionLevel() != snsv1.InterruptionLevel_INTERRUPTION_LEVEL_TIME_SENSITIVE ||
		pc.GetPriority() != snsv1.Priority_PRIORITY_NORMAL || pc.GetTtlSeconds() != 3600 ||
		got.GetPlatforms()[0] != snsv1.Platform_PLATFORM_IOS {
		t.Errorf("proto %v", got)
	}
	if v := pc.GetData().AsMap()["expense_id"]; v != float64(9) {
		t.Errorf("data %v", pc.GetData())
	}

	rep, err := c.GetMessage(context.Background(), res.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Content.IOS.InterruptionLevel != sns.InterruptionTimeSensitive || rep.Content.Actions[2].Type != sns.ActionTextInput ||
		rep.Content.Media.Type != sns.MediaImage || rep.Counts["queued"] != 1 {
		t.Errorf("report %+v", rep)
	}
	if _, err := c.GetMessage(context.Background(), "nope"); !sns.IsNotFound(err) {
		t.Errorf("missing message: %v", err)
	}
}

func TestSenderIsRefusedByTheServerToday(t *testing.T) {
	srv := snstest.NewServer(t)
	c := sns.New(snstest.Key, sns.WithBaseURL(srv.URL))
	m := alert()
	m.Content.Sender = sns.From("user-7", "Sam", "https://cdn.example.com/a.png")
	if _, err := c.Send(context.Background(), m); !sns.IsInvalid(err) {
		t.Errorf("err %v, want InvalidArgument", err)
	}
	if got := srv.Sends()[0].GetContent().GetSender(); got.GetDisplayName() != "Sam" {
		t.Errorf("sender %v", got)
	}
}

func TestValidation(t *testing.T) {
	long := "https://x.example/" + strings.Repeat("a", 2048)
	ten := 10
	cases := map[string]func(*sns.Message){
		"no target":          func(m *sns.Message) { m.Target = sns.Target{} },
		"both target lists":  func(m *sns.Message) { m.Target.SubscriptionIDs = []string{"s"} },
		"empty alert":        func(m *sns.Message) { m.Content.Title, m.Content.Body = "", "" },
		"background w/ body": func(m *sns.Message) { m.Content.Kind = sns.KindBackground },
		"http media":         func(m *sns.Message) { m.Content.Media = sns.Image("http://x.example/a.png") },
		"relative url":       func(m *sns.Message) { m.Content.URL = "/expenses/9" },
		"long url":           func(m *sns.Message) { m.Content.URL = long },
		"four actions": func(m *sns.Message) {
			m.Content.Actions = []sns.Action{sns.Button("a", "A"), sns.Button("b", "B"), sns.Button("c", "C"), sns.Button("d", "D")}
		},
		"duplicate action": func(m *sns.Message) {
			m.Content.Actions = []sns.Action{sns.Button("a", "A"), sns.AuthRequiredButton("a", "B")}
		},
		"collapse key":   func(m *sns.Message) { m.Content.CollapseKey = strings.Repeat("k", 65) },
		"ttl":            func(m *sns.Message) { m.Content.TTLSeconds = sns.TTL(sns.MaxTTLSeconds + 1) },
		"badge both":     func(m *sns.Message) { m.Content.Badge = &sns.Badge{Set: &ten, Increment: &ten} },
		"reserved data":  func(m *sns.Message) { m.Content.Data = map[string]any{"sns": 1} },
		"relevance":      func(m *sns.Message) { r := 2.0; m.Content.IOS = &sns.IOSOptions{RelevanceScore: &r} },
		"bad level":      func(m *sns.Message) { m.Content.IOS = &sns.IOSOptions{InterruptionLevel: "loud"} },
		"sender id":      func(m *sns.Message) { m.Content.Sender = sns.From("", "Sam", "") },
		"sender avatar":  func(m *sns.Message) { m.Content.Sender = sns.From("u", "Sam", "http://x.example/a") },
		"bad platform":   func(m *sns.Message) { m.Platforms = []sns.Platform{"symbian"} },
		"bad priority":   func(m *sns.Message) { m.Content.Priority = "urgent" },
		"too many users": func(m *sns.Message) { m.Target.ExternalIDs = make([]string, sns.MaxTargetIDs+1) },
	}
	srv := snstest.NewServer(t)
	c := sns.New(snstest.Key, sns.WithBaseURL(srv.URL))
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := alert()
			mutate(&m)
			_, err := c.Send(context.Background(), m)
			var v *sns.ValidationError
			if !errors.As(err, &v) || !sns.IsInvalid(err) {
				t.Errorf("err %v, want a ValidationError", err)
			}
		})
	}
	if n := len(srv.Headers()); n != 0 {
		t.Errorf("%d invalid messages reached the server", n)
	}

	ok := alert()
	ok.Content = sns.Content{Kind: sns.KindBackground, ContentAvailable: true, Data: map[string]any{"sync": true}}
	if err := ok.Validate(); err != nil {
		t.Errorf("background message: %v", err)
	}
}

func TestSubscriptions(t *testing.T) {
	for name, tc := range clients(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			c := tc.c
			info, err := c.Subscriptions.Upsert(ctx, sns.Subscription{
				Token: "aa11", Platform: sns.PlatformIOS, ExternalID: "user-1",
				Environment: sns.EnvironmentSandbox, Device: &sns.Device{Model: "iPhone17,1", Locale: "en-AU"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if info.ID == "" || info.Platform != sns.PlatformIOS || info.Provider != sns.ProviderAPNs ||
				info.TokenKind != sns.TokenKindAPNsDevice || *info.Environment != sns.EnvironmentSandbox || info.Status != sns.StatusActive {
				t.Errorf("info %+v", info)
			}
			// The v0 method still answers the id.
			id, err := c.RegisterSubscription(ctx, sns.Subscription{Token: "bb22", Platform: "ios", ExternalID: "user-1"})
			if err != nil || id == "" {
				t.Fatalf("v0 register: %q %v", id, err)
			}

			byID, err := c.Subscriptions.Get(ctx, info.ID)
			if err != nil || byID.ID != info.ID {
				t.Fatalf("get by id: %+v %v", byID, err)
			}
			byToken, err := c.GetSubscription(ctx, "bb22")
			if err != nil || byToken.ID != id {
				t.Fatalf("get by token: %+v %v", byToken, err)
			}

			page, next, err := c.Subscriptions.List(ctx, sns.ListSubscriptionsOptions{ExternalID: "user-1", PageSize: 1})
			if err != nil || len(page) != 1 || next == "" {
				t.Fatalf("page: %v %q %v", page, next, err)
			}
			all, err := c.ListUserSubscriptions(ctx, "user-1")
			if err != nil || len(all) != 2 {
				t.Fatalf("list all: %v %v", all, err)
			}
			if _, _, err := c.Subscriptions.List(ctx, sns.ListSubscriptionsOptions{ExternalID: "user-1", Platform: "symbian"}); err == nil {
				t.Error("unknown platform filter was accepted")
			}

			if err := c.Subscriptions.Delete(ctx, "aa11"); err != nil {
				t.Fatal(err)
			}
			if err := c.DeleteSubscription(ctx, "aa11"); err != nil {
				t.Errorf("deleting a missing subscription: %v", err)
			}
			if _, err := c.Subscriptions.Get(ctx, "aa11"); !sns.IsNotFound(err) {
				t.Errorf("get after delete: %v", err)
			}

			if err := c.Users.Delete(ctx, "user-1"); err != nil {
				t.Fatal(err)
			}
			if err := c.DeleteUser(ctx, "user-1"); err != nil {
				t.Errorf("deleting a missing user: %v", err)
			}
			if _, ok := tc.srv.Subscription("bb22"); ok {
				t.Error("user delete left a subscription")
			}
		})
	}
}

// Rows with a OneSignal id go over REST, the rest over sns.v1, and the
// result reports failures at the caller's indices (remove with APL-662).
func TestBatchUpsertSplitsOneSignalRows(t *testing.T) {
	for name, tc := range clients(t) {
		t.Run(name, func(t *testing.T) {
			subs := []sns.Subscription{
				{Token: "t0", ExternalID: "u0"},
				{Token: "t1", ExternalID: "u1", OneSignalID: "os-1"},
				{Token: "", ExternalID: "u2"},                      // fails over Connect
				{Token: "", ExternalID: "u3", OneSignalID: "os-3"}, // fails over REST
				{Token: "t4", ExternalID: "u4", OneSignalID: "os-4"},
				{Token: "t5", ExternalID: "u5"},
			}
			res, err := tc.c.RegisterSubscriptions(context.Background(), subs)
			if err != nil {
				t.Fatal(err)
			}
			if res.Registered != 4 || len(res.Failed) != 2 || res.Failed[0].Index != 2 || res.Failed[1].Index != 3 {
				t.Errorf("result %+v", res)
			}
			legacy := tc.srv.Legacy()
			if len(legacy) != 2 || legacy[0].OneSignalID != "os-1" || legacy[1].OneSignalID != "os-4" {
				t.Errorf("legacy %+v", legacy)
			}
			for _, tok := range []string{"t0", "t5"} {
				if _, ok := tc.srv.Subscription(tok); !ok {
					t.Errorf("%s not registered over sns.v1", tok)
				}
			}
			if _, ok := tc.srv.Subscription("t1"); ok {
				t.Error("a OneSignal row went over sns.v1")
			}
		})
	}
}

func TestUpsertWithOneSignalIDUsesREST(t *testing.T) {
	for name, tc := range clients(t) {
		t.Run(name, func(t *testing.T) {
			id, err := tc.c.RegisterSubscription(context.Background(),
				sns.Subscription{Token: "t1", Platform: "ios", ExternalID: "u1", InstallID: "ledger:d1", OneSignalID: "os-1"})
			if err != nil || id == "" {
				t.Fatalf("%q %v", id, err)
			}
			if l := tc.srv.Legacy(); len(l) != 1 || l[0].OneSignalID != "os-1" || l[0].ExternalID != "u1" {
				t.Errorf("legacy %+v", l)
			}
		})
	}
}

func TestNotifierNeverFailsTheCaller(t *testing.T) {
	srv := snstest.NewServer(t)
	srv.FailNext(100)
	var mu sync.Mutex
	var got []error
	done := make(chan struct{})
	n := sns.NewNotifier(sns.New(snstest.Key, sns.WithBaseURL(srv.URL), sns.WithAttempts(1)))
	n.OnError = func(_ context.Context, _ sns.Message, err error) {
		mu.Lock()
		got = append(got, err)
		mu.Unlock()
		close(done)
	}
	ctx, cancel := context.WithCancel(context.Background())
	n.Notify(ctx, alert())
	cancel() // the request that triggered it ends; the send must not be cancelled
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("OnError not called")
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(got[0].Error(), "503") {
		t.Errorf("err %v", got[0])
	}

	var nilNotifier *sns.Notifier
	nilNotifier.Notify(context.Background(), alert()) // no panic
}

func TestNotifierWithRecorder(t *testing.T) {
	rec := snstest.New()
	n := sns.NewNotifier(rec)
	n.NotifySync(context.Background(), alert())
	if len(rec.Messages()) != 1 {
		t.Errorf("recorded %d", len(rec.Messages()))
	}
}
