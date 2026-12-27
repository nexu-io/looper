package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	gh "github.com/google/go-github/v68/github"

	ghclient "restate-looper/internal/github"
)

// setup creates a GitHub App with GitHub's App Manifest flow: a local page sends the manifest to
// GitHub, a person confirms there, and GitHub comes back with a code for the credentials.
type setup struct {
	org, name, webhookURL, callbackURL, out string

	fixer bool
	port  int
	api   *gh.Client
	say   io.Writer
}

func runSetupApp(args []string) error {
	s := setup{api: gh.NewClient(&http.Client{Timeout: 20 * time.Second}), say: os.Stdout}
	fs := flag.NewFlagSet("setup-app", flag.ContinueOnError)
	fs.StringVar(&s.org, "org", "nexu-io", "GitHub organization (empty = your own account)")
	fs.StringVar(&s.name, "name", "", "Name of the GitHub App (default looper-rsi, or looper-rsi-dev with --fixer)")
	fs.StringVar(&s.webhookURL, "webhook-url", "", "Public address for webhooks, e.g. https://looper.example.com")
	fs.StringVar(&s.callbackURL, "callback-url", "", "Where your browser reaches this program, if not at http://127.0.0.1:<port>/callback")
	fs.BoolVar(&s.fixer, "fixer", false, "Create the App that only opens pull requests with fixes (serve --fix-as); needs no --webhook-url")
	fs.IntVar(&s.port, "port", 18990, "Local port to listen on")
	fs.StringVar(&s.out, "out", "", "Where to save the App's credentials, a new file (default "+ghclient.DefaultAppPath()+", or "+ghclient.DefaultFixerPath()+" with --fixer)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	name, out := "looper-rsi", ghclient.DefaultAppPath()
	if s.fixer {
		name, out = "looper-rsi-dev", ghclient.DefaultFixerPath()
	}
	s.name, s.out = cmp.Or(s.name, name), cmp.Or(s.out, out)
	if _, err := os.Lstat(s.out); err == nil { // before GitHub makes an App whose key has no place
		return fmt.Errorf("%s exists already; move it away or choose another --out", s.out)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return s.run(ctx)
}

// manifest is what the App asks for, in GitHub's words.
func (s *setup) manifest() (map[string]any, error) {
	if s.fixer {
		return map[string]any{
			"name": s.name, "url": "https://github.com/nexu-io/looper", "public": false, "redirect_url": s.callbackURL,
			"default_permissions": map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"},
		}, nil
	}
	u, err := url.Parse(s.webhookURL)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("--webhook-url must be an http(s) address, not %q", s.webhookURL)
	}
	const path = "/webhooks/github"
	hook := strings.TrimSuffix(strings.TrimRight(s.webhookURL, "/"), path) + path
	return map[string]any{
		"name": s.name, "url": "https://github.com/nexu-io/looper", "public": false, "redirect_url": s.callbackURL,
		"hook_attributes": map[string]any{"url": hook, "active": true},
		"default_permissions": map[string]string{
			"contents": "write", "issues": "write", "pull_requests": "write", "checks": "write",
			"actions":  "write", // to run failed checks again
			"statuses": "read", "metadata": "read",
		},
		"default_events": []string{
			"issues", "issue_comment", "pull_request", "pull_request_review", "pull_request_review_comment", "check_suite", "check_run", "push",
		},
	}, nil
}

var setupPage = template.Must(template.New("").Parse(`<!doctype html><meta charset="utf-8"><title>GitHub App</title>
<body style="font: 16px system-ui; max-width: 40em; margin: 3em auto">
{{if .Manifest}}<h1>Create {{.Name}}</h1>
<form method="post" action="{{.URL}}"><input type="hidden" name="manifest" value="{{.Manifest}}"><button>Create it on GitHub</button></form>
<script>document.forms[0].submit()</script>
{{else}}<h1>{{.Name}} is ready</h1><p>Its credentials are saved. <a href="{{.URL}}">Install it on repositories</a>, then close this page.</p>{{end}}`))

func (s *setup) run(ctx context.Context) error {
	if s.callbackURL == "" {
		s.callbackURL = fmt.Sprintf("http://127.0.0.1:%d/callback", s.port)
	}
	manifest, err := s.manifest()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	create := "https://github.com/settings/apps/new"
	if s.org != "" {
		create = "https://github.com/organizations/" + url.PathEscape(s.org) + "/settings/apps/new"
	}
	type page struct{ Name, URL, Manifest string }

	ready := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		_ = setupPage.Execute(w, page{s.name, create, string(raw)})
	})
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, r *http.Request) {
		code := r.URL.Query().Get("code")
		if code == "" {
			http.Error(w, "GitHub sent no code", http.StatusBadRequest)
			return
		}
		app, _, err := s.api.Apps.CompleteAppManifest(r.Context(), url.PathEscape(code))
		if err == nil {
			err = ghclient.SaveApp(s.out, app)
		}
		if err != nil {
			http.Error(w, fmt.Sprintf("could not get the App's credentials: %v", err), http.StatusBadGateway)
			return
		}
		install := "https://github.com/apps/" + app.GetSlug() + "/installations/new"
		_ = setupPage.Execute(w, page{app.GetName(), install, ""})
		select {
		case ready <- install:
		default:
		}
	})

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", s.port))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	defer func() {
		end, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(end) // sends the last page first
	}()
	fmt.Fprintf(s.say, "Open %s in your browser to create %s.\n", strings.TrimSuffix(s.callbackURL, "callback"), s.name)
	select {
	case install := <-ready:
		fmt.Fprintf(s.say, "Saved its credentials to %s. Now install it: %s\n", s.out, install)
		return nil
	case err := <-failed:
		return errors.Join(errors.New("the local page stopped"), err)
	case <-ctx.Done():
		return ctx.Err()
	}
}
