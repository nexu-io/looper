package codexrpc

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// program is what a sandbox has to be able to read of codex itself, if anything. On Linux codex starts
// itself again inside the sandbox, and no command runs if that is in a home directory, where npm often
// puts it. It is only ever the program and what belongs to it, never the folder they are in: somebody
// may have unpacked codex right into their home directory.
func program(binary string) []string {
	if runtime.GOOS != "linux" {
		return nil
	}
	path, err := exec.LookPath(binary)
	if err == nil {
		path, err = filepath.Abs(path)
	}
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return nil // starting it says what is wrong
	}
	if filepath.Base(path) == "codex.js" { // npm's launcher
		if path = launched(filepath.Dir(filepath.Dir(path))); path == "" {
			return nil
		}
	}
	own := []string{path}
	pkg := filepath.Dir(filepath.Dir(path))
	if _, err := os.Stat(filepath.Join(pkg, "codex-package.json")); err != nil {
		return own
	}
	for _, name := range []string{"codex-package.json", "codex-resources", "codex-path"} {
		if part := filepath.Join(pkg, name); exists(part) {
			own = append(own, part)
		}
	}
	return own
}

// launched is the program that npm's launcher in the package npm starts on this machine, or "". It looks in
// a package for the platform, inside its own or next to it, and then in its own.
func launched(npm string) string {
	arch := map[string][2]string{"amd64": {"x64", "x86_64"}, "arm64": {"arm64", "aarch64"}}[runtime.GOARCH]
	for _, at := range []string{
		filepath.Join(npm, "node_modules", "@openai", "codex-linux-"+arch[0]),
		filepath.Join(filepath.Dir(npm), "codex-linux-"+arch[0]),
		npm,
	} {
		path, err := filepath.EvalSymlinks(filepath.Join(at, "vendor", arch[1]+"-unknown-linux-musl", "bin", "codex"))
		if err == nil {
			return path
		}
	}
	return ""
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

// readable lets a permission profile also read what is at these paths.
func readable(profile string, paths []string) string {
	const system = `{":minimal"="read"`
	own := system
	for _, path := range paths {
		own += fmt.Sprintf(`,%q="read"`, path)
	}
	return strings.Replace(profile, system, own, 1)
}
