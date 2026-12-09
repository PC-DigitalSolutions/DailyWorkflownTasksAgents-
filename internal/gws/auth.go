// Package gws wraps Google Workspace auth (OAuth with a refresh token) and the
// small set of Gmail, Calendar and Tasks calls the agents need.
package gws

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strings"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"
)

// Least privilege: Gmail modify allows labels and drafts but not permanent
// delete; Calendar is read-only; Tasks is read/write.
var Scopes = []string{
	"https://www.googleapis.com/auth/gmail.modify",
	"https://www.googleapis.com/auth/calendar.readonly",
	"https://www.googleapis.com/auth/tasks",
}

const loopbackAddr = "127.0.0.1:8085"

func OAuthConfig(clientID, clientSecret string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Endpoint:     google.Endpoint,
		Scopes:       Scopes,
		RedirectURL:  "http://" + loopbackAddr + "/callback",
	}
}

// HTTPClient returns an authorized client that refreshes its own access token.
func HTTPClient(ctx context.Context, conf *oauth2.Config, refreshToken string) *http.Client {
	return conf.Client(ctx, &oauth2.Token{RefreshToken: refreshToken})
}

// Login runs the one-time browser sign-in and returns a refresh token.
func Login(ctx context.Context, conf *oauth2.Config) (string, error) {
	b := make([]byte, 12)
	rand.Read(b)
	state := hex.EncodeToString(b)

	ln, err := net.Listen("tcp", loopbackAddr)
	if err != nil {
		return "", fmt.Errorf("port 8085 busy: %w", err)
	}
	codeCh, errCh := make(chan string, 1), make(chan error, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("state") != state {
			// An old sign-in tab (from an earlier account) reloaded. Ignore it
			// and keep waiting for the sign-in we just started.
			http.Error(w, "This is an old sign-in tab. Close it and use the newest one.", http.StatusBadRequest)
			return
		}
		if e := r.URL.Query().Get("error"); e != "" {
			errCh <- errors.New(e)
			fmt.Fprintln(w, "Sign-in cancelled. You can close this tab.")
			return
		}
		codeCh <- r.URL.Query().Get("code")
		fmt.Fprintln(w, "Signed in. You can close this tab and go back to PowerShell.")
	})}
	go srv.Serve(ln)
	defer srv.Shutdown(context.Background())

	url := conf.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.ApprovalForce)
	fmt.Println("Opening your browser to sign in to Google. If it does not open, paste this URL:")
	fmt.Println(url)
	openBrowser(url)

	select {
	case code := <-codeCh:
		tok, err := conf.Exchange(ctx, code)
		if err != nil {
			return "", err
		}
		if tok.RefreshToken == "" {
			return "", errors.New("Google returned no refresh token; remove the app at myaccount.google.com/permissions and retry")
		}
		return tok.RefreshToken, nil
	case err := <-errCh:
		return "", err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func openBrowser(url string) {
	switch runtime.GOOS {
	case "windows":
		exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		exec.Command("open", url).Start()
	default:
		exec.Command("xdg-open", url).Start()
	}
}

// WhoAmI returns the Gmail address of the signed-in account.
func WhoAmI(ctx context.Context, hc *http.Client) (string, error) {
	svc, err := gmail.NewService(ctx, option.WithHTTPClient(hc))
	if err != nil {
		return "", err
	}
	p, err := svc.Users.GetProfile("me").Do()
	if err != nil {
		return "", err
	}
	return strings.ToLower(p.EmailAddress), nil
}
