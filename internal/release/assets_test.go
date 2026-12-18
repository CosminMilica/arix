package release

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, c := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCollect(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"dist/agent-linux-amd64":         "a",
		"dist/agent-linux-arm64":         "b",
		".arix-images/sbom/x-amd64.json": "c",
	})
	out := filepath.Join(t.TempDir(), "release")
	names, err := Collect(root, []string{"dist/*", ".arix-images/sbom/*.json", "missing/*"}, out)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"agent-linux-amd64", "agent-linux-arm64", "x-amd64.json"}; !slices.Equal(names, want) {
		t.Fatalf("names %v, want %v", names, want)
	}
	sums, err := os.ReadFile(filepath.Join(out, Checksums))
	if err != nil {
		t.Fatal(err)
	}
	want := "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb  agent-linux-amd64\n"
	if !strings.HasPrefix(string(sums), want) || strings.Count(string(sums), "\n") != 3 {
		t.Errorf("checksums:\n%s", sums)
	}
	if got, _ := os.ReadFile(filepath.Join(out, "x-amd64.json")); string(got) != "c" {
		t.Errorf("copied %q", got)
	}
}

func TestCollectNothingOrClash(t *testing.T) {
	root := t.TempDir()
	names, err := Collect(root, []string{"dist/*"}, filepath.Join(t.TempDir(), "r"))
	if err != nil || names != nil {
		t.Errorf("no assets: %v, %v", names, err)
	}
	write(t, root, map[string]string{"a/tool": "1", "b/tool": "2"})
	if _, err := Collect(root, []string{"*/tool"}, filepath.Join(t.TempDir(), "r")); err == nil || !strings.Contains(err.Error(), "two assets are named tool") {
		t.Errorf("clash: %v", err)
	}
}
