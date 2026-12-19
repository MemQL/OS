package health

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestDurableCrashRecovery(t *testing.T) {
	root := t.TempDir()
	saved := map[string]Hour{}
	offline := true
	save := func(ctx context.Context, writer string, k Key, h Hour) error {
		if offline {
			return errors.New("database offline")
		}
		if k.Account != "self" || k.Site != "shop" || k.At.Location() != time.UTC {
			t.Fatal("wrong scope")
		}
		if saved[writer].Requests < h.Requests {
			saved[writer] = h
		}
		return nil
	}
	c, err := Durable(root, "first", save)
	if err != nil {
		t.Fatal(err)
	}
	c.Observe("self", "shop", 200, 4, time.Millisecond)
	c.Observe("self", "shop", 404, 5, 2*time.Millisecond)
	if len(saved) != 0 {
		t.Fatal("offline")
	}
	// Deliberately leave the previous collector behind without a final flush.
	other, err := Durable(root, "second", save)
	if err != nil {
		t.Fatal(err)
	}
	other.flush(context.Background(), time.Now())
	offline = false
	other.flush(context.Background(), time.Now())
	other.Observe("self", "shop", 503, 1, time.Millisecond)
	if saved["first"].Requests != 2 || saved["first"].Bytes != 9 || saved["first"].Missing != 1 || saved["second"].Errors != 1 {
		t.Fatalf("wrong recovery %v", saved)
	}
	other.flush(context.Background(), time.Now())
	if files, _ := filepath.Glob(filepath.Join(root, "*.pending")); len(files) != 0 {
		t.Fatal("acknowledged work stayed pending")
	}
	if err := os.WriteFile(filepath.Join(root, "bad.pending"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	other.flush(context.Background(), time.Now())
	if len(saved) != 2 {
		t.Fatal("corrupt data replayed")
	}
}
func TestConcurrentDurableWrites(t *testing.T) {
	var mu sync.Mutex
	var count int64
	c, err := Durable(t.TempDir(), "id", func(_ context.Context, _ string, _ Key, h Hour) error {
		mu.Lock()
		defer mu.Unlock()
		count = max(h.Requests, count)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 80; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); c.Observe("self", "shop", 200, 1, 0) }()
	}
	wg.Wait()
	if count != 80 {
		t.Fatal(count)
	}
}
