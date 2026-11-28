package desktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

const safeStorageService = "Slack Safe Storage"

// Keychain account names used by the different Slack desktop app builds.
const (
	accountDirect   = "Slack Key"
	accountLegacy   = "Slack"
	accountAppStore = "Slack App Store Key"
)

// appStoreContainer is the sandbox container of the App Store build.
const appStoreContainer = "com.tinyspeck.slackmacgap"

// accountsFor returns the Keychain accounts to try for the profile in dir,
// most likely first. All accounts are returned, because a machine may have
// items left over from another Slack build, and only a successful
// decryption tells which one is right.
func accountsFor(dir string) []string {
	if strings.Contains(filepath.ToSlash(dir), "/Containers/"+appStoreContainer+"/") {
		return []string{accountAppStore, accountDirect, accountLegacy}
	}
	return []string{accountDirect, accountLegacy, accountAppStore}
}

// safeStoragePassword fetches the cookie encryption password for account from
// the macOS Keychain. It shells out to security(1) instead of using the
// Security framework, so that it works in CGO_ENABLED=0 builds.
func safeStoragePassword(ctx context.Context, account string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-w", "-s", safeStorageService, "-a", account)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	pw := bytes.TrimRight(out, "\r\n")
	if len(pw) == 0 {
		return nil, errors.New("empty password")
	}
	return pw, nil
}

// decryptWithKeychain decrypts an encrypted cookie value, trying the
// passwords of the given Keychain accounts in order until one produces a
// Slack cookie.
func decryptWithKeychain(ctx context.Context, encrypted []byte, accounts []string, password passwordFunc) (string, error) {
	ct, err := ciphertext(encrypted)
	if err != nil {
		return "", err
	}
	var errs []error
	for _, account := range accounts {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		key, err := password(ctx, account)
		if err != nil {
			errs = append(errs, fmt.Errorf("keychain account %q: %w", account, err))
			continue
		}
		value, err := decryptCookie(ct, key, pbkdf2Iterations)
		if err != nil {
			errs = append(errs, fmt.Errorf("keychain account %q: %w", account, err))
			continue
		}
		return value, nil
	}
	return "", fmt.Errorf("cannot decrypt cookie with any %q keychain item (allow access when prompted): %w", safeStorageService, errors.Join(errs...))
}
