package codexrpc

import (
	"path/filepath"
	"regexp"
	"strings"
)

type commandAction struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

var (
	shellWrapper = regexp.MustCompile(`^(/bin/|/usr/bin/)?(zsh|bash|sh) -l?c `)
	// Things that could run another program, write, or expand to a path we cannot see.
	unsafeInRead = regexp.MustCompile("[$`<>~]|\\.\\.|--pre|-exec|-ok|-delete|-fprint|-fls|--hostname-bin|--files-from|-L\\b|--follow")
)

// readsOnlyInside reports whether a command only lists, reads or searches files below root.
// Codex classifies the command; the extra checks fail closed. The read-only, no-network
// sandbox still applies to whatever is allowed here.
func readsOnlyInside(root, cwd, command string, actions []commandAction) bool {
	if root == "" || len(actions) == 0 {
		return false
	}
	if cwd == "" {
		cwd = root
	}
	inside := func(p string) bool {
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		rel, err := filepath.Rel(root, filepath.Clean(p))
		return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
	}
	if !inside(cwd) {
		return false
	}
	for _, a := range actions {
		switch a.Type {
		case "read", "listFiles", "search":
			if a.Path != "" && !inside(a.Path) {
				return false
			}
		default:
			return false
		}
	}
	body := shellWrapper.ReplaceAllString(command, "")
	if unsafeInRead.MatchString(body) {
		return false
	}
	for _, w := range strings.FieldsFunc(body, func(r rune) bool { return strings.ContainsRune(" \t\n'\"=;|&()", r) }) {
		if strings.HasPrefix(w, "/") && !inside(w) {
			return false
		}
	}
	return true
}
