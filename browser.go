package slackauth

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/defaults"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/launcher/flags"
	"github.com/go-rod/rod/lib/proto"
)

func (c *Client) usesTemporaryBrowser() bool {
	// Configured debug ports may reuse a browser instead of starting a fresh one.
	return !c.opts.forceUser && defaults.Dir == "" && defaults.Port == "0"
}

// keepInBrowserPrefs are the Chrome preferences that block slack:// links, so
// that the desktop app prompt does not interrupt the redirect to the Slack web
// workspace.
const keepInBrowserPrefs = `{"policy":{"url_blocklist":["slack:*"]}}`

// keepInBrowser reports whether the login should be kept in the web browser by
// blocking the Slack desktop app links.
func (c *Client) keepInBrowser(manual bool) bool {
	return manual && c.opts.noDesktopPrompt && c.usesTemporaryBrowser()
}

func (c *Client) browserLauncher(manual bool) (*launcher.Launcher, error) {
	if c.opts.forceUser {
		return c.usrBrwsrLauncher(), nil
	}
	l := c.newBrwsrLauncher(false)
	if c.keepInBrowser(manual) {
		// Chrome's desktop app prompt can interrupt the redirect to the Slack
		// web workspace, which must load for automatic token/cookie capture.
		// The file is replaced, so only write it for a fresh Rod profile.
		if err := writePreferences(l, keepInBrowserPrefs); err != nil {
			removeProfile(l)
			return nil, err
		}
	}
	return l, nil
}

// removeProfile removes the launcher's user-data dir.  It must only be used
// for a temporary profile created for this launch (see
// [Client.usesTemporaryBrowser]), as [launcher.Launcher.Cleanup] can't be used
// before the browser has been launched.
func removeProfile(l *launcher.Launcher) {
	if dir := l.Get(flags.UserDataDir); dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// writePreferences writes Chrome's Default/Preferences file in the launcher's
// user-data dir.  It is used instead of [launcher.Launcher.Preferences], which
// panics if the file can't be written.
func writePreferences(l *launcher.Launcher, prefs string) error {
	dir := l.Get(flags.UserDataDir)
	if dir == "" {
		return errors.New("browser user-data dir is not set")
	}
	profile := filepath.Join(dir, "Default")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(profile, "Preferences"), []byte(prefs), 0o600)
}

// newBrwsrLauncher creates a new incognito browser launcher with the given
// headless mode.
func (c *Client) newBrwsrLauncher(headless bool) *launcher.Launcher {
	l := launcher.New().Headless(headless).Leakless(isLeaklessEnabled).Devtools(false)
	if binpath, ok := c.opts.browserPath(); ok {
		l = l.Bin(binpath)
	}
	return l
}

// usrBrwsrLauncher creates a new user-mode browser launcher.
func (c *Client) usrBrwsrLauncher() *launcher.Launcher {
	l := launcher.NewUserMode().Headless(false).Leakless(isLeaklessEnabled).Devtools(false)
	if binpath, ok := c.opts.browserPath(); ok {
		l = l.Bin(binpath)
	}
	return l
}

// browserPath returns the path to the browser executable and a boolean
// indicating whether the path is valid.
func (o options) browserPath() (path string, ok bool) {
	if o.useBundledBrwsr && !o.forceUser {
		// bundled browser can't operate in the user mode.  forceUser overrides
		// useBundledBrwsr.
		return "", false
	}
	if o.localBrowser != "" {
		if p, err := exec.LookPath(o.localBrowser); err == nil {
			return p, true
		}
	}
	return lookPath()
}

var ErrNoBrowsers = fmt.Errorf("no browsers found")

// ListBrowsers returns a list of browsers that are installed on the system.
func ListBrowsers() ([]LocalBrowser, error) {
	LocalBrowsers, ok := discover()
	if !ok {
		return nil, ErrNoBrowsers
	}
	return LocalBrowsers, nil
}

const (
	bChrome   = "Google Chrome"
	bChromium = "Chromium"
	bEdge     = "Microsoft Edge"
	bBrave    = "Brave"
)

// LocalBrowser represents a browser that is installed on the system.
type LocalBrowser struct {
	Name string
	Path string
}

// discover returns the list of browsers that are installed on the system and a
// boolean indicating whether any browsers were found.
func discover() (found []LocalBrowser, has bool) {
	for _, br := range browserList {
		var err error
		p, err := exec.LookPath(br.Path)
		if err == nil {
			found = append(found, LocalBrowser{br.Name, p})
		}
	}

	return found, len(found) > 0
}

var browserList = map[string][]LocalBrowser{
	"darwin": {
		{bBrave, "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"},
		{bEdge, "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
		{bChrome, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
		{bChromium, "/Applications/Chromium.app/Contents/MacOS/Chromium"},
		{bChrome, "/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary"},
		{bChrome, "/usr/bin/google-chrome-stable"},
		{bChrome, "/usr/bin/google-chrome"},
		{bChromium, "/usr/bin/chromium"},
		{bChromium, "/usr/bin/chromium-browser"},
	},
	"linux": {
		{bBrave, "brave-browser"},
		{bChrome, "chrome"},
		{bChrome, "google-chrome"},
		{bChrome, "/usr/bin/google-chrome"},
		{bBrave, "/usr/bin/brave-browser"},
		{bEdge, "microsoft-edge"},
		{bEdge, "/usr/bin/microsoft-edge"},
		{bChromium, "chromium"},
		{bChromium, "chromium-browser"},
		{bChrome, "/usr/bin/google-chrome-stable"},
		{bChromium, "/usr/bin/chromium"},
		{bChromium, "/usr/bin/chromium-browser"},
		{bChromium, "/snap/bin/chromium"},
		{bChromium, "/data/data/com.termux/files/usr/bin/chromium-browser"},
		// flatpacks
		{bBrave, "/var/lib/flatpak/exports/bin/com.brave.Browser"},
		{bChromium, "/var/lib/flatpak/exports/bin/org.chromium.Chromium"},
	},
	"openbsd": {
		{bChrome, "chrome"},
		{bChromium, "chromium"},
	},
	"windows": append(
		[]LocalBrowser{{bEdge, "edge"}, {bBrave, "brave"}, {bChrome, "chrome"}},
		expandWindowsExePaths(
			LocalBrowser{bEdge, `Microsoft\Edge\Application\msedge.exe`},
			LocalBrowser{bBrave, `BraveSoftware\Brave-Browser\Application\brave.exe`},
			LocalBrowser{bChrome, `Google\Chrome\Application\chrome.exe`},
			LocalBrowser{bChromium, `Chromium\Application\chrome.exe`},
		)...),
}[runtime.GOOS]

// lookPath is extended launcher.LookPath that includes support for Brave
// browser.
//
// (c) MIT license: Copyright 2019 Yad Smood
func lookPath() (found string, has bool) {
	for _, b := range browserList {
		var err error
		found, err = exec.LookPath(b.Path)
		has = err == nil
		if has {
			break
		}
	}

	return
}

// expandWindowsExePaths is based on the same function from rod's browser.go.
//
// (c) MIT license: Copyright 2019 Yad Smood
func expandWindowsExePaths(list ...LocalBrowser) []LocalBrowser {
	newList := []LocalBrowser{}
	for _, p := range list {
		newList = append(
			newList,
			LocalBrowser{p.Name, filepath.Join(os.Getenv("ProgramFiles"), p.Path)},
			LocalBrowser{p.Name, filepath.Join(os.Getenv("ProgramFiles(x86)"), p.Path)},
			LocalBrowser{p.Name, filepath.Join(os.Getenv("LocalAppData"), p.Path)},
		)
	}

	return newList
}

func setCookies(browser *rod.Browser, cookies []*http.Cookie) error {
	if len(cookies) == 0 {
		return nil
	}
	for _, c := range cookies {
		if err := browser.SetCookies([]*proto.NetworkCookieParam{
			{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, Expires: proto.TimeSinceEpoch(c.Expires.Unix())},
		}); err != nil {
			return fmt.Errorf("failed to set cookies: %w", err)
		}
	}
	return nil
}

// RemveBundled removes the bundled browser from the system.
func RemoveBrowser() error {
	bpath := launcher.DefaultBrowserDir
	if bpath == "" {
		return nil
	}
	if _, err := os.Stat(bpath); os.IsNotExist(err) {
		return nil
	}
	if err := os.RemoveAll(bpath); err != nil {
		return fmt.Errorf("failed to remove bundled browser: %w", err)
	}
	return nil
}
