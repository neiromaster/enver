package config

import (
	"os"

	"golang.org/x/sys/windows"
)

func directoryFoldsCase(dir string) (bool, error) {
	f, err := os.Open(dir)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var flags [4]byte
	if err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileCaseSensitiveInfo, &flags[0], 4); err != nil {
		return false, err
	}
	return flags[0]&windows.FILE_CS_FLAG_CASE_SENSITIVE_DIR == 0, nil
}
