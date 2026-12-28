package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"restate-looper/internal/ledger"
)

// ownRepo is where Looper's own code lives. If this instance looks after it, its errors are facts there.
const ownRepo = "nexu-io/looper"

// changing matches the parts of a message that differ each time: IDs, numbers, addresses.
var changing = regexp.MustCompile(`[^\s"'/:=(){}\[\],]*[0-9][^\s"'/:=(){}\[\],]*`)

// report logs an error of Looper itself and records it.
func (c *channel) report(err error) {
	fmt.Fprintf(os.Stderr, "[error] %v\n", err)
	if err := c.recordOwn(err); err != nil {
		fmt.Fprintf(os.Stderr, "[error] could not record it: %v\n", err)
	}
}

// recordOwn keeps the same error once an hour, to show how long it lasts, and wakes the
// repository only when it was not there the day before.
func (c *channel) recordOwn(err error) error {
	home, now := ledger.Matter{Repo: ownRepo}, time.Now().UTC()
	if base, ok := c.repos[ownRepo]; !ok || base != "" {
		return nil
	}
	text := c.withoutNames(err.Error())
	first, _, _ := strings.Cut(text, "\n")
	same := fmt.Sprintf("own-error-%x-", sha256.Sum256([]byte(changing.ReplaceAllString(first, "#"))))[:23]
	entries, lerr := c.ledger.Entries(home)
	if lerr != nil {
		return lerr
	}
	known := slices.ContainsFunc(entries, func(e ledger.Entry) bool {
		return strings.HasPrefix(e.ID, same) && now.Sub(e.Seen) < 24*time.Hour
	})
	isNew, lerr := c.ledger.Add(home, ledger.Fact{ID: same + now.Format("-2006010215"), Kind: "own-error", Source: "looper", By: "looper", At: now, Quiet: known, Text: text})
	if lerr != nil || !isNew || known || c.wake == nil {
		return lerr
	}
	return c.wake(home)
}

// withoutNames takes out other repositories and the home directory. What is recorded for this
// repository can end up in a public issue; the log keeps the full text.
func (c *channel) withoutNames(text string) string {
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		text = strings.ReplaceAll(text, home, "~")
	}
	for slug := range c.repos {
		if slug != ownRepo {
			name := strings.ReplaceAll(regexp.QuoteMeta(slug), "/", "(/|__)") // __ in local paths; a longer name may start the same
			text = regexp.MustCompile(`(?i)`+name+`[\w.-]*`).ReplaceAllString(text, "another-repository")
		}
	}
	return text
}

// watchForCrash reports a crash of the previous process and keeps the last words of this one.
func (c *channel) watchForCrash(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(raw) > 0 { // emptied only once it is recorded
		fmt.Fprintf(os.Stderr, "[error] the previous process crashed:\n%s\n", raw)
		if err := c.recordOwn(fmt.Errorf("the previous process crashed: %s", strings.ToValidUTF8(string(raw[:min(len(raw), 4000)]), ""))); err != nil {
			return err
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close() // the runtime keeps its own copy
	return debug.SetCrashOutput(f, debug.CrashOptions{})
}
