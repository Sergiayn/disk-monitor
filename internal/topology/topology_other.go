//go:build !windows

package topology

import "errors"

// Discover is only supported on Windows.
func Discover() (*Topology, error) {
	return nil, errors.New("disk topology discovery is only supported on Windows")
}
