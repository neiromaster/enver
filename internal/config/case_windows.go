package config

import (
	"encoding/binary"
	"os"

	"golang.org/x/sys/windows"
)

func directoryFoldsCase(dir string) (bool, error) {
	f, err := os.Open(dir)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	var info struct {
		_     [0]uint32 // FILE_CASE_SENSITIVE_INFO requires ULONG alignment.
		flags [4]byte
	}
	if err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileCaseSensitiveInfo,
		&info.flags[0], uint32(len(info.flags))); err != nil {
		return false, err
	}
	return binary.LittleEndian.Uint32(info.flags[:])&windows.FILE_CS_FLAG_CASE_SENSITIVE_DIR == 0, nil
}
