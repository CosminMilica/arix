package release

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Checksums is the file of the sha256 of every asset, which the release signs and attests.
const Checksums = "checksums.txt"

// Collect copies the files matching globs, relative to root, flat into out and writes their checksums
// there. It returns the asset names, without the checksums; none means nothing to attach.
func Collect(root string, globs []string, out string) ([]string, error) {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, err
	}
	from := map[string]string{}
	for _, g := range globs {
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(g)))
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			st, err := os.Stat(m)
			if err != nil {
				return nil, err
			}
			if !st.Mode().IsRegular() {
				continue
			}
			name := filepath.Base(m)
			if prev, ok := from[name]; ok && prev != m {
				return nil, fmt.Errorf("two assets are named %s: %s and %s", name, prev, m)
			}
			from[name] = m
		}
	}
	names := make([]string, 0, len(from))
	for n := range from {
		names = append(names, n)
	}
	slices.Sort(names)
	if len(names) == 0 {
		return nil, nil
	}
	var sums strings.Builder
	for _, n := range names {
		sum, err := copyFile(from[n], filepath.Join(out, n))
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&sums, "%s  %s\n", sum, n)
	}
	return names, os.WriteFile(filepath.Join(out, Checksums), []byte(sums.String()), 0o644)
}

func copyFile(src, dst string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
		out.Close()
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), out.Close()
}
