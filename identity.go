package sns

// Identity tokens (APL-612): the ES256 JWT an app's backend signs so an
// install of its app (the SNS device SDK) can link itself to one of the
// app's users with Identify. sns-api verifies them (AGENTS.md "Device API"
// in aidenappl/sns-api); this file produces exactly that format with the
// standard library only.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	// IdentityTokenMaxTTL is the longest lifetime (exp - iat) sns-api accepts.
	IdentityTokenMaxTTL = 600 * time.Second
	// IdentityTokenDefaultTTL is the lifetime when IdentityOptions.TTL is zero.
	IdentityTokenDefaultTTL = 300 * time.Second

	maxExternalID = 255
	maxJTI        = 128
)

var kidRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// IdentitySigner signs identity tokens with one of the app's identity keys:
// an ECDSA P-256 private key whose public half is registered in SNS under
// kid (admin: POST /admin/v1/apps/{app}/identity-keys). Safe for concurrent
// use. The private key never goes to SNS.
type IdentitySigner struct {
	kid string
	key *ecdsa.PrivateKey
	now func() time.Time
}

// NewIdentitySigner returns a signer for kid. The key must be P-256 (ES256);
// kid is 1-64 characters of [A-Za-z0-9._-], as sns-api requires.
func NewIdentitySigner(kid string, key *ecdsa.PrivateKey) (*IdentitySigner, error) {
	if !kidRE.MatchString(kid) {
		return nil, errors.New("sns: identity key kid must be 1-64 characters of [A-Za-z0-9._-]")
	}
	if key == nil || key.Curve == nil || key.Curve.Params().Name != elliptic.P256().Params().Name {
		return nil, errors.New("sns: identity key must be an ECDSA P-256 key (ES256)")
	}
	return &IdentitySigner{kid: kid, key: key, now: time.Now}, nil
}

// NewIdentitySignerPEM is NewIdentitySigner for a PEM private key: PKCS #8
// ("PRIVATE KEY", what GenerateIdentityKey writes) or SEC 1 ("EC PRIVATE
// KEY", what `openssl ecparam -genkey` writes).
func NewIdentitySignerPEM(kid string, privatePEM []byte) (*IdentitySigner, error) {
	key, err := ParseIdentityPrivateKey(privatePEM)
	if err != nil {
		return nil, err
	}
	return NewIdentitySigner(kid, key)
}

// ParseIdentityPrivateKey reads a PEM ECDSA private key (PKCS #8 or SEC 1).
func ParseIdentityPrivateKey(privatePEM []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(privatePEM)
	if block == nil {
		return nil, errors.New("sns: identity key: no PEM block")
	}
	switch block.Type {
	case "PRIVATE KEY":
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("sns: identity key: %w", err)
		}
		ec, ok := k.(*ecdsa.PrivateKey)
		if !ok {
			return nil, errors.New("sns: identity key must be an ECDSA P-256 key (ES256)")
		}
		return ec, nil
	case "EC PRIVATE KEY":
		k, err := x509.ParseECPrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("sns: identity key: %w", err)
		}
		return k, nil
	}
	return nil, fmt.Errorf("sns: identity key: PEM type %q is not a private key", block.Type)
}

// GenerateIdentityKey makes a new P-256 identity key pair: the private key
// as PKCS #8 PEM (keep it in the backend's secret store) and the public key
// as PKIX PEM (register it in SNS under a kid).
func GenerateIdentityKey() (privatePEM, publicPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	priv, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv}),
		pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub}), nil
}

// IdentityOptions tune one token. The zero value is fine.
type IdentityOptions struct {
	// TTL is exp - iat: at most IdentityTokenMaxTTL (600 s); zero means
	// IdentityTokenDefaultTTL (300 s).
	TTL time.Duration
	// InstallID binds the token to one install (a UUID): sns-api then refuses
	// it from any other.
	InstallID string
	// JTI overrides the random single-use id (at most 128 characters). SNS
	// accepts a jti once per app, so leave it empty unless you track them.
	JTI string
}

// Sign returns a compact JWS for appID (aud) and externalID (sub), the
// user's id in the app's own system, valid from now for opts.TTL. Hand it
// to the device, which passes it to the SDK's Identify.
func (s *IdentitySigner) Sign(appID, externalID string, opts *IdentityOptions) (string, error) {
	var o IdentityOptions
	if opts != nil {
		o = *opts
	}
	switch {
	case strings.TrimSpace(appID) == "":
		return "", errors.New("sns: identity token: app id is required")
	case externalID == "" || len(externalID) > maxExternalID:
		return "", errors.New("sns: identity token: external id must be 1-255 characters")
	case o.TTL < 0 || o.TTL > IdentityTokenMaxTTL:
		return "", fmt.Errorf("sns: identity token: TTL must be at most %v", IdentityTokenMaxTTL)
	case o.TTL%time.Second != 0:
		return "", errors.New("sns: identity token: TTL must be whole seconds")
	case len(o.JTI) > maxJTI:
		return "", errors.New("sns: identity token: jti must be at most 128 characters")
	case o.InstallID != "" && !uuidRE.MatchString(o.InstallID):
		return "", errors.New("sns: identity token: install id must be a UUID")
	}
	if o.TTL == 0 {
		o.TTL = IdentityTokenDefaultTTL
	}
	if o.JTI == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		o.JTI = hex.EncodeToString(b)
	}
	iat := s.now().Unix()
	header, err := json.Marshal(map[string]string{"alg": "ES256", "kid": s.kid, "typ": "JWT"})
	if err != nil {
		return "", err
	}
	claims := map[string]any{"aud": appID, "sub": externalID, "iat": iat, "exp": iat + int64(o.TTL/time.Second),
		"jti": o.JTI}
	if o.InstallID != "" {
		claims["install_id"] = strings.ToLower(o.InstallID)
	}
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString(header) + "." + enc.EncodeToString(body)
	digest := sha256.Sum256([]byte(signing))
	r, sv, err := ecdsa.Sign(rand.Reader, s.key, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	sv.FillBytes(sig[32:])
	return signing + "." + enc.EncodeToString(sig), nil
}

// Kid is the identity key id the signer puts in each token's header.
func (s *IdentitySigner) Kid() string { return s.kid }
