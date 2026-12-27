//go:build linux && !e2e

package keys

import (
	"errors"
	"os/exec"

	"github.com/godbus/dbus/v5"
)

// keychainAvailable reports whether the session D-Bus is reachable. Linux
// without a session bus — a container, a CI runner, a headless shell — has no
// Secret Service to read; a bus that is up but has no Secret Service is caught
// by the read error's type instead.
func keychainAvailable() bool {
	conn, err := dbus.SessionBus()
	return err == nil && conn != nil
}

// platformUnavailable recognises, by type, the errors that mean the Secret
// Service or the bus to reach it is not there.
func platformUnavailable(err error) bool {
	if errors.Is(err, dbus.ErrClosed) {
		return true
	}
	var dbusErr dbus.Error
	if errors.As(err, &dbusErr) && dbusNameUnavailable(dbusErr.Name) {
		return true
	}
	var dbusErrPtr *dbus.Error
	if errors.As(err, &dbusErrPtr) && dbusErrPtr != nil && dbusNameUnavailable(dbusErrPtr.Name) {
		return true
	}
	// dbus-launch is how a session bus is found when nothing else says where
	// it is: not being able to start it means there is no bus.
	var execErr *exec.Error
	if errors.As(err, &execErr) {
		return true
	}
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr)
}

func dbusNameUnavailable(name string) bool {
	switch name {
	case "org.freedesktop.DBus.Error.ServiceUnknown",
		"org.freedesktop.DBus.Error.NameHasNoOwner",
		"org.freedesktop.DBus.Error.Disconnected",
		"org.freedesktop.DBus.Error.NoServer",
		"org.freedesktop.DBus.Error.Spawn.ExecFailed",
		"org.freedesktop.DBus.Error.Spawn.ChildExited",
		"org.freedesktop.DBus.Error.Spawn.ChildSignaled":
		return true
	}
	return false
}
