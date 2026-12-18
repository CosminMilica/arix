package release

import (
	"strings"
	"testing"
)

func TestCreateValidates(t *testing.T) {
	if err := Create(t.TempDir(), "v1.0.0", "abc", nil); err == nil || !strings.Contains(err.Error(), "X.Y.Z") {
		t.Fatalf("bad version: %v", err)
	}
	if err := Create(t.TempDir(), "1.0.0", "", nil); err == nil || !strings.Contains(err.Error(), "target") {
		t.Fatalf("no target: %v", err)
	}
}
