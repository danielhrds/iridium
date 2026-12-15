// Command release-key creates, backs up and uses the key that signs Iridium releases. It is a
// maintainer tool; it is not part of the release package.
//
//	release-key generate   create the key, its working copy and its passphrase backup
//	release-key restore F  rebuild the working copy from backup file F (asks the passphrase)
//	release-key sign F     sign F (SHA256SUMS.txt) with the working copy, writing F.sig
//	release-key verify F   check F.sig against the public key built into this build
//	release-key public     print the public key of the working copy
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"video-editor/internal/releasekey"
	"video-editor/internal/update"
)

func main() {
	defaultKey := ""
	if dir, err := os.UserConfigDir(); err == nil {
		defaultKey = filepath.Join(dir, "GoVideoEditor", "release.key")
	}
	defaultBackup := ""
	if home, err := os.UserHomeDir(); err == nil {
		defaultBackup = filepath.Join(home, "Documents", "iridium-release-key-backup.txt")
	}
	keyPath := flag.String("key", defaultKey, "working copy of the release key (protected by Windows for this user)")
	backupPath := flag.String("backup", defaultBackup, "passphrase-protected backup written by generate")
	publicFile := flag.String("public-key-file", filepath.Join("internal", "update", "release_key.txt"), "file that builds the public key into the app (generate and restore write it)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: release-key [flags] generate | restore BACKUP | sign SHA256SUMS.txt | verify SHA256SUMS.txt | public")
		flag.PrintDefaults()
	}
	flag.Parse()
	var err error
	switch flag.Arg(0) {
	case "generate":
		err = generate(*keyPath, *backupPath, *publicFile)
	case "restore":
		err = restore(*keyPath, flag.Arg(1), *publicFile)
	case "sign":
		err = sign(*keyPath, flag.Arg(1))
	case "verify":
		err = verify(flag.Arg(1))
	case "public":
		var key *releasekey.Key
		if key, err = releasekey.Load(*keyPath); err == nil {
			fmt.Println(key.PublicKey())
		}
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "release-key:", err)
		os.Exit(1)
	}
}

func generate(keyPath, backupPath, publicFile string) error {
	for _, path := range []string{keyPath, backupPath} {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("%s already exists; nothing was changed", path)
		}
	}
	fmt.Printf("The backup protects the release key with a passphrase of at least %d characters.\n", releasekey.MinPassphraseLength)
	fmt.Println("Keep the passphrase somewhere safe: without it the backup cannot be opened.")
	passphrase, err := readPassphrase("Passphrase: ")
	if err != nil {
		return err
	}
	again, err := readPassphrase("Repeat the passphrase: ")
	if err != nil {
		return err
	}
	if passphrase != again {
		return errors.New("the passphrases differ; nothing was changed")
	}
	key, err := releasekey.Generate()
	if err != nil {
		return err
	}
	backup, err := key.Backup(passphrase)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(backupPath), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(backupPath, []byte(backup), 0o600); err != nil {
		return err
	}
	if err := storeWorkingCopy(key, keyPath); err != nil {
		return err
	}
	if err := os.WriteFile(publicFile, []byte(key.PublicKey()+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Println("Release key created.")
	fmt.Println("  working copy:", keyPath, "(only this Windows user on this PC can use it)")
	fmt.Println("  backup:      ", backupPath, "(copy it off this PC, for example to a USB drive or a password manager)")
	fmt.Println("  public key:  ", key.PublicKey(), "written to", publicFile)
	return nil
}

func restore(keyPath, backupPath, publicFile string) error {
	if backupPath == "" {
		return errors.New("name the backup file: release-key restore BACKUP")
	}
	text, err := os.ReadFile(backupPath)
	if err != nil {
		return err
	}
	passphrase, err := readPassphrase("Backup passphrase: ")
	if err != nil {
		return err
	}
	key, err := releasekey.FromBackup(string(text), passphrase)
	if err != nil {
		return err
	}
	if err := storeWorkingCopy(key, keyPath); err != nil {
		return err
	}
	if built := update.ReleasePublicKey(); built != "" && built != key.PublicKey() {
		fmt.Println("warning: this build has another public key; releases signed with this key will not install as updates")
	}
	if err := os.WriteFile(publicFile, []byte(key.PublicKey()+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Println("Working copy restored:", keyPath)
	return nil
}

func storeWorkingCopy(key *releasekey.Key, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return key.Store(path)
}

func sign(keyPath, sumsPath string) error {
	if sumsPath == "" {
		return errors.New("name the file to sign: release-key sign SHA256SUMS.txt")
	}
	key, err := releasekey.Load(keyPath)
	if err != nil {
		return err
	}
	sums, err := os.ReadFile(sumsPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(sumsPath+".sig", key.Sign(sums), 0o644); err != nil {
		return err
	}
	fmt.Println("signed", sumsPath+".sig")
	return nil
}

func verify(sumsPath string) error {
	if sumsPath == "" {
		return errors.New("name the file to verify: release-key verify SHA256SUMS.txt")
	}
	public := update.ReleasePublicKey()
	if public == "" {
		return errors.New("this build has no release public key")
	}
	sums, err := os.ReadFile(sumsPath)
	if err != nil {
		return err
	}
	signature, err := os.ReadFile(sumsPath + ".sig")
	if err != nil {
		return err
	}
	if !releasekey.Verify(public, sums, signature) {
		return errors.New("the signature does not match the public key built into this build")
	}
	fmt.Println("signature checks out")
	return nil
}

var (
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	getConsoleMode = kernel32.NewProc("GetConsoleMode")
	setConsoleMode = kernel32.NewProc("SetConsoleMode")
)

const enableEchoInput = 0x4

// stdin is shared by every prompt, so a line buffered by one read is not lost to the next.
var stdin = bufio.NewReader(os.Stdin)

// readPassphrase reads one line from the console without echoing it.
func readPassphrase(prompt string) (string, error) {
	fmt.Print(prompt)
	handle := os.Stdin.Fd()
	var mode uint32
	if ok, _, _ := getConsoleMode.Call(handle, uintptr(unsafe.Pointer(&mode))); ok != 0 {
		setConsoleMode.Call(handle, uintptr(mode&^enableEchoInput))
		defer setConsoleMode.Call(handle, uintptr(mode))
	}
	line, err := stdin.ReadString('\n')
	fmt.Println()
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
