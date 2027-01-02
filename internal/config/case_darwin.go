package config

import "golang.org/x/sys/unix"

func directoryFoldsCase(dir string) (bool, error) {
	const pcCaseSensitive = 11 // _PC_CASE_SENSITIVE in sys/unistd.h
	sensitive, err := unix.Pathconf(dir, pcCaseSensitive)
	if err != nil {
		return false, err
	}
	if sensitive < 0 {
		return false, unix.ENOTSUP
	}
	return sensitive == 0, nil
}
