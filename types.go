package sns

import "time"

// The typed string enums below use sns-api's REST spellings ("ios", "apns",
// "time-sensitive"), so JSON stays the REST wire shape and a literal like
// Platform: "ios" keeps compiling. The client converts them to sns.v1's proto
// enums. Values are added, never removed.

// Platform is the operating system or runtime an app install runs on.
// SNS delivers to iOS today; the others exist so client and server agree on
// them from day one.
type Platform string

const (
	PlatformIOS     Platform = "ios"
	PlatformIPadOS  Platform = "ipados"
	PlatformMacOS   Platform = "macos"
	PlatformAndroid Platform = "android"
	PlatformWeb     Platform = "web"
)

// Provider is the push service a subscription is delivered through.
type Provider string

const (
	ProviderAPNs    Provider = "apns"
	ProviderFCM     Provider = "fcm"
	ProviderWebPush Provider = "webpush"
)

// TokenKind says what a subscription's token is.
type TokenKind string

const (
	TokenKindAPNsDevice      TokenKind = "apns_device"
	TokenKindFCMRegistration TokenKind = "fcm_registration"
	TokenKindWebPushEndpoint TokenKind = "webpush_endpoint"
)

// Environment is the provider environment a token belongs to. Leave it empty
// when unknown: SNS tries production, then sandbox once, and remembers.
type Environment string

const (
	EnvironmentSandbox    Environment = "sandbox"
	EnvironmentProduction Environment = "production"
)

// PayloadFormat is the payload shape an app build expects. Empty uses the
// app's default.
type PayloadFormat string

const (
	PayloadFormatSNS PayloadFormat = "sns"
	// PayloadFormatOneSignal is for builds that still ship the OneSignal SDK.
	PayloadFormatOneSignal PayloadFormat = "onesignal"
)

// SubscriptionStatus is whether SNS still delivers to a subscription.
type SubscriptionStatus string

const (
	StatusActive  SubscriptionStatus = "active"
	StatusInvalid SubscriptionStatus = "invalid"
)

// Kind is what a message does on the device.
type Kind string

const (
	KindAlert      Kind = "alert"
	KindBackground Kind = "background"
)

// Priority is the provider delivery priority.
type Priority string

const (
	PriorityHigh   Priority = "high"
	PriorityNormal Priority = "normal"
)

// MediaType is the kind of attachment.
type MediaType string

const (
	MediaImage MediaType = "image"
	MediaGIF   MediaType = "gif"
	MediaAudio MediaType = "audio"
	MediaVideo MediaType = "video"
)

// ActionType is how a notification button behaves.
type ActionType string

const (
	ActionDefault     ActionType = "default"
	ActionDestructive ActionType = "destructive"
	// ActionTextInput asks for a text reply. SNS records that a reply
	// happened, never its text.
	ActionTextInput ActionType = "text_input"
	// ActionAuthRequired requires the device to be unlocked.
	ActionAuthRequired ActionType = "auth_required"
)

// InterruptionLevel is iOS's notification interruption level.
type InterruptionLevel string

const (
	InterruptionPassive       InterruptionLevel = "passive"
	InterruptionActive        InterruptionLevel = "active"
	InterruptionTimeSensitive InterruptionLevel = "time-sensitive"
	InterruptionCritical      InterruptionLevel = "critical"
)

// Content is SNS's platform-neutral message. SNS renders it for each
// device's push service and payload format. The common core is here;
// platform-shaped overrides live in their own blocks (IOS today; Android and
// Web are added beside it without changing the core).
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
	Priority Priority `json:"priority,omitempty"`
	// Kind is KindAlert (default) or KindBackground (silent, data only).
	Kind             Kind   `json:"kind,omitempty"`
	ContentAvailable bool   `json:"content_available,omitempty"`
	Badge            *Badge `json:"badge,omitempty"`
	// Sender makes the notification conversation-style. sns-api does not
	// render it yet and answers InvalidArgument when it is set.
	Sender *SenderInfo `json:"sender,omitempty"`
	IOS    *IOSOptions `json:"ios,omitempty"`
}

// Media is an image, gif, audio or video attachment (https only). Build one
// with Image, GIF, Audio or Video.
type Media struct {
	Type MediaType `json:"type"`
	URL  string    `json:"url"`
}

// Action is a notification button. At most 3 per message, with unique ids.
// Build one with Button and its variants.
type Action struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Type is ActionDefault (when empty), ActionDestructive, ActionTextInput
	// or ActionAuthRequired.
	Type ActionType `json:"type,omitempty"`
	URL  string     `json:"url,omitempty"`
}

// SenderInfo is who a conversation-style notification is from (sns.v1
// Content.sender). Build one with From. (The name Sender is taken by the
// interface callers depend on.)
type SenderInfo struct {
	// ID is the app's stable id for the sender.
	ID          string `json:"id"`
	DisplayName string `json:"display_name,omitempty"`
	// AvatarURL is an https URL.
	AvatarURL string `json:"avatar_url,omitempty"`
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

// IOSOptions are Apple-platform overrides.
type IOSOptions struct {
	InterruptionLevel InterruptionLevel `json:"interruption_level,omitempty"`
	// RelevanceScore is between 0 and 1.
	RelevanceScore *float64 `json:"relevance_score,omitempty"`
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

// ToSubscriptions targets subscription ids.
func ToSubscriptions(ids ...string) Target { return Target{SubscriptionIDs: ids} }

// Message is one send.
type Message struct {
	Target  Target  `json:"target"`
	Content Content `json:"content"`
	// Platforms limits delivery to these platforms. Empty means all.
	Platforms []Platform `json:"platforms,omitempty"`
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
	// Platform defaults to PlatformIOS.
	Platform   Platform `json:"platform,omitempty"`
	ExternalID string   `json:"external_id,omitempty"`
	// Environment is "sandbox" or "production"; leave empty when unknown and
	// SNS works it out on the first send.
	Environment Environment `json:"environment,omitempty"`
	// PayloadFormat is "sns" or "onesignal" (app builds that still ship the
	// OneSignal SDK). Empty uses the app's default.
	PayloadFormat PayloadFormat `json:"payload_format,omitempty"`
	OptedIn       *bool         `json:"opted_in,omitempty"`
	InstallID     string        `json:"install_id,omitempty"`
	Device        *Device       `json:"device,omitempty"`
	// TokenKind defaults to the platform's usual kind (an APNs device token).
	TokenKind TokenKind `json:"token_kind,omitempty"`
	// OneSignalID links the OneSignal player id during the migration. sns.v1
	// has no field for it, so a subscription that sets it is registered
	// through REST (legacy_onesignal.go; removed with APL-662).
	OneSignalID string `json:"onesignal_id,omitempty"`
}

// Device describes the install a subscription belongs to, for backends whose
// apps don't run the SNS SDK.
type Device struct {
	Model      string `json:"model,omitempty"`
	OSName     string `json:"os_name,omitempty"`
	OSVersion  string `json:"os_version,omitempty"`
	AppVersion string `json:"app_version,omitempty"`
	AppBuild   string `json:"app_build,omitempty"`
	SDKVersion string `json:"sdk_version,omitempty"`
	// Locale is BCP 47, e.g. "en-AU".
	Locale string `json:"locale,omitempty"`
	// Timezone is IANA, e.g. "Australia/Sydney".
	Timezone string `json:"timezone,omitempty"`
}

// BatchFailure is one subscription a batch could not register. Index is its
// position in the slice the caller passed.
type BatchFailure struct {
	Index int    `json:"index"`
	Error string `json:"error"`
}

type BatchResult struct {
	Registered int            `json:"registered"`
	Failed     []BatchFailure `json:"failed"`
}

// SubscriptionInfo is a registered subscription (the token is never returned).
type SubscriptionInfo struct {
	ID            string             `json:"id"`
	ExternalID    *string            `json:"external_id"`
	DeviceID      string             `json:"device_id,omitempty"`
	Platform      Platform           `json:"platform"`
	Provider      Provider           `json:"provider"`
	TokenKind     TokenKind          `json:"token_kind,omitempty"`
	Environment   *Environment       `json:"environment"`
	PayloadFormat PayloadFormat      `json:"payload_format"`
	Status        SubscriptionStatus `json:"status"`
	OptedIn       bool               `json:"opted_in"`
	Source        string             `json:"source"`
	InvalidReason *string            `json:"invalid_reason"`
	RegisteredAt  time.Time          `json:"registered_at"`
	UpdatedAt     time.Time          `json:"updated_at"`
}

// MessageReport is a message with its delivery counts.
type MessageReport struct {
	ID         string    `json:"id"`
	Content    Content   `json:"content"`
	Recipients int       `json:"recipients"`
	ExpiresAt  time.Time `json:"expires_at"`
	CreatedAt  time.Time `json:"created_at"`
	// Counts has the keys queued, sending, sent and failed.
	Counts map[string]int `json:"counts"`
	// Deliveries is not filled over sns.v1 yet: per-delivery listing
	// (ListDeliveries) is not implemented by sns-api. Kept for callers of v0.
	Deliveries []Delivery `json:"deliveries"`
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
