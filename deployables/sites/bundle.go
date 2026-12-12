// Package sites publishes and serves versioned site files.
package sites

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/OS/deployables/packages"
)

const SiteConcept = "v1:deployables:site"

var segment = regexp.MustCompile("^[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9_-])?$")

func siteSegment(id string) string { return strings.TrimPrefix(id, SiteConcept+":") }

// BundlePrefix accepts only a version belonging to this site, on both writes and reads.
func BundlePrefix(id, ref string) (string, bool) {
	bare := siteSegment(id)
	key, ok := strings.CutPrefix(ref, "blob://")
	parts := strings.Split(strings.TrimSuffix(key, "/"), "/")
	if !ok || !segment.MatchString(bare) || len(parts) != 3 || parts[0] != "sites" || (parts[1] != bare && parts[1] != SiteConcept+":"+bare) || !segment.MatchString(parts[2]) {
		return "", false
	}
	return strings.Join(parts, "/") + "/", true
}

type ImmutableFiles interface {
	PutImmutable(context.Context, string, []byte) error
}

// UploadBundle returns a reference only after every file of the version is durable.
func UploadBundle(ctx context.Context, store ImmutableFiles, siteID string, files map[string][]byte) (string, error) {
	bare := siteSegment(siteID)
	if !segment.MatchString(bare) {
		return "", fmt.Errorf("invalid site identifier")
	}
	if _, ok := files["index.html"]; !ok {
		return "", fmt.Errorf("site bundle requires index.html")
	}
	if len(files) > packages.DefaultMaxFileCount {
		return "", fmt.Errorf("site bundle exceeds the file count limit")
	}
	names := make([]string, 0, len(files))
	var total int64
	for name, data := range files {
		size := int64(len(data))
		if !filestore.ValidKey(name) || size > packages.DefaultMaxFileBytes || size > packages.DefaultMaxSourceBytes-total {
			return "", fmt.Errorf("invalid bundle file or size")
		}
		total += size
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		fmt.Fprintf(h, "%s\x00%d\x00", name, len(files[name]))
		h.Write(files[name])
	}
	prefix := "sites/" + bare + "/v" + hex.EncodeToString(h.Sum(nil)) + "/"
	for _, name := range names {
		if err := store.PutImmutable(ctx, prefix+name, files[name]); err != nil {
			return "", fmt.Errorf("store bundle file: %w", err)
		}
	}
	return "blob://" + prefix, nil
}
