package sns

import (
	"encoding/json"
	"fmt"
	"net/url"
)

// The server's limits (sns-proto content.proto and sns-api's
// structs.Content.Validate). Checked client-side so a bad message fails at
// the call site, with the field named, before a network round trip. The
// server checks again and stays the authority; the rendered payload size
// (4 KB for APNs) is only checked there.
const (
	MaxActions        = 3
	MaxCollapseKey    = 64
	MaxURLBytes       = 2048
	MaxTTLSeconds     = 28 * 24 * 3600
	MaxTargetIDs      = 10000
	MaxBatchSubscribe = 1000
)

// ValidationError is a message the client refused before sending it.
type ValidationError struct {
	Field  string
	Reason string
}

func (e *ValidationError) Error() string {
	if e.Field == "" {
		return "sns: invalid message: " + e.Reason
	}
	return fmt.Sprintf("sns: invalid message: %s: %s", e.Field, e.Reason)
}

func invalidf(field, format string, args ...any) error {
	return &ValidationError{Field: field, Reason: fmt.Sprintf(format, args...)}
}

// Validate checks the message against the server's rules.
func (m Message) Validate() error {
	if err := m.Target.Validate(); err != nil {
		return err
	}
	for i, p := range m.Platforms {
		switch p {
		case PlatformIOS, PlatformIPadOS, PlatformMacOS, PlatformAndroid, PlatformWeb:
		default:
			return invalidf(fmt.Sprintf("platforms[%d]", i), "unknown platform %q", p)
		}
	}
	return m.Content.Validate()
}

// Validate checks that exactly one id list is set, within the limit.
func (t Target) Validate() error {
	set, n := 0, 0
	for _, l := range [][]string{t.ExternalIDs, t.SubscriptionIDs} {
		if len(l) > 0 {
			set++
			n += len(l)
		}
	}
	if set != 1 {
		return invalidf("target", "needs exactly one of external_ids or subscription_ids")
	}
	if n > MaxTargetIDs {
		return invalidf("target", "lists at most %d ids", MaxTargetIDs)
	}
	return nil
}

// Validate checks the content against the server's rules.
func (c Content) Validate() error {
	switch c.Kind {
	case "", KindAlert:
		if c.Title == "" && c.Body == "" {
			return invalidf("content", "an alert needs a title or a body")
		}
	case KindBackground:
		if c.Title != "" || c.Body != "" || c.Subtitle != "" || len(c.Actions) > 0 || c.Media != nil {
			return invalidf("content", "a background message carries data only: no title, subtitle, body, media or actions")
		}
	default:
		return invalidf("kind", "must be alert or background")
	}
	switch c.Priority {
	case "", PriorityHigh, PriorityNormal:
	default:
		return invalidf("priority", "must be high or normal")
	}
	if c.URL != "" {
		if err := checkURL("url", c.URL, false); err != nil {
			return err
		}
	}
	if c.Media != nil {
		switch c.Media.Type {
		case MediaImage, MediaGIF, MediaAudio, MediaVideo:
		default:
			return invalidf("media.type", "must be image, gif, audio or video")
		}
		if err := checkURL("media.url", c.Media.URL, true); err != nil {
			return err
		}
	}
	if len(c.Actions) > MaxActions {
		return invalidf("actions", "at most %d", MaxActions)
	}
	seen := map[string]bool{}
	for i, a := range c.Actions {
		field := fmt.Sprintf("actions[%d]", i)
		if a.ID == "" || a.Title == "" {
			return invalidf(field, "needs an id and a title")
		}
		if seen[a.ID] {
			return invalidf(field, "duplicate id %q", a.ID)
		}
		seen[a.ID] = true
		switch a.Type {
		case "", ActionDefault, ActionDestructive, ActionTextInput, ActionAuthRequired:
		default:
			return invalidf(field+".type", "must be default, destructive, text_input or auth_required")
		}
		if a.URL != "" {
			if err := checkURL(field+".url", a.URL, false); err != nil {
				return err
			}
		}
	}
	if len(c.CollapseKey) > MaxCollapseKey {
		return invalidf("collapse_key", "at most %d bytes", MaxCollapseKey)
	}
	if c.TTLSeconds != nil && (*c.TTLSeconds < 0 || *c.TTLSeconds > MaxTTLSeconds) {
		return invalidf("ttl_seconds", "must be between 0 and %d", MaxTTLSeconds)
	}
	if b := c.Badge; b != nil {
		if (b.Set == nil) == (b.Increment == nil) {
			return invalidf("badge", "needs exactly one of set or increment")
		}
		if b.Set != nil && *b.Set < 0 {
			return invalidf("badge.set", "must be 0 or more")
		}
	}
	if s := c.Sender; s != nil {
		if s.ID == "" {
			return invalidf("sender.id", "is required")
		}
		if s.AvatarURL != "" {
			if err := checkURL("sender.avatar_url", s.AvatarURL, true); err != nil {
				return err
			}
		}
	}
	if o := c.IOS; o != nil {
		switch o.InterruptionLevel {
		case "", InterruptionPassive, InterruptionActive, InterruptionTimeSensitive, InterruptionCritical:
		default:
			return invalidf("ios.interruption_level", "must be passive, active, time-sensitive or critical")
		}
		if r := o.RelevanceScore; r != nil && (*r < 0 || *r > 1) {
			return invalidf("ios.relevance_score", "must be between 0 and 1")
		}
	}
	if c.Data != nil {
		if _, err := json.Marshal(c.Data); err != nil {
			return invalidf("data", "%v", err)
		}
		if _, reserved := c.Data["sns"]; reserved {
			return invalidf("data.sns", "is reserved for SNS")
		}
	}
	return nil
}

func checkURL(field, raw string, httpsOnly bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return invalidf(field, "must be an absolute URL")
	}
	if httpsOnly && u.Scheme != "https" {
		return invalidf(field, "must be https")
	}
	if len(raw) > MaxURLBytes {
		return invalidf(field, "must be at most %d bytes", MaxURLBytes)
	}
	return nil
}
