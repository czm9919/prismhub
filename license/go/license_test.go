package license

import (
	"testing"
	"time"
)

func testPayload(machine string) *Payload {
	return &Payload{
		V:         Version,
		LicID:     "PRSM-PROB-7K3M-2Q9X-8F1A",
		Customer:  "czm9919",
		SKU:       "pro_bundle",
		NodeLimit: 3,
		MachineID: machine,
		Plugins:   []string{"advanced-channel", "guard-audit"},
		IssuedAt:  time.Now().Unix(),
		ExpiresAt: time.Now().Add(30 * 24 * time.Hour).Unix(),
		GraceDays: 7,
		KID:       "k1",
	}
}

func TestSignAndVerify(t *testing.T) {
	signer, pub, err := GenerateKey("k1")
	if err != nil {
		t.Fatal(err)
	}
	p := testPayload("sha256:abc")
	sig, err := signer.Sign(p)
	if err != nil {
		t.Fatal(err)
	}
	ring := KeyRing{"k1": pub}
	now := time.Now()
	if err := Verify(p, sig, ring, "sha256:abc", now); err != nil {
		t.Fatalf("valid license rejected: %v", err)
	}
	if err := Verify(p, sig, ring, "sha256:other", now); err != ErrMachineMismatch {
		t.Fatalf("expected machine mismatch, got %v", err)
	}
}

func TestBadSignature(t *testing.T) {
	_, pub, _ := GenerateKey("k1")
	other, _, _ := GenerateKey("k2")
	p := testPayload("*")
	sig, _ := other.Sign(p)
	p.KID = "k1"
	if err := Verify(p, sig, KeyRing{"k1": pub}, "anything", time.Now()); err != ErrBadSignature {
		t.Fatalf("expected bad signature, got %v", err)
	}
}

func TestExpiredBeyondGrace(t *testing.T) {
	signer, pub, _ := GenerateKey("k1")
	p := testPayload("*")
	p.ExpiresAt = time.Now().Add(-10 * 24 * time.Hour).Unix()
	p.GraceDays = 7
	sig, _ := signer.Sign(p)
	if err := Verify(p, sig, KeyRing{"k1": pub}, "x", time.Now()); err != ErrExpired {
		t.Fatalf("expected expired, got %v", err)
	}
}

func TestWithinGrace(t *testing.T) {
	signer, pub, _ := GenerateKey("k1")
	p := testPayload("*")
	p.ExpiresAt = time.Now().Add(-3 * 24 * time.Hour).Unix()
	p.GraceDays = 7
	sig, _ := signer.Sign(p)
	if err := Verify(p, sig, KeyRing{"k1": pub}, "x", time.Now()); err != nil {
		t.Fatalf("within grace should pass: %v", err)
	}
}

func TestWildcardMachine(t *testing.T) {
	signer, pub, _ := GenerateKey("k1")
	p := testPayload("*")
	sig, _ := signer.Sign(p)
	if err := Verify(p, sig, KeyRing{"k1": pub}, "random-machine", time.Now()); err != nil {
		t.Fatalf("wildcard should pass: %v", err)
	}
}

func TestPluginAllowed(t *testing.T) {
	p := testPayload("*")
	if !PluginAllowed(p, "guard-audit") {
		t.Fatal("guard-audit should be allowed")
	}
	if PluginAllowed(p, "enterprise-sso") {
		t.Fatal("enterprise-sso should not be allowed")
	}
}

func TestCanonicalJSONStable(t *testing.T) {
	a := map[string]any{"b": 2, "a": 1}
	x, _ := canonicalJSON(a)
	y, _ := canonicalJSON(a)
	if string(x) != string(y) {
		t.Fatal("canonical JSON not stable")
	}
	if string(x) != `{"a":1,"b":2}` {
		t.Fatalf("unexpected canonical form: %s", x)
	}
}

func TestMachineID(t *testing.T) {
	a := MachineID("hw1", "install1", "salt1")
	b := MachineID("hw1", "install1", "salt1")
	c := MachineID("hw2", "install1", "salt1")
	if a != b {
		t.Fatal("machine id not stable")
	}
	if a == c {
		t.Fatal("different hardware should differ")
	}
	if len(a) != len("sha256:")+64 {
		t.Fatalf("unexpected machine id length: %d", len(a))
	}
}

func TestLicenseKeyFormat(t *testing.T) {
	k := LicenseKey("PROB", "seed-123")
	if len(k) != len("PRSM-PROB-XXXX-XXXX-XXXX") {
		t.Fatalf("unexpected key length %d: %s", len(k), k)
	}
	if k[:9] != "PRSM-PROB" {
		t.Fatalf("unexpected prefix: %s", k)
	}
}
