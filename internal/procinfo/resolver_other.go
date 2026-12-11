//go:build !windows

package procinfo

func (r *Resolver) preloadSnapshot() {}

func queryPIDForThread(uint32) (uint32, bool) {
	return UnknownPID, false
}

func queryProcessName(uint32) (string, bool) {
	return "", false
}
