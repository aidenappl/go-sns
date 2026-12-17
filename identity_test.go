package sns

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"
)

// verifyLikeSNS is sns-api's verifyIdentityToken and identityClaims
// (services/identitytoken.service.go at 96fceb68), with the key lookup
// replaced by kid → public key PEM. Keep it in step with sns-api.
func verifyLikeSNS(raw string, keys map[string][]byte, appID string, now time.Time) (sub, jti, installID string, err error) {
	refuse := func(r string) (string, string, string, error) { return "", "", "", errors.New(r) }
	seg := func(s string) ([]byte, bool) { b, err := base64.RawURLEncoding.DecodeString(s); return b, err == nil }
	if raw == "" || len(raw) > 4096 {
		return refuse("size")
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return refuse("not a compact JWS")
	}
	hb, ok := seg(parts[0])
	var h struct {
		Alg  string          `json:"alg"`
		Kid  string          `json:"kid"`
		Typ  *string         `json:"typ"`
		Crit json.RawMessage `json:"crit"`
	}
	if !ok || json.Unmarshal(hb, &h) != nil {
		return refuse("malformed header")
	}
	switch {
	case h.Alg != "ES256":
		return refuse("alg must be ES256")
	case h.Typ != nil && *h.Typ != "JWT":
		return refuse("typ must be JWT")
	case h.Crit != nil:
		return refuse("crit")
	case h.Kid == "":
		return refuse("kid is required")
	}
	pubPEM, found := keys[h.Kid]
	if !found {
		return refuse("unknown or revoked kid")
	}
	block, _ := pem.Decode(pubPEM)
	pk, perr := x509.ParsePKIXPublicKey(block.Bytes)
	pub, isEC := pk.(*ecdsa.PublicKey)
	if perr != nil || !isEC || pub.Curve != elliptic.P256() {
		return refuse("bad key")
	}
	sig, ok := seg(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ok || len(sig) != 64 || !ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return refuse("bad signature")
	}
	pb, ok := seg(parts[1])
	var c struct {
		Aud       json.RawMessage `json:"aud"`
		Sub       string          `json:"sub"`
		Iat       json.Number     `json:"iat"`
		Exp       json.Number     `json:"exp"`
		JTI       string          `json:"jti"`
		InstallID string          `json:"install_id"`
	}
	dec := json.NewDecoder(bytes.NewReader(pb))
	dec.UseNumber()
	if !ok || dec.Decode(&c) != nil {
		return refuse("malformed claims")
	}
	var aud []string
	if json.Unmarshal(c.Aud, &aud) != nil {
		var one string
		if json.Unmarshal(c.Aud, &one) != nil {
			return refuse("wrong audience")
		}
		aud = []string{one}
	}
	if !slices.Contains(aud, appID) {
		return refuse("wrong audience")
	}
	iat, err1 := c.Iat.Float64()
	exp, err2 := c.Exp.Float64()
	nowS := float64(now.Unix())
	switch {
	case c.Iat == "" || c.Exp == "" || err1 != nil || err2 != nil || math.IsInf(iat, 0) || math.IsInf(exp, 0):
		return refuse("iat and exp are required")
	case exp <= iat:
		return refuse("exp is not after iat")
	case exp-iat > 600:
		return refuse("lifetime over 600 s")
	case nowS > exp+60:
		return refuse("expired")
	case iat > nowS+60:
		return refuse("issued in the future")
	case c.Sub == "" || len(c.Sub) > 255:
		return refuse("sub")
	case c.JTI == "" || len(c.JTI) > 128:
		return refuse("jti")
	}
	return c.Sub, c.JTI, c.InstallID, nil
}

const testApp = "0b6f3a52-0000-4000-8000-000000000001"

func newTestSigner(t *testing.T, kid string) (*IdentitySigner, []byte) {
	t.Helper()
	priv, pub, err := GenerateIdentityKey()
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewIdentitySignerPEM(kid, priv)
	if err != nil {
		t.Fatal(err)
	}
	return s, pub
}

func TestIdentityTokenVerifiesLikeSNS(t *testing.T) {
	s, pub := newTestSigner(t, "backend-2026.12")
	tok, err := s.Sign(testApp, "user-42", nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string][]byte{"backend-2026.12": pub}
	sub, jti, inst, err := verifyLikeSNS(tok, keys, testApp, time.Now())
	if err != nil || sub != "user-42" || len(jti) != 32 || inst != "" {
		t.Fatalf("verify = %q %q %q %v", sub, jti, inst, err)
	}

	// Header and claims as sns-api documents them.
	parts := strings.Split(tok, ".")
	hb, _ := base64.RawURLEncoding.DecodeString(parts[0])
	if string(hb) != `{"alg":"ES256","kid":"backend-2026.12","typ":"JWT"}` {
		t.Fatalf("header = %s", hb)
	}
	cb, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c map[string]any
	_ = json.Unmarshal(cb, &c)
	if c["exp"].(float64)-c["iat"].(float64) != 300 || c["aud"] != testApp {
		t.Fatalf("claims = %s", cb)
	}

	// Refused: other app, other kid, expired, tampered.
	if _, _, _, err := verifyLikeSNS(tok, keys, "other-app", time.Now()); err == nil {
		t.Error("wrong audience accepted")
	}
	other, _ := newTestSigner(t, "backend-2026.12")
	forged, _ := other.Sign(testApp, "user-42", nil)
	if _, _, _, err := verifyLikeSNS(forged, keys, testApp, time.Now()); err == nil || err.Error() != "bad signature" {
		t.Errorf("another key's token: %v", err)
	}
	if _, _, _, err := verifyLikeSNS(tok, keys, testApp, time.Now().Add(361*time.Second)); err == nil {
		t.Error("expired token accepted")
	}
	if _, _, _, err := verifyLikeSNS(parts[0]+"."+base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"x"}`))+"."+parts[2],
		keys, testApp, time.Now()); err == nil {
		t.Error("tampered claims accepted")
	}
}

func TestIdentityTokenOptions(t *testing.T) {
	s, pub := newTestSigner(t, "k1")
	at := time.Unix(1765800000, 0)
	s.now = func() time.Time { return at }
	tok, err := s.Sign(testApp, "u", &IdentityOptions{TTL: 600 * time.Second, InstallID: "0B6F3A52-1111-4000-8000-00000000000A",
		JTI: "sns_test_jti"})
	if err != nil {
		t.Fatal(err)
	}
	_, jti, inst, err := verifyLikeSNS(tok, map[string][]byte{"k1": pub}, testApp, at.Add(10*time.Minute))
	if err != nil || jti != "sns_test_jti" || inst != "0b6f3a52-1111-4000-8000-00000000000a" {
		t.Fatalf("verify = %q %q %v", jti, inst, err)
	}
}

func TestIdentityTokenJTIsAreUnique(t *testing.T) {
	s, _ := newTestSigner(t, "k1")
	seen := map[string]bool{}
	for range 100 {
		tok, err := s.Sign(testApp, "u", nil)
		if err != nil {
			t.Fatal(err)
		}
		cb, _ := base64.RawURLEncoding.DecodeString(strings.Split(tok, ".")[1])
		var c struct{ JTI string }
		_ = json.Unmarshal(cb, &c)
		if seen[c.JTI] {
			t.Fatalf("jti %q repeated", c.JTI)
		}
		seen[c.JTI] = true
	}
}

func TestIdentitySignerRefuses(t *testing.T) {
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if _, err := NewIdentitySigner("k1", p384); err == nil {
		t.Error("P-384 key accepted")
	}
	if _, err := NewIdentitySigner("k1", nil); err == nil {
		t.Error("nil key accepted")
	}
	p256, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	for _, kid := range []string{"", "has space", strings.Repeat("k", 65), "slash/"} {
		if _, err := NewIdentitySigner(kid, p256); err == nil {
			t.Errorf("kid %q accepted", kid)
		}
	}
	der, _ := x509.MarshalPKCS8PrivateKey(p384)
	if _, err := NewIdentitySignerPEM("k1", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err == nil {
		t.Error("P-384 PEM accepted")
	}
	if _, err := NewIdentitySignerPEM("k1", []byte("sns_test_xxx")); err == nil {
		t.Error("non-PEM accepted")
	}

	s, _ := NewIdentitySigner("k1", p256)
	for name, c := range map[string]struct {
		app, sub string
		o        *IdentityOptions
	}{
		"ttl over 600 s":    {testApp, "u", &IdentityOptions{TTL: 601 * time.Second}},
		"negative ttl":      {testApp, "u", &IdentityOptions{TTL: -time.Second}},
		"fractional ttl":    {testApp, "u", &IdentityOptions{TTL: 1500 * time.Millisecond}},
		"no app":            {"", "u", nil},
		"no sub":            {testApp, "", nil},
		"long sub":          {testApp, strings.Repeat("u", 256), nil},
		"long jti":          {testApp, "u", &IdentityOptions{JTI: strings.Repeat("j", 129)}},
		"install not uuid":  {testApp, "u", &IdentityOptions{InstallID: "sns_test_xxx"}},
	} {
		if _, err := s.Sign(c.app, c.sub, c.o); err == nil {
			t.Errorf("%s: signed", name)
		}
	}
}

func TestIdentitySignerSEC1PEM(t *testing.T) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalECPrivateKey(k)
	s, err := NewIdentitySignerPEM("k1", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
	if err != nil {
		t.Fatal(err)
	}
	pubDER, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	tok, _ := s.Sign(testApp, "u", nil)
	if _, _, _, err := verifyLikeSNS(tok, map[string][]byte{"k1": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})},
		testApp, time.Now()); err != nil {
		t.Fatal(err)
	}
}
