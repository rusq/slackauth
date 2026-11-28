package desktop

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// row is a "d" cookie row in the test database.
type row struct {
	host       string
	value      string
	enc        []byte
	expires    int64 // Chromium time; 0 = session cookie
	lastAccess int64
	topFrame   string
	path       string // "" means "/"
}

// r returns a simple row: [host, value, encrypted_value].
func r(host, value string, enc []byte) row {
	return row{host: host, value: value, enc: enc}
}

// makeDB creates a cookie database with the current Chromium schema columns
// that the package uses, in a new temporary directory.
func makeDB(t *testing.T, rows ...row) string {
	t.Helper()
	dir := t.TempDir()
	writeDB(t, dir, true, rows...)
	return dir
}

// writeDB creates a cookie database in dir. If partitioned is false, the
// top_frame_site_key column is omitted, as in older Chromium versions.
func writeDB(t *testing.T, dir string, partitioned bool, rows ...row) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	db, err := sql.Open("sqlite", filepath.Join(dir, cookieDBName))
	require.NoError(t, err)
	defer db.Close()
	schema := `CREATE TABLE cookies (host_key TEXT NOT NULL, name TEXT NOT NULL, value TEXT NOT NULL, encrypted_value BLOB NOT NULL,
		expires_utc INTEGER NOT NULL, last_access_utc INTEGER NOT NULL, path TEXT NOT NULL`
	if partitioned {
		schema += `, top_frame_site_key TEXT NOT NULL`
	}
	_, err = db.Exec(schema + `)`)
	require.NoError(t, err)
	for _, r := range rows {
		if r.enc == nil {
			r.enc = []byte{}
		}
		if r.path == "" {
			r.path = "/"
		}
		if partitioned {
			_, err = db.Exec(`INSERT INTO cookies VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, r.host, cookieName, r.value, r.enc, r.expires, r.lastAccess, r.path, r.topFrame)
		} else {
			_, err = db.Exec(`INSERT INTO cookies VALUES (?, ?, ?, ?, ?, ?, ?)`, r.host, cookieName, r.value, r.enc, r.expires, r.lastAccess, r.path)
		}
		require.NoError(t, err)
	}
}

// keychain is a fake Keychain: account -> password. It records lookups.
type keychain struct {
	items map[string]string
	calls []string
}

func (k *keychain) password(_ context.Context, account string) ([]byte, error) {
	k.calls = append(k.calls, account)
	pw, ok := k.items[account]
	if !ok {
		return nil, errors.New("item not found")
	}
	return []byte(pw), nil
}

func noPassword(t *testing.T) Option {
	return withPasswordFunc(func(context.Context, string) ([]byte, error) {
		t.Error("password should not be requested")
		return nil, errors.New("unexpected")
	})
}

func setNow(t *testing.T, now time.Time) {
	t.Cleanup(func() { timeNow = time.Now })
	timeNow = func() time.Time { return now }
}

func setHome(t *testing.T, home string) {
	t.Cleanup(func() { userHomeDir = os.UserHomeDir })
	userHomeDir = func() (string, error) { return home, nil }
}

var (
	directRel   = filepath.Join("Library", "Application Support", "Slack")
	appStoreRel = filepath.Join("Library", "Containers", appStoreContainer, "Data", "Library", "Application Support", "Slack")
)

func TestCookie(t *testing.T) {
	const want = "xoxd-abc%2Bdef"
	staticPW := withPasswordFunc(func(context.Context, string) ([]byte, error) { return []byte(testPassword), nil })

	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	setNow(t, now)
	past, future, farFuture := chromeTime(now.Add(-time.Hour)), chromeTime(now.AddDate(1, 0, 0)), chromeTime(now.AddDate(2, 0, 0))

	legacyDir := t.TempDir()
	writeDB(t, legacyDir, false,
		row{host: cookieHost, value: "xoxd-expired", expires: past},
		row{host: cookieHost, value: want, expires: future},
	)

	tests := []struct {
		name     string
		dir      string
		password Option
		want     string
		wantErr  error
		anyErr   bool
	}{
		{
			name: "skips expired row",
			dir: makeDB(t,
				row{host: cookieHost, value: "xoxd-expired", expires: past, lastAccess: past},
				row{host: cookieHost, value: want, expires: future},
			),
			want: want,
		},
		{
			name:    "only expired rows",
			dir:     makeDB(t, row{host: cookieHost, value: "xoxd-expired", expires: past}),
			wantErr: ErrNotFound,
		},
		{
			name: "ignores partitioned row",
			dir: makeDB(t,
				row{host: cookieHost, value: "xoxd-partitioned", expires: farFuture, lastAccess: future, topFrame: "https://example.com"},
				row{host: cookieHost, value: want, expires: future},
			),
			want: want,
		},
		{
			name:    "only partitioned rows",
			dir:     makeDB(t, row{host: cookieHost, value: "xoxd-partitioned", expires: future, topFrame: "https://example.com"}),
			wantErr: ErrNotFound,
		},
		{
			name: "ignores non-root path row",
			dir: makeDB(t,
				row{host: cookieHost, value: "xoxd-narrow", expires: farFuture, lastAccess: future, path: "/api"},
				row{host: cookieHost, value: want, expires: future},
			),
			want: want,
		},
		{
			name:    "only non-root path rows",
			dir:     makeDB(t, row{host: cookieHost, value: "xoxd-narrow", expires: future, path: "/api"}),
			wantErr: ErrNotFound,
		},
		{
			name: "ignores row without a value",
			dir: makeDB(t,
				row{host: cookieHost, expires: farFuture, lastAccess: future},
				row{host: cookieHost, value: want, expires: future},
			),
			want: want,
		},
		{
			name:    "only rows without a value",
			dir:     makeDB(t, row{host: cookieHost, expires: future}),
			wantErr: ErrNotFound,
		},
		{
			name: "prefers longest-lived row",
			dir: makeDB(t,
				row{host: cookieHost, value: "xoxd-shorter", expires: future},
				row{host: cookieHost, value: want, expires: farFuture},
			),
			want: want,
		},
		{
			name: "session cookie",
			dir:  makeDB(t, row{host: cookieHost, value: want, expires: 0}),
			want: want,
		},
		{
			name: "legacy schema without partition column",
			dir:  legacyDir,
			want: want,
		},
		{
			name:     "encrypted",
			dir:      makeDB(t, r(cookieHost, "", encrypt(t, "v10", append(hashPrefix(cookieHost), want...), []byte(testPassword)))),
			password: staticPW,
			want:     want,
		},
		{
			name:     "encrypted, not a slack cookie",
			dir:      makeDB(t, r(cookieHost, "", encrypt(t, "v10", []byte("not-a-cookie"), []byte(testPassword)))),
			password: staticPW,
			wantErr:  errWrongKey,
		},
		{
			name:   "unknown encryption version",
			dir:    makeDB(t, r(cookieHost, "", []byte("v99"+"0123456789abcdef"))),
			anyErr: true,
		},
		{
			name: "password error",
			dir:  makeDB(t, r(cookieHost, "", encrypt(t, "v10", []byte(want), []byte(testPassword)))),
			password: withPasswordFunc(func(context.Context, string) ([]byte, error) {
				return nil, errors.New("denied")
			}),
			anyErr: true,
		},
		{
			name:    "other host only",
			dir:     makeDB(t, r(".example.com", want, nil)),
			wantErr: ErrNotFound,
		},
		{
			name:    "no database",
			dir:     t.TempDir(),
			wantErr: ErrNotFound,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pw := tt.password
			if pw == nil {
				pw = noPassword(t)
			}
			got, err := Cookie(t.Context(), WithProfileDir(tt.dir), pw)
			switch {
			case tt.wantErr != nil:
				assert.ErrorIs(t, err, tt.wantErr)
			case tt.anyErr:
				assert.Error(t, err)
			default:
				require.NoError(t, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestCookieKeychainAccounts(t *testing.T) {
	const want = "xoxd-abc"
	enc := encrypt(t, "v10", []byte(want), []byte("app-store-pw"))

	t.Run("tries the next account when decryption fails", func(t *testing.T) {
		dir := makeDB(t, r(cookieHost, "", enc))
		kc := &keychain{items: map[string]string{accountDirect: "stale-direct-pw", accountAppStore: "app-store-pw"}}
		got, err := Cookie(t.Context(), WithProfileDir(dir), withPasswordFunc(kc.password))
		require.NoError(t, err)
		assert.Equal(t, want, got)
		assert.Equal(t, []string{accountDirect, accountLegacy, accountAppStore}, kc.calls)
	})
	t.Run("app store profile tries the app store account first", func(t *testing.T) {
		home := t.TempDir()
		dir := filepath.Join(home, appStoreRel)
		writeDB(t, dir, true, r(cookieHost, "", enc))
		kc := &keychain{items: map[string]string{accountDirect: "stale-direct-pw", accountAppStore: "app-store-pw"}}
		got, err := Cookie(t.Context(), WithProfileDir(dir), withPasswordFunc(kc.password))
		require.NoError(t, err)
		assert.Equal(t, want, got)
		assert.Equal(t, []string{accountAppStore}, kc.calls)
	})
	t.Run("no account works", func(t *testing.T) {
		dir := makeDB(t, r(cookieHost, "", enc))
		kc := &keychain{items: map[string]string{accountDirect: "wrong"}}
		_, err := Cookie(t.Context(), WithProfileDir(dir), withPasswordFunc(kc.password))
		require.Error(t, err)
		assert.ErrorContains(t, err, "cannot decrypt cookie with any")
		assert.Len(t, kc.calls, 3)
	})
	t.Run("stops when the context is cancelled", func(t *testing.T) {
		dir := makeDB(t, r(cookieHost, "", enc))
		ctx, cancel := context.WithCancel(t.Context())
		kc := &keychain{}
		_, err := Cookie(ctx, WithProfileDir(dir), withPasswordFunc(func(ctx context.Context, account string) ([]byte, error) {
			cancel()
			return kc.password(ctx, account)
		}))
		assert.ErrorIs(t, err, context.Canceled)
		assert.Len(t, kc.calls, 1)
	})
}

func TestCookieProfileDiscovery(t *testing.T) {
	const want = "xoxd-current"
	t.Run("falls back to the next profile without a session", func(t *testing.T) {
		home := t.TempDir()
		setHome(t, home)
		writeDB(t, filepath.Join(home, directRel), true)                             // stale, empty
		writeDB(t, filepath.Join(home, appStoreRel), true, r(cookieHost, want, nil)) // current
		got, err := Cookie(t.Context(), noPassword(t))
		require.NoError(t, err)
		assert.Equal(t, want, got)
	})
	t.Run("explicit profile does not fall back", func(t *testing.T) {
		home := t.TempDir()
		setHome(t, home)
		writeDB(t, filepath.Join(home, directRel), true)
		writeDB(t, filepath.Join(home, appStoreRel), true, r(cookieHost, want, nil))
		_, err := Cookie(t.Context(), WithProfileDir(filepath.Join(home, directRel)), noPassword(t))
		assert.ErrorIs(t, err, ErrNotFound)
	})
	t.Run("does not fall back on other errors", func(t *testing.T) {
		home := t.TempDir()
		setHome(t, home)
		writeDB(t, filepath.Join(home, directRel), true, r(cookieHost, "", []byte("v99"+"0123456789abcdef")))
		writeDB(t, filepath.Join(home, appStoreRel), true, r(cookieHost, want, nil))
		_, err := Cookie(t.Context(), noPassword(t))
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrNotFound)
	})
	t.Run("empty-value row does not mask the next profile", func(t *testing.T) {
		home := t.TempDir()
		setHome(t, home)
		writeDB(t, filepath.Join(home, directRel), true, r(cookieHost, "", nil))
		writeDB(t, filepath.Join(home, appStoreRel), true, r(cookieHost, want, nil))
		got, err := Cookie(t.Context(), noPassword(t))
		require.NoError(t, err)
		assert.Equal(t, want, got)
	})
	t.Run("access error is reported when no accessible profile has a session", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root ignores permissions")
		}
		home := t.TempDir()
		setHome(t, home)
		writeDB(t, filepath.Join(home, directRel), true) // stale, empty
		writeDB(t, filepath.Join(home, appStoreRel), true, r(cookieHost, want, nil))
		containers := filepath.Join(home, "Library", "Containers")
		require.NoError(t, os.Chmod(containers, 0))
		t.Cleanup(func() { os.Chmod(containers, 0o755) })

		_, err := Cookie(t.Context(), noPassword(t))
		require.Error(t, err)
		assert.ErrorIs(t, err, fs.ErrPermission)
		assert.NotErrorIs(t, err, ErrNotFound, "must not look like Slack is not signed in")
	})
	t.Run("access error does not matter when a session is found", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root ignores permissions")
		}
		home := t.TempDir()
		setHome(t, home)
		writeDB(t, filepath.Join(home, directRel), true, r(cookieHost, want, nil))
		writeDB(t, filepath.Join(home, appStoreRel), true)
		containers := filepath.Join(home, "Library", "Containers")
		require.NoError(t, os.Chmod(containers, 0))
		t.Cleanup(func() { os.Chmod(containers, 0o755) })

		got, err := Cookie(t.Context(), noPassword(t))
		require.NoError(t, err)
		assert.Equal(t, want, got)
	})
	t.Run("no profile has a session", func(t *testing.T) {
		home := t.TempDir()
		setHome(t, home)
		writeDB(t, filepath.Join(home, directRel), true)
		writeDB(t, filepath.Join(home, appStoreRel), true)
		_, err := Cookie(t.Context(), noPassword(t))
		assert.ErrorIs(t, err, ErrNotFound)
	})
}

func TestProfileDirs(t *testing.T) {
	mkdb := func(t *testing.T, dir string) {
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, cookieDBName), nil, 0o644))
	}

	t.Run("both", func(t *testing.T) {
		home := t.TempDir()
		setHome(t, home)
		mkdb(t, filepath.Join(home, directRel))
		mkdb(t, filepath.Join(home, appStoreRel))
		got, discoveryErr, err := profileDirs()
		require.NoError(t, err)
		require.NoError(t, discoveryErr)
		assert.Equal(t, []string{filepath.Join(home, directRel), filepath.Join(home, appStoreRel)}, got)
	})
	t.Run("app store only", func(t *testing.T) {
		home := t.TempDir()
		setHome(t, home)
		mkdb(t, filepath.Join(home, appStoreRel))
		got, discoveryErr, err := profileDirs()
		require.NoError(t, err)
		require.NoError(t, discoveryErr)
		assert.Equal(t, []string{filepath.Join(home, appStoreRel)}, got)
	})
	t.Run("not installed", func(t *testing.T) {
		setHome(t, t.TempDir())
		_, _, err := profileDirs()
		assert.ErrorIs(t, err, ErrNotFound)
	})
	t.Run("access denied", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root ignores permissions")
		}
		home := t.TempDir()
		setHome(t, home)
		containers := filepath.Join(home, "Library", "Containers")
		mkdb(t, filepath.Join(home, appStoreRel))
		require.NoError(t, os.Chmod(containers, 0))
		t.Cleanup(func() { os.Chmod(containers, 0o755) })

		_, _, err := profileDirs()
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrNotFound)
		assert.ErrorIs(t, err, fs.ErrPermission)
	})
}

func TestCookieStatError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores permissions")
	}
	dir := makeDB(t, r(cookieHost, "xoxd-plain", nil))
	require.NoError(t, os.Chmod(dir, 0))
	t.Cleanup(func() { os.Chmod(dir, 0o755) })

	_, err := Cookie(t.Context(), WithProfileDir(dir))
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotFound, "permission errors must not be reported as not found")
	assert.ErrorIs(t, err, fs.ErrPermission)
}

func TestReadOnlyDSN(t *testing.T) {
	src := filepath.Join(makeDB(t, r(cookieHost, "xoxd-plain", nil)), cookieDBName)
	data, err := os.ReadFile(src)
	require.NoError(t, err)

	tests := []struct {
		name string
		// dir returns the profile directory to use; it may be relative to
		// the current directory.
		dir func(t *testing.T) string
	}{
		{
			name: "absolute path with space, hash and percent",
			dir: func(t *testing.T) string {
				return filepath.Join(t.TempDir(), "Application Support #frag %41")
			},
		},
		{
			name: "absolute path with question mark",
			dir: func(t *testing.T) string {
				return filepath.Join(t.TempDir(), "Application Support?x=1")
			},
		},
		{
			name: "relative path",
			dir: func(t *testing.T) string {
				t.Chdir(t.TempDir())
				return filepath.Join("profiles", "slack")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := tt.dir(t)
			require.NoError(t, os.MkdirAll(dir, 0o755))
			dbPath := filepath.Join(dir, cookieDBName)
			require.NoError(t, os.WriteFile(dbPath, data, 0o644))

			// end-to-end through the public API
			got, err := Cookie(t.Context(), WithProfileDir(dir), noPassword(t))
			require.NoError(t, err, "dsn: %s", readOnlyDSN(dbPath))
			assert.Equal(t, "xoxd-plain", got)

			db, err := sql.Open("sqlite", readOnlyDSN(dbPath))
			require.NoError(t, err)
			defer db.Close()
			_, err = db.Exec(`DELETE FROM cookies`)
			assert.Error(t, err, "database must be opened read-only")

			// a missing database must not be created
			missing := filepath.Join(dir, "missing")
			db2, err := sql.Open("sqlite", readOnlyDSN(missing))
			require.NoError(t, err)
			defer db2.Close()
			assert.Error(t, db2.Ping())
			assert.NoFileExists(t, missing)
		})
	}
}
