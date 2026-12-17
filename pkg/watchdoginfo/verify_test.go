/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package watchdoginfo

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVerifyDisarmed(t *testing.T) {
	testCases := []struct {
		name     string
		state    string
		expected DisarmVerification
	}{
		{"inactive device is verified disarmed", "inactive", DisarmVerified},
		{"active device is still running", "active", DisarmStillActive},
		{"missing state attribute is unknown", "", DisarmUnknown},
		{"garbage state attribute is unknown", "banana", DisarmUnknown},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixtureOrFatal(t)
			if err := f.AddDevice(DeviceSpec{
				Name: "watchdog0", State: tc.state, Nowayout: "0", Dev: "10:130", DevNode: "watchdog0",
			}); err != nil {
				t.Fatalf("failed to add device: %v", err)
			}

			got := f.Prober().VerifyDisarmed(filepath.Join(f.DevDir, "watchdog0"))
			if got != tc.expected {
				t.Errorf("expected %v, got %v", tc.expected, got)
			}
		})
	}
}

func TestVerifyDisarmedUnreadableState(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", State: "inactive", Dev: "10:130", DevNode: "watchdog0",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	if err := f.ChmodSysfsAttribute("watchdog0", stateFileName, 0o000); err != nil {
		t.Fatalf("failed to chmod: %v", err)
	}
	if got := f.Prober().VerifyDisarmed(filepath.Join(f.DevDir, "watchdog0")); got != DisarmUnknown {
		t.Errorf("expected unknown for unreadable state, got %v", got)
	}
}

func TestVerifyDisarmedUnmappableDevice(t *testing.T) {
	f := newFixtureOrFatal(t)
	if got := f.Prober().VerifyDisarmed(filepath.Join(f.DevDir, "watchdog7")); got != DisarmUnknown {
		t.Errorf("expected unknown for unmappable device, got %v", got)
	}
	if got := f.Prober().VerifyDisarmed(""); got != DisarmUnknown {
		t.Errorf("expected unknown for empty path, got %v", got)
	}
}

func TestVerifyDisarmedStringer(t *testing.T) {
	cases := map[DisarmVerification]string{
		DisarmVerified:    "verified-disarmed",
		DisarmStillActive: "still-active",
		DisarmUnknown:     "unknown",
	}
	for value, expected := range cases {
		if value.String() != expected {
			t.Errorf("expected %q, got %q", expected, value.String())
		}
	}
}

func TestDiscoverDevices(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "i6300esb", Dev: "10:130",
		DevNode: "watchdog0", SymlinkFrom: "watchdog",
	}); err != nil {
		t.Fatalf("failed to add device 0: %v", err)
	}
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog1", Nowayout: "1", State: "inactive", Identity: "softdog", Dev: "10:131",
		DevNode: "watchdog1",
	}); err != nil {
		t.Fatalf("failed to add device 1: %v", err)
	}
	// Noise that must be ignored.
	for _, noise := range []string{"watchdogctl", "watchdogd", "notawatchdog"} {
		if err := writeFixtureFile(filepath.Join(f.DevDir, noise)); err != nil {
			t.Fatalf("failed to create noise file: %v", err)
		}
	}

	devices, err := f.Prober().DiscoverDevices(f.DevDir)
	if err != nil {
		t.Fatalf("DiscoverDevices failed: %v", err)
	}

	// watchdog (symlink), watchdog0 and watchdog1 — sorted by name.
	if len(devices) != 3 {
		t.Fatalf("expected 3 devices, got %d: %+v", len(devices), devices)
	}
	if devices[0].DevicePath != filepath.Join(f.DevDir, "watchdog") {
		t.Errorf("unexpected first device %q", devices[0].DevicePath)
	}
	if devices[0].SysfsPath != filepath.Join(f.SysfsWatchdogClass, "watchdog0") {
		t.Errorf("symlink should map to watchdog0 sysfs, got %q", devices[0].SysfsPath)
	}
	if devices[1].DevicePath != filepath.Join(f.DevDir, "watchdog0") ||
		devices[1].SysfsPath != filepath.Join(f.SysfsWatchdogClass, "watchdog0") {
		t.Errorf("unexpected mapping for watchdog0: %+v", devices[1])
	}
	if devices[2].DevicePath != filepath.Join(f.DevDir, "watchdog1") ||
		devices[2].SysfsPath != filepath.Join(f.SysfsWatchdogClass, "watchdog1") {
		t.Errorf("unexpected mapping for watchdog1: %+v", devices[2])
	}
}

func TestDiscoverDevicesUnmappedStillListed(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := writeFixtureFile(filepath.Join(f.DevDir, "watchdog5")); err != nil {
		t.Fatalf("failed to create device: %v", err)
	}

	devices, err := f.Prober().DiscoverDevices(f.DevDir)
	if err != nil {
		t.Fatalf("DiscoverDevices failed: %v", err)
	}
	if len(devices) != 1 || devices[0].DevicePath != filepath.Join(f.DevDir, "watchdog5") {
		t.Fatalf("expected the unmapped device to be listed, got %+v", devices)
	}
	if devices[0].SysfsPath != "" {
		t.Errorf("expected empty sysfs path for unmapped device, got %q", devices[0].SysfsPath)
	}
}

func TestDiscoverDevicesErrors(t *testing.T) {
	f := newFixtureOrFatal(t)
	if _, err := f.Prober().DiscoverDevices(""); err == nil {
		t.Error("expected an error for an empty directory")
	}
	if _, err := f.Prober().DiscoverDevices(filepath.Join(f.Root, "nonexistent")); err == nil {
		t.Error("expected an error for a nonexistent directory")
	}
}

func TestDiscoverDevicesMajorMinor(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog2", Nowayout: "1", State: "active", Identity: "softdog", Dev: "10:132",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	if err := writeFixtureFile(filepath.Join(f.DevDir, "wdt9")); err != nil {
		t.Fatalf("failed to create device: %v", err)
	}

	// "wdt9" is not name-mapped; the common prober only enumerates
	// watchdog* names, so only watchdog-class nodes are discovered.
	devices, err := f.Prober().DiscoverDevices(f.DevDir)
	if err != nil {
		t.Fatalf("DiscoverDevices failed: %v", err)
	}
	if len(devices) != 0 {
		t.Errorf("expected no watchdog* device nodes in dev dir, got %+v", devices)
	}
}

func writeFixtureFile(path string) error {
	return os.WriteFile(path, nil, 0o600)
}
