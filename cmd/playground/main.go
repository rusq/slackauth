// Command playground is a manual testing tool.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"runtime/trace"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/joho/godotenv"
	"github.com/rusq/chttp"

	"github.com/rusq/slackauth/desktop"
	"github.com/rusq/slackauth/internal/qrslack"

	"github.com/rusq/slackauth"
)

var _ = godotenv.Load()

var (
	auto      = flag.Bool("auto", false, "attempt auto login")
	qr        = flag.Bool("qr", false, "attempt qr code login")
	desktopFl = flag.Bool("desktop", false, "use the d cookie from the Slack desktop app")
	forceNew  = flag.Bool("force-user", false, "force open a user browser, instead of the clean one")
	bundled   = flag.Bool("bundled", false, "force using a bundled browser")
	noDesktop = flag.Bool("no-desktop-prompt", false, "block slack:// links during manual login")
	isDebug   = flag.Bool("d", os.Getenv("DEBUG") == "1", "enable debug")
	traceFile = flag.String("trace", "", "trace `filename`")
)

type testResponse struct {
	AuthTestResponse
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

type AuthTestResponse struct {
	URL    string `json:"url"`
	Team   string `json:"team"`
	User   string `json:"user"`
	TeamID string `json:"team_id"`
	UserID string `json:"user_id"`
	// EnterpriseID is only returned when an enterprise id present
	EnterpriseID string `json:"enterprise_id,omitempty"`
	BotID        string `json:"bot_id"`
}

func main() {
	flag.Parse()
	slog.SetLogLoggerLevel(slog.LevelDebug)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
func run(ctx context.Context) error {
	if *traceFile != "" {
		f, err := os.Create(*traceFile)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := trace.Start(f); err != nil {
			return err
		}
		defer trace.Stop()
	}

	if *desktopFl {
		return desktopLogin(ctx, envOrScan(ctx, "AUTH_WORKSPACE", "Enter workspace: "))
	}

	c, err := initClient(envOrScan(ctx, "AUTH_WORKSPACE", "Enter workspace: "), *isDebug)
	if err != nil {
		return err
	}
	defer c.Close()

	if b, err := slackauth.ListBrowsers(); err != nil {
		slog.Warn("no browsers found on the system, using built-in", "err", err)
	} else {
		fmt.Println("Available browsers on the system:")
		for _, br := range b {
			fmt.Printf("%s:\t%s\n", br.Name, br.Path)
		}
	}

	var (
		token   string
		cookies []*http.Cookie
	)
	switch {
	case *auto:
		username := envOrScan(ctx, "EMAIL", "Enter email: ")
		password := envOrScan(ctx, "PASSWORD", "Enter password: ")
		token, cookies, err = autoLogin(ctx, c, username, password)
	case *qr:
		token, cookies, err = qrLogin(ctx, c)
	default:
		token, cookies, err = browserLogin(ctx, c)
	}
	if err != nil {
		return err
	}
	if token == "" {
		return errors.New("empty token")
	}
	if len(cookies) == 0 {
		return errors.New("empty cookies")
	}
	slog.Info("attempting slack login")
	if err := testCreds(ctx, token, cookies); err != nil {
		return err
	}
	slog.Info("login successful")
	return nil
}

func testCreds(ctx context.Context, token string, cookies []*http.Cookie) error {
	chc, err := chttp.New("https://slack.com", cookies)
	if err != nil {
		return err
	}
	var values = url.Values{
		"token": {token},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://slack.com/api/auth.test", strings.NewReader(values.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := chc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}
	dec := json.NewDecoder(resp.Body)
	var tr testResponse
	if err := dec.Decode(&tr); err != nil {
		return err
	}
	if !tr.OK {
		return fmt.Errorf("API error: %s", tr.Error)
	}
	fmt.Printf("%#v\n", tr)

	return nil
}

func initClient(workspace string, trace bool) (*slackauth.Client, error) {
	var opts = []slackauth.Option{
		slackauth.WithNoConsentPrompt(),
		slackauth.WithDebug(trace),
	}
	if *forceNew {
		opts = append(opts, slackauth.WithForceUser())
	}
	if *noDesktop {
		opts = append(opts, slackauth.WithNoDesktopPrompt())
	}
	if *bundled {
		opts = append(opts, slackauth.WithBundledBrowser())
	}

	c, err := slackauth.New(workspace, opts...)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func browserLogin(ctx context.Context, c *slackauth.Client) (string, []*http.Cookie, error) {
	ctx, task := trace.NewTask(ctx, "browserLogin")
	defer task.End()

	ctx, cancel := context.WithTimeoutCause(ctx, 180*time.Second, errors.New("user too slow"))
	defer cancel()
	token, cookies, err := c.Manual(ctx)
	if err != nil {
		return "", nil, err
	}
	fmt.Println(token)
	printCookies(cookies)
	return token, cookies, nil
}

func autoLogin(ctx context.Context, c *slackauth.Client, username, password string) (string, []*http.Cookie, error) {
	ctx, task := trace.NewTask(ctx, "autoLogin")
	defer task.End()
	ctx, cancel := context.WithTimeoutCause(ctx, 180*time.Second, errors.New("user too slow"))
	defer cancel()

	start := time.Now()
	token, cookies, err := c.Headless(ctx, username, password)
	if err != nil {
		return "", nil, err
	}
	slog.Info("login duration", "d", time.Since(start))
	fmt.Println(token)
	printCookies(cookies)
	return token, cookies, nil
}

func qrLogin(ctx context.Context, c *slackauth.Client) (string, []*http.Cookie, error) {
	ctx, task := trace.NewTask(ctx, "qrLogin")
	defer task.End()
	// read image data from stdin
	imgData := envOrScan(ctx, "QR_CODE", "Paste encoded image data:")

	// ctx, cancel := context.WithTimeoutCause(ctx, 180*time.Second, errors.New("user too slow"))
	// defer cancel()
	// _ = ctx
	loginURL, err := qrslack.Decode(imgData)
	if err != nil {
		return "", nil, err
	}
	fmt.Println("Decoded:", loginURL)
	start := time.Now()
	token, cookies, err := c.QRAuth(ctx, imgData)
	if err != nil {
		return "", nil, err
	}
	slog.Info("login duration", "d", time.Since(start))
	fmt.Println(token)
	printCookies(cookies)
	return token, cookies, nil
}

// desktopLogin reads the d cookie from the Slack desktop app, exchanges it for
// a token via /ssb/redirect and verifies it with auth.test.
func desktopLogin(ctx context.Context, workspace string) error {
	if !reWorkspace.MatchString(workspace) {
		return fmt.Errorf("invalid workspace name %q: expected the subdomain only, e.g. \"acme\" for acme.slack.com", workspace)
	}
	d, err := desktop.Cookie(ctx)
	if err != nil {
		return err
	}
	slog.Info("found Slack desktop app cookie")

	cookies := []*http.Cookie{{Name: "d", Value: d, Domain: ".slack.com", Path: "/", Secure: true}}
	chc, err := chttp.New("https://slack.com", cookies)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+workspace+".slack.com/ssb/redirect", nil)
	if err != nil {
		return err
	}
	resp, err := chc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ssb/redirect: unexpected status code: %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	m := reAPIToken.FindSubmatch(body)
	if m == nil {
		return errors.New("api token not found in ssb/redirect response")
	}
	slog.Info("got token, attempting slack login")
	if err := testCreds(ctx, string(m[1]), cookies); err != nil {
		return err
	}
	slog.Info("login successful")
	return nil
}

// reWorkspace matches a workspace subdomain, e.g. "acme" or
// "acme.enterprise".
var reWorkspace = regexp.MustCompile(`^(?i)[a-z0-9-]+(\.[a-z0-9-]+)*$`)

var reAPIToken = regexp.MustCompile(`"api_token":"([^"]+)"`)

func printCookies(cookies []*http.Cookie) {
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 1, ' ', 0)
	defer tw.Flush()
	fmt.Fprintln(tw, "Domain\tName")
	for _, c := range cookies {
		fmt.Fprintf(tw, "%s\t%s\n", c.Domain, c.Name)
	}
}

func envOrScan(ctx context.Context, env, prompt string) string {
	v := os.Getenv(env)
	if v != "" {
		return v
	}
	resC := make(chan string)
	errC := make(chan error)
	go func() {
		for v == "" {
			fmt.Print(prompt + " ")
			_, err := fmt.Scanln(&v)
			if err != nil {
				errC <- err
				return
			}
		}
		resC <- v
	}()
	select {
	case <-ctx.Done():
		return ""
	case v := <-resC:
		return v
	case err := <-errC:
		fmt.Println("user chose not to continue this journey:", err)
		os.Exit(2)
	}
	return "" //should never get here
}
