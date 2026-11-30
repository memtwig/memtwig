package upgrade

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/memtwig/memtwig/internal/config"
)

// NoticePath is the file that stores the last version a notice was shown for.
func NoticePath() (string, error) {
	dir, err := config.DefaultCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "notified_version"), nil
}

// MaybeNotice writes at most three lines to w when this is the first run after
// a version change, then records the version. It never writes to stdout and
// never fails the command: errors are ignored. MEMTWIG_NO_NOTICE=1 silences it.
func MaybeNotice(w io.Writer, version string) {
	if os.Getenv("MEMTWIG_NO_NOTICE") == "1" || version == "" {
		return
	}
	path, err := NoticePath()
	if err != nil {
		return
	}
	last := ""
	if b, err := os.ReadFile(path); err == nil {
		last = strings.TrimSpace(string(b))
	}
	if last == version {
		return
	}

	main := "run `memtwig upgrade` for the actions to take"
	for _, a := range DocActionsFor(version) {
		if a.Check == "routine" {
			main = a.Title
			if a.Command != "" {
				main += " (" + a.Command + ")"
			}
			break
		}
	}
	if last == "" {
		fmt.Fprintf(w, "memtwig %s: first run with this version\n", version)
	} else {
		fmt.Fprintf(w, "memtwig %s is installed (previous run: %s)\n", version, last)
	}
	fmt.Fprintf(w, "Main action: %s\n", main)
	fmt.Fprint(w, "Everything else: memtwig upgrade\n")

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		_ = os.WriteFile(path, []byte(version+"\n"), 0o644)
	}
}
