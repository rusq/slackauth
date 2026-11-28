package desktop

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// timeNow and userHomeDir are replaced in tests.
var (
	timeNow     = time.Now
	userHomeDir = os.UserHomeDir
)

func cookie(ctx context.Context, opts ...Option) (string, error) {
	o := options{password: safeStoragePassword}
	for _, opt := range opts {
		opt(&o)
	}
	if o.dir != "" {
		return profileCookie(ctx, o.dir, o.password)
	}

	dirs, discoveryErr, err := profileDirs()
	if err != nil {
		return "", err
	}
	// A profile left behind by a previously used Slack build may have no
	// session; move on to the next one in that case.
	var errs []error
	for _, dir := range dirs {
		value, err := profileCookie(ctx, dir, o.password)
		if err == nil {
			return value, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return "", err
		}
		errs = append(errs, err)
	}
	if discoveryErr != nil {
		// Another profile could not be checked (e.g. macOS privacy controls);
		// report that rather than ErrNotFound, as it may hold the session.
		return "", fmt.Errorf("no session in accessible profiles (%v), and %w", errors.Join(errs...), discoveryErr)
	}
	return "", errors.Join(errs...)
}

// profileDirs returns the Slack desktop app data directories that contain a
// cookie database, in order of preference. If some directories were found
// but another could not be checked, the latter error is returned as
// discoveryErr. err is non-nil only if no directory was found.
func profileDirs() (dirs []string, discoveryErr error, err error) {
	home, err := userHomeDir()
	if err != nil {
		return nil, nil, err
	}
	candidates := []string{
		filepath.Join(home, "Library", "Application Support", "Slack"),
		// App Store build
		filepath.Join(home, "Library", "Containers", appStoreContainer, "Data", "Library", "Application Support", "Slack"),
	}
	var firstErr error
	for _, dir := range candidates {
		_, err := os.Stat(filepath.Join(dir, cookieDBName))
		if err == nil {
			dirs = append(dirs, dir)
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) && firstErr == nil {
			// e.g. macOS privacy controls denying access to the container.
			firstErr = fmt.Errorf("slack desktop app data: %w", err)
		}
	}
	switch {
	case len(dirs) > 0:
		return dirs, firstErr, nil
	case firstErr != nil:
		return nil, nil, firstErr
	default:
		return nil, nil, fmt.Errorf("%w: is the Slack desktop app installed and signed in?", ErrNotFound)
	}
}

// profileCookie returns the "d" cookie from the profile in dir.
func profileCookie(ctx context.Context, dir string, password passwordFunc) (string, error) {
	dbPath := filepath.Join(dir, cookieDBName)
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: cookie database %s: %w", ErrNotFound, dbPath, err)
		}
		return "", fmt.Errorf("cookie database: %w", err)
	}

	value, encrypted, err := readCookie(ctx, dbPath)
	if err != nil {
		return "", err
	}
	if value != "" {
		return value, nil
	}
	return decryptWithKeychain(ctx, encrypted, accountsFor(dir), password)
}

// readCookie reads the plain and encrypted values of the "d" cookie from the
// Chromium cookie database at dbPath.
func readCookie(ctx context.Context, dbPath string) (value string, encrypted []byte, err error) {
	db, err := sql.Open("sqlite", readOnlyDSN(dbPath))
	if err != nil {
		return "", nil, fmt.Errorf("opening cookie database: %w", err)
	}
	defer db.Close()

	// Chromium's unique key also includes path, port, scheme and partition
	// (top_frame_site_key), so there may be several "d" rows. Only consider
	// rows that would be sent to every Slack endpoint: root path, not
	// expired, not partitioned (those are only sent under another top-level
	// site), and holding a value. Then prefer the longest-lived and most
	// recently used.
	var hasPartition bool
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) > 0 FROM pragma_table_info('cookies') WHERE name = 'top_frame_site_key'`,
	).Scan(&hasPartition); err != nil {
		return "", nil, fmt.Errorf("querying cookie database schema: %w", err)
	}
	query := `SELECT value, encrypted_value FROM cookies
		WHERE host_key = ? AND name = ? AND path = '/'
		AND (expires_utc = 0 OR expires_utc > ?)
		AND (value <> '' OR length(encrypted_value) > 0)`
	if hasPartition {
		query += ` AND top_frame_site_key = ''`
	}
	query += ` ORDER BY expires_utc DESC, last_access_utc DESC LIMIT 1`
	err = db.QueryRowContext(ctx, query, cookieHost, cookieName, chromeTime(timeNow())).Scan(&value, &encrypted)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil, fmt.Errorf("%w: no usable %q cookie for %s in %s, is the Slack app signed in?", ErrNotFound, cookieName, cookieHost, dbPath)
		}
		return "", nil, fmt.Errorf("querying cookie database: %w", err)
	}
	return value, encrypted, nil
}

// chromeEpochOffset is the number of seconds between 1601-01-01 (the Chromium
// / Windows FILETIME epoch) and 1970-01-01.
const chromeEpochOffset = 11644473600

// chromeTime converts t to Chromium's cookie timestamp format: microseconds
// since 1601-01-01 UTC.
func chromeTime(t time.Time) int64 {
	return t.UnixMicro() + chromeEpochOffset*1e6
}

// readOnlyDSN returns a SQLite URI that opens the database at path in
// read-only mode. The "file:" scheme is required: the driver strips the query
// string from plain file names, which would silently drop mode=ro. Building
// the URI with net/url escapes spaces, "?" and "#" in the path. OmitHost
// produces "file:/abs/path" or "file:rel/path"; without it a relative path
// would become "file://rel/path", and SQLite would read "rel" as the URI
// authority and reject it.
func readOnlyDSN(path string) string {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro", OmitHost: true}
	return u.String()
}
