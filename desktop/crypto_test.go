package desktop

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testPassword = "test-safe-storage-password"

// encrypt is the inverse of decryptCBC, prefixed with ver.
func encrypt(t *testing.T, ver string, plain, password []byte) []byte {
	t.Helper()
	key, err := pbkdf2.Key(sha1.New, string(password), []byte(pbkdf2Salt), pbkdf2Iterations, pbkdf2KeyLen)
	require.NoError(t, err)
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	n := aes.BlockSize - len(plain)%aes.BlockSize
	padded := append(bytes.Clone(plain), bytes.Repeat([]byte{byte(n)}, n)...)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, chromiumIV).CryptBlocks(out, padded)
	return append([]byte(ver), out...)
}

func hashPrefix(host string) []byte {
	s := sha256.Sum256([]byte(host))
	return s[:]
}

func TestDecryptCBC(t *testing.T) {
	plain := []byte("xoxd-some%2Fcookie%3Dvalue")
	enc := encrypt(t, "v10", plain, []byte(testPassword))[versionLen:]

	got, err := decryptCBC(enc, []byte(testPassword), pbkdf2Iterations)
	require.NoError(t, err)
	assert.Equal(t, plain, got)

	_, err = decryptCBC(enc, []byte("wrong"), pbkdf2Iterations)
	assert.Error(t, err, "wrong password should fail padding check")

	_, err = decryptCBC(enc[:len(enc)-1], []byte(testPassword), pbkdf2Iterations)
	assert.Error(t, err, "truncated ciphertext")
}

func TestDecryptCookie(t *testing.T) {
	const want = "xoxd-abc%2Bdef"
	pw := []byte(testPassword)
	tests := []struct {
		name    string
		enc     []byte
		want    string
		wantErr error
		anyErr  bool
	}{
		{name: "v10 with domain hash", enc: encrypt(t, "v10", append(hashPrefix(cookieHost), want...), pw), want: want},
		{name: "v11 without domain hash", enc: encrypt(t, "v11", []byte(want), pw), want: want},
		{name: "not a slack cookie", enc: encrypt(t, "v10", []byte("not-a-cookie"), pw), wantErr: errWrongKey},
		{name: "domain hash of another host", enc: encrypt(t, "v10", append(hashPrefix(".example.com"), want...), pw), wantErr: errWrongKey},
		{name: "unknown version", enc: []byte("v99" + "0123456789abcdef"), anyErr: true},
		{name: "too short", enc: []byte("v10"), anyErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ct, err := ciphertext(tt.enc)
			if err == nil {
				var got string
				got, err = decryptCookie(ct, pw, pbkdf2Iterations)
				if err == nil {
					assert.Equal(t, tt.want, got)
				}
			}
			switch {
			case tt.wantErr != nil:
				assert.ErrorIs(t, err, tt.wantErr)
			case tt.anyErr:
				assert.Error(t, err)
			default:
				assert.NoError(t, err)
			}
		})
	}
}

func TestUnpad(t *testing.T) {
	tests := []struct {
		name    string
		in      []byte
		want    []byte
		wantErr bool
	}{
		{"one byte", []byte("abc\x01"), []byte("abc"), false},
		{"full block", bytes.Repeat([]byte{16}, 16), []byte{}, false},
		{"empty", nil, nil, true},
		{"zero pad", []byte("abc\x00"), nil, true},
		{"too large", []byte("abc\x11"), nil, true},
		{"inconsistent", []byte("ab\x01\x02"), nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := unpad(tt.in)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestStripDomainHash(t *testing.T) {
	// Known prefixes, as used by gh-slackdump.
	slackCom := []byte{3, 202, 236, 172, 132, 247, 212, 240, 217, 211, 68, 226, 103, 153, 245, 64, 85, 68, 2, 183, 83, 182, 186, 218, 14, 102, 237, 62, 231, 241, 231, 142}
	dotSlackCom := []byte{145, 28, 115, 68, 173, 92, 42, 78, 104, 243, 5, 63, 24, 206, 51, 190, 31, 169, 160, 244, 247, 106, 147, 228, 60, 68, 92, 134, 105, 199, 162, 120}
	tests := []struct {
		name string
		in   []byte
		want string
	}{
		{"slack.com", append(bytes.Clone(slackCom), "xoxd-1"...), "xoxd-1"},
		{".slack.com", append(bytes.Clone(dotSlackCom), "xoxd-2"...), "xoxd-2"},
		{"no prefix", []byte("xoxd-3"), "xoxd-3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, string(stripDomainHash(tt.in, cookieHost)))
		})
	}
}
