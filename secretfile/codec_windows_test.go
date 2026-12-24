package secretfile

import (
	"bytes"
	"testing"
)

func TestDPAPI(t *testing.T) {
	secret := []byte("node key")
	sealed, err := dpapiSeal(secret)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, secret) {
		t.Fatal("sealed data holds the plaintext")
	}
	if got, err := dpapiUnseal(sealed); err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("unseal = %q, %v", got, err)
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := dpapiUnseal(sealed); err == nil {
		t.Fatal("unsealed tampered data")
	}
}
