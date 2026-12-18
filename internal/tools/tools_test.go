package tools

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipped(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

type server struct {
	*httptest.Server
	hits atomic.Int32
}

func serve(t *testing.T, files map[string][]byte) *server {
	t.Helper()
	s := &server{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(s.Close)
	return s
}

func TestInstall(t *testing.T) {
	tgz := tarGz(t, map[string]string{"x-1.0-linux-x64/x": "binary-x", "x-1.0-linux-x64/README": "r"})
	zp := zipped(t, map[string]string{"bin/y": "binary-y"})
	raw := []byte("binary-z")
	srv := serve(t, map[string][]byte{
		"/x/1.0/x-1.0-linux-x64.tar.gz": tgz,
		"/y.zip":                        zp,
		"/z":                            raw,
	})
	lock := &Lock{Tools: map[string]*Tool{
		"x": {Version: "1.0", URL: srv.URL + "/x/{version}/x-{version}-{os}-{arch}.tar.gz", Path: "x-{version}-{os}-{arch}/x",
			Arch: map[string]string{"amd64": "x64"}, SHA256: map[string]string{"linux/amd64": sum(tgz)}},
		"y": {Version: "2", URL: srv.URL + "/y.zip", Path: "bin/y", SHA256: map[string]string{"linux/amd64": sum(zp)}},
		"z": {Version: "3", URL: srv.URL + "/z", SHA256: map[string]string{"linux/amd64": sum(raw)}},
	}}
	in := &Installer{Lock: lock, CacheDir: t.TempDir(), Platform: "linux/amd64"}
	bin := t.TempDir()
	for name, want := range map[string]string{"x": "binary-x", "y": "binary-y", "z": "binary-z"} {
		p, err := in.Install(name, bin)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if p != filepath.Join(bin, name) {
			t.Fatalf("%s: path %s", name, p)
		}
		got, err := os.ReadFile(p)
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q, %v", name, got, err)
		}
		st, err := os.Stat(p)
		if err != nil || st.Mode().Perm()&0o111 == 0 {
			t.Fatalf("%s: not executable: %v", name, err)
		}
	}
	before := srv.hits.Load()
	if _, err := in.Install("x", bin); err != nil {
		t.Fatal(err)
	}
	if srv.hits.Load() != before {
		t.Fatal("second install downloaded again instead of using the cache")
	}
}

func TestInstallRejects(t *testing.T) {
	tgz := tarGz(t, map[string]string{"x": "binary"})
	srv := serve(t, map[string][]byte{"/x.tar.gz": tgz})
	cases := map[string]struct {
		tool *Tool
		want string
	}{
		"sha mismatch":   {&Tool{Version: "1", URL: srv.URL + "/x.tar.gz", Path: "x", SHA256: map[string]string{"linux/amd64": strings.Repeat("0", 64)}}, "tools.lock pins"},
		"no platform":    {&Tool{Version: "1", URL: srv.URL + "/x.tar.gz", Path: "x", SHA256: map[string]string{"darwin/arm64": sum(tgz)}}, "no sha256 for linux/amd64"},
		"missing entry":  {&Tool{Version: "1", URL: srv.URL + "/x.tar.gz", Path: "other", SHA256: map[string]string{"linux/amd64": sum(tgz)}}, "is not in"},
		"404":            {&Tool{Version: "1", URL: srv.URL + "/nope.tar.gz", Path: "x", SHA256: map[string]string{"linux/amd64": sum(tgz)}}, "404"},
		"unknown format": {&Tool{Version: "1", URL: srv.URL + "/x.tar.gz?.rar", Path: "x", SHA256: map[string]string{"linux/amd64": sum(tgz)}}, "unsupported"},
	}
	for name, c := range cases {
		cache := t.TempDir()
		in := &Installer{Lock: &Lock{Tools: map[string]*Tool{"x": c.tool}}, CacheDir: cache, Platform: "linux/amd64"}
		_, err := in.Install("x", t.TempDir())
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want %q", name, err, c.want)
		}
		if _, err := os.Stat(filepath.Join(cache, "tools", "x", "1", "linux-amd64", "x")); err == nil {
			t.Errorf("%s: a rejected download was cached", name)
		}
	}
	if _, err := (&Installer{Lock: &Lock{}}).Install("nope", t.TempDir()); err == nil {
		t.Error("unknown tool: want an error")
	}
}

func TestPin(t *testing.T) {
	a := tarGz(t, map[string]string{"x-linux": "a"})
	b := tarGz(t, map[string]string{"x-darwin": "b"})
	srv := serve(t, map[string][]byte{"/linux.tar.gz": a, "/darwin.tar.gz": b})
	lock := &Lock{Tools: map[string]*Tool{"x": {Version: "1", URL: srv.URL + "/{os}.tar.gz", Path: "x-{os}"}}}
	in := &Installer{Lock: lock}
	if err := in.Pin("x", []string{"linux/amd64", "darwin/arm64"}); err != nil {
		t.Fatal(err)
	}
	if lock.Tools["x"].SHA256["linux/amd64"] != sum(a) || lock.Tools["x"].SHA256["darwin/arm64"] != sum(b) {
		t.Fatalf("sums: %v", lock.Tools["x"].SHA256)
	}
	out, err := lock.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseLock(out)
	if err != nil || again.Tools["x"].SHA256["linux/amd64"] != sum(a) {
		t.Fatalf("round trip: %v", err)
	}
	lock.Tools["x"].Path = "missing"
	if err := in.Pin("x", []string{"linux/amd64"}); err == nil {
		t.Fatal("pin of an archive without the binary: want an error")
	}
}

func TestParseLock(t *testing.T) {
	if _, err := ParseLock([]byte("tools:\n  x: {version: '1', url: u, sha256: {linux/amd64: ABC}}\n")); err == nil {
		t.Error("bad sha256: want an error")
	}
	if _, err := ParseLock([]byte("tools:\n  x: {version: '1'}\n")); err == nil {
		t.Error("missing url: want an error")
	}
	if _, err := ParseLock([]byte("tools:\n  x: {version: '1', url: u, extra: 1}\n")); err == nil {
		t.Error("unknown field: want an error")
	}
}

func TestInstallZstdAndPlatformArch(t *testing.T) {
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: "w", Mode: 0o755, Size: 8, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("binary-w")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	tzst := buf.Bytes()
	srv := serve(t, map[string][]byte{"/w-Linux-aarch64.tar.zst": tzst, "/w-Darwin-arm64.tar.zst": tzst})
	tool := &Tool{Version: "1", URL: srv.URL + "/w-{os}-{arch}.tar.zst", Path: "w",
		OS:     map[string]string{"linux": "Linux", "darwin": "Darwin"},
		Arch:   map[string]string{"arm64": "arm64", "linux/arm64": "aarch64"},
		SHA256: map[string]string{"linux/arm64": sum(tzst), "darwin/arm64": sum(tzst)}}
	for _, platform := range []string{"linux/arm64", "darwin/arm64"} {
		in := &Installer{Lock: &Lock{Tools: map[string]*Tool{"w": tool}}, CacheDir: t.TempDir(), Platform: platform}
		p, err := in.Install("w", t.TempDir())
		if err != nil {
			t.Fatalf("%s: %v", platform, err)
		}
		if got, err := os.ReadFile(p); err != nil || string(got) != "binary-w" {
			t.Fatalf("%s: %q, %v", platform, got, err)
		}
	}
}
