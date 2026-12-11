//go:build !windows

package uac

import "errors"

func IsElevated() bool { return false }

func RelaunchAsAdmin(uintptr) (bool, error) {
	return false, errors.New("UAC elevation is only supported on Windows")
}

func OpenFolder(uintptr, string) error {
	return errors.New("OpenFolder is only supported on Windows")
}
