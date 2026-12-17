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
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProberPathsDefaults(t *testing.T) {
	// Empty fields fall back to the defaults one by one.
	p := NewProberWithPaths(Paths{SysfsWatchdogClass: "/custom/class"})
	got := p.Paths()
	if got.SysfsWatchdogClass != "/custom/class" {
		t.Errorf("custom class path not honored: %+v", got)
	}
	if got.SysfsModule != SysfsModulePath {
		t.Errorf("module path default not applied: %+v", got)
	}
	if got.ProcCmdline != ProcCmdlinePath {
		t.Errorf("cmdline path default not applied: %+v", got)
	}

	// The plain constructor uses the production defaults.
	if got := NewProber().Paths(); got != DefaultPaths() {
		t.Errorf("expected default paths, got %+v", got)
	}
}

func TestDiagnosticsString(t *testing.T) {
	d := Diagnostics{
		Driver:        "softdog",
		ModuleParam:   "true",
		CoreDefault:   "false",
		KernelCmdline: diagnosticAbsent,
	}
	s := d.String()
	for _, want := range []string{"driver=softdog", "module-param=true", "core-default=false", "kernel-cmdline=(absent)"} {
		if !strings.Contains(s, want) {
			t.Errorf("expected %q in %q", want, s)
		}
	}
}

// TestLinuxStatDevice exercises the real (non-injected) statDevice against
// ordinary character devices. Stat only — no device is opened, armed or
// written to, so this is safe next to a real watchdog.
func TestLinuxStatDevice(t *testing.T) {
	// /dev/null is a character device present on every Linux system.
	num, err := linuxStatDevice("/dev/null")
	if err != nil {
		t.Skipf("cannot stat /dev/null on this platform: %v", err)
	}
	if num.major != 1 || num.minor != 3 {
		t.Errorf("expected /dev/null to be 1:3, got %d:%d", num.major, num.minor)
	}

	// Regular files are rejected with an error (fixture files must never
	// produce bogus device numbers).
	if _, err := linuxStatDevice(t.TempDir()); err == nil {
		t.Error("expected an error for a directory")
	}
	if _, err := linuxStatDevice("/nonexistent-definitely-missing"); err == nil {
		t.Error("expected an error for a missing path")
	}
}

func TestReadSysfsDevNumberErrors(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "0", DevNode: "watchdog0",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	prober := f.Prober()

	// Malformed dev attribute.
	if err := f.SetSysfsAttribute("watchdog0", devFileName, "banana"); err != nil {
		t.Fatalf("failed to set dev attribute: %v", err)
	}
	if _, err := prober.readSysfsDevNumber(filepath.Join(f.SysfsWatchdogClass, "watchdog0")); err == nil {
		t.Error("expected an error for a malformed dev attribute")
	}

	// Unparseable major.
	if err := f.SetSysfsAttribute("watchdog0", devFileName, "x:5"); err != nil {
		t.Fatalf("failed to set dev attribute: %v", err)
	}
	if _, err := prober.readSysfsDevNumber(filepath.Join(f.SysfsWatchdogClass, "watchdog0")); err == nil {
		t.Error("expected an error for an unparseable major")
	}

	// Unparseable minor.
	if err := f.SetSysfsAttribute("watchdog0", devFileName, "5:y"); err != nil {
		t.Fatalf("failed to set dev attribute: %v", err)
	}
	if _, err := prober.readSysfsDevNumber(filepath.Join(f.SysfsWatchdogClass, "watchdog0")); err == nil {
		t.Error("expected an error for an unparseable minor")
	}

	// Missing dev attribute.
	if err := f.SetSysfsAttribute("watchdog0", devFileName, ""); err != nil {
		t.Fatalf("failed to remove dev attribute: %v", err)
	}
	if _, err := prober.readSysfsDevNumber(filepath.Join(f.SysfsWatchdogClass, "watchdog0")); err == nil {
		t.Error("expected an error for a missing dev attribute")
	}
}

func TestSysfsDirMappingEdgeCases(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "0", DevNode: "watchdog0", Dev: "10:130",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	prober := f.Prober()

	// A regular-file device node with a matching sysfs name and a dev
	// attribute: name-based mapping is accepted (the device cannot be a
	// real character device in tests, e.g. fixtures).
	dir, err := prober.sysfsDirForDevice(filepath.Join(f.DevDir, "watchdog0"))
	if err != nil || dir == "" {
		t.Errorf("expected name-based mapping, got %q err %v", dir, err)
	}

	// Name match but no device node of that name exists: EvalSymlinks
	// fails and the mapping fails cleanly.
	if err := f.AddDevice(DeviceSpec{Name: "watchdog1", Nowayout: "1"}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	if _, err := prober.sysfsDirForDevice(filepath.Join(f.DevDir, "watchdog1")); err == nil {
		t.Error("expected an error for a missing device node")
	}

	// Missing device node: EvalSymlinks fails.
	if _, err := prober.sysfsDirForDevice(filepath.Join(f.DevDir, "watchdog9")); err == nil {
		t.Error("expected an error for a missing device node")
	}

	// Empty sysfs class directory: the scan fails cleanly.
	empty, err := NewFixture()
	if err != nil {
		t.Fatalf("failed to create fixture: %v", err)
	}
	t.Cleanup(empty.Cleanup)
	if err := empty.AddDevice(DeviceSpec{Name: "watchdog0", Nowayout: "1"}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	if _, err := empty.Prober().sysfsDirForDevice(filepath.Join(empty.DevDir, "watchdog0")); err == nil {
		t.Error("expected an error when nothing matches")
	}
}

func TestProbeNowayoutUnparseableCmdlineParam(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "0", DevNode: "watchdog0",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	if err := f.SetCmdline("BOOT_IMAGE=vmlinuz watchdog.nowayout=banana"); err != nil {
		t.Fatalf("failed to set cmdline: %v", err)
	}

	result := f.Prober().ProbeNowayout(filepath.Join(f.DevDir, "watchdog0"))
	if result.Value != NowayoutFalse {
		t.Errorf("cmdline noise must not affect the result, got %q", result.Value)
	}
	if result.Diagnostics.KernelCmdline != diagnosticAbsent {
		t.Errorf("unparseable cmdline param should be absent, got %q", result.Diagnostics.KernelCmdline)
	}
}

func TestDescribeNodeList(t *testing.T) {
	if describeNodeList(nil) != "none" {
		t.Error("empty list should render as none")
	}
	if got := describeNodeList([]string{"a"}); got != "a" {
		t.Errorf("unexpected render %q", got)
	}
	if got := describeNodeList([]string{"a", "b"}); got != "a, b" {
		t.Errorf("unexpected render %q", got)
	}
}

func TestAggregateArmedUnknownState(t *testing.T) {
	// A fresh-but-unknown state must block the armed gate with
	// PartialArm, naming the node.
	now := time.Now()
	reports := []NodeReport{{
		NodeName:           "x",
		State:              NodeStateUnknown,
		Nowayout:           NowayoutUnknown,
		ObservedGeneration: 1,
		LastReportTime:     now,
	}}
	rollup := Aggregate(ModeArmed, 1, reports, now, DefaultFreshnessWindow)
	if rollup.Armed.Status != "False" || rollup.Armed.Reason != ReasonPartialArm {
		t.Errorf("expected False/PartialArm, got %s/%s", rollup.Armed.Status, rollup.Armed.Reason)
	}
	if !strings.Contains(rollup.Armed.Message, "x") {
		t.Errorf("unknown node should be named: %q", rollup.Armed.Message)
	}
	if len(rollup.Nodes.Unknown) != 1 {
		t.Errorf("expected the node in Unknown, got %+v", rollup.Nodes.Unknown)
	}
}
