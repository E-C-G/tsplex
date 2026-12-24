package secretfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	"tailscale.com/ipn"
)

// Store is an [ipn.StateStore] kept in one file. Before encryption its format
// is that of Tailscale's FileStore, so existing state files are taken over.
type Store struct {
	path  string
	codec *codec

	mu    sync.Mutex
	cache map[ipn.StateKey][]byte
}

var _ ipn.StateStore = (*Store)(nil)

// OpenStore opens the store at path. A missing or empty file is an empty
// store. A file that cannot be decrypted is an error rather than an empty
// store, which would enroll the node a second time and lose its key.
func OpenStore(path string) (*Store, error) {
	return openStore(path, platformCodec)
}

func openStore(path string, c *codec) (*Store, error) {
	s := &Store{path: path, codec: c, cache: map[ipn.StateKey][]byte{}}
	data, err := load(path, c)
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(data) == 0) {
		// Write at once, to fail now if the path is not writable.
		return s, s.saveLocked()
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &s.cache); err != nil {
		return nil, fmt.Errorf("load %s: %w", path, err)
	}
	if s.cache == nil {
		s.cache = map[ipn.StateKey][]byte{}
	}
	return s, nil
}

// ReadState implements [ipn.StateStore].
func (s *Store) ReadState(id ipn.StateKey) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.cache[id]
	if !ok {
		return nil, ipn.ErrStateNotExist
	}
	return bytes.Clone(value), nil
}

// WriteState implements [ipn.StateStore]. A nil value deletes the key.
func (s *Store) WriteState(id ipn.StateKey, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.cache[id]; ok == (value != nil) && bytes.Equal(old, value) {
		return nil
	}
	if value == nil {
		delete(s.cache, id)
	} else {
		s.cache[id] = bytes.Clone(value)
	}
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	data, err := json.MarshalIndent(s.cache, "", "  ")
	if err != nil {
		return err
	}
	return save(s.path, data, s.codec)
}
