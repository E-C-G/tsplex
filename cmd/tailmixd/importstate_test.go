package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/maisem/tailmix/state"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

// makeTailmixState writes a tailmix installation with one enrolled network,
// one never started and one removed.
func makeTailmixState(t *testing.T) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "tailmix")
	work := filepath.Join(src, "profiles", "p_work")
	writeTestFile(t, filepath.Join(work, "tailscaled.state"), "node key")
	writeTestFile(t, filepath.Join(work, "certs", "a.crt"), "cert")
	writeTestFile(t, filepath.Join(src, "tailmixd.log"), "log")
	err := state.NewJSONStore(filepath.Join(src, "state.json")).Save(state.State{
		SyntheticPool: "100.127.0.0/16",
		Updates:       state.UpdateState{InstallID: "tailmix-install"},
		Profiles: []state.Profile{
			{ID: "p_work", Name: "work", Alias: "work", StateDir: work},
			{ID: "p_new", Name: "new", Alias: "new", StateDir: filepath.Join(src, "profiles", "p_new")},
			{ID: "p_old", Name: "old", Alias: "old", StateDir: filepath.Join(src, "profiles", "p_old"), Removed: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestImportTailmixState(t *testing.T) {
	src := makeTailmixState(t)
	before, err := os.ReadFile(filepath.Join(src, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "tsplex")
	statePath := filepath.Join(dst, "state.json")
	// A daemon that already ran without networks leaves a state file behind.
	if err := state.NewJSONStore(statePath).Save(state.State{SyntheticPool: "100.126.0.0/16"}); err != nil {
		t.Fatal(err)
	}

	n, err := importTailmixState(src, statePath)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("imported %d networks, want 2", n)
	}
	st, err := state.NewJSONStore(statePath).Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.SyntheticPool != "100.127.0.0/16" {
		t.Errorf("synthetic pool = %q, want the imported one", st.SyntheticPool)
	}
	if st.Updates != (state.UpdateState{}) {
		t.Errorf("update state was imported: %+v", st.Updates)
	}
	for _, p := range st.Profiles {
		if want := filepath.Join(dst, "profiles", p.ID); p.StateDir != want {
			t.Errorf("profile %s state dir = %q, want %q", p.ID, p.StateDir, want)
		}
	}
	for name, want := range map[string]string{"tailscaled.state": "node key", filepath.Join("certs", "a.crt"): "cert"} {
		got, err := os.ReadFile(filepath.Join(dst, "profiles", "p_work", name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "tailmixd.log")); !os.IsNotExist(err) {
		t.Errorf("tailmix log was copied: %v", err)
	}
	if after, err := os.ReadFile(filepath.Join(src, "state.json")); err != nil || string(after) != string(before) {
		t.Errorf("tailmix state changed: %v", err)
	}

	if _, err := importTailmixState(src, statePath); err == nil {
		t.Error("a second import replaced existing networks")
	}
}

func TestImportTailmixStateRefusals(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		statePath := filepath.Join(t.TempDir(), "state.json")
		if _, err := importTailmixState(t.TempDir(), statePath); err == nil {
			t.Fatal("import succeeded without a tailmix state")
		}
		if _, err := os.Stat(statePath); !os.IsNotExist(err) {
			t.Fatalf("failed import wrote a state file: %v", err)
		}
	})
	t.Run("same directory", func(t *testing.T) {
		src := makeTailmixState(t)
		if _, err := importTailmixState(src, filepath.Join(src, "state.json")); err == nil {
			t.Fatal("import into the tailmix directory succeeded")
		}
	})
	t.Run("state outside", func(t *testing.T) {
		src := t.TempDir()
		err := state.NewJSONStore(filepath.Join(src, "state.json")).Save(state.State{
			Profiles: []state.Profile{{ID: "p", Name: "p", Alias: "p", StateDir: t.TempDir()}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := importTailmixState(src, filepath.Join(t.TempDir(), "state.json")); err == nil {
			t.Fatal("imported a profile whose state stays shared with tailmix")
		}
	})
}
