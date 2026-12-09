package handshake

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func sample() Info {
	return Info{
		PID:              4242,
		Port:             8787,
		StartedAt:        time.Date(2026, 11, 5, 0, 30, 0, 0, time.UTC),
		ProcessCreatedAt: time.Date(2026, 11, 5, 0, 29, 58, 0, time.UTC), // 进程创建时间早于启动2秒
		Version:          "0.1.0",
		BaseURL:          "http://127.0.0.1:8787",
	}
}

func TestWriteReadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if err := Write(dir, sample()); err != nil {
		t.Fatalf("Write: %v", err)
	}

	got, err := Read(dir)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got != sample() {
		t.Fatalf("round trip mismatch: got %+v want %+v", got, sample())
	}

	info, err := os.Stat(FilePath(dir))
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("handshake permission = %o, want 600", info.Mode().Perm())
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".engine.json.tmp-") {
			t.Fatalf("temporary handshake file left behind: %s", entry.Name())
		}
	}
}

func TestWriteOverwritesAtomically(t *testing.T) {
	dir := t.TempDir()
	first := sample()
	if err := Write(dir, first); err != nil {
		t.Fatalf("Write first: %v", err)
	}
	second := sample()
	second.PID = 5252
	if err := Write(dir, second); err != nil {
		t.Fatalf("Write second: %v", err)
	}
	got, err := Read(dir)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got.PID != 5252 {
		t.Fatalf("PID = %d, want 5252", got.PID)
	}
}

func TestWriteValidates(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]Info{
		"zero pid":   {Port: 8787, StartedAt: time.Now(), Version: "0.1.0"},
		"bad port":   {PID: 1, Port: 70000, StartedAt: time.Now(), Version: "0.1.0"},
		"no started": {PID: 1, Port: 8787, Version: "0.1.0"},
		"no version": {PID: 1, Port: 8787, StartedAt: time.Now()},
	}
	for name, info := range cases {
		t.Run(name, func(t *testing.T) {
			if err := Write(dir, info); err == nil {
				t.Fatalf("Write(%+v) succeeded, want error", info)
			}
		})
	}
}

func TestReadRejectsInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := Read(dir); err == nil {
		t.Fatal("Read succeeded, want error")
	}
}

func TestRemove(t *testing.T) {
	dir := t.TempDir()
	if err := Remove(dir); err != nil {
		t.Fatalf("Remove missing file: %v", err)
	}
	if err := Write(dir, sample()); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := Remove(dir); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(FilePath(dir)); !os.IsNotExist(err) {
		t.Fatalf("handshake still exists, stat err = %v", err)
	}
}
