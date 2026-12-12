package build

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/MemQL/OS/deployables/packages"
)

var limits = packages.Limits{MaxSourceBytes: packages.DefaultMaxSourceBytes, MaxFileBytes: packages.DefaultMaxFileBytes, MaxFileCount: packages.DefaultMaxFileCount}

func relative(name string) bool {
	return fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00")
}

func eachFile(ctx context.Context, tree fs.FS, visit func(string, fs.FileMode, int64, io.Reader) error) error {
	var count int
	var total int64
	return fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !relative(name) {
			return fmt.Errorf("invalid source path %q", name)
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("source entry %q must be a regular file", name)
		}
		size := info.Size()
		count++
		if count > limits.MaxFileCount || size < 0 || size > limits.MaxFileBytes || size > limits.MaxSourceBytes-total {
			return errors.New("build file limits exceeded")
		}
		total += size
		f, err := tree.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		return visit(name, info.Mode().Perm(), size, io.LimitReader(f, size))
	})
}

func pack(ctx context.Context, dst io.Writer, tree fs.FS) error {
	gz := gzip.NewWriter(dst)
	tw := tar.NewWriter(gz)
	err := eachFile(ctx, tree, func(name string, mode fs.FileMode, size int64, src io.Reader) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: int64(mode), Size: size, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err := io.CopyN(tw, src, size)
		return err
	})
	return errors.Join(err, tw.Close(), gz.Close())
}

func readFiles(ctx context.Context, tree fs.FS) (map[string][]byte, error) {
	result := make(map[string][]byte)
	err := eachFile(ctx, tree, func(name string, _ fs.FileMode, size int64, src io.Reader) error {
		data, err := io.ReadAll(src)
		if err != nil {
			return err
		}
		if int64(len(data)) != size {
			return io.ErrUnexpectedEOF
		}
		result[name] = data
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// readArchive accepts only regular files under the archive root. Directory entries
// count against the transport budget too, before any filesystem operation.
func readArchive(src io.Reader, l packages.Limits, visit func(string, fs.FileMode, int64, io.Reader) error) error {
	gz, err := gzip.NewReader(src)
	if err != nil {
		return err
	}
	defer gz.Close()
	// Account for headers, padding and GNU/PAX metadata as well as file bodies.
	expanded := &io.LimitedReader{R: gz, N: l.MaxSourceBytes + int64(l.MaxFileCount+3)*4096}
	tr := tar.NewReader(expanded)
	seen := map[string]bool{}
	var total int64
	files := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
			if name == "" || name == "." {
				continue
			}
		}
		if !relative(name) || name == "." || seen[name] {
			return fmt.Errorf("invalid or repeated build entry %q", h.Name)
		}
		seen[name] = true
		if len(seen) > l.MaxFileCount*2+1 {
			return errors.New("build archive has too many entries")
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA {
			return errors.New("build archive contains a nonregular entry")
		}
		files++
		if files > l.MaxFileCount || h.Size < 0 || h.Size > l.MaxFileBytes || h.Size > l.MaxSourceBytes-total {
			return errors.New("build archive exceeds its file limits")
		}
		total += h.Size
		if err := visit(name, fs.FileMode(h.Mode)&0777, h.Size, tr); err != nil {
			return err
		}
	}
	// Consume the gzip trailer so a truncated transfer cannot pass as a bundle.
	_, err = io.Copy(io.Discard, expanded)
	if expanded.N == 0 {
		return errors.New("build archive exceeds its transport limit")
	}
	return err
}

func unpack(src io.Reader, l packages.Limits) (map[string][]byte, error) {
	out := map[string][]byte{}
	err := readArchive(src, l, func(name string, _ fs.FileMode, size int64, r io.Reader) error {
		data := new(bytes.Buffer)
		if _, err := io.CopyN(data, r, size); err != nil {
			return err
		}
		out[name] = data.Bytes()
		return nil
	})
	if err != nil {
		return nil, err
	}
	for name := range out {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if _, file := out[parent]; file {
				return nil, errors.New("build output uses one path as a file and directory")
			}
		}
	}
	return out, nil
}

func extract(src io.Reader, root *os.Root) error {
	return readArchive(src, limits, func(name string, mode fs.FileMode, size int64, r io.Reader) error {
		if err := root.MkdirAll(path.Dir(name), 0700); err != nil {
			return err
		}
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|mode&0100)
		if err != nil {
			return err
		}
		_, err = io.CopyN(f, r, size)
		return errors.Join(err, f.Close())
	})
}
