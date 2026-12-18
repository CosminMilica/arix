// Package detect finds the units of a repository from their manifests.
package detect

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/CosminMilica/arix/internal/config"
)

type Unit struct {
	Path string
	Lang string
}

var manifests = map[string]string{
	"go.mod":         "go",
	"Cargo.toml":     "rust",
	"pyproject.toml": "python",
	"package.json":   "node",
}

var skipDirs = map[string]bool{
	"node_modules": true, "vendor": true, "target": true, "dist": true, "build": true,
	"venv": true, "__pycache__": true, "testdata": true,
}

// Units lists one unit per manifest found under root, sorted by path and language. Members of a Cargo, npm or uv
// workspace belong to the workspace's unit. A unit in the config with a lang replaces what is found at its path, or at each path its glob matches.
func Units(root string, cfg *config.Config) ([]Unit, error) {
	type manifest struct {
		dir, lang string
		workspace bool
	}
	var all []manifest
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && (strings.HasPrefix(d.Name(), ".") || skipDirs[d.Name()] || ignored(rel, cfg.Ignore)) {
				return filepath.SkipDir
			}
			return nil
		}
		lang, ok := manifests[d.Name()]
		if !ok || ignored(path.Dir(rel), cfg.Ignore) {
			return nil
		}
		all = append(all, manifest{dir: path.Dir(rel), lang: lang, workspace: isWorkspace(p, lang)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	var units []Unit
	for _, m := range all {
		member := slices.ContainsFunc(all, func(ws manifest) bool {
			return ws.workspace && ws.lang == m.lang && ws.dir != m.dir && within(m.dir, ws.dir)
		})
		if !member {
			units = append(units, Unit{Path: m.dir, Lang: m.lang})
		}
	}
	for p, u := range cfg.Units {
		if u.Lang == "" {
			continue
		}
		if IsGlob(p) {
			for i := range units {
				if ok, _ := path.Match(p, units[i].Path); ok {
					units[i].Lang = u.Lang
				}
			}
			continue
		}
		units = slices.DeleteFunc(units, func(x Unit) bool { return x.Path == p })
		units = append(units, Unit{Path: p, Lang: u.Lang})
	}
	units = slices.CompactFunc(sortUnits(units), func(a, b Unit) bool { return a == b })
	return units, nil
}

func IsGlob(p string) bool {
	return strings.ContainsAny(p, "*?[")
}

func sortUnits(units []Unit) []Unit {
	slices.SortFunc(units, func(a, b Unit) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Lang, b.Lang)
	})
	return units
}

func ignored(rel string, globs []string) bool {
	for _, g := range globs {
		if ok, _ := path.Match(g, rel); ok {
			return true
		}
	}
	return false
}

func within(dir, ws string) bool {
	return ws == "." || dir == ws || strings.HasPrefix(dir, ws+"/")
}

func isWorkspace(manifest, lang string) bool {
	data, err := os.ReadFile(manifest)
	if err != nil {
		return false
	}
	switch lang {
	case "rust":
		return hasTOMLTable(string(data), "workspace")
	case "python":
		return hasTOMLTable(string(data), "tool.uv.workspace")
	case "node":
		var pkg struct {
			Workspaces json.RawMessage `json:"workspaces"`
		}
		return json.Unmarshal(data, &pkg) == nil && len(pkg.Workspaces) > 0 && string(pkg.Workspaces) != "null"
	}
	return false
}

func hasTOMLTable(doc, table string) bool {
	for line := range strings.Lines(doc) {
		if strings.TrimSpace(line) == "["+table+"]" {
			return true
		}
	}
	return false
}
