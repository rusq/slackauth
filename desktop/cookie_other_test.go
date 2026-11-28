//go:build !darwin

package desktop

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCookieUnsupportedOS(t *testing.T) {
	_, err := Cookie(t.Context(), WithProfileDir(t.TempDir()))
	assert.ErrorIs(t, err, ErrUnsupportedOS, "profile override must not bypass the platform check")
}
