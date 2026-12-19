package health

import (
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"golang.org/x/text/language"
)

// TrustCountryProxies is configured only on the collecting node, before it
// serves traffic. The named peers must replace any client-supplied header.
func (s *Store) TrustCountryProxies(raw string) error {
	s.countryPeers = nil
	if raw == "" {
		return nil
	}
	var peers []netip.Prefix
	for _, text := range strings.Split(raw, ",") {
		p, err := netip.ParsePrefix(strings.TrimSpace(text))
		if err != nil || p.Bits() == 0 || p.Addr().Is4In6() || p != p.Masked() {
			return errors.New("invalid country proxy prefix")
		}
		peers = append(peers, p)
	}
	s.countryPeers = peers
	return nil
}
func (s Store) country(r *http.Request) string {
	if len(s.countryPeers) == 0 {
		return ""
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	values := r.Header.Values("X-MemQL-Visitor-Country")
	if len(values) != 1 || len(values[0]) != 2 {
		return ""
	}
	for _, p := range s.countryPeers {
		if !p.Contains(peer.Addr().Unmap()) {
			continue
		}
		region, err := language.ParseRegion(values[0])
		if err == nil && region.IsCountry() && region.String() == values[0] {
			return values[0]
		}
	}
	return ""
}
