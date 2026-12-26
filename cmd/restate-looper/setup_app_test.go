package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	gh "github.com/google/go-github/v68/github"

	ghclient "restate-looper/internal/github"
)

func TestSetupApp(t *testing.T) {
	t.Parallel()
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/app-manifests/good/conversions" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":12,"slug":"bot","name":"Bot","owner":{"login":"o"},"pem":"KEY","webhook_secret":"HOOK","client_secret":"CLIENT"}`)
	}))
	defer github.Close()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	_ = free.Close()

	var said bytes.Buffer
	api := gh.NewClient(nil)
	api.BaseURL, _ = url.Parse(github.URL + "/")
	s := setup{org: "o", name: "Bot", webhookURL: "https://looper.example.com/", port: port, out: filepath.Join(t.TempDir(), "app.json"), api: api, say: &said}
	done := make(chan error, 1)
	go func() { done <- s.run(t.Context()) }()

	get := func(path string) (int, string) {
		t.Helper()
		for try := 0; ; try++ {
			resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d%s", port, path))
			if err != nil && try < 100 {
				time.Sleep(20 * time.Millisecond)
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(body)
		}
	}
	_, form := get("/")
	if !strings.Contains(form, `action="https://github.com/organizations/o/settings/apps/new"`) {
		t.Fatal(form)
	}
	var asks struct {
		Name        string
		Public      bool
		RedirectURL string               `json:"redirect_url"`
		Hook        struct{ URL string } `json:"hook_attributes"`
		Permissions map[string]string    `json:"default_permissions"`
		Events      []string             `json:"default_events"`
	}
	if err := json.Unmarshal([]byte(html.UnescapeString(regexp.MustCompile(`name="manifest" value="([^"]+)"`).FindStringSubmatch(form)[1])), &asks); err != nil {
		t.Fatal(err)
	}
	if asks.Name != "Bot" || asks.Public || asks.RedirectURL != fmt.Sprintf("http://127.0.0.1:%d/callback", port) || asks.Hook.URL != "https://looper.example.com/webhooks/github" ||
		asks.Permissions["contents"] != "write" || asks.Permissions["statuses"] != "read" || len(asks.Permissions) != 7 || len(asks.Events) != 8 {
		t.Errorf("%+v", asks)
	}
	for path, want := range map[string]int{"/callback": 400, "/callback?code=bad": 502, "/other": 404} {
		if code, _ := get(path); code != want {
			t.Errorf("%s: %d", path, code)
		}
	}
	code, ready := get("/callback?code=good")
	if err := <-done; err != nil || code != 200 {
		t.Fatal(code, err)
	}
	for _, text := range []string{ready, said.String()} {
		if !strings.Contains(text, "https://github.com/apps/bot/installations/new") || strings.Contains(text, "KEY") || strings.Contains(text, "HOOK") || strings.Contains(text, "CLIENT") {
			t.Error(text)
		}
	}
	if app, err := ghclient.LoadApp(s.out); err != nil || app.ID != 12 || app.PEM != "KEY" {
		t.Error(err)
	}
}

func TestSetupAppWantsAWebhookAddress(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "looper.example.com", "ftp://x", "https://"} {
		if err := (&setup{webhookURL: bad}).run(t.Context()); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	m, err := (&setup{webhookURL: "https://x/webhooks/github"}).manifest()
	if err != nil || m["hook_attributes"].(map[string]any)["url"] != "https://x/webhooks/github" {
		t.Error(m, err)
	}
	// The one that only opens pull requests asks for nothing more, and hears nothing.
	m, err = (&setup{fixer: true}).manifest()
	if err != nil || len(m["default_permissions"].(map[string]string)) != 3 || m["hook_attributes"] != nil || m["default_events"] != nil {
		t.Error(m, err)
	}
}
