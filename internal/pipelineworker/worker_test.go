package pipelineworker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrivateConfiguration(t *testing.T) {
	dir := t.TempDir()
	values := map[string]string{"account": "v1:accounts:account:one", "owner": "v1:identity:user:one", "package": "v1:deployables:package:one", "host": "database.svc", "user": "queue", "database": "instance", "password": "fixture"}
	for key, v := range values {
		if os.WriteFile(filepath.Join(dir, key), []byte(v), 0600) != nil {
			t.Fatal("fixture")
		}
	}
	if _, err := load(dir); err != nil {
		t.Fatal("valid worker configuration")
	}
	for key, v := range values {
		if os.WriteFile(filepath.Join(dir, key), []byte(v+"\n../invalid"), 0600) != nil {
			t.Fatal("fixture")
		}
		if _, err := load(dir); err == nil || strings.Contains(err.Error(), v) {
			t.Fatal("invalid configuration accepted or disclosed")
		}
		if os.WriteFile(filepath.Join(dir, key), []byte(v), 0600) != nil {
			t.Fatal("fixture")
		}
	}
	if _, err := load(t.TempDir()); err == nil {
		t.Fatal("accepted missing scope")
	}
}
