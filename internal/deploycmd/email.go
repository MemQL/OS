package deploycmd

import (
	"context"
	"errors"
)

// EmailConnection connects the instance to its Azure Communication Services
// resource. The instance checks the endpoint and the access key with one
// request that sends no mail, then seals both. Only the connection's builtin
// receives the key, and no result or error repeats it: the result names the
// endpoint and the key's fingerprint, and each refusal is a fixed error.
func EmailConnection(ctx context.Context, c Call, endpoint, accessKey string) (map[string]any, error) {
	row, err := single(ctx, c, "builtin emailSetConnection", map[string]any{"endpoint": endpoint, "accessKey": accessKey})
	if err != nil {
		return nil, err
	}
	switch col(row, "reason") {
	case "ok":
		return map[string]any{"endpoint": col(row, "endpoint"), "status": "connected", "fingerprint": col(row, "fingerprint")}, nil
	case "endpoint_invalid":
		return nil, errors.New("the endpoint must be https://RESOURCE.communication.azure.com, with no port, path or query")
	case "access_key_invalid":
		return nil, errors.New("MEMQL_ACS_ACCESS_KEY must hold one of the resource's access keys, as Azure shows it")
	case "connection_refused":
		return nil, errors.New("the resource refused the access key, or did not answer; nothing was stored")
	case "secret_name_ambiguous":
		return nil, errors.New("the instance holds more than one secret under one of the connection's names; nothing was stored")
	default:
		return nil, errors.New("the email connection was refused")
	}
}
