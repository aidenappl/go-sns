// Package snstest provides a fake sns.Sender for tests.
package snstest

import (
	"context"
	"fmt"
	"sync"

	sns "github.com/aidenappl/go-sns"
)

// Recorder captures messages instead of sending them.
type Recorder struct {
	mu   sync.Mutex
	sent []sns.Message
	// Err, when set, is returned by Send (the message is still recorded).
	Err error
}

var _ sns.Sender = (*Recorder)(nil)

func New() *Recorder { return &Recorder{} }

func (r *Recorder) Send(_ context.Context, m sns.Message) (*sns.SendResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, m)
	if r.Err != nil {
		return nil, r.Err
	}
	n := len(m.Target.ExternalIDs) + len(m.Target.SubscriptionIDs)
	return &sns.SendResult{ID: fmt.Sprintf("recorded-%d", len(r.sent)), Recipients: n}, nil
}

// Messages returns a copy of what was sent.
func (r *Recorder) Messages() []sns.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sns.Message(nil), r.sent...)
}

// Reset clears the capture.
func (r *Recorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = nil
}
