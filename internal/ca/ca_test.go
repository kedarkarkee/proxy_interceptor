package ca

import (
	"crypto/x509"
	"testing"
)

func TestLeafVerifiesAgainstRoot(t *testing.T) {
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(c.Certificate())
	for _, host := range []string{"api.example.com", "10.0.0.5", "api.example.com:443", "[::1]:8443"} {
		leaf, err := c.LeafFor(host)
		if err != nil {
			t.Fatal(err)
		}
		name := map[string]string{"api.example.com:443": "api.example.com", "[::1]:8443": "::1"}[host]
		if name == "" {
			name = host
		}
		if _, err := leaf.Leaf.Verify(x509.VerifyOptions{DNSName: name, Roots: pool}); err != nil {
			t.Errorf("%s: %v", host, err)
		}
	}
	a, _ := c.LeafFor("x.test")
	b, _ := c.LeafFor("X.TEST.")
	if a != b {
		t.Error("leaf cache should normalise host names")
	}
}

func TestLoadOrCreatePersists(t *testing.T) {
	dir := t.TempDir()
	a, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.Fingerprint() != b.Fingerprint() {
		t.Fatal("CA was regenerated instead of loaded")
	}
	if !a.Certificate().IsCA {
		t.Fatal("root is not a CA")
	}
}
