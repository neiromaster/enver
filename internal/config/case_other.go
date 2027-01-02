//go:build !darwin && !linux && !windows

package config

import "fmt"

func directoryFoldsCase(dir string) (bool, error) {
	return false, fmt.Errorf("cannot determine case sensitivity of %s", dir)
}
