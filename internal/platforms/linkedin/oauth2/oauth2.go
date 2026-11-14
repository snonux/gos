package oauth2

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"time"

	"github.com/snonux/gos/internal/colour"
	"github.com/snonux/gos/internal/config"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/linkedin"
)

// apiTimeout bounds a single non-interactive LinkedIn API call, such as
// validating a stored access token against the userinfo endpoint.
const apiTimeout = 10 * time.Second

// AuthTimeout bounds the interactive browser login/consent flow. It must be
// generous enough for manual entry of credentials and 2FA. LinkedInCreds
// applies it itself only once it knows the interactive flow is needed:
// callers cannot tell in advance, because a stored token may be non-empty
// but expired (which previously ran the whole login under the 10s API
// timeout and always ended in "context deadline exceeded").
const AuthTimeout = 5 * time.Minute

var (
	oauthConfig      *oauth2.Config
	oauthAccessToken string
	oauthPersonID    string
	// errCh is buffered so neither the callback handler nor the server
	// goroutine blocks forever when waitForCallback has already given up
	// (e.g. on timeout). The callback handler closes it on completion; the
	// single-use oauthState ensures that happens at most once per flow.
	errCh     chan error
	globalCtx context.Context
	// oauthState is the random OAuth2 state value of the flow in progress.
	// The callback rejects any other value, so a forged or replayed
	// callback (login CSRF) cannot plant someone else's token.
	oauthState string
)

// oauthListenAddr binds the callback server to loopback only: the flow is
// driven from a browser on this machine, and nobody else on the network
// should be able to reach the callback.
const oauthListenAddr = "127.0.0.1:8080"

// newOAuthState returns a fresh, unguessable OAuth2 state value.
func newOAuthState() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating OAuth2 state: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func getOauthPersonID(ctx context.Context, token *oauth2.Token) (string, error) {
	const url = "https://api.linkedin.com/v2/userinfo"

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", fmt.Errorf("Error creating request:%w", err)
	}

	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	req.Header.Set("X-RestLi-Protocol-Version", "2.0.0")

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("Error making the request:%w", err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			// Log the error but don't fail the operation since we've already read the data
			colour.Errorln("Error closing response body:", err)
		}
	}()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Failed to retrieve user profile. Status: %s\n%s\n", resp.Status, string(body))
	}

	type User struct {
		Sub string `json:"sub"`
	}
	var user User
	if err := json.Unmarshal(body, &user); err != nil {
		return "", fmt.Errorf("Error unmarshalling JSON: %w", err)
	}

	return user.Sub, nil
}

func upHandler(w http.ResponseWriter, r *http.Request) {
	_, _ = w.Write([]byte("I am up!\n"))
}

func oauthIndexHandler(w http.ResponseWriter, r *http.Request) {
	url := oauthConfig.AuthCodeURL(oauthState, oauth2.AccessTypeOffline)
	http.Redirect(w, r, url, http.StatusTemporaryRedirect)
}

func oauthCallbackHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	state := r.URL.Query().Get("state")
	if oauthState == "" || subtle.ConstantTimeCompare([]byte(state), []byte(oauthState)) != 1 {
		// Not our flow: refuse it, but keep waiting for the real callback.
		http.Error(w, "invalid OAuth2 state", http.StatusBadRequest)
		return
	}
	// The state is single use.
	oauthState = ""
	defer close(errCh)
	code := r.URL.Query().Get("code")

	colour.Infoln("Exchanging OAuth2 token")
	token, err := oauthConfig.Exchange(globalCtx, code)
	if err != nil {
		_, _ = w.Write([]byte(err.Error()))
		errCh <- err
		return
	}
	oauthAccessToken = token.AccessToken
	_, _ = w.Write([]byte("Successfully fetched LinkedIn access token\n"))

	if oauthPersonID, err = getOauthPersonID(globalCtx, token); err != nil {
		_, _ = w.Write([]byte(err.Error()))
		errCh <- err
		return
	}
	_, _ = w.Write([]byte("Successfully fetched LinkedIn person ID\n"))
}

// tryCreds returns LinkedIn credentials when the access token can call the
// userinfo API. The check is bounded by apiTimeout so a hanging API does not
// eat into the interactive login budget.
func tryCreds(ctx context.Context, conf config.Config) (personID, accessToken string, ok bool) {
	if conf.LinkedInAccessToken == "" || conf.LinkedInPersonID == "" {
		return "", "", false
	}
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	token := &oauth2.Token{AccessToken: conf.LinkedInAccessToken}
	if _, err := getOauthPersonID(ctx, token); err != nil {
		return "", "", false
	}
	return conf.LinkedInPersonID, conf.LinkedInAccessToken, true
}

// LinkedInCreds returns valid LinkedIn credentials, either from the config
// or by running the interactive browser OAuth2 flow. ctx should not carry a
// short deadline: this function applies apiTimeout to token validation and
// AuthTimeout to the interactive flow itself.
func LinkedInCreds(ctx context.Context, args config.Args) (string, string, error) {
	if personID, accessToken, ok := tryCreds(ctx, args.Config); ok {
		return personID, accessToken, nil
	}

	// args.Config is a value copy. An earlier OAuth in this process may have
	// written fresh credentials to disk without updating the caller's Args.
	if disk, err := config.New(args.ConfigPath, false); err == nil {
		if personID, accessToken, ok := tryCreds(ctx, disk); ok {
			return personID, accessToken, nil
		}
	}

	authCtx, cancel := context.WithTimeout(ctx, AuthTimeout)
	defer cancel()
	if err := runOAuthFlow(authCtx, args); err != nil {
		return "", "", err
	}

	conf := args.Config
	conf.LinkedInAccessToken = oauthAccessToken
	conf.LinkedInPersonID = oauthPersonID
	return oauthPersonID, oauthAccessToken, conf.WriteToDisk(args.ConfigPath)
}

// runOAuthFlow starts the local callback server, opens the browser and waits
// until the callback has fetched a token and person ID, or ctx is done.
func runOAuthFlow(ctx context.Context, args config.Args) error {
	conf := args.Config
	oauthConfig = &oauth2.Config{
		ClientID:     conf.LinkedInClientID,
		ClientSecret: conf.LinkedInSecret,
		RedirectURL:  conf.LinkedInRedirectURL,
		Scopes:       []string{"openid", "profile", "w_member_social"},
		Endpoint:     linkedin.Endpoint,
	}
	errCh = make(chan error, 2)
	globalCtx = ctx
	state, err := newOAuthState()
	if err != nil {
		return err
	}
	oauthState = state

	server := startOAuthServer()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			colour.Errorln("Error shutting down LinkedIn OAuth server:", err)
		}
	}()

	colour.Infoln("Listening on http://localhost:8080 for LinkedIn OAuth2")
	if err := WaitUntilURLIsReachable("http://localhost:8080/up"); err != nil {
		return err
	}
	if err := openURLInFirefox(args.OAuth2Browser, "http://localhost:8080"); err != nil {
		return err
	}
	return waitForCallback(ctx)
}

// startOAuthServer serves the OAuth2 endpoints in the background. It uses a
// dedicated mux/server so a second OAuth attempt in the same process does
// not panic on re-registering "/" with http.DefaultServeMux (Go 1.22+).
func startOAuthServer() *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/", oauthIndexHandler)
	mux.HandleFunc("/callback", oauthCallbackHandler)
	mux.HandleFunc("/up", upHandler)

	server := &http.Server{Addr: oauthListenAddr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	return server
}

// waitForCallback returns nil once the callback handler closed errCh without
// reporting an error, the first reported error otherwise, or a timeout error
// when ctx is done before the user completed the browser login.
func waitForCallback(ctx context.Context) error {
	select {
	case err, ok := <-errCh:
		if ok {
			return err
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("LinkedIn OAuth2 login not completed in time (limit %s): %w", AuthTimeout, ctx.Err())
	}
}

func openURLInFirefox(browser, url string) error {
	colour.Infoln("Opening", url, "in", browser)
	switch runtime.GOOS {
	case "windows":
		cmd := exec.Command("cmd", "/C", "start", browser, url)
		return cmd.Start()
	case "darwin":
		cmd := exec.Command("open", "-a", browser, url)
		return cmd.Start()
	default:
		// Linux and other Unix like (e.g. *BSDs)
		cmd := exec.Command(browser, url)
		return cmd.Start()
	}
}

func WaitUntilURLIsReachable(url string) error {
	var counter int
	for counter < 10 {
		counter++
		time.Sleep(1 * time.Second)
		resp, err := http.Get(url)

		if err != nil {
			colour.Infofln("URL is not reachable: %v", err)
		} else {
			colour.Infofln("URL is reachable: %s - Status Code: %d", url, resp.StatusCode)
			if err := resp.Body.Close(); err != nil {
				// Log the error but don't fail the operation since we've already read the data
				colour.Errorln("Error closing response body:", err)
			}
			return nil
		}
	}
	return fmt.Errorf("%s not reachable after %d tries", url, counter)
}
