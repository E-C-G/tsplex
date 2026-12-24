package secretfile

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"tailscale.com/ipn"
	"tailscale.com/ipn/store"
)

// xorCodec stands in for DPAPI where the test needs encryption on any OS.
func xorCodec(key byte) *codec {
	flip := func(data []byte) []byte {
		out := bytes.Clone(data)
		for i := range out {
			out[i] ^= key
		}
		return out
	}
	return &codec{
		seal: func(data []byte) ([]byte, error) { return append([]byte{key}, flip(data)...), nil },
		unseal: func(data []byte) ([]byte, error) {
			if len(data) == 0 || data[0] != key {
				return nil, errors.New("wrong key")
			}
			return flip(data[1:]), nil
		},
	}
}

func TestStoreTakesOverPlaintextState(t *testing.T) {
	codecs := map[string]*codec{"fake": xorCodec(0x5a)}
	if platformCodec != nil {
		codecs["platform"] = platformCodec
	}
	for name, c := range codecs {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tailscaled.state")
			old, err := store.NewFileStore(t.Logf, path)
			if err != nil {
				t.Fatal(err)
			}
			secret := []byte("privkey:0123456789")
			if err := old.WriteState(ipn.MachineKeyStateKey, secret); err != nil {
				t.Fatal(err)
			}
			for range 2 { // the first open converts, the second reads the result
				s, err := openStore(path, c)
				if err != nil {
					t.Fatal(err)
				}
				if got, err := s.ReadState(ipn.MachineKeyStateKey); err != nil || !bytes.Equal(got, secret) {
					t.Fatalf("ReadState = %q, %v; want %q", got, err, secret)
				}
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				// FileStore keeps values in base64, so look for the key name.
				if !bytes.HasPrefix(raw, []byte(header)) || bytes.Contains(raw, []byte(ipn.MachineKeyStateKey)) {
					t.Fatalf("state is not encrypted on disk")
				}
			}
		})
	}
}

func TestStoreWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles", "p", "tailscaled.state")
	c := xorCodec(0x5a)
	s, err := openStore(path, c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadState("a"); !errors.Is(err, ipn.ErrStateNotExist) {
		t.Fatalf("missing key error = %v", err)
	}
	for key, value := range map[ipn.StateKey][]byte{"a": []byte("1"), "b": []byte("2"), "empty": {}} {
		if err := s.WriteState(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.WriteState("b", nil); err != nil {
		t.Fatal(err)
	}
	if s, err = openStore(path, c); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ReadState("a"); err != nil || string(got) != "1" {
		t.Fatalf("a = %q, %v", got, err)
	}
	if _, err := s.ReadState("empty"); err != nil {
		t.Fatalf("empty value was lost: %v", err)
	}
	if _, err := s.ReadState("b"); !errors.Is(err, ipn.ErrStateNotExist) {
		t.Fatalf("deleted key error = %v", err)
	}
}

func TestUnreadableStateIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tailscaled.state")
	if err := save(path, []byte(`{}`), xorCodec(1)); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	for name, c := range map[string]*codec{"other computer": xorCodec(2), "no encryption": nil} {
		if _, err := openStore(path, c); err == nil {
			t.Errorf("%s: opened state it cannot decrypt", name)
		}
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Error("unreadable state was modified")
	}
}

func TestFailedEncryptionKeepsTheOldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tailscaled.state")
	plain := []byte(`{"a":"MQ=="}`)
	if err := os.WriteFile(path, plain, 0600); err != nil {
		t.Fatal(err)
	}
	broken := xorCodec(1)
	broken.unseal = func([]byte) ([]byte, error) { return []byte("garbage"), nil }
	if _, err := openStore(path, broken); err == nil {
		t.Fatal("accepted encryption that does not read back")
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, plain) {
		t.Errorf("file = %q, want it unchanged", got)
	}
}
