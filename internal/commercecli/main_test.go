package commercecli

import (
	"context"
	"strings"
	"testing"
)

func TestNoUnscopedCollection(t *testing.T) {
	for _, args := range [][]string{nil, {"-store", "a"}, {"-account", "ok", "-domain", "shop.example", "-store", "a", "-directory", t.TempDir()}} {
		if err := run(context.Background(), args, strings.NewReader("fixture")); err == nil || strings.Contains(err.Error(), "fixture") {
			t.Fatal("unsafe config")
		}
	}
}
