package main

import (
	"crypto/sha256"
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

// report logs an error of Looper itself and records it. The same error is kept once an hour, to
// show how long it lasts, and wakes the repository only when it was not there the day before.
func (c *channel) report(err error) {
	fmt.Fprintf(os.Stderr, "[error] %v\n", err)
	home, now := ledger.Matter{Repo: ownRepo}, time.Now().UTC()
	if !c.repos[ownRepo] {
		return
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	same := fmt.Sprintf("own-error-%x-", sha256.Sum256([]byte(changing.ReplaceAllString(first, "#"))))[:23]
	entries, rerr := c.ledger.Entries(home)
	if rerr == nil {
		known := slices.ContainsFunc(entries, func(e ledger.Entry) bool {
			return strings.HasPrefix(e.ID, same) && now.Sub(e.Seen) < 24*time.Hour
		})
		var isNew bool
		isNew, rerr = c.ledger.Add(home, ledger.Fact{ID: same + now.Format("-2006010215"), Kind: "own-error", Source: "looper", By: "looper", At: now, Quiet: known, Text: err.Error()})
		if rerr == nil && isNew && !known && c.wake != nil {
			rerr = c.wake(home)
		}
	}
	if rerr != nil {
		fmt.Fprintf(os.Stderr, "[error] could not record it: %v\n", rerr)
	}
}

// watchForCrash reports a crash of the previous process and keeps the last words of this one.
func (c *channel) watchForCrash(path string) error {
	if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
		c.report(fmt.Errorf("the previous process crashed: %s", strings.ToValidUTF8(string(raw[:min(len(raw), 4000)]), "")))
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close() // the runtime keeps its own copy
	return debug.SetCrashOutput(f, debug.CrashOptions{})
}
