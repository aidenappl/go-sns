package sns

import "time"

// Content is SNS's platform-neutral message. SNS renders it for each
// device's push service and payload format.
type Content struct {
	Title    string `json:"title,omitempty"`
	Subtitle string `json:"subtitle,omitempty"`
	Body     string `json:"body,omitempty"`
	// URL opens when the notification is tapped (deep link or https).
	URL     string   `json:"url,omitempty"`
	Media   *Media   `json:"media,omitempty"`
	Actions []Action `json:"actions,omitempty"`
	// ThreadKey groups notifications in Notification Center.
	ThreadKey string `json:"thread_key,omitempty"`
	// CollapseKey replaces an earlier notification with the same key (≤ 64 bytes).
	CollapseKey string `json:"collapse_key,omitempty"`
	// Category names an action set the app registered.
	Category string         `json:"category,omitempty"`
	Data     map[string]any `json:"data,omitempty"`
	// TTLSeconds bounds how long delivery is attempted. 0 = now or never.
	TTLSeconds *int `json:"ttl_seconds,omitempty"`
	// Priority is PriorityHigh (default for alerts) or PriorityNormal.
	Priority string `json:"priority,omitempty"`
	// Kind is KindAlert (default) or KindBackground (silent, data only).
	Kind             string      `json:"kind,omitempty"`
	ContentAvailable bool        `json:"content_available,omitempty"`
	Badge            *Badge      `json:"badge,omitempty"`
	IOS              *IOSOptions `json:"ios,omitempty"`
}

const (
	KindAlert      = "alert"
	KindBackground = "background"
	PriorityHigh   = "high"
	PriorityNormal = "normal"
)

// Media is an image, gif, audio or video attachment (https only).
type Media struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// Action is a notification button. At most 3 per message.
type Action struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Type is default, destructive, text_input or auth_required.
	Type string `json:"type,omitempty"`
	URL  string `json:"url,omitempty"`
}

// Badge sets or increments the app icon badge. Use SetBadge or IncrementBadge.
type Badge struct {
	Set       *int `json:"set,omitempty"`
	Increment *int `json:"increment,omitempty"`
}

// SetBadge sets the badge to n.
func SetBadge(n int) *Badge { return &Badge{Set: &n} }

// IncrementBadge adds n to the badge.
func IncrementBadge(n int) *Badge { return &Badge{Increment: &n} }

type IOSOptions struct {
	// InterruptionLevel is passive, active, time-sensitive or critical.
	InterruptionLevel string   `json:"interruption_level,omitempty"`
	RelevanceScore    *float64 `json:"relevance_score,omitempty"`
	// Sound is a bundled sound name, "default", or "none" for silence.
	Sound      string `json:"sound,omitempty"`
	SummaryArg string `json:"summary_arg,omitempty"`
}

// Target selects recipients. Set exactly one list (at most 10,000 ids).
type Target struct {
	ExternalIDs     []string `json:"external_ids,omitempty"`
	SubscriptionIDs []string `json:"subscription_ids,omitempty"`
}

// ToUsers targets your own user ids.
func ToUsers(externalIDs ...string) Target { return Target{ExternalIDs: externalIDs} }

// Message is one send.
type Message struct {
	Target  Target  `json:"target"`
	Content Content `json:"content"`
	// IdempotencyKey makes retries safe: the same key returns the first
	// message instead of sending again. When empty the client generates one
	// per Send call, so its own retries never double-send.
	IdempotencyKey string `json:"-"`
}

type SendResult struct {
	ID         string `json:"id"`
	Recipients int    `json:"recipients"`
	// ExternalIDsWithoutSubscriptions counts targeted users SNS can't reach.
	ExternalIDsWithoutSubscriptions int  `json:"external_ids_without_subscriptions"`
	Duplicate                       bool `json:"duplicate"`
}

// Subscription registers one push token.
type Subscription struct {
	Token string `json:"token"`
	// Platform defaults to "ios".
	Platform   string `json:"platform,omitempty"`
	ExternalID string `json:"external_id,omitempty"`
	// Environment is "sandbox" or "production"; leave empty when unknown and
	// SNS works it out on the first send.
	Environment string `json:"environment,omitempty"`
	// PayloadFormat is "sns" or "onesignal" (app builds that still ship the
	// OneSignal SDK). Empty uses the app's default.
	PayloadFormat string  `json:"payload_format,omitempty"`
	OptedIn       *bool   `json:"opted_in,omitempty"`
	InstallID     string  `json:"install_id,omitempty"`
	Device        *Device `json:"device,omitempty"`
	// OneSignalID links the OneSignal player id during the migration.
	OneSignalID string `json:"onesignal_id,omitempty"`
}

type Device struct {
	Model      string `json:"model,omitempty"`
	OSVersion  string `json:"os_version,omitempty"`
	AppVersion string `json:"app_version,omitempty"`
	Timezone   string `json:"timezone,omitempty"`
}

type BatchResult struct {
	Registered int `json:"registered"`
	Failed     []struct {
		Index int    `json:"index"`
		Error string `json:"error"`
	} `json:"failed"`
}

// SubscriptionInfo is a registered subscription (the token is never returned).
type SubscriptionInfo struct {
	ID            string    `json:"id"`
	ExternalID    *string   `json:"external_id"`
	Platform      string    `json:"platform"`
	Provider      string    `json:"provider"`
	Environment   *string   `json:"environment"`
	PayloadFormat string    `json:"payload_format"`
	Status        string    `json:"status"`
	OptedIn       bool      `json:"opted_in"`
	Source        string    `json:"source"`
	InvalidReason *string   `json:"invalid_reason"`
	RegisteredAt  time.Time `json:"registered_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// MessageReport is a message with its delivery counts.
type MessageReport struct {
	ID         string         `json:"id"`
	Content    Content        `json:"content"`
	Recipients int            `json:"recipients"`
	ExpiresAt  time.Time      `json:"expires_at"`
	CreatedAt  time.Time      `json:"created_at"`
	Counts     map[string]int `json:"counts"`
	Deliveries []Delivery     `json:"deliveries"`
}

type Delivery struct {
	ID             string     `json:"id"`
	SubscriptionID string     `json:"subscription_id"`
	Status         string     `json:"status"`
	Outcome        *string    `json:"outcome"`
	Attempts       int        `json:"attempts"`
	Environment    *string    `json:"environment"`
	ProviderStatus *int       `json:"provider_status"`
	ProviderReason *string    `json:"provider_reason"`
	SentAt         *time.Time `json:"sent_at"`
}
