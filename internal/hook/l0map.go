package hook

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/scope"
)

// L0 vault map: a compact, deterministic, timestamp-free overview appended once to
// SessionStart so the session prefix stays byte-identical (KV-cache safe) while the
// model learns where notes live before it ever calls memory_search.

const (
	// L0MapMaxBytes caps the rendered map.
	L0MapMaxBytes = 600
	// l0MaxEntries bounds the directory walk on very large vaults.
	l0MaxEntries = 50000
	l0MaxFolders = 10
	l0MaxHubs    = 4
)

var l0SkipDirs = map[string]bool{".git": true, ".curator": true, "private": true, "archive": true, "archivio": true, "bin": true, "node_modules": true, ".obsidian": true, ".trash": true}

// hubStems are note names treated as navigation hubs.
var hubStems = map[string]bool{"index": true, "readme": true, "home": true, "moc": true, "soul": true}

type l0Vault struct {
	name    string
	total   int
	folders map[string]int
	hubs    []string
}

// L0VaultMap renders the L0 map for the vaults active in cwd ("" when there are none).
func L0VaultMap(cfg *config.Config, cwd string) string {
	if cfg == nil {
		return ""
	}
	active := scope.Resolve(cfg, cwd, "")
	if len(active) == 0 {
		return ""
	}
	var vaults []l0Vault
	for _, av := range active {
		root := config.ExpandHome(av.Config.Path)
		v := l0Vault{name: av.Name, folders: map[string]int{}}
		n := 0
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			n++
			if n > l0MaxEntries {
				return filepath.SkipAll
			}
			if d.IsDir() {
				if p != root && (l0SkipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
				return nil
			}
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if !av.AllowsPath(rel) {
				return nil
			}
			v.total++
			folder := ""
			if i := strings.IndexByte(rel, '/'); i > 0 {
				folder = rel[:i]
			}
			v.folders[folder]++
			stem := strings.ToLower(strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel)))
			if hubStems[stem] && strings.Count(rel, "/") <= 1 {
				v.hubs = append(v.hubs, rel)
			}
			return nil
		})
		if v.total > 0 {
			sort.Strings(v.hubs)
			vaults = append(vaults, v)
		}
	}
	if len(vaults) == 0 {
		return ""
	}
	sort.Slice(vaults, func(i, j int) bool { return vaults[i].name < vaults[j].name })

	var sb strings.Builder
	sb.WriteString("## Vault map (L0, memtwig)\n")
	for _, v := range vaults {
		line := renderL0Vault(v)
		if sb.Len()+len(line) > L0MapMaxBytes {
			break
		}
		sb.WriteString(line)
	}
	out := strings.TrimRight(sb.String(), "\n")
	if !strings.Contains(out, "\n") {
		return ""
	}
	return out
}

func renderL0Vault(v l0Vault) string {
	type fc struct {
		name string
		n    int
	}
	var fl []fc
	for name, n := range v.folders {
		fl = append(fl, fc{name, n})
	}
	// Largest folders first, then by name, so truncation keeps the most useful ones.
	sort.Slice(fl, func(i, j int) bool {
		if fl[i].n != fl[j].n {
			return fl[i].n > fl[j].n
		}
		return fl[i].name < fl[j].name
	})
	if len(fl) > l0MaxFolders {
		fl = fl[:l0MaxFolders]
	}
	sort.Slice(fl, func(i, j int) bool { return fl[i].name < fl[j].name })
	parts := make([]string, 0, len(fl))
	for _, f := range fl {
		name := f.name + "/"
		if f.name == "" {
			name = "(root)"
		}
		parts = append(parts, fmt.Sprintf("%s %d", name, f.n))
	}
	line := fmt.Sprintf("- %s (%d notes): %s\n", v.name, v.total, strings.Join(parts, ", "))
	if len(v.hubs) > 0 {
		hubs := v.hubs
		if len(hubs) > l0MaxHubs {
			hubs = hubs[:l0MaxHubs]
		}
		line += "  hubs: " + strings.Join(hubs, ", ") + "\n"
	}
	return line
}
