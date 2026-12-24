package registry

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/beckn-one/beckn-onix/pkg/log"
	"github.com/beckn-one/beckn-onix/pkg/model"
	"github.com/beckn-one/beckn-onix/pkg/plugin/definition"
	"github.com/beckn-one/beckn-onix/pkg/plugin/implementation/internal/signing"
	"github.com/beckn-one/beckn-onix/pkg/telemetry"
	"github.com/hashicorp/go-retryablehttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

const defaultCacheTTL = 5 * time.Minute

// codeSubscriberNotFound is used when the registry answers a lookup with a NACK.
const codeSubscriberNotFound = "AUT_SUBSCRIBER_NOT_FOUND"

// Config holds configuration parameters for the registry client.
type Config struct {
	URL          string        `yaml:"url" json:"url"`
	CacheTTL     time.Duration `yaml:"cacheTTL" json:"cacheTTL"`
	RetryMax     int           `yaml:"retry_max" json:"retry_max"`
	RetryWaitMin time.Duration `yaml:"retry_wait_min" json:"retry_wait_min"`
	RetryWaitMax time.Duration `yaml:"retry_wait_max" json:"retry_wait_max"`

	// When all three are set, lookups are signed with this node's key and
	// name the key ID "ukId" instead of "key_id". Left empty, lookups are sent
	// unsigned, as before.
	SubscriberID      string `yaml:"subscriber_id" json:"subscriber_id"`
	KeyID             string `yaml:"key_id" json:"key_id"`
	SigningPrivateKey string `yaml:"signing_private_key" json:"signing_private_key"`
}

// String keeps the signing key out of logs that print the config.
func (c Config) String() string {
	if c.SigningPrivateKey != "" {
		c.SigningPrivateKey = "[REDACTED]"
	}
	type plain Config
	return fmt.Sprintf("%+v", plain(c))
}

// RegistryClient encapsulates the logic for calling the registry endpoints.
type RegistryClient struct {
	config   *Config
	client   *retryablehttp.Client
	cache    definition.Cache
	cacheTTL time.Duration
}

// validate checks if the provided registry configuration is valid.
func validate(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("registry config cannot be nil")
	}
	if cfg.URL == "" {
		return fmt.Errorf("registry URL cannot be empty")
	}
	if cfg.SubscriberID != "" || cfg.KeyID != "" || cfg.SigningPrivateKey != "" {
		if cfg.SubscriberID == "" || cfg.KeyID == "" || cfg.SigningPrivateKey == "" {
			return fmt.Errorf("subscriber_id, key_id and signing_private_key must be set together to sign registry lookups")
		}
		seed, err := base64.StdEncoding.DecodeString(cfg.SigningPrivateKey)
		if err != nil {
			return fmt.Errorf("signing_private_key is not valid base64: %w", err)
		}
		if len(seed) != ed25519.SeedSize {
			return fmt.Errorf("signing_private_key is %d bytes, want a %d-byte ed25519 seed", len(seed), ed25519.SeedSize)
		}
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		// Lookups with such a URL cannot succeed, but releases before 1.9.5
		// started with one (for example a placeholder on a module that never
		// verifies signatures), so the 1.9 line only warns.
		log.Warnf(context.Background(), "registry URL %q is not an absolute http(s) URL; registry lookups will fail", cfg.URL)
		return nil
	}
	if u.Scheme == "http" {
		// The registry is where signing keys come from. Over plain http anyone
		// on the path can replace them.
		log.Warnf(context.Background(), "registry URL %q uses plain http: key lookups can be tampered with in transit; use https outside local development", cfg.URL)
	}
	return nil
}

// recordsForSubscriber drops records that are not for the subscriber that was
// asked for. The registry's answer is not trusted on this: a record for
// another subscriber, returned under this lookup, would let that subscriber's
// key verify messages sent in this one's name. A lookup with no subscriber ID
// is returned as is.
func recordsForSubscriber(ctx context.Context, results []model.Subscription, subscriberID string) []model.Subscription {
	if subscriberID == "" {
		return results
	}
	kept := make([]model.Subscription, 0, len(results))
	for _, r := range results {
		if !model.SameSubscriberID(r.SubscriberID, subscriberID) {
			log.Warnf(ctx, "registry lookup for subscriber %q returned a record for %q; ignored", subscriberID, r.SubscriberID)
			continue
		}
		kept = append(kept, r)
	}
	return kept
}

// New creates a new instance of RegistryClient.
func New(ctx context.Context, cache definition.Cache, cfg *Config) (*RegistryClient, func() error, error) {
	log.Debugf(ctx, "Initializing Registry client with config: %+v", cfg)

	if err := validate(cfg); err != nil {
		return nil, nil, err
	}

	rc := retryablehttp.NewClient()

	// Configure retry settings if provided
	if cfg.RetryMax > 0 {
		rc.RetryMax = cfg.RetryMax
	}
	if cfg.RetryWaitMin > 0 {
		rc.RetryWaitMin = cfg.RetryWaitMin
	}
	if cfg.RetryWaitMax > 0 {
		rc.RetryWaitMax = cfg.RetryWaitMax
	}

	ttl := cfg.CacheTTL
	if ttl <= 0 {
		ttl = defaultCacheTTL
	}

	client := &RegistryClient{
		config:   cfg,
		client:   rc,
		cache:    cache,
		cacheTTL: ttl,
	}

	// Cleanup function
	closer := func() error {
		log.Debugf(ctx, "Cleaning up Registry client resources")
		if client.client != nil {
			client.client.HTTPClient.CloseIdleConnections()
		}
		return nil
	}

	log.Infof(ctx, "Registry client is created successfully")
	return client, closer, nil
}

// Subscribe calls the /subscribe endpoint with retry.
func (c *RegistryClient) Subscribe(ctx context.Context, subscription *model.Subscription) error {
	subscribeURL := fmt.Sprintf("%s/subscribe", c.config.URL)

	jsonData, err := json.Marshal(subscription)
	if err != nil {
		return model.NewBadReqErr("", fmt.Errorf("failed to marshal subscription data: %w", err))
	}

	req, err := retryablehttp.NewRequest("POST", subscribeURL, bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(ctx)

	log.Debugf(ctx, "Making subscribe request to: %s", subscribeURL)
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to send subscribe request with retry: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		log.Errorf(ctx, nil, "Subscribe request failed with status: %s, response: %s", resp.Status, string(body))
		return fmt.Errorf("subscribe request failed with status: %s", resp.Status)
	}

	log.Debugf(ctx, "Subscribe request is initiated successfully")
	return nil
}

// Lookup calls the /lookup endpoint with retry and returns a slice of Subscription.
// Results are cached using the subscriber ID and key ID as the cache key.
// On a cache hit the network call is skipped entirely.
func (c *RegistryClient) Lookup(ctx context.Context, subscription *model.Subscription) ([]model.Subscription, error) {
	// "/" separates the parts and is escaped inside them, so two different
	// {subscriber, key} pairs cannot share a key, and no key written by an
	// earlier release ("lookup_<sub>_<key>") can be read as one of these.
	cacheKey := fmt.Sprintf("lookup_v3/%s/%s", url.PathEscape(subscription.SubscriberID), url.PathEscape(subscription.KeyID))
	tracer := otel.Tracer(telemetry.ScopeName, trace.WithInstrumentationVersion(telemetry.ScopeVersion))

	if c.cache != nil {
		cacheCtx, cacheSpan := tracer.Start(ctx, "cache lookup")
		cached, err := c.cache.Get(cacheCtx, cacheKey)
		if err == nil {
			var results []model.Subscription
			if err := json.Unmarshal([]byte(cached), &results); err == nil {
				// An entry that holds nothing for this subscriber is not an
				// answer; ask the registry.
				if kept := recordsForSubscriber(ctx, results, subscription.SubscriberID); len(kept) > 0 {
					log.Debugf(ctx, "Registry lookup cache hit for key: %s", cacheKey)
					cacheSpan.End()
					return kept, nil
				}
			}
		}
		cacheSpan.End()
	}

	lookupURL := fmt.Sprintf("%s/lookup", c.config.URL)

	var lookupBody any = subscription
	if c.signsLookups() {
		lookupBody = signedLookupRequest{SubscriberID: subscription.SubscriberID, UkID: subscription.KeyID}
	}
	jsonData, err := json.Marshal(lookupBody)
	if err != nil {
		return nil, model.NewBadReqErr("", fmt.Errorf("failed to marshal subscription data: %w", err))
	}

	req, err := retryablehttp.NewRequest("POST", lookupURL, bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.signsLookups() {
		authHeader, err := c.authHeader(jsonData)
		if err != nil {
			return nil, fmt.Errorf("failed to sign lookup request: %w", err)
		}
		req.Header.Set(model.AuthHeaderSubscriber, authHeader)
	}

	httpCtx, httpSpan := tracer.Start(ctx, "http lookup")
	req = req.WithContext(httpCtx)

	log.Debugf(ctx, "Making lookup request to: %s", lookupURL)
	resp, err := c.client.Do(req)
	if err != nil {
		httpSpan.End()
		return nil, fmt.Errorf("failed to send lookup request with retry: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		httpSpan.End()
		log.Errorf(ctx, nil, "Lookup request failed with status: %s, response: %s", resp.Status, string(body))
		return nil, fmt.Errorf("lookup request failed with status: %s", resp.Status)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		httpSpan.End()
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}
	httpSpan.End()

	results, err := c.decodeRecords(body)
	if err != nil {
		if isNACK(body) {
			// Logged in full: the registry may be rejecting this node's own lookup.
			log.Warnf(ctx, "Registry answered the lookup of subscriber %s key %s with a NACK: %s", subscription.SubscriberID, subscription.KeyID, body)
			return nil, model.NewSignValidationErr(codeSubscriberNotFound, errors.New("registry answered the key lookup with a NACK"))
		}
		return nil, fmt.Errorf("failed to unmarshal response body: %w", err)
	}

	log.Debugf(ctx, "Lookup request successful, found %d subscriptions", len(results))
	results = recordsForSubscriber(ctx, results, subscription.SubscriberID)

	if c.cache != nil && len(results) > 0 {
		// Never cache longer than cacheTTL: a revoked key must stop verifying
		// within that time. A record that expires sooner is cached only until then.
		ttl := c.cacheTTL
		if !results[0].ValidUntil.IsZero() {
			if d := time.Until(results[0].ValidUntil); d > 0 && d < ttl {
				ttl = d
			}
		}
		if data, err := json.Marshal(results); err == nil {
			if err := c.cache.Set(ctx, cacheKey, string(data), ttl); err != nil {
				log.Warnf(ctx, "Failed to cache registry lookup result for key %s: %v", cacheKey, err)
			}
		}
	}

	return results, nil
}

// signsLookups reports whether lookups are signed. validate has already made
// sure that the subscriber ID and key ID are set with the key.
func (c *RegistryClient) signsLookups() bool {
	return c.config.SigningPrivateKey != ""
}

// signedLookupRequest is the request body of a signed lookup.
type signedLookupRequest struct {
	SubscriberID string `json:"subscriber_id,omitempty"`
	UkID         string `json:"ukId,omitempty"`
}

// isNACK reports whether a lookup response is a NACK object, with the status in
// message.ack (before Beckn v2) or directly in message.
func isNACK(body []byte) bool {
	var resp struct {
		Message struct {
			Status model.Status `json:"status"`
			Ack    struct {
				Status model.Status `json:"status"`
			} `json:"ack"`
		} `json:"message"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return false
	}
	return resp.Message.Status == model.StatusNACK || resp.Message.Ack.Status == model.StatusNACK
}

// decodeRecords parses a lookup response. A registry that takes "ukId" in the
// request may name it that way in its records too. Without the key ID, a
// participant with several keys could be checked against the wrong one.
func (c *RegistryClient) decodeRecords(body []byte) ([]model.Subscription, error) {
	var results []model.Subscription
	if err := json.Unmarshal(body, &results); err != nil {
		return nil, err
	}
	if !c.signsLookups() {
		return results, nil
	}
	var keyIDs []struct {
		UkID string `json:"ukId"`
	}
	if err := json.Unmarshal(body, &keyIDs); err != nil {
		return nil, err
	}
	for i := range results {
		if results[i].KeyID == "" {
			results[i].KeyID = keyIDs[i].UkID
		}
	}
	return results, nil
}

// authHeader signs body the same way outgoing Beckn requests are signed.
func (c *RegistryClient) authHeader(body []byte) (string, error) {
	now := time.Now()
	createdAt, expiresAt := now.Unix(), now.Add(5*time.Minute).Unix()
	signingString, err := signing.SigningString(body, createdAt, expiresAt)
	if err != nil {
		return "", err
	}
	signature, err := signing.Sign([]byte(signingString), c.config.SigningPrivateKey)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(
		"Signature keyId=\"%s|%s|ed25519\",algorithm=\"ed25519\",created=\"%d\",expires=\"%d\",headers=\"(created) (expires) digest\",signature=\"%s\"",
		c.config.SubscriberID, c.config.KeyID, createdAt, expiresAt, base64.StdEncoding.EncodeToString(signature),
	), nil
}
