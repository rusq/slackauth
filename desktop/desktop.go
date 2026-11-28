// Package desktop reads the Slack "d" cookie from the local cookie store of
// the Slack desktop application, so that a session can be reused without
// driving a browser.
//
// The approach is based on gh-slackdump by Tomas Vesely
// (https://github.com/wham/gh-slackdump, MIT License).
//
// Only macOS is supported at the moment. On other platforms [Cookie] returns
// [ErrUnsupportedOS], and the SQLite driver is not compiled in.
package desktop

import (
	"context"
	"errors"
)

var (
	// ErrNotFound is returned when the Slack desktop app cookie database,
	// or a usable "d" cookie inside it, cannot be found.
	ErrNotFound = errors.New("slack desktop cookie not found")
	// ErrUnsupportedOS is returned on platforms where reading the Slack
	// desktop app cookies is not implemented.
	ErrUnsupportedOS = errors.New("reading slack desktop cookies is not supported on this OS")
)

const (
	cookieDBName = "Cookies"
	cookieHost   = ".slack.com"
	cookieName   = "d"
	// cookiePrefix is the prefix of every Slack "d" cookie value.
	cookiePrefix = "xoxd-"
)

// passwordFunc returns the cookie encryption password stored under the given
// Keychain account.
type passwordFunc func(ctx context.Context, account string) ([]byte, error)

type options struct {
	dir      string
	password passwordFunc
}

// Option configures [Cookie].
type Option func(*options)

// WithProfileDir sets the Slack desktop app data directory (the one that
// contains the "Cookies" database), overriding auto-detection. Only this
// directory is searched.
func WithProfileDir(dir string) Option {
	return func(o *options) {
		o.dir = dir
	}
}

// withPasswordFunc overrides the cookie encryption password source. Used in
// tests.
func withPasswordFunc(fn passwordFunc) Option {
	return func(o *options) {
		o.password = fn
	}
}

// Cookie returns the value of the "d" cookie stored by the Slack desktop app.
//
// Without [WithProfileDir], the known Slack data directories (direct download,
// then App Store) are searched in turn, and the first one with a usable
// cookie wins. On macOS, decrypting the cookie requires access to the "Slack
// Safe Storage" Keychain item, and the user may be prompted to allow it.
func Cookie(ctx context.Context, opts ...Option) (string, error) {
	return cookie(ctx, opts...)
}
