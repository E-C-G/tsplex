package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/maisem/tailmix/state"
)

// importTailmixState copies the state of a tailmix installation in srcDir next
// to statePath, so its networks stay logged in under tsplexd. It returns the
// number of imported networks.
//
// The copies hold the same node keys as the originals, so tailmixd must be
// stopped first and must stay stopped while tsplexd runs. srcDir is never
// modified, which keeps going back to tailmix possible.
func importTailmixState(srcDir, statePath string) (int, error) {
	srcDir, err := filepath.Abs(srcDir)
	if err != nil {
		return 0, err
	}
	dstDir, err := filepath.Abs(filepath.Dir(statePath))
	if err != nil {
		return 0, err
	}
	if _, inside := relocate(dstDir, srcDir, srcDir); inside {
		return 0, fmt.Errorf("cannot import %s into itself", srcDir)
	}
	if err := checkImportSource(srcDir); err != nil {
		return 0, err
	}
	srcState := filepath.Join(srcDir, "state.json")
	if _, err := os.Stat(srcState); err != nil {
		return 0, fmt.Errorf("find tailmix state: %w", err)
	}
	st, err := state.NewJSONStore(srcState).Load()
	if err != nil {
		return 0, err
	}
	store := state.NewJSONStore(statePath)
	current, err := store.Load()
	if err != nil {
		return 0, err
	}
	if countNetworks(current) > 0 {
		return 0, fmt.Errorf("%s already has networks; refusing to replace them", statePath)
	}

	for i := range st.Profiles {
		p := &st.Profiles[i]
		if p.StateDir != "" {
			dir, ok := relocate(p.StateDir, srcDir, dstDir)
			if !ok {
				return 0, fmt.Errorf("profile %q keeps its state outside %s; it cannot be imported", p.ID, srcDir)
			}
			p.StateDir = dir
		}
	}
	st.Updates = state.UpdateState{}

	if err := copyProfiles(srcDir, dstDir, st.Profiles); err != nil {
		return 0, fmt.Errorf("copy tailmix profiles: %w", err)
	}
	// The state file goes last: until it names the profiles, a failed import
	// can simply be run again.
	if err := store.Save(st); err != nil {
		return 0, err
	}
	return countNetworks(st), nil
}

func countNetworks(st state.State) int {
	n := 0
	for _, p := range st.Profiles {
		if !p.Removed {
			n++
		}
	}
	return n
}

// relocate maps path from inside srcDir to the same place inside dstDir. It
// reports false if path is not inside srcDir.
func relocate(path, srcDir, dstDir string) (string, bool) {
	rel, err := filepath.Rel(srcDir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.Join(dstDir, rel), true
}

// copyProfiles copies the state directory of every profile. Profiles that
// were added but never started have none.
func copyProfiles(srcDir, dstDir string, profiles []state.Profile) error {
	for _, p := range profiles {
		if p.StateDir == "" {
			continue
		}
		src, ok := relocate(p.StateDir, dstDir, srcDir)
		if !ok || filepath.Clean(src) == filepath.Clean(srcDir) {
			return fmt.Errorf("profile %q has no state directory of its own", p.ID)
		}
		if err := copyTree(src, p.StateDir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// copyTree copies the directories and regular files under src to dst with
// owner-only permissions. It skips anything else, such as sockets and links.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target, _ := relocate(path, src, dst)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0700)
		case d.Type().IsRegular():
			return copyFile(path, target)
		}
		return nil
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
