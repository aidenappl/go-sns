package sns

import (
	"context"
	"regexp"

	"connectrpc.com/connect"
	snsv1 "github.com/aidenappl/sns-proto/gen/go/sns/v1"
	"github.com/aidenappl/sns-proto/gen/go/sns/v1/snsv1connect"
)

// UsersClient manages the users (your external ids) SNS knows about.
type UsersClient struct {
	c   *Client
	rpc snsv1connect.UsersServiceClient
}

// Delete removes a user with their devices and subscriptions (account
// deletion). A user that doesn't exist is not an error.
func (u *UsersClient) Delete(ctx context.Context, externalID string) error {
	_, err := u.rpc.DeleteUser(ctx, connect.NewRequest(&snsv1.DeleteUserRequest{ExternalId: externalID}))
	if err = wrapErr(err); IsNotFound(err) {
		return nil
	}
	return err
}

// SubscriptionsClient manages push tokens.
type SubscriptionsClient struct {
	c   *Client
	rpc snsv1connect.SubscriptionsServiceClient
}

// Upsert registers a push token, or updates it (and reactivates it if SNS had
// marked it invalid) when it is already registered.
func (s *SubscriptionsClient) Upsert(ctx context.Context, sub Subscription) (*SubscriptionInfo, error) {
	if sub.OneSignalID != "" {
		return s.c.legacyUpsert(ctx, sub)
	}
	req, err := subscriptionToProto(sub)
	if err != nil {
		return nil, err
	}
	res, err := s.rpc.RegisterSubscription(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, wrapErr(err)
	}
	return subscriptionFromProto(res.Msg.GetSubscription()), nil
}

// BatchUpsert registers up to MaxBatchSubscribe tokens (backfills). A failure
// on one token doesn't fail the batch: it is reported in Failed, with its
// index in subs.
func (s *SubscriptionsClient) BatchUpsert(ctx context.Context, subs []Subscription) (*BatchResult, error) {
	if len(subs) > MaxBatchSubscribe {
		return nil, invalidf("subscriptions", "at most %d per batch", MaxBatchSubscribe)
	}
	// Rows carrying a OneSignal id go through REST (legacy_onesignal.go);
	// the rest through sns.v1. idx maps each part back to subs.
	var modern, legacy []Subscription
	var modernIdx, legacyIdx []int
	for i, sub := range subs {
		if sub.OneSignalID != "" {
			legacy, legacyIdx = append(legacy, sub), append(legacyIdx, i)
		} else {
			modern, modernIdx = append(modern, sub), append(modernIdx, i)
		}
	}
	out := &BatchResult{Failed: []BatchFailure{}}
	if len(modern) > 0 {
		req := &snsv1.BatchRegisterSubscriptionsRequest{}
		for _, sub := range modern {
			p, err := subscriptionToProto(sub)
			if err != nil {
				return nil, err
			}
			req.Subscriptions = append(req.Subscriptions, p)
		}
		res, err := s.rpc.BatchRegisterSubscriptions(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, wrapErr(err)
		}
		out.Registered += int(res.Msg.GetRegistered())
		for _, f := range res.Msg.GetFailed() {
			out.Failed = append(out.Failed, BatchFailure{Index: remap(modernIdx, int(f.GetIndex())), Error: f.GetError()})
		}
	}
	if len(legacy) > 0 {
		res, err := s.c.legacyBatchUpsert(ctx, legacy)
		if err != nil {
			return nil, err
		}
		out.Registered += res.Registered
		for _, f := range res.Failed {
			out.Failed = append(out.Failed, BatchFailure{Index: remap(legacyIdx, f.Index), Error: f.Error})
		}
	}
	sortFailures(out.Failed)
	return out, nil
}

func remap(idx []int, i int) int {
	if i >= 0 && i < len(idx) {
		return idx[i]
	}
	return i
}

func sortFailures(f []BatchFailure) {
	for i := 1; i < len(f); i++ {
		for j := i; j > 0 && f[j].Index < f[j-1].Index; j-- {
			f[j], f[j-1] = f[j-1], f[j]
		}
	}
}

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ref names a subscription by id when ref looks like one (a UUID) and by its
// raw token otherwise. APNs tokens are hex without dashes, so they never
// look like an id.
func ref(idOrToken string) (id, token string) {
	if uuidRE.MatchString(idOrToken) {
		return idOrToken, ""
	}
	return "", idOrToken
}

// Get looks a subscription up by its id or raw token.
func (s *SubscriptionsClient) Get(ctx context.Context, idOrToken string) (*SubscriptionInfo, error) {
	req := &snsv1.GetSubscriptionRequest{}
	if id, tok := ref(idOrToken); id != "" {
		req.Lookup = &snsv1.GetSubscriptionRequest_Id{Id: id}
	} else {
		req.Lookup = &snsv1.GetSubscriptionRequest_Token{Token: tok}
	}
	res, err := s.rpc.GetSubscription(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, wrapErr(err)
	}
	return subscriptionFromProto(res.Msg.GetSubscription()), nil
}

// Delete removes a subscription by id or raw token (logout). A subscription
// that doesn't exist is not an error.
func (s *SubscriptionsClient) Delete(ctx context.Context, idOrToken string) error {
	req := &snsv1.DeleteSubscriptionRequest{}
	if id, tok := ref(idOrToken); id != "" {
		req.Lookup = &snsv1.DeleteSubscriptionRequest_Id{Id: id}
	} else {
		req.Lookup = &snsv1.DeleteSubscriptionRequest_Token{Token: tok}
	}
	_, err := s.rpc.DeleteSubscription(ctx, connect.NewRequest(req))
	if err = wrapErr(err); IsNotFound(err) {
		return nil
	}
	return err
}

// ListSubscriptionsOptions filters List. sns-api requires ExternalID today
// (listing a whole app answers Unimplemented).
type ListSubscriptionsOptions struct {
	ExternalID string
	Status     SubscriptionStatus
	Platform   Platform
	// PageSize defaults to the server's maximum (100).
	PageSize  int
	PageToken string
}

// List returns one page of subscriptions and the token for the next page
// ("" on the last).
func (s *SubscriptionsClient) List(ctx context.Context, o ListSubscriptionsOptions) ([]SubscriptionInfo, string, error) {
	req := &snsv1.ListSubscriptionsRequest{ExternalId: o.ExternalID, PageSize: int32(o.PageSize), PageToken: o.PageToken}
	var err error
	if req.Status, err = toEnum[snsv1.SubscriptionStatus]("status", "SUBSCRIPTION_STATUS_", string(o.Status), snsv1.SubscriptionStatus_value); err != nil {
		return nil, "", err
	}
	if req.Platform, err = toEnum[snsv1.Platform]("platform", "PLATFORM_", string(o.Platform), snsv1.Platform_value); err != nil {
		return nil, "", err
	}
	res, err := s.rpc.ListSubscriptions(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, "", wrapErr(err)
	}
	out := make([]SubscriptionInfo, 0, len(res.Msg.GetSubscriptions()))
	for _, x := range res.Msg.GetSubscriptions() {
		out = append(out, *subscriptionFromProto(x))
	}
	return out, res.Msg.GetNextPageToken(), nil
}

// ListAll follows List's pages to the end.
func (s *SubscriptionsClient) ListAll(ctx context.Context, o ListSubscriptionsOptions) ([]SubscriptionInfo, error) {
	var all []SubscriptionInfo
	for {
		page, next, err := s.List(ctx, o)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if next == "" {
			return all, nil
		}
		o.PageToken = next
	}
}
