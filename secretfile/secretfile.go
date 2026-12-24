// Package secretfile keeps files that hold private keys. On Windows it
// encrypts them with DPAPI, so a copy of the file is useless on another
// computer. Elsewhere files are only restricted to their owner.
package secretfile

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"tailscale.com/atomicfile"
)

// header starts every encrypted file. It is not valid JSON, so it cannot be
// confused with the plaintext files tailmix and older versions wrote.
const header = "tsplex-dpapi-1\n"

// Load returns the contents of path. Where the platform encrypts, a plaintext
// file is encrypted in place first.
func Load(path string) ([]byte, error) {
	return load(path, platformCodec)
}

// Save replaces path with data, encrypted where the platform supports it.
func Save(path string, data []byte) error {
	return save(path, data, platformCodec)
}

// codec encrypts and decrypts file contents. A nil *codec stores plaintext.
type codec struct {
	seal   func([]byte) ([]byte, error)
	unseal func([]byte) ([]byte, error)
}

func load(path string, c *codec) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sealed, encrypted := bytes.CutPrefix(raw, []byte(header))
	if !encrypted {
		if c != nil && len(raw) > 0 {
			if err := save(path, raw, c); err != nil {
				return nil, err
			}
		}
		return raw, nil
	}
	if c == nil {
		return nil, fmt.Errorf("%s was encrypted by Windows and cannot be read here", path)
	}
	data, err := c.unseal(sealed)
	if err != nil {
		return nil, fmt.Errorf("decrypt %s (it can only be read on the computer that wrote it, by the tsplexd service): %w", path, err)
	}
	return data, nil
}

func save(path string, data []byte, c *codec) error {
	out := data
	if c != nil {
		sealed, err := c.seal(data)
		if err != nil {
			return fmt.Errorf("encrypt %s: %w", path, err)
		}
		// Losing a node key means enrolling again, so prove that the new
		// contents can be read back before they replace the old ones.
		check, err := c.unseal(sealed)
		if err != nil {
			return fmt.Errorf("verify encrypted %s: %w", path, err)
		}
		if !bytes.Equal(check, data) {
			return fmt.Errorf("verify encrypted %s: contents differ", path)
		}
		out = append([]byte(header), sealed...)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return atomicfile.WriteFile(path, out, 0600)
}
