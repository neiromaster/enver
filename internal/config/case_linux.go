package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func directoryFoldsCase(dir string) (bool, error) {
	f, err := os.Open(dir)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	var fs unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &fs); err != nil {
		return false, err
	}
	switch int64(fs.Type) & 0xffffffff {
	case unix.XFS_SUPER_MAGIC:
		return xfsFoldsCase(dir, int(f.Fd()))
	case unix.BTRFS_SUPER_MAGIC, unix.RAMFS_MAGIC:
		return false, nil
	case unix.EXT4_SUPER_MAGIC, unix.F2FS_SUPER_MAGIC, unix.OVERLAYFS_SUPER_MAGIC, unix.TMPFS_MAGIC:
		const fsCasefoldFL = 0x40000000 // FS_CASEFOLD_FL in linux/fs.h
		flags, err := unix.IoctlGetUint32(int(f.Fd()), unix.FS_IOC_GETFLAGS)
		return flags&fsCasefoldFL != 0, err
	default:
		return false, fmt.Errorf("cannot determine case sensitivity of %s", dir)
	}
}

// XFS ASCII case folding is filesystem-wide. Test an existing directory
// name only if its containing directory belongs to the same mount.
func xfsFoldsCase(dir string, fd int) (bool, error) {
	var mount unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &mount); err != nil {
		return false, err
	}
	for parent := filepath.Dir(dir); dir != parent; dir, parent = parent, filepath.Dir(parent) {
		var st unix.Statx_t
		if err := unix.Statx(unix.AT_FDCWD, parent, 0, unix.STATX_MNT_ID, &st); err != nil {
			return false, err
		}
		if mount.Mask&st.Mask&unix.STATX_MNT_ID == 0 || mount.Mnt_id != st.Mnt_id {
			break
		}
		name := filepath.Base(dir)
		i := strings.IndexAny(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
		if i < 0 {
			continue
		}
		original, err := os.Lstat(dir)
		if err != nil {
			return false, err
		}
		alt := name[:i] + string(name[i]^0x20) + name[i+1:]
		other, err := os.Lstat(filepath.Join(parent, alt))
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return os.SameFile(original, other), nil
	}
	return false, fmt.Errorf("cannot determine case sensitivity of %s", dir)
}
