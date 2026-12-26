package codexrpc

import (
	"path/filepath"
	"regexp"
	"slices"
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
// Either every program in it is a known reader, or Codex classified it as reading and extra
// checks agree. Both fail closed. The read-only, no-network
// sandbox still applies to whatever is allowed here.
func readsOnlyInside(root, cwd, command string, actions []commandAction) bool {
	if root == "" {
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
	if onlyReaders(root, command) {
		return true
	}
	if len(actions) == 0 {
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

// readers only print files or their input. None can start another program, except through the
// options refused below.
var readers = []string{"cat", "cut", "grep", "head", "ls", "nl", "rg", "sed", "sort", "tail", "uniq", "wc"}

var (
	refusedOption = regexp.MustCompile(`^--(pre|hostname-bin|search-zip|files|follow|compress|output|dereference)|^-[A-Za-z]*[Lz]`)
	plainSed      = regexp.MustCompile(`^[0-9,;p ]+$`)
	upwards       = regexp.MustCompile(`(^|/)\.\.(/|$)`)
)

// onlyReaders reports whether a command is nothing but readers joined by | ; && or ||, on paths
// below root. It understands a small part of the shell and refuses the rest: variables,
// substitution, redirection, subshells and glob qualifiers, which can all run code in zsh.
func onlyReaders(root, command string) bool {
	outer, ok := splitShell(command)
	if !ok || len(outer) != 1 {
		return false
	}
	script := command
	if w := outer[0]; len(w) == 3 && shellWrapper.MatchString(command) {
		script = w[2]
	}
	parts, ok := splitShell(script)
	if !ok || len(parts) == 0 {
		return false
	}
	for _, words := range parts {
		if len(words) == 0 || !slices.Contains(readers, words[0]) {
			return false
		}
		scripts := 0
		for _, w := range words[1:] {
			switch {
			case strings.HasPrefix(w, "-"):
				cluster := !strings.HasPrefix(w, "--")
				switch {
				case refusedOption.MatchString(w),
					words[0] == "sed" && w != "-n",
					words[0] != "cut" && strings.Contains(w, "/"),
					words[0] == "sort" && cluster && strings.Contains(w, "o"),
					words[0] == "tail" && cluster && strings.ContainsAny(w, "fF"):
					return false
				}
			case words[0] == "sed" && scripts == 0:
				if scripts++; !plainSed.MatchString(w) {
					return false
				}
			}
			if strings.HasPrefix(w, "/") {
				rel, err := filepath.Rel(root, filepath.Clean(w))
				if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
					return false
				}
			}
			if upwards.MatchString(w) {
				return false
			}
		}
	}
	return true
}

// splitShell cuts a command line into simple commands and their words. It returns false for
// anything it does not fully understand.
func splitShell(s string) (parts [][]string, ok bool) {
	var words []string
	var word strings.Builder
	inWord := false
	endWord := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\'':
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				return nil, false
			}
			word.WriteString(s[i+1 : i+1+end])
			i, inWord = i+1+end, true
		case c == '"':
			inWord = true
			for i++; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\\\"$`", s[i+1]) >= 0 {
					i++
				} else if s[i] == '$' || s[i] == '`' {
					return nil, false
				}
				word.WriteByte(s[i])
			}
			if i >= len(s) {
				return nil, false
			}
		case c == ' ' || c == '\t':
			endWord()
		case c == '|' || c == ';' || c == '\n' || c == '&':
			endWord()
			if c == '&' && (i+1 >= len(s) || s[i+1] != '&') {
				return nil, false // runs in the background
			}
			if (c == '|' || c == '&') && i+1 < len(s) && s[i+1] == c {
				i++
			}
			if len(words) == 0 {
				return nil, false
			}
			parts, words = append(parts, words), nil
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c >= 0x80, strings.IndexByte("_-./*?,:@%+[]", c) >= 0,
			inWord && strings.IndexByte("=#", c) >= 0:
			if word.Len() == 0 && strings.IndexByte("*?[", c) >= 0 {
				return nil, false // could match a file whose name reads as an option
			}
			word.WriteByte(c)
			inWord = true
		default:
			return nil, false
		}
	}
	endWord()
	if len(words) > 0 {
		parts = append(parts, words)
	}
	return parts, true
}
