//go:build !linux && !darwin && !windows

package cli

import "errors"

func disableTerminalEcho() (func() error, error) {
	return nil, errors.New("hidden password input is not supported on this operating system")
}
