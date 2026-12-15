package releasekey

import (
	"path/filepath"
	"strings"
	"testing"
)

const passphrase = "correct horse battery staple"

func TestSignaturesCheckTheFileAndTheKey(t *testing.T) {
	key, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	other, _ := Generate()
	file := []byte("abc123  iridium.exe\n")
	signature := key.Sign(file)
	if !Verify(key.PublicKey(), file, signature) {
		t.Fatal("a valid signature was rejected")
	}
	if Verify(key.PublicKey(), []byte("abc124  iridium.exe\n"), signature) {
		t.Fatal("a changed file was accepted")
	}
	if Verify(other.PublicKey(), file, signature) {
		t.Fatal("another key was accepted")
	}
	for _, damaged := range [][]byte{nil, []byte("zz"), signature[:20]} {
		if Verify(key.PublicKey(), file, damaged) {
			t.Fatalf("damaged signature %q was accepted", damaged)
		}
	}
	if Verify("not hex", file, signature) {
		t.Fatal("a damaged public key was accepted")
	}
}

func TestBackupNeedsItsPassphrase(t *testing.T) {
	key, _ := Generate()
	if _, err := key.Backup("short"); err == nil {
		t.Fatal("a short passphrase was accepted")
	}
	text, err := key.Backup(passphrase)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(text, backupHeader) || !strings.Contains(text, key.PublicKey()) {
		t.Fatalf("backup text: %q", text)
	}
	restored, err := FromBackup(text, passphrase)
	if err != nil || restored.PublicKey() != key.PublicKey() {
		t.Fatalf("restore: %v", err)
	}
	if _, err := FromBackup(text, passphrase+"!"); err == nil {
		t.Fatal("a wrong passphrase opened the backup")
	}
	other, _ := Generate()
	forged := strings.Replace(text, key.PublicKey(), other.PublicKey(), 1)
	if _, err := FromBackup(forged, passphrase); err == nil {
		t.Fatal("a backup with another public key line was accepted")
	}
	if _, err := FromBackup("something else", passphrase); err == nil {
		t.Fatal("a foreign file was accepted")
	}
}

func TestWorkingCopyRoundTrip(t *testing.T) {
	key, _ := Generate()
	path := filepath.Join(t.TempDir(), "release.key")
	if err := key.Store(path); err != nil {
		t.Fatal(err)
	}
	if err := key.Store(path); err == nil {
		t.Fatal("Store replaced an existing working copy")
	}
	loaded, err := Load(path)
	if err != nil || loaded.PublicKey() != key.PublicKey() {
		t.Fatalf("load: %v", err)
	}
	file := []byte("x")
	if !Verify(key.PublicKey(), file, loaded.Sign(file)) {
		t.Fatal("the loaded key signs differently")
	}
}
