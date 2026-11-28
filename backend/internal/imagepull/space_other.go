//go:build !linux

package imagepull

import "errors"

// LinuxSpace is unavailable outside Linux: every pull fails closed.
type LinuxSpace struct{}

// OpenDir implements SpaceProbe.
func (LinuxSpace) OpenDir(string) (Dir, error) { return nil, errors.New("space probe needs linux") }
