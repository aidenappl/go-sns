package sns

import (
	"context"
	"log/slog"
	"time"
)

// Notifier sends in the background so a push never fails, slows or blocks
// the write that caused it (an expense saved, a comment posted). Errors are
// reported to OnError (default: slog at warn level), never to the caller.
//
//	n := sns.NewNotifier(client)
//	n.Notify(ctx, msg) // returns at once
type Notifier struct {
	sender Sender
	// Timeout bounds one background send (default 15 s).
	Timeout time.Duration
	// OnError receives each failed send. It must not panic.
	OnError func(ctx context.Context, m Message, err error)
}

// NewNotifier wraps any Sender (*Client, snstest.Recorder).
func NewNotifier(s Sender) *Notifier {
	return &Notifier{sender: s, Timeout: 15 * time.Second}
}

// Notify sends m in a goroutine detached from ctx's cancellation (the
// request that caused it usually ends first) but keeping its values. A nil
// Notifier or Sender does nothing, so wiring SNS stays optional.
func (n *Notifier) Notify(ctx context.Context, m Message) {
	if n == nil || n.sender == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go n.send(ctx, m)
}

// NotifySync is Notify on the caller's goroutine, for jobs and tests. It
// still never returns an error.
func (n *Notifier) NotifySync(ctx context.Context, m Message) {
	if n == nil || n.sender == nil {
		return
	}
	n.send(ctx, m)
}

func (n *Notifier) send(ctx context.Context, m Message) {
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "sns: notifier panicked", slog.Any("panic", r))
		}
	}()
	timeout := n.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if _, err := n.sender.Send(ctx, m); err != nil {
		if n.OnError != nil {
			n.OnError(ctx, m, err)
			return
		}
		// Never log the message content or recipients: they are user data.
		slog.WarnContext(ctx, "sns: notification not sent", slog.String("error", err.Error()))
	}
}
