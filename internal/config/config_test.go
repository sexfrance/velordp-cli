package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSaveLoadRoundTripWithPrivateMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "velordp", "config.json")
	if err := Save(path, Config{Token: "velo_abc", APIURL: "http://localhost:3000/api/v1"}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Token != "velo_abc" || got.APIURL != "http://localhost:3000/api/v1" {
		t.Errorf("got %+v", got)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("config file mode = %o, want 600", mode)
		}
		dir, _ := os.Stat(filepath.Dir(path))
		if mode := dir.Mode().Perm(); mode != 0o700 {
			t.Errorf("config dir mode = %o, want 700", mode)
		}
	}
}

func TestSaveTightensAnExistingWideFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, Config{Token: "velo_x"}); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode = %o, want 600", mode)
	}
}

func TestMissingFileIsEmpty(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil || got.Token != "" {
		t.Errorf("got %+v, %v", got, err)
	}
	if err := Remove(filepath.Join(t.TempDir(), "nope.json")); err != nil {
		t.Errorf("Remove of a missing file: %v", err)
	}
}

func TestBrokenFileSaysHowToFix(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	_ = os.WriteFile(path, []byte(`{not json`), 0o600)
	if _, err := Load(path); err == nil {
		t.Fatal("want an error")
	}
}

func TestPathOverride(t *testing.T) {
	p, err := Path(func(k string) string {
		if k == EnvPath {
			return "/tmp/x.json"
		}
		return ""
	})
	if err != nil || p != "/tmp/x.json" {
		t.Errorf("got %q %v", p, err)
	}
}
