package slackauth

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/go-rod/rod/lib/defaults"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/launcher/flags"
)

func TestClient_browserLauncher(t *testing.T) {
	oldDir, oldPort := defaults.Dir, defaults.Port
	t.Cleanup(func() { defaults.Dir, defaults.Port = oldDir, oldPort })

	for _, tt := range []struct {
		name            string
		manual          bool
		noDesktopPrompt bool
		forceUser       bool
		dir             string
		port            string
		wantPrefs       bool
	}{
		{
			name:            "manual fresh profile",
			manual:          true,
			noDesktopPrompt: true,
			wantPrefs:       true,
		},
		{
			name:   "manual fresh profile, option off",
			manual: true,
		},
		{
			name:            "manual user browser",
			manual:          true,
			noDesktopPrompt: true,
			forceUser:       true,
		},
		{
			name:            "manual caller profile",
			manual:          true,
			noDesktopPrompt: true,
			dir:             t.TempDir(),
		},
		{
			name:            "manual configured debug port",
			manual:          true,
			noDesktopPrompt: true,
			port:            "9222",
		},
		{
			name:            "QR fresh profile",
			noDesktopPrompt: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defaults.Dir = tt.dir
			defaults.Port = "0"
			if tt.port != "" {
				defaults.Port = tt.port
			}
			c := &Client{opts: options{forceUser: tt.forceUser, noDesktopPrompt: tt.noDesktopPrompt}}
			l, err := c.browserLauncher(tt.manual)
			if err != nil {
				t.Fatalf("browserLauncher: %v", err)
			}
			if got := l.Get(flags.Preferences); got != "" {
				t.Errorf("rod Preferences flag = %q, want empty", got)
			}
			if tt.forceUser {
				if got := l.Get(flags.UserDataDir); got != "" {
					t.Errorf("user browser UserDataDir = %q, want empty", got)
				}
				return
			}
			dir := l.Get(flags.UserDataDir)
			if tt.dir == "" {
				t.Cleanup(func() { os.RemoveAll(dir) })
			} else if dir != tt.dir {
				t.Errorf("UserDataDir = %q, want %q", dir, tt.dir)
			}
			got, err := os.ReadFile(filepath.Join(dir, "Default", "Preferences"))
			if tt.wantPrefs {
				if err != nil {
					t.Fatalf("read Preferences: %v", err)
				}
				if string(got) != keepInBrowserPrefs {
					t.Errorf("Preferences = %q, want %q", got, keepInBrowserPrefs)
				}
			} else if !os.IsNotExist(err) {
				t.Errorf("Preferences file exists or unreadable (err=%v), want none", err)
			}
		})
	}
}

func TestClient_startBrowser_removesProfileOnLaunchFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as a fake browser")
	}
	oldDir, oldPort, oldPrefix := defaults.Dir, defaults.Port, launcher.DefaultUserDataDirPrefix
	t.Cleanup(func() {
		defaults.Dir, defaults.Port, launcher.DefaultUserDataDirPrefix = oldDir, oldPort, oldPrefix
	})
	defaults.Dir, defaults.Port = "", "0"
	launcher.DefaultUserDataDirPrefix = t.TempDir()

	// a "browser" that exits immediately without printing the DevTools URL.
	bin := filepath.Join(t.TempDir(), "fake-browser")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	c := &Client{opts: options{noDesktopPrompt: true, localBrowser: bin}}
	if _, err := c.startBrowser(context.Background(), true); err == nil {
		t.Fatal("startBrowser: want error, got nil")
	}
	entries, err := os.ReadDir(launcher.DefaultUserDataDirPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("temporary profile left behind: %v", entries)
	}
}

func Test_writePreferences(t *testing.T) {
	t.Run("writes the file", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "profile")
		l := launcher.New().UserDataDir(dir)
		if err := writePreferences(l, keepInBrowserPrefs); err != nil {
			t.Fatalf("writePreferences: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "Default", "Preferences"))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != keepInBrowserPrefs {
			t.Errorf("Preferences = %q, want %q", got, keepInBrowserPrefs)
		}
	})
	t.Run("returns an error instead of panicking", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		l := launcher.New().UserDataDir(filepath.Join(file, "profile"))
		if err := writePreferences(l, keepInBrowserPrefs); err == nil {
			t.Error("writePreferences: want error, got nil")
		}
	})
	t.Run("no user-data dir", func(t *testing.T) {
		l := launcher.New().UserDataDir("")
		if err := writePreferences(l, keepInBrowserPrefs); err == nil {
			t.Error("writePreferences: want error, got nil")
		}
	})
}

func Test_options_browserPath(t *testing.T) {
	// create a fake browser
	tmp := t.TempDir()
	fakeChromeBin := filepath.Join(tmp, "chrome")
	if err := os.WriteFile(fakeChromeBin, nil, 0o755); err != nil {
		t.Fatal(err)
	}

	lookPathBin, lookPathOk := lookPath() // whatever is discovered here is fine

	type fields struct {
		cookies         []*http.Cookie
		userAgent       string
		autoTimeout     time.Duration
		forceUser       bool
		useBundledBrwsr bool
		localBrowser    string
		codeFn          func(email string) (code int, err error)
		debug           bool
		lg              Logger
	}
	tests := []struct {
		name     string
		fields   fields
		wantPath string
		wantOk   bool
	}{
		{
			name: "bundled browser",
			fields: fields{
				useBundledBrwsr: true,
			},
			wantPath: "",
			wantOk:   false,
		},
		{
			name: "local browser",
			fields: fields{
				localBrowser: fakeChromeBin,
			},
			wantPath: fakeChromeBin,
			wantOk:   true,
		},
		{
			name:     "look path browser",
			fields:   fields{},
			wantPath: lookPathBin,
			wantOk:   lookPathOk,
		},
		{
			name: "force user overrides the use of bundled browser",
			fields: fields{
				useBundledBrwsr: true,
				forceUser:       true,
				localBrowser:    fakeChromeBin,
			},
			wantPath: fakeChromeBin,
			wantOk:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := options{
				cookies:         tt.fields.cookies,
				userAgent:       tt.fields.userAgent,
				autoTimeout:     tt.fields.autoTimeout,
				forceUser:       tt.fields.forceUser,
				useBundledBrwsr: tt.fields.useBundledBrwsr,
				localBrowser:    tt.fields.localBrowser,
				codeFn:          tt.fields.codeFn,
				debug:           tt.fields.debug,
				lg:              tt.fields.lg,
			}
			gotPath, gotOk := o.browserPath()
			if gotPath != tt.wantPath {
				t.Errorf("options.browserPath() gotPath = %v, want %v", gotPath, tt.wantPath)
			}
			if gotOk != tt.wantOk {
				t.Errorf("options.browserPath() gotOk = %v, want %v", gotOk, tt.wantOk)
			}
		})
	}
}

func TestRemoveBrowser(t *testing.T) {
	tests := []struct {
		name    string
		wantErr bool
	}{
		{
			name:    "no error",
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := RemoveBrowser(); (err != nil) != tt.wantErr {
				t.Errorf("RemoveBrowser() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
