package commercecli

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	_ "time/tzdata" // A minimal node image may have no system time zone files.

	"github.com/MemQL/Engine/component/license"
)

// The reader runs in a separate container with no API session or database
// configuration. Only it mounts the app secret and writes the private volume.
func Worker() {
	dir := os.Getenv("MEMQL_COMMERCE_DIR")
	pin := os.Getenv("MEMQL_COMMERCE_DEVELOPMENT_STORE")
	settings, err := license.FromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err) // it names the setting alone
		os.Exit(1)
	}
	ctx := context.Background()
	may, _ := permitOf(settings, nil)
	for {
		time.Sleep(may.pass(ctx, os.Stderr, func() error { return refresh(ctx, nil, "/etc/commerce/credentials", dir, pin) }))
	}
}

func refresh(ctx context.Context, rt http.RoundTripper, path, dir, pin string) error {
	parts := strings.Split(pin, "/")
	if len(parts) != 3 {
		return invalid
	}
	if err := privateDir(dir); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return invalid
	}
	defer f.Close()
	return collect(ctx, rt, []string{"-client-credentials", "-account", parts[0], "-store", parts[1], "-domain", parts[2], "-directory", dir, "-development=true"}, f)
}

// privateDir makes dir, or checks that nobody but its owner can open it.
func privateDir(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
		return invalid
	}
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return invalid
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
		return invalid
	}
	return nil
}
