package deploycmd

import (
	"context"
	"errors"
	"net/url"
	"strings"
)

// List returns the active tracked sources visible to the operator. Omit
// repository credentials and internal metadata even for an instance owner.
func List(ctx context.Context, c Call) (map[string]any, error) {
	rows, err := c(ctx, "query packagesTrackingRepos", nil)
	if err != nil {
		return nil, err
	}
	entries := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, map[string]any{"packageId": col(row, "id"), "name": col(row, "name"), "autoDeploy": row["autoDeploy"] == true})
	}
	return map[string]any{"packages": entries}, nil
}

func Track(ctx context.Context, c Call, id string, enabled bool) (map[string]any, error) {
	pid := normalizeID(packageType, id)
	if pid == "" {
		return nil, errors.New("expected a package ID")
	}
	args := map[string]any{"packageId": pid, "autoDeploy": enabled}
	if _, err := single(ctx, c, "builtin packageSetAutoDeploy", args); err != nil {
		return nil, err
	}
	row, err := single(ctx, c, "query packageById", map[string]any{"packageId": pid})
	if err != nil {
		return nil, err
	}
	if normalizeID(packageType, col(row, "id")) != pid || row["autoDeploy"] != enabled {
		return nil, errors.New("source tracking was not confirmed")
	}
	return args, nil
}

func Sandbox(ctx context.Context, c Call, id string) (map[string]any, error) {
	sid := normalizeID(siteType, id)
	if sid == "" {
		return nil, errors.New("expected a site ID")
	}
	row, err := single(ctx, c, "builtin sitePreviewOpen", map[string]any{"siteId": sid})
	if err != nil {
		return nil, err
	}
	raw := col(row, "url")
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(u.Host, "test--") || !strings.Contains(u.Host, ".") || u.Hostname() != u.Host || raw != "https://"+u.Host+"/" || col(row, "hostname") != u.Host || normalizeID(siteType, col(row, "siteId")) != sid {
		return nil, errors.New("unexpected sandbox address")
	}
	return map[string]any{"url": raw, "siteId": sid}, nil
}
