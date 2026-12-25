//go:build !darwin || !arm64 || !cgo

package host

func inspectPlatform() (Info, error)                                { return Info{}, errUnsupported }
func platformKey(string, keyAction, string, []byte) ([]byte, error) { return nil, errUnsupported }
func platformAgent() (agent, error)                                 { return agent{}, errUnsupported }
