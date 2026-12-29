// Package license implements PrismHub License v1.
// It signs/verifies self-contained licenses with Ed25519.
package license

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const Version = 1

var ErrBadSignature = errors.New("license: invalid signature")
var ErrExpired = errors.New("license: expired beyond grace period")
var ErrMachineMismatch = errors.New("license: machine id mismatch")
var ErrPluginNotAllowed = errors.New("license: plugin not allowed")
var ErrUnsupportedVersion = errors.New("license: unsupported version")

// Payload is the signed license payload (License v1).
type Payload struct {
	V         int      `json:"v"`
	LicID     string   `json:"lic_id"`
	Customer  string   `json:"customer"`
	SKU       string   `json:"sku"`
	NodeLimit int      `json:"node_limit"`
	MachineID string   `json:"machine_id"`
	Plugins   []string `json:"plugins"`
	IssuedAt  int64    `json:"issued_at"`
	ExpiresAt int64    `json:"expires_at"`
	GraceDays int      `json:"grace_days"`
	KID       string   `json:"kid"`
	Nonce     string   `json:"nonce"`
}

// canonicalJSON returns deterministic JSON: keys sorted, no whitespace.
func canonicalJSON(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	sb.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		sb.Write(kb)
		sb.WriteByte(':')
		sb.Write(m[k])
	}
	sb.WriteByte('}')
	return []byte(sb.String()), nil
}

// KeyRing maps key IDs to public keys (gateway side).
type KeyRing map[string]ed25519.PublicKey

// Signer holds a private key for issuing licenses (authorization center side).
type Signer struct {
	KID  string
	Priv ed25519.PrivateKey
}

// GenerateKey creates a new Ed25519 keypair with the given key ID.
func GenerateKey(kid string) (*Signer, ed25519.PublicKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	return &Signer{KID: kid, Priv: priv}, pub, nil
}

// Sign signs the payload and returns raw 64-byte signature.
func (s *Signer) Sign(p *Payload) ([]byte, error) {
	if p.V == 0 {
		p.V = Version
	}
	if p.KID == "" {
		p.KID = s.KID
	}
	if p.Nonce == "" {
		p.Nonce = randomNonce()
	}
	data, err := canonicalJSON(p)
	if err != nil {
		return nil, err
	}
	return ed25519.Sign(s.Priv, data), nil
}

// Verify checks signature, version, expiry and machine binding.
func Verify(p *Payload, sig []byte, ring KeyRing, machineID string, now time.Time) error {
	pub, ok := ring[p.KID]
	if !ok {
		return fmt.Errorf("license: unknown key id %q", p.KID)
	}
	data, err := canonicalJSON(p)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, data, sig) {
		return ErrBadSignature
	}
	if p.V != Version {
		return ErrUnsupportedVersion
	}
	grace := time.Duration(p.GraceDays) * 24 * time.Hour
	if now.Unix() > p.ExpiresAt+int64(grace/time.Second) {
		return ErrExpired
	}
	if p.MachineID != "*" && p.MachineID != machineID {
		return ErrMachineMismatch
	}
	return nil
}

// PluginAllowed reports whether the plugin SKU is permitted.
func PluginAllowed(p *Payload, plugin string) bool {
	for _, v := range p.Plugins {
		if v == plugin {
			return true
		}
	}
	return false
}

// MachineID derives a stable, one-way machine fingerprint.
func MachineID(hwFingerprint, installID, salt string) string {
	h := sha256.Sum256([]byte(hwFingerprint + "|" + installID + "|" + salt))
	return "sha256:" + hex.EncodeToString(h[:])
}

// LicenseKey builds a human-readable license key.
func LicenseKey(sku, seed string) string {
	raw := sha256.Sum256([]byte(seed + sku))
	enc := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])
	enc = strings.ToUpper(enc)
	if len(enc) < 15 {
		enc += strings.Repeat("0", 15-len(enc))
	}
	return fmt.Sprintf("PRSM-%s-%s-%s-%s", strings.ToUpper(sku), enc[0:4], enc[4:8], enc[8:12])
}

func randomNonce() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}
