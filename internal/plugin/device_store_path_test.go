package plugin

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestDeviceStoreRejectsSymlinkEntries(t *testing.T) {
	for _, name := range []string{controlSuspensionName, deviceDBName, deviceDBName + "-journal", deviceDBName + "-wal", deviceDBName + "-shm"} {
		t.Run(name, func(t *testing.T) {
			dir, outside := t.TempDir(), t.TempDir()
			target := filepath.Join(outside, name)
			if err := os.WriteFile(target, []byte("0"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
				if os.IsPermission(err) {
					t.Skip(err)
				}
				t.Fatal(err)
			}
			s, err := OpenDeviceStore(dir)
			if err == nil {
				_ = s.Close()
				t.Fatal("unexpected success opening device data through a symlink")
			}
			if raw, readErr := os.ReadFile(target); readErr != nil || string(raw) != "0" {
				t.Fatalf("outside file was modified: %q %v", raw, readErr)
			}
		})
	}
}

func TestDeviceStoreReadsRegularControlSuspension(t *testing.T) {
	dir := t.TempDir()
	until := time.Now().Add(time.Minute).Unix()
	if err := os.WriteFile(filepath.Join(dir, controlSuspensionName), []byte(strconv.FormatInt(until, 10)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenDeviceStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if store.controlSuspendedUntil.Unix() != until {
		t.Fatalf("control suspension not loaded: %v", store.controlSuspendedUntil)
	}
}
