package kernel

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestInstallZipValidatesArchiveAndExecutable(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, err := z.Create("mihomo.exe")
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("test executable")
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "mihomo.exe")
	if err := InstallArchive(dest, buf.Bytes(), Digest(buf.Bytes()), Digest(payload)); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("installed content mismatch: %v", err)
	}
	if err := InstallArchive(dest, buf.Bytes(), Digest(buf.Bytes()), Digest([]byte("wrong"))); err == nil {
		t.Fatal("unexpected success with incorrect binary digest")
	}
	if _, err := decompressZipExecutable(buf.Bytes(), 3); err == nil {
		t.Fatal("oversized executable accepted")
	}
}

// Optional integration check against an independently downloaded official release archive.
func TestOfficialWindowsArchive(t *testing.T) {
	archivePath := os.Getenv("IPCHECK_WINDOWS_ARCHIVE_TEST")
	if archivePath == "" {
		t.Skip("official release archive not provided")
	}
	archive, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	asset, err := DefaultLock().Asset("windows", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "mihomo.exe")
	if err := InstallArchive(dest, archive, asset.SHA256, asset.BinarySHA256); err != nil {
		t.Fatal(err)
	}
	if err := WriteOfficialManifest(dest, DefaultLock(), asset, "windows", "amd64"); err != nil {
		t.Fatal(err)
	}
	if err := VerifyInstalled(dest, DefaultLock(), "windows", "amd64", false); err != nil {
		t.Fatal(err)
	}
}
