//go:build !linux

package desk

import "errors"

// Probe: hxoa desk drives only KDE Plasma on Linux.
func Probe() (Dev, error) { return nil, errors.New("只支持 Linux 上的 KDE Plasma (Wayland)") }
