//go:build linux && !e2e

package keys

import (
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestLinuxKeychainClassifiesDBus(t *testing.T) {
	for name, unavailable := range map[string]bool{
		"ServiceUnknown": true,
		"NameHasNoOwner": true,
		"AccessDenied":   false,
	} {
		t.Run(name, func(t *testing.T) {
			err := dbus.Error{Name: "org.freedesktop.DBus.Error." + name}
			for _, form := range []error{err, &err} {
				if got := platformUnavailable(form); got != unavailable {
					t.Errorf("platformUnavailable(%T) = %t, want %t", form, got, unavailable)
				}
			}
		})
	}
}
