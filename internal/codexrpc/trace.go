package codexrpc

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"restate-looper/internal/ledger"
)

type traceKey struct{}

// Traced has sessions opened with the returned context add what they do to the file at path: what the model
// was told, each command with its output, every draft. The answer never depends on it.
func Traced(ctx context.Context, path string) context.Context {
	return context.WithValue(ctx, traceKey{}, path)
}

// trace is one session's record: compressed, one message of codex per line. A nil one keeps nothing.
type trace struct {
	mu   sync.Mutex
	file *os.File // nil once it ended
	zip  *gzip.Writer
}

// keepFree is the disk space that is left to the ledger, in bytes: far more than all sessions of a moment write.
var keepFree uint64 = 1 << 30

// room is an error if the disk that path is on, or will be, has no more than that.
func room(path string) error {
	var disk syscall.Statfs_t
	for syscall.Statfs(path, &disk) != nil && path != filepath.Dir(path) {
		path = filepath.Dir(path)
	}
	if disk.Bavail*uint64(disk.Bsize) < keepFree {
		return errors.New("the disk is nearly full")
	}
	return nil
}

func openTrace(ctx context.Context) *trace {
	path, _ := ctx.Value(traceKey{}).(string)
	if path == "" {
		return nil
	}
	err := room(path)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o700)
	}
	if err == nil {
		var file *os.File
		if file, err = os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			return &trace{file: file, zip: gzip.NewWriter(file)}
		}
	}
	fmt.Printf("[codex] no trace: %v\n", err)
	return nil
}

func (t *trace) add(m message) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.file == nil {
		return
	}
	raw, err := json.Marshal(m)
	if err == nil {
		err = room(t.file.Name())
	}
	if err == nil {
		_, err = t.zip.Write([]byte(ledger.HideSecrets(string(raw)) + "\n"))
	}
	if err == nil && m.Method == "turn/completed" { // a crash later leaves this much readable
		err = t.zip.Flush()
	}
	if err != nil {
		t.end(err)
	}
}

func (t *trace) close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.file != nil {
		t.end(nil)
	}
}

func (t *trace) end(err error) {
	if full := room(t.file.Name()); full != nil {
		err = full // even what is still in memory would take the ledger's space
	} else {
		err = errors.Join(err, t.zip.Close())
	}
	if err = errors.Join(err, t.file.Close()); err != nil {
		fmt.Printf("[codex] trace cut short: %v\n", err)
	}
	t.file = nil
}
