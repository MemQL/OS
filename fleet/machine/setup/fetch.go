package setup

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

// What keeps something from being fetched that the person can do something about.
// Everything else is trouble.
var (
	ErrOffline = errors.New("the download does not get through")
	ErrDisk    = errors.New("there is too little free space")
	errOther   = errors.New("the file is not the one that was expected")
)

// refused is a server's no to a file. Asking again does not change it, unless the
// server only has too much to do.
type refused struct {
	name string
	code int
}

func (r refused) Error() string { return fmt.Sprintf("%s answered %d", r.name, r.code) }
func (r refused) forGood() bool {
	return r.code >= 400 && r.code < 500 && r.code != http.StatusRequestTimeout && r.code != http.StatusTooEarly && r.code != http.StatusTooManyRequests
}

// line are the words with which other programs say that their line to the internet is
// down. Ours may be up all the same: they can have a proxy of their own.
var line = regexp.MustCompile(`(?i)dial tcp|no such host|server misbehaving|proxyconnect|connection (refused|reset|timed out|closed|lost)|i/o timeout|handshake timeout|deadline exceeded|unexpected EOF|max retries exceeded|network is (unreachable|down)|no route to host|wsarecv|wsasend`)

// file is one that is fetched: where it is, and what it has to be. A file whose
// maker signs it instead has no sum here, and is checked by its signature.
type file struct {
	url  string
	sum  string // SHA-256
	size int64  // about, for a sum of several
}

// fetcher gets files. A download that breaks off goes on where it stopped, also
// after a restart.
type fetcher struct {
	http  *http.Client
	pause time.Duration // before the first try again
	tries int
}

func aFetcher() fetcher {
	return fetcher{pause: 2 * time.Second, tries: 6, http: &http.Client{Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 20 * time.Second, ResponseHeaderTimeout: 60 * time.Second, DisableCompression: true,
	}}}
}

// fetch puts the file at to. done is told how many bytes are there, now and then.
func (f fetcher) fetch(ctx context.Context, from file, to string, done func(int64)) error {
	if from.sum != "" && sumOf(to) == from.sum {
		done(from.size)
		return nil
	}
	part := to + ".part"
	if from.sum == "" {
		// Under the same address there may be a newer one by now.
		_ = os.Remove(part)
	}
	pause := f.pause
	for try := 1; ; try++ {
		before := sizeOf(part)
		err := f.resume(ctx, from.url, part, done)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if noSpace(err) {
			return ErrDisk
		}
		if no := (refused{}); errors.As(err, &no) && no.forGood() {
			return fmt.Errorf("%w: %w", errOther, err)
		}
		// As long as something arrives it is worth going on.
		if sizeOf(part) > before {
			try, pause = 1, f.pause
		}
		if try >= f.tries {
			return fmt.Errorf("%w: %w", ErrOffline, err)
		}
		if !wait(ctx, pause) {
			return ctx.Err()
		}
		pause = min(2*pause, time.Minute)
	}
	if from.sum != "" {
		if got := sumOf(part); got != from.sum {
			_ = os.Remove(part)
			return fmt.Errorf("%w: %s has the sum %s", errOther, path.Base(from.url), got)
		}
	}
	return os.Rename(part, to)
}

func (f fetcher) resume(ctx context.Context, url, part string, done func(int64)) error {
	out, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	have := sizeOf(part)
	// A line that delivers nothing for a minute is dead.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := time.AfterFunc(2*time.Minute, cancel)
	defer idle.Stop()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	res, err := f.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		// It begins again, whatever was asked for.
		if have > 0 {
			if err := out.Truncate(0); err != nil {
				return err
			}
			have = 0
		}
	case http.StatusPartialContent:
	case http.StatusRequestedRangeNotSatisfiable:
		return nil // everything is there, or it is another file, which its sum shows
	default:
		return refused{path.Base(url), res.StatusCode}
	}
	buffer := make([]byte, 1<<20)
	for {
		n, err := res.Body.Read(buffer)
		if n > 0 {
			idle.Reset(time.Minute)
			if _, err := out.Write(buffer[:n]); err != nil {
				return err
			}
			have += int64(n)
			done(have)
		}
		if err == io.EOF {
			return out.Close()
		}
		if err != nil {
			return err
		}
	}
}

// answers is whether a site says anything, whatever it is.
func (f fetcher) answers(ctx context.Context, site string) bool {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "HEAD", site, nil)
	if err != nil {
		return false
	}
	res, err := f.http.Do(req)
	if err != nil {
		return false
	}
	return res.Body.Close() == nil
}

func sizeOf(name string) int64 {
	info, err := os.Stat(name)
	if err != nil {
		return 0
	}
	return info.Size()
}

func sumOf(name string) string {
	f, err := os.Open(name)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func wait(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// unpack puts what is in an archive into a folder, and nothing outside of it.
func unpack(ctx context.Context, archive, name, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if strings.HasSuffix(name, ".zip") {
		return unzip(ctx, archive, root)
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	var plain io.Reader
	if strings.HasSuffix(name, ".zst") {
		z, err := zstd.NewReader(f)
		if err != nil {
			return err
		}
		defer z.Close()
		plain = z
	} else {
		z, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer z.Close()
		plain = z
	}
	files := tar.NewReader(plain)
	for ctx.Err() == nil {
		h, err := files.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch name := path.Clean(h.Name); h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0700)
		case tar.TypeReg:
			err = put(root, name, files, h.FileInfo().Mode())
		case tar.TypeSymlink:
			if !filepath.IsLocal(path.Join(path.Dir(name), h.Linkname)) || path.IsAbs(h.Linkname) {
				return fmt.Errorf("%s leads out of its folder", name)
			}
			if err = root.MkdirAll(path.Dir(name), 0700); err == nil {
				err = root.Symlink(h.Linkname, name)
			}
		}
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}

func unzip(ctx context.Context, archive string, root *os.Root) error {
	files, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer files.Close()
	for _, f := range files.File {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		name := path.Clean(strings.ReplaceAll(f.Name, `\`, "/"))
		if f.FileInfo().IsDir() {
			if err := root.MkdirAll(name, 0700); err != nil {
				return err
			}
			continue
		}
		from, err := f.Open()
		if err != nil {
			return err
		}
		err = put(root, name, from, f.Mode())
		from.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func put(root *os.Root, name string, from io.Reader, mode fs.FileMode) error {
	if err := root.MkdirAll(path.Dir(name), 0700); err != nil {
		return err
	}
	to, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|mode.Perm()&0100)
	if err != nil {
		return err
	}
	_, err = io.Copy(to, from)
	return errors.Join(err, to.Close())
}
