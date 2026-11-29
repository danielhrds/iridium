package preferences

import "errors"

type ProxyProfile string

const (
	ProxyBalanced   ProxyProfile = "balanced"
	ProxyResponsive ProxyProfile = "responsive"
)

type Proxy struct {
	Profile  ProxyProfile `json:"profile"`
	CacheGiB int32        `json:"cache_gib"`
}

func DefaultProxy() Proxy { return Proxy{Profile: ProxyBalanced, CacheGiB: 4} }
func (p Proxy) GOP() int {
	if p.Profile == ProxyResponsive {
		return 8
	}
	return 15
}
func (p Proxy) Validate() error {
	if p.Profile != ProxyBalanced && p.Profile != ProxyResponsive || p.CacheGiB <= 0 {
		return errors.New("invalid proxy profile or cache size")
	}
	return nil
}
