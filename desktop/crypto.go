package desktop

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
)

const (
	pbkdf2Salt   = "saltysalt"
	pbkdf2KeyLen = 16
	// pbkdf2Iterations is the number of PBKDF2 iterations Chromium uses on
	// macOS.
	pbkdf2Iterations = 1003
	// versionLen is the length of the "v10"/"v11" prefix.
	versionLen = 3
)

// chromiumIV is the fixed IV used by Chromium for v10/v11 cookies: 16 spaces.
var chromiumIV = []byte("                ")

// errWrongKey is returned when a value does not decrypt to a Slack cookie.
var errWrongKey = errors.New("decrypted value is not a Slack cookie (wrong key?)")

// ciphertext validates the version prefix of a Chromium encrypted cookie value
// and returns the ciphertext that follows it.
func ciphertext(encrypted []byte) ([]byte, error) {
	if len(encrypted) <= versionLen {
		return nil, errors.New("encrypted cookie value is too short")
	}
	switch ver := string(encrypted[:versionLen]); ver {
	case "v10", "v11":
		return encrypted[versionLen:], nil
	default:
		return nil, fmt.Errorf("unsupported cookie encryption version %q", ver)
	}
}

// decryptCookie decrypts ciphertext (without the version prefix) with
// password and checks that the result is a Slack "d" cookie.
func decryptCookie(ciphertext, password []byte, iterations int) (string, error) {
	plain, err := decryptCBC(ciphertext, password, iterations)
	if err != nil {
		return "", err
	}
	value := string(stripDomainHash(plain, cookieHost))
	// The PKCS#7 padding check alone passes for ~1/256 wrong keys.
	if !strings.HasPrefix(value, cookiePrefix) {
		return "", errWrongKey
	}
	return value, nil
}

// decryptCBC decrypts a Chromium AES-128-CBC encrypted value (without the
// version prefix), deriving the key from password with PBKDF2-SHA1.
func decryptCBC(value, password []byte, iterations int) ([]byte, error) {
	if len(value) == 0 || len(value)%aes.BlockSize != 0 {
		return nil, errors.New("ciphertext is not a multiple of the block size")
	}
	key, err := pbkdf2.Key(sha1.New, string(password), []byte(pbkdf2Salt), iterations, pbkdf2KeyLen)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(value))
	cipher.NewCBCDecrypter(block, chromiumIV).CryptBlocks(out, value)
	return unpad(out)
}

var errPadding = errors.New("invalid padding, wrong password?")

// unpad removes PKCS#7 padding.
func unpad(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, errPadding
	}
	n := int(b[len(b)-1])
	if n == 0 || n > aes.BlockSize || n > len(b) {
		return nil, errPadding
	}
	for _, c := range b[len(b)-n:] {
		if int(c) != n {
			return nil, errPadding
		}
	}
	return b[:len(b)-n], nil
}

// stripDomainHash removes the SHA256(host_key) prefix that Chromium (cookie
// DB version 24+) prepends to the plaintext of encrypted cookies.
// See https://chromium-review.googlesource.com/c/chromium/src/+/5792044
func stripDomainHash(value []byte, host string) []byte {
	for _, h := range []string{host, host[1:]} { // ".slack.com", "slack.com"
		sum := sha256.Sum256([]byte(h))
		if bytes.HasPrefix(value, sum[:]) {
			return value[len(sum):]
		}
	}
	return value
}
