package codexrpc

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// program is what a sandbox has to be able to read of codex itself, or "" if nothing. On Linux codex
// starts itself again inside the sandbox, and no command runs if that is in a home directory, where npm
// often puts it. It is the folder of codex's own package, or else only the one file.
func program(binary string) string {
	if runtime.GOOS != "linux" {
		return ""
	}
	path, err := exec.LookPath(binary)
	if err == nil {
		path, err = filepath.Abs(path)
	}
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return "" // starting it says what is wrong
	}
	if filepath.Base(path) == "codex.js" { // npm's launcher; the program is in a package next to it or inside
		npm := filepath.Dir(filepath.Dir(path))
		for _, at := range []string{filepath.Join(npm, "node_modules", "@openai"), filepath.Dir(npm)} {
			if found, _ := filepath.Glob(filepath.Join(at, "codex-linux-*", "vendor", "*", "codex-package.json")); len(found) == 1 {
				return filepath.Dir(found[0])
			}
		}
		return ""
	}
	pkg := filepath.Dir(filepath.Dir(path))
	if _, err := os.Stat(filepath.Join(pkg, "codex-package.json")); err == nil {
		return pkg
	}
	return path
}

// readable lets a permission profile also read what is at path.
func readable(profile, path string) string {
	if path == "" {
		return profile
	}
	const system = `{":minimal"="read"`
	return strings.Replace(profile, system, system+fmt.Sprintf(`,%q="read"`, path), 1)
}
