package github

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	gh "github.com/google/go-github/v68/github"
	"github.com/gregjones/httpcache"
)

// ErrWriteBlocked means no rule allows this change, so it was never sent.
var ErrWriteBlocked = errors.New("not allowed to change this on GitHub")

// ClientConfig says who Looper is on GitHub and what it may do there.
type ClientConfig struct {
	// App is Looper's identity. Without it the client only reads what is public.
	App *App
	// Bases names, for a lowercase owner/repo, the one branch Looper looks after there; empty means all.
	Bases map[string]string
	// ActIn lists owner/repo where Looper may send what the rules allow. Everywhere else it only reads.
	ActIn []string
	// CommentIn is ActIn for comments and reviews that neither approve nor request changes, and nothing else.
	CommentIn []string
	// ApproveInto lists owner/repo:branch, where pull requests may be approved but not merged, which
	// people do. The repository must be in ActIn or CommentIn too.
	ApproveInto []string
	// MergeInto lists owner/repo:branch where pull requests may be approved and merged. The
	// repository must be in ActIn too.
	MergeInto []string
	// ReservedLabels are name prefixes of labels Looper may neither add nor remove.
	ReservedLabels []string
	// RunIn is the owner/repo with the branch run-code, where code of pull requests may run.
	RunIn string
	// BaseURL is another address than api.github.com, for tests.
	BaseURL string
}

// Client reads GitHub, and changes it only through Request, Queued and the rules.
type Client struct {
	gh             *gh.Client // only reads, with a cache
	eventsGH       *gh.Client // gh for the App's events, so that running out of calls to repositories does not stop them
	writeGH        *gh.Client // no cache, and lets only what a rule allows through
	slug           string
	app            *appLogin // nil without a GitHub App
	bases          map[string]string
	actIn          []string
	commentIn      []string
	approveInto    []string
	mergeInto      []string
	reservedLabels []string
	runIn          string
	runPoll        time.Duration
	logWait        time.Duration // for the log of a failed check
	known          sync.Map      // what once read, such as "files of owner/repo#7" -> reading
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// readOnly refuses everything that could change something.
func readOnly(next http.RoundTripper) http.RoundTripper {
	return roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			return nil, fmt.Errorf("%w: %s %s", ErrWriteBlocked, req.Method, req.URL.Path)
		}
		return next.RoundTrip(req)
	})
}

// cached reads through a cache. GitHub marks answers fresh for a minute. Ask every time instead
// (free when nothing changed), or new commits show up late.
func cached(next http.RoundTripper) http.RoundTripper {
	cache := httpcache.NewTransport(&answers{at: map[string]answer{}})
	cache.Transport = next
	return roundTrip(func(req *http.Request) (*http.Response, error) {
		req = req.Clone(req.Context())
		req.Header.Set("Cache-Control", "max-age=0")
		resp, err := cache.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		// The cache keeps only what was read to its very end, and a JSON decoder stops before that.
		body, err := io.ReadAll(resp.Body)
		if err = errors.Join(err, resp.Body.Close()); err != nil {
			return nil, err
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		return resp, nil
	})
}

// answers keeps what GitHub said for as long as it helps: with a new token, which comes every hour,
// GitHub sends everything again.
type answers struct {
	mu sync.Mutex
	at map[string]answer
}

type answer struct {
	raw  []byte
	used time.Time // when GitHub last sent or confirmed it
}

func (a *answers) Get(key string) ([]byte, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	got, ok := a.at[key]
	return got.raw, ok
}

func (a *answers) Set(key string, raw []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	maps.DeleteFunc(a.at, func(_ string, old answer) bool { return now.Sub(old.used) > time.Hour })
	a.at[key] = answer{raw, now}
}

func (a *answers) Delete(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.at, key)
}

type reading struct{ at, got any }

// once reads what only changes together with at, and then remembers it. The cache does not do that,
// as it starts anew with each token.
func once[T any](c *Client, what string, at any, read func() (T, error)) (T, error) {
	if known, ok := c.known.Load(what); ok && known.(reading).at == at {
		return known.(reading).got.(T), nil
	}
	got, err := read()
	if err == nil {
		c.known.Store(what, reading{at, got})
	}
	return got, err
}

func given(in []string) (out []string) {
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func NewClient(cfg ClientConfig) (*Client, error) {
	c := &Client{bases: cfg.Bases, reservedLabels: given(cfg.ReservedLabels), runIn: strings.ToLower(cfg.RunIn), runPoll: 5 * time.Second, logWait: 10 * time.Second}
	for _, slug := range given(cfg.ActIn) {
		c.actIn = append(c.actIn, strings.ToLower(slug))
	}
	for _, slug := range given(cfg.CommentIn) {
		if slug = strings.ToLower(slug); c.CanAct(slug) {
			return nil, fmt.Errorf("%s is in both ActIn and CommentIn, or there twice", slug)
		}
		if slug == c.runIn {
			return nil, fmt.Errorf("%s is in CommentIn, so it cannot be RunIn, where Looper starts workflows", slug)
		}
		c.commentIn = append(c.commentIn, slug)
	}
	for _, target := range given(cfg.ApproveInto) {
		slug, branch, _ := strings.Cut(target, ":")
		if slug = strings.ToLower(slug); branch == "" || !c.CanAct(slug) {
			return nil, fmt.Errorf("ApproveInto %q must be owner/repo:branch of a repository in ActIn or CommentIn", target)
		}
		c.approveInto = append(c.approveInto, slug+":"+branch)
	}
	for _, target := range given(cfg.MergeInto) {
		slug, branch, _ := strings.Cut(target, ":")
		if slug = strings.ToLower(slug); branch == "" || !slices.Contains(c.actIn, slug) {
			return nil, fmt.Errorf("MergeInto %q must be owner/repo:branch of a repository in ActIn", target)
		}
		if anyIn(c.approveInto, slug) {
			return nil, fmt.Errorf("%s is in both ApproveInto and MergeInto", slug)
		}
		c.mergeInto = append(c.mergeInto, slug+":"+branch)
	}
	base, err := url.Parse(strings.TrimRight(cmp.Or(cfg.BaseURL, "https://api.github.com"), "/") + "/")
	if err != nil {
		return nil, fmt.Errorf("invalid BaseURL: %w", err)
	}
	login := http.DefaultTransport
	if cfg.App != nil {
		c.slug = cfg.App.Slug
		if c.app, err = newAppLogin(cfg.App, base); err != nil {
			return nil, err
		}
		login = c.app
	}
	if len(c.actIn)+len(c.commentIn) > 0 && c.slug == "" {
		return nil, errors.New("ActIn and CommentIn need GitHub App credentials with a slug")
	}
	client := func(through http.RoundTripper) *gh.Client {
		out := gh.NewClient(&http.Client{Timeout: 30 * time.Second, Transport: through})
		out.BaseURL = base
		return out
	}
	c.gh = client(readOnly(cached(login)))
	c.eventsGH = client(readOnly(login)) // each event is read once, so there is nothing to keep
	c.writeGH = client(&actGuardTransport{repos: c.actIn, comment: c.commentIn, approve: c.approveInto, merge: c.mergeInto, runIn: c.runIn, next: login})
	return c, nil
}

// ReadToken lets git read the code of one repository, for an hour at most.
func (c *Client) ReadToken(ctx context.Context, slug string) (string, error) {
	if c.app == nil {
		return "", errors.New("no GitHub App to sign in as")
	}
	return c.app.readToken(ctx, slug)
}

// Login is the account Looper's comments appear under, or "" without a GitHub App.
func (c *Client) Login() string {
	if c.slug == "" {
		return ""
	}
	return c.slug + "[bot]"
}

// pages reads a list to its end, or until it has limit entries.
func pages[T any](limit int, get func(gh.ListOptions) ([]T, *gh.Response, error)) (out []T, err error) {
	for at := (gh.ListOptions{Page: 1, PerPage: 100}); at.Page > 0 && len(out) < limit; {
		page, resp, err := get(at)
		if err != nil {
			return nil, err
		}
		out, at.Page = append(out, page...), resp.NextPage
	}
	return out[:min(limit, len(out))], nil
}
