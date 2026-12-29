// Command lictool issues and verifies PrismHub licenses.
package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/prismhub/license"
)

func main() {
	cmd := flag.String("cmd", "", "issue | verify | keygen")
	kid := flag.String("kid", "k1", "key id")
	keyFile := flag.String("key", "priv.key", "private key file (base64)")
	pubFile := flag.String("pub", "pub.key", "public key file (base64)")
	licFile := flag.String("lic", "license.json", "license payload file")
	sigFile := flag.String("sig", "license.sig", "signature file")
	machine := flag.String("machine", "*", "machine id to verify")
	sku := flag.String("sku", "pro_bundle", "sku when issuing")
	days := flag.Int("days", 30, "valid days when issuing")
	flag.Parse()

	switch *cmd {
	case "keygen":
		signer, pub, err := license.GenerateKey(*kid)
		if err != nil {
			fail(err)
		}
		os.WriteFile(*keyFile, []byte(base64.StdEncoding.EncodeToString(signer.Priv)), 0600)
		os.WriteFile(*pubFile, []byte(base64.StdEncoding.EncodeToString(pub)), 0644)
		fmt.Println("keygen ok:", *kid)

	case "issue":
		privB, err := os.ReadFile(*keyFile)
		if err != nil {
			fail(err)
		}
		privRaw, err := base64.StdEncoding.DecodeString(string(privB))
		if err != nil {
			fail(err)
		}
		signer := &license.Signer{KID: *kid, Priv: privRaw}
		now := time.Now()
		p := &license.Payload{
			V:         license.Version,
			LicID:     license.LicenseKey(*sku, fmt.Sprint(now.UnixNano())),
			Customer:  "customer",
			SKU:       *sku,
			NodeLimit: 1,
			MachineID: *machine,
			Plugins:   []string{"advanced-channel", "guard-audit", "alert-plus"},
			IssuedAt:  now.Unix(),
			ExpiresAt: now.Add(time.Duration(*days) * 24 * time.Hour).Unix(),
			GraceDays: 7,
			KID:       *kid,
		}
		sig, err := signer.Sign(p)
		if err != nil {
			fail(err)
		}
		pj, _ := json.MarshalIndent(p, "", "  ")
		os.WriteFile(*licFile, pj, 0644)
		os.WriteFile(*sigFile, []byte(base64.StdEncoding.EncodeToString(sig)), 0644)
		fmt.Println("issued:", p.LicID)

	case "verify":
		pubB, err := os.ReadFile(*pubFile)
		if err != nil {
			fail(err)
		}
		pubRaw, err := base64.StdEncoding.DecodeString(string(pubB))
		if err != nil {
			fail(err)
		}
		licB, err := os.ReadFile(*licFile)
		if err != nil {
			fail(err)
		}
		var p license.Payload
		if err := json.Unmarshal(licB, &p); err != nil {
			fail(err)
		}
		sigB, err := os.ReadFile(*sigFile)
		if err != nil {
			fail(err)
		}
		sig, err := base64.StdEncoding.DecodeString(string(sigB))
		if err != nil {
			fail(err)
		}
		ring := license.KeyRing{p.KID: pubRaw}
		if err := license.Verify(&p, sig, ring, *machine, time.Now()); err != nil {
			fail(err)
		}
		fmt.Println("verified: OK, sku =", p.SKU, "expires =", time.Unix(p.ExpiresAt, 0).Format("2006-01-02"))

	default:
		fmt.Fprintln(os.Stderr, "usage: lictool -cmd keygen|issue|verify [options]")
		os.Exit(1)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
