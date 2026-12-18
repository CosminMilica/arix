// Package tools installs the binaries pinned in tools.lock, each checked against its sha256.
package tools

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/klauspost/compress/zstd"
	"go.yaml.in/yaml/v3"
)

var DefaultPlatforms = []string{"darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64"}

const maxDownload = 1 << 30

type Lock struct {
	Tools map[string]*Tool `yaml:"tools"`
}

type Tool struct {
	Version string `yaml:"version"`
	// URL and Path may use {version}, {os} and {arch}; Path is the binary inside the archive, empty for a bare binary.
	// OS and Arch rename the Go names; an Arch key may also be a whole platform, os/arch.
	URL  string            `yaml:"url"`
	Path string            `yaml:"path,omitempty"`
	OS   map[string]string `yaml:"os,omitempty"`
	Arch map[string]string `yaml:"arch,omitempty"`
	// Platforms the tool is built for, when not every one of DefaultPlatforms.
	Platforms []string          `yaml:"platforms,omitempty"`
	SHA256    map[string]string `yaml:"sha256"`
}

// Built lists the platforms the tool is released for.
func (t *Tool) Built() []string {
	if len(t.Platforms) > 0 {
		return t.Platforms
	}
	return DefaultPlatforms
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

func ParseLock(data []byte) (*Lock, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var l Lock
	if err := dec.Decode(&l); err != nil {
		return nil, fmt.Errorf("tools.lock: %w", err)
	}
	var errs []error
	for name, t := range l.Tools {
		if t == nil || t.Version == "" || t.URL == "" {
			errs = append(errs, fmt.Errorf("tools.lock: %s needs version and url", name))
			continue
		}
		for platform, sum := range t.SHA256 {
			if !sha256Hex.MatchString(sum) {
				errs = append(errs, fmt.Errorf("tools.lock: %s %s: sha256 must be 64 lowercase hex characters", name, platform))
			}
		}
	}
	return &l, errors.Join(errs...)
}

func (l *Lock) Names() []string {
	return slices.Sorted(maps.Keys(l.Tools))
}

func (l *Lock) Get(name string) (*Tool, error) {
	t, ok := l.Tools[name]
	if !ok {
		return nil, fmt.Errorf("%s is not in tools.lock (known: %s)", name, strings.Join(l.Names(), ", "))
	}
	return t, nil
}

func HostPlatform() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}

func (t *Tool) expand(s, platform string) string {
	goos, goarch, _ := strings.Cut(platform, "/")
	if v, ok := t.OS[goos]; ok {
		goos = v
	}
	if v, ok := t.Arch[platform]; ok {
		goarch = v
	} else if v, ok := t.Arch[goarch]; ok {
		goarch = v
	}
	return strings.NewReplacer("{version}", t.Version, "{os}", goos, "{arch}", goarch).Replace(s)
}

func (t *Tool) URLFor(platform string) string {
	return t.expand(t.URL, platform)
}

func (t *Tool) binaryName(name string) string {
	if t.Path == "" {
		return name
	}
	return path.Base(t.Path)
}

type Installer struct {
	Lock     *Lock
	CacheDir string
	Client   *http.Client
	Platform string
}

func DefaultCacheDir() (string, error) {
	if dir := os.Getenv("ARIX_CACHE"); dir != "" {
		return dir, nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "arix"), nil
}

// Install puts name's binary in the cache, unless it is there already, links it into binDir and returns its path there.
func (in *Installer) Install(name, binDir string) (string, error) {
	t, err := in.Lock.Get(name)
	if err != nil {
		return "", err
	}
	platform := in.Platform
	if platform == "" {
		platform = HostPlatform()
	}
	if !slices.Contains(t.Built(), platform) {
		return "", fmt.Errorf("%s is only released for %s", name, strings.Join(t.Built(), ", "))
	}
	want, ok := t.SHA256[platform]
	if !ok {
		return "", fmt.Errorf("%s %s has no sha256 for %s in tools.lock", name, t.Version, platform)
	}
	dir := filepath.Join(in.CacheDir, "tools", name, t.Version, strings.ReplaceAll(platform, "/", "-"))
	cached := filepath.Join(dir, t.binaryName(name))
	if _, err := os.Stat(cached); errors.Is(err, os.ErrNotExist) {
		if err := in.fetch(t, name, platform, want, dir, cached); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return "", err
	}
	link := filepath.Join(binDir, t.binaryName(name))
	if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.Symlink(cached, link); err != nil {
		return "", err
	}
	return link, nil
}

func (in *Installer) fetch(t *Tool, name, platform, want, dir, dest string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	url := t.URLFor(platform)
	archive, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	got, err := download(in.client(), url, archive)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if got != want {
		return fmt.Errorf("%s %s: sha256 of %s is %s, tools.lock pins %s", name, t.Version, url, got, want)
	}
	tmp, err := os.CreateTemp(dir, ".binary-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := extract(archive, url, t.expand(t.Path, platform), tmp); err != nil {
		tmp.Close()
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

func (in *Installer) client() *http.Client {
	if in.Client != nil {
		return in.Client
	}
	return http.DefaultClient
}

func download(client *http.Client, url string, w io.Writer) (string, error) {
	resp, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return "", fmt.Errorf("GET %s: %w", url, err)
	}
	if n > maxDownload {
		return "", fmt.Errorf("GET %s: larger than %d bytes", url, maxDownload)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extract copies the archive entry at inner, or the whole file when inner is empty, to w.
func extract(f *os.File, url, inner string, w io.Writer) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	switch {
	case inner == "":
		_, err := io.Copy(w, f)
		return err
	case strings.HasSuffix(url, ".tar.gz") || strings.HasSuffix(url, ".tgz"):
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gz.Close()
		return fromTar(tar.NewReader(gz), url, inner, w)
	case strings.HasSuffix(url, ".tar.zst"):
		zr, err := zstd.NewReader(f)
		if err != nil {
			return err
		}
		defer zr.Close()
		return fromTar(tar.NewReader(zr), url, inner, w)
	case strings.HasSuffix(url, ".zip"):
		st, err := f.Stat()
		if err != nil {
			return err
		}
		zr, err := zip.NewReader(f, st.Size())
		if err != nil {
			return err
		}
		for _, zf := range zr.File {
			if path.Clean(zf.Name) == inner && zf.Mode().IsRegular() {
				rc, err := zf.Open()
				if err != nil {
					return err
				}
				defer rc.Close()
				_, err = io.Copy(w, rc)
				return err
			}
		}
		return fmt.Errorf("%s is not in %s", inner, url)
	}
	return fmt.Errorf("%s: unsupported archive (want .tar.gz, .tgz, .tar.zst or .zip)", url)
}

func fromTar(tr *tar.Reader, url, inner string, w io.Writer) error {
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%s is not in %s", inner, url)
		}
		if err != nil {
			return err
		}
		if path.Clean(hdr.Name) == inner && hdr.Typeflag == tar.TypeReg {
			_, err := io.Copy(w, tr)
			return err
		}
	}
}

// Pin downloads name for each platform, by default every platform it is built for, and records the
// sha256 of each download in the lock.
func (in *Installer) Pin(name string, platforms []string) error {
	t, err := in.Lock.Get(name)
	if err != nil {
		return err
	}
	if len(platforms) == 0 {
		platforms = t.Built()
	}
	sums := map[string]string{}
	for _, platform := range platforms {
		sum, err := in.pinOne(t, platform)
		if err != nil {
			return fmt.Errorf("%s %s: %w", name, platform, err)
		}
		sums[platform] = sum
	}
	t.SHA256 = sums
	return nil
}

func (in *Installer) pinOne(t *Tool, platform string) (string, error) {
	f, err := os.CreateTemp("", "arix-pin-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	url := t.URLFor(platform)
	sum, err := download(in.client(), url, f)
	if err != nil {
		return "", err
	}
	if err := extract(f, url, t.expand(t.Path, platform), io.Discard); err != nil {
		return "", err
	}
	return sum, nil
}

func (l *Lock) Marshal() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("# Tools arix installs, pinned by version and sha256 per platform. Update with `arix tools pin <name>`.\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(l); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}
