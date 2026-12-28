package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"restate-looper/internal/ledger"
)

type sentryProject struct{ repo, base, project, env, prefix, tokenFile string }

func parseSentry(value, file, owner string, repos map[string]string) (*sentryProject, error) {
	repo, spec, _ := strings.Cut(value, "=")
	repo = strings.ToLower(repo)
	_, watched := repos[repo]
	p := regexp.MustCompile(`^([\w-]+)/([1-9][0-9]*)/([\w.-]+)/([\w.-]+)$`).FindStringSubmatch(spec)
	if p == nil || !watched || file == "" || owner == "" {
		return nil, errors.New("--sentry must be owner/repo=org/projectID/environment/releasePrefix for a repository in --repos and needs --sentry-token and --tell-lark")
	}
	return &sentryProject{repo, "https://sentry.io/api/0/organizations/" + p[1] + "/", p[2], p[3], p[4] + "@", file}, nil
}

func (s *sentryProject) watch(ctx context.Context, c *channel) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		if err := s.read(ctx, c, time.Now().UTC()); err != nil && ctx.Err() == nil {
			c.report(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

type problem struct {
	Title, Culprit, Level string
	Process               string `json:"process_role"`
}

type eventCounts struct {
	problem
	Release string
	System  string `json:"os.name"`
	Reports *int   `json:"count()"`
	Users   *int   `json:"count_unique(user)"`
}

type starts struct {
	By     struct{ Release string }
	Totals struct {
		Count *int `json:"sum(session)"`
	}
	Series struct {
		Counts []int `json:"sum(session)"`
	}
}

var badAnswer = errors.New("sentry: unreadable response")

func (s *sentryProject) read(ctx context.Context, c *channel, now time.Time) error {
	m := ledger.Matter{Repo: s.repo}
	id := "production-errors-" + now.Format(time.DateOnly)
	if have, err := c.ledger.Has(m, id); err != nil {
		return err
	} else if have {
		return c.rouse(m, false)
	}
	raw, err := os.ReadFile(s.tokenFile)
	token := strings.TrimSpace(string(raw))
	if err != nil || token == "" {
		return errors.New("sentry: cannot read token")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(path string, q url.Values, out any) error {
		q.Set("project", s.project)
		q.Set("environment", s.env)
		q.Set("statsPeriod", "14d")
		req, err := http.NewRequestWithContext(ctx, "GET", s.base+path+"/?"+q.Encode(), nil)
		if err != nil {
			return errors.New("sentry: invalid request")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("sentry: could not read %s", path)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("sentry: %s returned %d", path, resp.StatusCode)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil || json.Unmarshal(body, out) != nil {
			return badAnswer
		}
		return nil
	}
	var totals, details struct{ Data []eventCounts }
	var sessions struct {
		Groups    []starts
		Intervals []time.Time
	}
	q := url.Values{"dataset": {"errors"}, "query": {"release:" + s.prefix + "*"}, "sort": {"-count()"}, "per_page": {"100"}}
	fields := []string{"title", "culprit", "level", "process_role", "count()"}
	q["field"] = append(fields, "count_unique(user)")
	if err := get("events", q, &totals); err != nil {
		return err
	}
	q["field"] = append(fields, "release", "os.name")
	if err := get("events", q, &details); err != nil {
		return err
	}
	if err := get("sessions", url.Values{"field": {"sum(session)"}, "groupBy": {"release"}, "interval": {"1d"}}, &sessions); err != nil {
		return err
	}
	if totals.Data == nil || details.Data == nil || sessions.Groups == nil || len(totals.Data) == 0 && len(details.Data) > 0 {
		return badAnswer
	}
	// Without interval labels, the rolling window ends in today's partial bucket.
	days := sessions.Intervals
	partial := len(days) == 0 || !days[len(days)-1].Before(now.Truncate(24*time.Hour))
	text, err := s.summary(totals.Data, details.Data, sessions.Groups, partial)
	if err != nil {
		return err
	}
	added, err := c.ledger.Add(m, ledger.Fact{ID: id, Kind: "production-errors", Source: "sentry", By: "sentry", At: now, Text: text})
	if err != nil {
		return err
	}
	return c.rouse(m, added)
}

// Only these can leave Sentry. A title may hold what somebody typed, so its type must name an error and
// its code must be one the app is known to send. A new code reads `unknown` until it is added here.
var (
	errorType = regexp.MustCompile(`^([A-Z][A-Za-z]*)?(Error|Exception)$`)
	reason    = regexp.MustCompile(`^(route_boundary|window_error|unhandled_rejection|uncaught_exception|startup_failed|health_check_failed|unexpected_exit|unclean_exit|event_loop_stall|unresponsive|load-failed|crashed|killed|oom|abnormal-exit|launch-failed|integrity-failure|memory-eviction|SIG(ABRT|BUS|FPE|ILL|INT|KILL|SEGV|TERM|TRAP))$`)
	location  = regexp.MustCompile(`^[\w$.<>?-]+\((@?[\w\[][\w.\[\]-]*/)*[\w\[][\w.\[\]-]*\)$`) // no absolute paths
	process   = regexp.MustCompile(`^[a-z]+$`)
	version   = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*$`)
	system    = regexp.MustCompile(`^(macOS|Windows|Linux)$`)
	level     = regexp.MustCompile(`^(fatal|error)$`)
)

func allowed(pattern *regexp.Regexp, value string) string {
	if len(value) <= 160 && pattern.MatchString(value) {
		return value
	}
	return "unknown"
}

func newest(a, b string) int {
	if a == "unknown" || b == "unknown" {
		return strings.Compare(a, b)
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < min(len(x), len(y)); i++ {
		if d := cmp.Or(len(y[i])-len(x[i]), strings.Compare(y[i], x[i])); d != 0 {
			return d
		}
	}
	return len(y) - len(x)
}

func (s *sentryProject) summary(rows, details []eventCounts, groups []starts, partial bool) (string, error) {
	var b strings.Builder
	b.WriteString("What users of released versions ran into in the past 14 days. Devices leave out many repeats, so users say more than reports.\n\n")
	b.WriteString("App starts per version (a version without starts in the last day reports nothing: its errors are unknown, not zero):\n")
	if partial {
		b.WriteString("Last day includes yesterday and today so far.\n")
	} else {
		b.WriteString("Last day is the last complete day.\n")
	}
	totals, last := map[string]int{}, map[string]int{}
	for _, g := range groups {
		if g.Totals.Count == nil || len(g.Series.Counts) == 0 {
			return "", badAnswer
		}
		v, ok := strings.CutPrefix(g.By.Release, s.prefix)
		if !ok {
			continue
		}
		v = allowed(version, v)
		a := g.Series.Counts
		totals[v] += *g.Totals.Count
		last[v] += a[len(a)-1]
		if partial && len(a) > 1 {
			last[v] += a[len(a)-2]
		}
	}
	for _, v := range slices.SortedFunc(maps.Keys(totals), newest) {
		if b.Len() > 1200 {
			b.WriteString("More versions omitted.\n")
			break
		}
		fmt.Fprintf(&b, "- %s: %d, last day %d\n", v, totals[v], last[v])
	}
	if len(totals) == 0 {
		b.WriteString("No starts reported.\n")
	}
	b.WriteString("\nProblems, most users first:\n")
	if len(rows) == 0 {
		b.WriteString("No problems reported.\n")
	}
	if len(rows) >= 100 || len(details) >= 100 || len(groups) >= 100 {
		b.WriteString("There are more rows than Sentry returned.\n")
	}
	for _, r := range rows {
		if r.Users == nil || r.Reports == nil {
			return "", badAnswer
		}
	}
	for _, r := range details {
		if r.Reports == nil {
			return "", badAnswer
		}
	}
	slices.SortStableFunc(rows, func(a, b eventCounts) int { return cmp.Compare(*b.Users, *a.Users) })
	for _, r := range rows {
		typ, code, _ := strings.Cut(r.Title, ": ")
		name := allowed(level, r.Level) + " " + allowed(errorType, typ) + " " + allowed(reason, code)
		if r.Culprit != "" {
			name += " in " + allowed(location, r.Culprit)
		}
		if r.Process != "" {
			name += " [" + allowed(process, r.Process) + "]"
		}
		versions, systems := map[string]int{}, map[string]int{}
		for _, d := range details {
			if d.problem != r.problem {
				continue
			}
			v, ok := strings.CutPrefix(d.Release, s.prefix)
			if !ok && d.Release != "" {
				continue
			}
			versions[allowed(version, v)] += *d.Reports
			systems[allowed(system, d.System)] += *d.Reports
		}
		line := fmt.Sprintf("- %s: %d users, %d reports", name, *r.Users, *r.Reports)
		for i, counts := range []map[string]int{versions, systems} {
			keys := slices.Sorted(maps.Keys(counts))
			if len(keys) == 0 {
				continue
			}
			if i == 0 {
				slices.SortFunc(keys, newest)
			} else {
				slices.SortStableFunc(keys, func(a, b string) int { return cmp.Compare(counts[b], counts[a]) })
			}
			var parts []string
			for _, k := range keys {
				parts = append(parts, fmt.Sprintf("%s %d", k, counts[k]))
			}
			line += "; " + strings.Join(parts, ", ")
		}
		if b.Len()+len(line) > 5950 {
			b.WriteString("More problems omitted.\n")
			break
		}
		b.WriteString(line + "\n")
	}
	return strings.TrimSpace(b.String()), nil
}
