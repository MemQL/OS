//go:build !linux && !windows && (!darwin || !cgo)

package host

func inspectPlatform() (Info, error)                                { return Info{}, errUnsupported }
func platformKey(string, keyAction, string, []byte) ([]byte, error) { return nil, errUnsupported }
func platformLogin(string) (login, error)                           { return nil, errUnsupported }
func platformStay() string                                          { return "" }
