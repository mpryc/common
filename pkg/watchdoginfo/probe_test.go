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
	"strings"
	"testing"
)

// newFixtureOrFatal creates a fixture and registers its cleanup.
func newFixtureOrFatal(t *testing.T) *Fixture {
	t.Helper()
	f, err := NewFixture()
	if err != nil {
		t.Fatalf("failed to create fixture: %v", err)
	}
	t.Cleanup(f.Cleanup)
	return f
}

func TestProbeNowayout(t *testing.T) {
	testCases := []struct {
		name     string
		devices  []DeviceSpec
		module   map[string]string // driver -> param value
		cmdline  string
		device   string
		expected NowayoutValue
	}{
		{
			name: "nowayout set on the device",
			devices: []DeviceSpec{{
				Name: "watchdog0", Nowayout: "1", State: "active", Identity: "softdog", Dev: "10:130",
				DevNode: "watchdog0",
			}},
			device:   filepath.Join("dev", "watchdog0"),
			expected: NowayoutTrue,
		},
		{
			name: "nowayout not set on the device",
			devices: []DeviceSpec{{
				Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
				DevNode: "watchdog0",
			}},
			device:   filepath.Join("dev", "watchdog0"),
			expected: NowayoutFalse,
		},
		{
			name: "missing attribute is unknown even when the module default is readable",
			devices: []DeviceSpec{{
				Name: "watchdog0", State: "active", Identity: "softdog", Dev: "10:130",
				DevNode: "watchdog0",
			}},
			module:   map[string]string{"softdog": "N"},
			device:   filepath.Join("dev", "watchdog0"),
			expected: NowayoutUnknown,
		},
		{
			name: "missing attribute is unknown even with a conflicting module default",
			devices: []DeviceSpec{{
				Name: "watchdog0", State: "active", Identity: "softdog", Dev: "10:130",
				DevNode: "watchdog0",
			}},
			module:   map[string]string{"softdog": "Y"},
			cmdline:  "BOOT_IMAGE=vmlinuz watchdog.nowayout=0",
			device:   filepath.Join("dev", "watchdog0"),
			expected: NowayoutUnknown,
		},
		{
			name: "effective state differs from the module default: sysfs is authoritative",
			devices: []DeviceSpec{{
				Name: "watchdog0", Nowayout: "1", State: "active", Identity: "softdog", Dev: "10:130",
				DevNode: "watchdog0",
			}},
			module:   map[string]string{"softdog": "N"},
			device:   filepath.Join("dev", "watchdog0"),
			expected: NowayoutTrue,
		},
		{
			name: "effective state false while module default true: sysfs is authoritative",
			devices: []DeviceSpec{{
				Name: "watchdog0", Nowayout: "0", State: "active", Identity: "i6300esb", Dev: "10:130",
				DevNode: "watchdog0",
			}},
			module:   map[string]string{"i6300esb": "Y"},
			device:   filepath.Join("dev", "watchdog0"),
			expected: NowayoutFalse,
		},
		{
			name: "garbage attribute value is unknown",
			devices: []DeviceSpec{{
				Name: "watchdog0", Nowayout: "banana", State: "active", Identity: "softdog", Dev: "10:130",
				DevNode: "watchdog0",
			}},
			device:   filepath.Join("dev", "watchdog0"),
			expected: NowayoutUnknown,
		},
		{
			name: "second device on a multi-device node",
			devices: []DeviceSpec{
				{Name: "watchdog0", Nowayout: "0", State: "active", Identity: "i6300esb", Dev: "10:130", DevNode: "watchdog0"},
				{Name: "watchdog1", Nowayout: "1", State: "inactive", Identity: "softdog", Dev: "10:131", DevNode: "watchdog1"},
			},
			device:   filepath.Join("dev", "watchdog1"),
			expected: NowayoutTrue,
		},
		{
			name: "device accessed through the canonical symlink",
			devices: []DeviceSpec{{
				Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
				DevNode: "watchdog0", SymlinkFrom: "watchdog",
			}},
			device:   filepath.Join("dev", "watchdog"),
			expected: NowayoutFalse,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixtureOrFatal(t)
			for _, dev := range tc.devices {
				if err := f.AddDevice(dev); err != nil {
					t.Fatalf("failed to add device: %v", err)
				}
			}
			for driver, value := range tc.module {
				if err := f.SetModuleParam(driver, value); err != nil {
					t.Fatalf("failed to set module param: %v", err)
				}
			}
			if tc.cmdline != "" {
				if err := f.SetCmdline(tc.cmdline); err != nil {
					t.Fatalf("failed to set cmdline: %v", err)
				}
			}

			prober := f.Prober()
			devicePath := filepath.Join(f.Root, tc.device)
			result := prober.ProbeNowayout(devicePath)

			if result.Value != tc.expected {
				t.Errorf("expected value %q, got %q (diagnostics: %+v)", tc.expected, result.Value, result.Diagnostics)
			}
			if result.Device != devicePath {
				t.Errorf("expected device %q, got %q", devicePath, result.Device)
			}
			if result.SysfsPath == "" {
				t.Errorf("expected a resolved sysfs path, got empty")
			}
		})
	}
}

func TestProbeNowayoutDiagnostics(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "1", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	if err := f.SetModuleParam("softdog", "Y"); err != nil {
		t.Fatalf("failed to set module param: %v", err)
	}
	if err := f.SetModuleParam(coreModuleName, "N"); err != nil {
		t.Fatalf("failed to set core param: %v", err)
	}
	if err := f.SetCmdline("BOOT_IMAGE=vmlinuz watchdog.nowayout=1"); err != nil {
		t.Fatalf("failed to set cmdline: %v", err)
	}

	result := f.Prober().ProbeNowayout(filepath.Join(f.DevDir, "watchdog0"))

	if result.Diagnostics.Driver != "softdog" {
		t.Errorf("expected driver softdog, got %q", result.Diagnostics.Driver)
	}
	if result.Diagnostics.ModuleParam != "true" {
		t.Errorf("expected module param true, got %q", result.Diagnostics.ModuleParam)
	}
	if result.Diagnostics.CoreDefault != "false" {
		t.Errorf("expected core default false, got %q", result.Diagnostics.CoreDefault)
	}
	if result.Diagnostics.KernelCmdline != "true" {
		t.Errorf("expected cmdline true, got %q", result.Diagnostics.KernelCmdline)
	}
	// nowayout=true with a "false" core default: a disagreement must be noted.
	foundNote := false
	for _, note := range result.Diagnostics.Notes {
		if strings.Contains(note, "differs") {
			foundNote = true
		}
	}
	if !foundNote {
		t.Errorf("expected a disagreement note for true-vs-false core default, got %v", result.Diagnostics.Notes)
	}
}

func TestProbeNowayoutAbsentDiagnostics(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}

	result := f.Prober().ProbeNowayout(filepath.Join(f.DevDir, "watchdog0"))

	if result.Diagnostics.ModuleParam != diagnosticAbsent {
		t.Errorf("expected absent module param, got %q", result.Diagnostics.ModuleParam)
	}
	if result.Diagnostics.CoreDefault != diagnosticAbsent {
		t.Errorf("expected absent core default, got %q", result.Diagnostics.CoreDefault)
	}
	if result.Diagnostics.KernelCmdline != diagnosticAbsent {
		t.Errorf("expected absent cmdline param, got %q", result.Diagnostics.KernelCmdline)
	}
}

func TestProbeNowayoutUnreadableAttribute(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "1", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	// Make the authoritative attribute unreadable.
	if err := f.ChmodSysfsAttribute("watchdog0", nowayoutFileName, 0o000); err != nil {
		t.Fatalf("failed to chmod attribute: %v", err)
	}
	// Note: running as root would bypass the permission check; skip then.
	if _, err := os.ReadFile(filepath.Join(f.SysfsWatchdogClass, "watchdog0", nowayoutFileName)); err == nil {
		t.Skip("running with privileges that bypass file permissions; nothing to test")
	}

	result := f.Prober().ProbeNowayout(filepath.Join(f.DevDir, "watchdog0"))
	if result.Value != NowayoutUnknown {
		t.Errorf("expected unknown for unreadable attribute, got %q", result.Value)
	}
	if len(result.Diagnostics.Errors) == 0 {
		t.Errorf("expected diagnostics errors for the unreadable attribute")
	}
}

func TestProbeNowayoutUnmappableDevice(t *testing.T) {
	f := newFixtureOrFatal(t)
	// A device node with no sysfs counterpart at all.
	devicePath := filepath.Join(f.DevDir, "watchdog9")
	if err := os.WriteFile(devicePath, nil, 0o600); err != nil {
		t.Fatalf("failed to create device node: %v", err)
	}

	result := f.Prober().ProbeNowayout(devicePath)
	if result.Value != NowayoutUnknown {
		t.Errorf("expected unknown for unmappable device, got %q", result.Value)
	}
	if result.SysfsPath != "" {
		t.Errorf("expected empty sysfs path, got %q", result.SysfsPath)
	}
	// Best-effort core/cmdline diagnostics are still collected.
	if result.Diagnostics.CoreDefault != diagnosticAbsent {
		t.Errorf("expected absent core default, got %q", result.Diagnostics.CoreDefault)
	}
}

func TestProbeNowayoutEmptyDevicePath(t *testing.T) {
	f := newFixtureOrFatal(t)
	result := f.Prober().ProbeNowayout("")
	if result.Value != NowayoutUnknown {
		t.Errorf("expected unknown for empty device path, got %q", result.Value)
	}
}

// TestProbeNowayoutMajorMinorMapping verifies the major:minor based mapping
// used when the device node name does not match a sysfs entry (e.g.
// /dev/watchdog as a real character device, or aliased device nodes).
func TestProbeNowayoutMajorMinorMapping(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "1", State: "active", Identity: "i6300esb", Dev: "10:130",
		DevNode: "watchdog-custom",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}

	prober := f.Prober()
	// Simulate a real character device: watchdog-custom reports major 10,
	// minor 130, matching the sysfs dev attribute.
	prober.statDevice = f.FakeStatDevice("watchdog-custom", 10, 130)

	result := prober.ProbeNowayout(filepath.Join(f.DevDir, "watchdog-custom"))
	if result.Value != NowayoutTrue {
		t.Errorf("expected true via major:minor mapping, got %q", result.Value)
	}
	if result.SysfsPath != filepath.Join(f.SysfsWatchdogClass, "watchdog0") {
		t.Errorf("unexpected sysfs path %q", result.SysfsPath)
	}
}

// TestProbeNowayoutMajorMinorMismatch verifies that a name-based candidate
// whose device number does not match is rejected and the scan takes over.
func TestProbeNowayoutMajorMinorMismatch(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "1", State: "active", Identity: "i6300esb", Dev: "10:130",
		DevNode: "watchdog0",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog1", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:131",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}

	prober := f.Prober()
	// /dev/watchdog0 exists as a name candidate, but its real device
	// number is 10:131 (watchdog1) — a re-created node under a stale
	// name. The scan must resolve to watchdog1.
	prober.statDevice = f.FakeStatDevice("watchdog0", 10, 131)

	result := prober.ProbeNowayout(filepath.Join(f.DevDir, "watchdog0"))
	if result.Value != NowayoutFalse {
		t.Errorf("expected false via major:minor scan after mismatch, got %q", result.Value)
	}
	if result.SysfsPath != filepath.Join(f.SysfsWatchdogClass, "watchdog1") {
		t.Errorf("unexpected sysfs path %q", result.SysfsPath)
	}
}

// TestLegacyMiscWatchdogAlias verifies the watchdog core's legacy misc
// alias mapping: /dev/watchdog (major 10, name "watchdog" in /proc/misc)
// is the same underlying watchdog as the first-registered sysfs device
// (kernel Documentation/watchdog/watchdog-api.rst). Softdog exposes both
// nodes, and holders of either keep the very same countdown alive.
func TestLegacyMiscWatchdogAlias(t *testing.T) {
	f := newFixtureOrFatal(t)
	// softdog's sysfs-visible device.
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "Software Watchdog", Dev: "247:0",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	// The legacy misc node in the dev dir (a regular fixture file; the
	// device number comes from the injected statDevice).
	if err := os.WriteFile(filepath.Join(f.DevDir, "watchdog"), nil, 0o600); err != nil {
		t.Fatalf("failed to create the misc node: %v", err)
	}
	if err := f.SetMiscEntry(130, "watchdog"); err != nil {
		t.Fatalf("failed to set /proc/misc: %v", err)
	}
	if err := f.EnsureCoreModuleLoaded(); err != nil {
		t.Fatalf("failed to fake the core module: %v", err)
	}

	prober := f.Prober()
	prober.statDevice = f.FakeStatDevice("watchdog", 10, 130)

	result := prober.ProbeNowayout(filepath.Join(f.DevDir, "watchdog"))
	if result.Value != NowayoutFalse {
		t.Errorf("expected the misc alias to map to watchdog0 (nowayout=false), got %q", result.Value)
	}
	if result.SysfsPath != filepath.Join(f.SysfsWatchdogClass, "watchdog0") {
		t.Errorf("unexpected sysfs path %q", result.SysfsPath)
	}

	// Verification flows through the same mapping.
	if got := prober.VerifyDisarmed(filepath.Join(f.DevDir, "watchdog")); got != DisarmStillActive {
		t.Errorf("expected still-active through the misc alias, got %v", got)
	}

	// Without the watchdog core module the mapping must NOT happen
	// (an arbitrary misc node named "watchdog" is not enough evidence).
	if err := os.RemoveAll(filepath.Join(f.SysfsModule, coreModuleName)); err != nil {
		t.Fatalf("failed to remove the core module dir: %v", err)
	}
	result = prober.ProbeNowayout(filepath.Join(f.DevDir, "watchdog"))
	if result.Value != NowayoutUnknown || result.SysfsPath != "" {
		t.Errorf("expected unknown without the core module, got %q (%q)", result.Value, result.SysfsPath)
	}
}

// TestLegacyMiscWatchdogAliasWrongName verifies that a misc device that is
// NOT the watchdog core alias (different /proc/misc name) never maps.
func TestLegacyMiscWatchdogAliasWrongName(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "Software Watchdog", Dev: "247:0",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	if err := os.WriteFile(filepath.Join(f.DevDir, "watchdog"), nil, 0o600); err != nil {
		t.Fatalf("failed to create the misc node: %v", err)
	}
	if err := f.SetMiscEntry(130, "notawatchdog"); err != nil {
		t.Fatalf("failed to set /proc/misc: %v", err)
	}
	if err := f.EnsureCoreModuleLoaded(); err != nil {
		t.Fatalf("failed to fake the core module: %v", err)
	}

	prober := f.Prober()
	prober.statDevice = f.FakeStatDevice("watchdog", 10, 130)

	result := prober.ProbeNowayout(filepath.Join(f.DevDir, "watchdog"))
	if result.Value != NowayoutUnknown || result.SysfsPath != "" {
		t.Errorf("expected unknown for a non-watchdog misc node, got %q (%q)", result.Value, result.SysfsPath)
	}
}
