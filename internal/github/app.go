package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	gh "github.com/google/go-github/v68/github"
	tokens "github.com/google/go-github/v88/github" // ghinstallation takes its options
)

// App is Looper's identity on GitHub, as far as the program uses it.
type App struct {
	ID   int64  `json:"id"`
	Slug string `json:"slug"`
	PEM  string `json:"pem"`
}

// String keeps the key out of logs.
func (a App) String() string { return fmt.Sprintf("%s (id %d)", a.Slug, a.ID) }

// DefaultAppPath is where the App's credentials are unless told otherwise.
func DefaultAppPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".restate-looper", "secrets", "github-app.json")
}

// DefaultFixerPath is the same for the App that opens pull requests with fixes.
func DefaultFixerPath() string {
	return filepath.Join(filepath.Dir(DefaultAppPath()), "fixer-app.json")
}

// LoadApp reads credentials that SaveApp wrote.
func LoadApp(path string) (*App, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read GitHub App credentials: %w", err)
	}
	var a App
	if json.Unmarshal(raw, &a) != nil || a.ID <= 0 || a.Slug == "" || a.PEM == "" { // the error could quote the file
		return nil, fmt.Errorf("%s has no GitHub App credentials", path)
	}
	return &a, nil
}

// SaveApp keeps everything GitHub said about a new App, readable only by this user. It never
// replaces a file: the key in there exists nowhere else.
func SaveApp(path string, app *gh.AppConfig) error {
	if app.GetID() <= 0 || app.GetSlug() == "" || app.GetPEM() == "" {
		return errors.New("GitHub sent no credentials")
	}
	raw, err := json.MarshalIndent(app, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".github-app-*") // only this user can read it
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Link(tmp.Name(), path)
}

// appLogin signs every request as the App where it is installed: with the repository's own token,
// or with the App's key for what is about no repository.
type appLogin struct {
	app  *App
	key  *ghinstallation.AppsTransport
	find *gh.Client

	mu     sync.Mutex
	tokens map[string]*ghinstallation.Transport // lowercase owner/repo
	// readers are for git, which needs to read one repository and nothing more.
	readers map[string]*ghinstallation.Transport
}

func newAppLogin(app *App, base *url.URL) (*appLogin, error) {
	key, err := ghinstallation.NewAppsTransport(http.DefaultTransport, app.ID, []byte(app.PEM))
	if err != nil {
		return nil, fmt.Errorf("the key of GitHub App %s: %w", app, err)
	}
	key.BaseURL = strings.TrimRight(base.String(), "/")
	find := gh.NewClient(&http.Client{Timeout: 15 * time.Second, Transport: key})
	find.BaseURL = base
	return &appLogin{app: app, key: key, find: find, tokens: map[string]*ghinstallation.Transport{}, readers: map[string]*ghinstallation.Transport{}}, nil
}

var repoPath = regexp.MustCompile(`^/repos/([^/]+/[^/]+)`)

func (l *appLogin) RoundTrip(req *http.Request) (*http.Response, error) {
	slug := graphQLRepo(req.Context())
	if m := repoPath.FindStringSubmatch(req.URL.Path); m != nil {
		slug = m[1]
	}
	if slug == "" {
		return l.key.RoundTrip(req)
	}
	token, err := l.token(req.Context(), strings.ToLower(slug))
	if err != nil {
		return nil, err
	}
	return token.RoundTrip(req)
}

func (l *appLogin) token(ctx context.Context, slug string) (*ghinstallation.Transport, error) {
	l.mu.Lock()
	t := l.tokens[slug]
	l.mu.Unlock()
	if t != nil {
		return t, nil
	}
	owner, repo, _ := strings.Cut(slug, "/")
	in, _, err := l.find.Apps.FindRepositoryInstallation(ctx, owner, repo)
	if err != nil { // %v: being unable to sign in says nothing final about the request
		return nil, fmt.Errorf("sign in to %s as GitHub App %s, installed at https://github.com/apps/%s/installations/new: %v", slug, l.app, l.app.Slug, err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.tokens[slug] == nil {
		l.tokens[slug] = ghinstallation.NewFromAppsTransport(l.key, in.GetID())
	}
	return l.tokens[slug], nil
}

// readToken can read the code of one repository and nothing else, whatever the App may do there.
func (l *appLogin) readToken(ctx context.Context, slug string) (string, error) {
	slug = strings.ToLower(slug)
	l.mu.Lock()
	t := l.readers[slug]
	l.mu.Unlock()
	if t == nil {
		all, err := l.token(ctx, slug)
		if err != nil {
			return "", err
		}
		_, repo, _ := strings.Cut(slug, "/")
		t = ghinstallation.NewFromAppsTransport(l.key, all.InstallationID())
		t.InstallationTokenOptions = &tokens.InstallationTokenOptions{
			Repositories: []string{repo}, Permissions: &tokens.InstallationPermissions{Contents: gh.Ptr("read")},
		}
		l.mu.Lock()
		if l.readers[slug] == nil {
			l.readers[slug] = t
		}
		t = l.readers[slug]
		l.mu.Unlock()
	}
	return t.Token(ctx)
}
