package sns

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	snsv1 "github.com/aidenappl/sns-proto/gen/go/sns/v1"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Conversion between go-sns's REST-spelled types and sns.v1's proto enums.
// The proto enum value names are the REST string upper-cased with the enum's
// prefix ("ios" ↔ PLATFORM_IOS, "time-sensitive" ↔
// INTERRUPTION_LEVEL_TIME_SENSITIVE), which is what toEnum/fromEnum rely on.

type protoEnum interface {
	~int32
	String() string
}

// toEnum maps a REST string onto the proto enum whose value names start with
// prefix. Empty is UNSPECIFIED; an unknown value is an error, never a silent
// UNSPECIFIED (that would mean "default", not what the caller asked for).
func toEnum[E protoEnum](field, prefix, v string, values map[string]int32) (E, error) {
	if v == "" {
		return 0, nil
	}
	name := prefix + strings.ToUpper(strings.NewReplacer("-", "_").Replace(v))
	n, ok := values[name]
	if !ok {
		return 0, &ValidationError{Field: field, Reason: fmt.Sprintf("unknown value %q", v)}
	}
	return E(n), nil
}

// fromEnum is toEnum's inverse. UNSPECIFIED is "".
func fromEnum[E protoEnum](prefix string, e E) string {
	if e == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(e.String(), prefix))
}

func messageToProto(m Message) (*snsv1.SendMessageRequest, error) {
	content, err := contentToProto(m.Content)
	if err != nil {
		return nil, err
	}
	req := &snsv1.SendMessageRequest{
		Target:         &snsv1.Target{ExternalIds: m.Target.ExternalIDs, SubscriptionIds: m.Target.SubscriptionIDs},
		Content:        content,
		IdempotencyKey: m.IdempotencyKey,
	}
	for i, p := range m.Platforms {
		v, err := toEnum[snsv1.Platform](fmt.Sprintf("platforms[%d]", i), "PLATFORM_", string(p), snsv1.Platform_value)
		if err != nil {
			return nil, err
		}
		req.Platforms = append(req.Platforms, v)
	}
	return req, nil
}

func contentToProto(c Content) (*snsv1.Content, error) {
	out := &snsv1.Content{
		Title: c.Title, Subtitle: c.Subtitle, Body: c.Body, Url: c.URL,
		ThreadKey: c.ThreadKey, CollapseKey: c.CollapseKey, Category: c.Category,
		ContentAvailable: c.ContentAvailable,
	}
	var err error
	if out.Priority, err = toEnum[snsv1.Priority]("priority", "PRIORITY_", string(c.Priority), snsv1.Priority_value); err != nil {
		return nil, err
	}
	if out.Kind, err = toEnum[snsv1.Kind]("kind", "KIND_", string(c.Kind), snsv1.Kind_value); err != nil {
		return nil, err
	}
	if c.Media != nil {
		t, err := toEnum[snsv1.MediaType]("media.type", "MEDIA_TYPE_", string(c.Media.Type), snsv1.MediaType_value)
		if err != nil {
			return nil, err
		}
		out.Media = &snsv1.Media{Type: t, Url: c.Media.URL}
	}
	for i, a := range c.Actions {
		t, err := toEnum[snsv1.ActionType](fmt.Sprintf("actions[%d].type", i), "ACTION_TYPE_", string(a.Type), snsv1.ActionType_value)
		if err != nil {
			return nil, err
		}
		out.Actions = append(out.Actions, &snsv1.Action{Id: a.ID, Title: a.Title, Type: t, Url: a.URL})
	}
	if c.Data != nil {
		if out.Data, err = dataToStruct(c.Data); err != nil {
			return nil, err
		}
	}
	if c.TTLSeconds != nil {
		n := int32(*c.TTLSeconds)
		out.TtlSeconds = &n
	}
	if b := c.Badge; b != nil {
		switch {
		case b.Set != nil:
			out.Badge = &snsv1.Badge{Value: &snsv1.Badge_Set{Set: int32(*b.Set)}}
		case b.Increment != nil:
			out.Badge = &snsv1.Badge{Value: &snsv1.Badge_Increment{Increment: int32(*b.Increment)}}
		}
	}
	if s := c.Sender; s != nil {
		out.Sender = &snsv1.Sender{Id: s.ID, DisplayName: s.DisplayName, AvatarUrl: s.AvatarURL}
	}
	if o := c.IOS; o != nil {
		lvl, err := toEnum[snsv1.InterruptionLevel]("ios.interruption_level", "INTERRUPTION_LEVEL_", string(o.InterruptionLevel), snsv1.InterruptionLevel_value)
		if err != nil {
			return nil, err
		}
		out.Ios = &snsv1.IosOptions{InterruptionLevel: lvl, RelevanceScore: o.RelevanceScore, Sound: o.Sound, SummaryArg: o.SummaryArg}
	}
	return out, nil
}

// dataToStruct converts app data through JSON, so any JSON-encodable map
// works ([]string, nested structs, ints), not just the types structpb takes.
func dataToStruct(d map[string]any) (*structpb.Struct, error) {
	raw, err := json.Marshal(d)
	if err != nil {
		return nil, &ValidationError{Field: "data", Reason: err.Error()}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, &ValidationError{Field: "data", Reason: err.Error()}
	}
	s, err := structpb.NewStruct(m)
	if err != nil {
		return nil, &ValidationError{Field: "data", Reason: err.Error()}
	}
	return s, nil
}

func contentFromProto(c *snsv1.Content) Content {
	if c == nil {
		return Content{}
	}
	out := Content{
		Title: c.GetTitle(), Subtitle: c.GetSubtitle(), Body: c.GetBody(), URL: c.GetUrl(),
		ThreadKey: c.GetThreadKey(), CollapseKey: c.GetCollapseKey(), Category: c.GetCategory(),
		Priority:         Priority(fromEnum("PRIORITY_", c.GetPriority())),
		Kind:             Kind(fromEnum("KIND_", c.GetKind())),
		ContentAvailable: c.GetContentAvailable(),
	}
	if m := c.GetMedia(); m != nil {
		out.Media = &Media{Type: MediaType(fromEnum("MEDIA_TYPE_", m.GetType())), URL: m.GetUrl()}
	}
	for _, a := range c.GetActions() {
		out.Actions = append(out.Actions, Action{ID: a.GetId(), Title: a.GetTitle(), Type: ActionType(fromEnum("ACTION_TYPE_", a.GetType())), URL: a.GetUrl()})
	}
	if d := c.GetData(); d != nil {
		out.Data = d.AsMap()
	}
	if c.TtlSeconds != nil {
		n := int(c.GetTtlSeconds())
		out.TTLSeconds = &n
	}
	if b := c.GetBadge(); b != nil {
		switch v := b.GetValue().(type) {
		case *snsv1.Badge_Set:
			out.Badge = SetBadge(int(v.Set))
		case *snsv1.Badge_Increment:
			out.Badge = IncrementBadge(int(v.Increment))
		}
	}
	if s := c.GetSender(); s != nil {
		out.Sender = &SenderInfo{ID: s.GetId(), DisplayName: s.GetDisplayName(), AvatarURL: s.GetAvatarUrl()}
	}
	if o := c.GetIos(); o != nil {
		out.IOS = &IOSOptions{
			InterruptionLevel: InterruptionLevel(strings.ReplaceAll(fromEnum("INTERRUPTION_LEVEL_", o.GetInterruptionLevel()), "_", "-")),
			RelevanceScore:    o.RelevanceScore, Sound: o.GetSound(), SummaryArg: o.GetSummaryArg(),
		}
	}
	return out
}

func messageReportFromProto(m *snsv1.Message) *MessageReport {
	if m == nil {
		return &MessageReport{}
	}
	out := &MessageReport{
		ID: m.GetId(), Content: contentFromProto(m.GetContent()), Recipients: int(m.GetRecipients()),
		CreatedAt: tsTime(m.GetCreatedAt()), ExpiresAt: tsTime(m.GetExpiresAt()),
	}
	if c := m.GetCounts(); c != nil {
		out.Counts = map[string]int{
			"queued": int(c.GetQueued()), "sending": int(c.GetSending()),
			"sent": int(c.GetSent()), "failed": int(c.GetFailed()),
		}
	}
	return out
}

func subscriptionToProto(s Subscription) (*snsv1.RegisterSubscriptionRequest, error) {
	out := &snsv1.RegisterSubscriptionRequest{Token: s.Token, OptedIn: s.OptedIn, InstallId: s.InstallID}
	var err error
	if out.Platform, err = toEnum[snsv1.Platform]("platform", "PLATFORM_", string(s.Platform), snsv1.Platform_value); err != nil {
		return nil, err
	}
	if out.Environment, err = toEnum[snsv1.Environment]("environment", "ENVIRONMENT_", string(s.Environment), snsv1.Environment_value); err != nil {
		return nil, err
	}
	if out.PayloadFormat, err = toEnum[snsv1.PayloadFormat]("payload_format", "PAYLOAD_FORMAT_", string(s.PayloadFormat), snsv1.PayloadFormat_value); err != nil {
		return nil, err
	}
	if out.TokenKind, err = toEnum[snsv1.TokenKind]("token_kind", "TOKEN_KIND_", string(s.TokenKind), snsv1.TokenKind_value); err != nil {
		return nil, err
	}
	if s.ExternalID != "" {
		id := s.ExternalID
		out.ExternalId = &id
	}
	if d := s.Device; d != nil {
		out.Device = &snsv1.DeviceInfo{
			Model: d.Model, OsName: d.OSName, OsVersion: d.OSVersion, AppVersion: d.AppVersion,
			AppBuild: d.AppBuild, SdkVersion: d.SDKVersion, Locale: d.Locale, Timezone: d.Timezone,
		}
	}
	return out, nil
}

func subscriptionFromProto(s *snsv1.Subscription) *SubscriptionInfo {
	if s == nil {
		return &SubscriptionInfo{}
	}
	out := &SubscriptionInfo{
		ID:            s.GetId(),
		DeviceID:      s.GetDeviceId(),
		Platform:      Platform(fromEnum("PLATFORM_", s.GetPlatform())),
		Provider:      Provider(fromEnum("PROVIDER_", s.GetProvider())),
		TokenKind:     TokenKind(fromEnum("TOKEN_KIND_", s.GetTokenKind())),
		PayloadFormat: PayloadFormat(fromEnum("PAYLOAD_FORMAT_", s.GetPayloadFormat())),
		Status:        SubscriptionStatus(fromEnum("SUBSCRIPTION_STATUS_", s.GetStatus())),
		OptedIn:       s.GetOptedIn(),
		Source:        fromEnum("SOURCE_", s.GetSource()),
		RegisteredAt:  tsTime(s.GetRegisteredAt()),
		UpdatedAt:     tsTime(s.GetUpdatedAt()),
	}
	if v := s.GetExternalId(); v != "" {
		out.ExternalID = &v
	}
	if v := Environment(fromEnum("ENVIRONMENT_", s.GetEnvironment())); v != "" {
		out.Environment = &v
	}
	if v := s.GetInvalidReason(); v != "" {
		out.InvalidReason = &v
	}
	return out
}

func tsTime(t *timestamppb.Timestamp) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.AsTime()
}
