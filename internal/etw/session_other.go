//go:build !windows || !amd64

package etw

import "errors"

const SessionName = "DiskMonitorETW"

type Session struct{}

func Start(Handlers) (*Session, error) {
	return nil, errors.New("ETW disk tracing is only supported on windows/amd64")
}

func (*Session) DroppedEvents() uint64 { return 0 }

func (*Session) Stop() error { return nil }
