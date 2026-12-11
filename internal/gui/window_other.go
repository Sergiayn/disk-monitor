//go:build !windows || !amd64

package gui

import (
	"errors"

	"disk-monitor/internal/monitor"
)

func Run(monitor.Config, string, string) error {
	return errors.New("native Windows GUI is only supported on windows/amd64")
}
