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
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
)

// lifecycleTestEnv wires a fixture, a fake device and a lifecycle together.
type lifecycleTestEnv struct {
	fixture   *Fixture
	device    *FakeDevice
	lifecycle *Lifecycle
}

// newLifecycleTest starts the lifecycle Run loop and returns the env.
func newLifecycleTest(t *testing.T, spec DeviceSpec, initial NodeState, mutators ...func(*LifecycleConfig)) *lifecycleTestEnv {
	t.Helper()
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(spec); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	device, err := NewFakeDevice(f, spec.Name, filepath.Base(spec.DevNode))
	if err != nil {
		t.Fatalf("failed to create fake device: %v", err)
	}
	devicePath := filepath.Join(f.DevDir, spec.DevNode)
	if initial == NodeStateArmed {
		device.Open = true
	}
	cfg := LifecycleConfig{
		Device:        device,
		DevicePath:    devicePath,
		Prober:        f.Prober(),
		InitialState:  initial,
		RetryInterval: 10 * time.Millisecond,
		Logger:        logr.Discard(),
	}
	for _, mutate := range mutators {
		mutate(&cfg)
	}
	lifecycle := NewLifecycle(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		_ = lifecycle.Run(ctx)
	}()
	return &lifecycleTestEnv{fixture: f, device: device, lifecycle: lifecycle}
}

// waitUntilState polls until the lifecycle reaches the state or fails.
func (e *lifecycleTestEnv) waitUntilState(t *testing.T, state NodeState) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if e.lifecycle.State() == state {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("lifecycle did not reach state %q, still in %q", state, e.lifecycle.State())
}

// waitUntilPets polls until the hold loop has petted at least minPets.
func (e *lifecycleTestEnv) waitUntilPets(t *testing.T, minPets int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if e.device.PetsTotal() >= minPets {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("expected at least %d pets, got %d", minPets, e.device.PetsTotal())
}

func TestLifecycleDisarmNormalDevice(t *testing.T) {
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed)

	env.lifecycle.SetDesired(ModeDisarmed)
	env.waitUntilState(t, NodeStateDisarmed)

	// Positive evidence: the fixture state flipped to inactive.
	if env.device.State() != "inactive" {
		t.Errorf("expected device state inactive, got %q", env.device.State())
	}
	if env.device.IsOpen() {
		t.Error("device should be closed after disarm")
	}
	// Maintenance mode is ON from before the close until re-arm.
	if !env.lifecycle.MaintenanceMode() {
		t.Error("maintenance mode must be set while disarmed")
	}
	if env.device.PetsTotal() != 0 {
		t.Errorf("the lifecycle must not pet a disarmed device, got %d pets", env.device.PetsTotal())
	}

	// Re-arm restores the device and fencing.
	env.lifecycle.SetDesired(ModeArmed)
	env.waitUntilState(t, NodeStateArmed)
	if env.device.State() != "active" {
		t.Errorf("expected device state active after re-arm, got %q", env.device.State())
	}
	if env.lifecycle.MaintenanceMode() {
		t.Error("maintenance mode must be cleared after re-arm")
	}
	if env.device.PetsTotal() != 0 {
		t.Errorf("while armed the operator's feed loop pets, not the lifecycle; got %d pets", env.device.PetsTotal())
	}
}

func TestLifecycleDisarmNowayoutHold(t *testing.T) {
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "1", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed)

	env.lifecycle.SetDesired(ModeDisarmed)
	env.waitUntilState(t, NodeStateNowayoutHold)

	// The device could not be stopped: still active, but held and
	// petted forever by the lifecycle.
	if env.device.State() != "active" {
		t.Errorf("a nowayout device cannot stop; expected active, got %q", env.device.State())
	}
	if !env.device.IsOpen() {
		t.Error("the lifecycle must hold the nowayout device open for petting")
	}
	if !env.lifecycle.MaintenanceMode() {
		t.Error("hold must suppress fencing")
	}
	// Pets accumulate: the hold loop keeps the node alive.
	env.waitUntilPets(t, 1)
	pets := env.device.PetsTotal()
	time.Sleep(3 * env.device.Interval)
	if env.device.PetsTotal() <= pets {
		t.Error("expected continued petting in nowayout-hold")
	}

	// Re-arm from hold restores the trigger without reopening (the
	// lifecycle already holds the device).
	env.lifecycle.SetDesired(ModeArmed)
	env.waitUntilState(t, NodeStateArmed)
	if env.lifecycle.MaintenanceMode() {
		t.Error("re-arm must restore the fencing trigger")
	}
	if env.device.State() != "active" {
		t.Errorf("device must remain active after re-arm from hold, got %q", env.device.State())
	}
}

func TestLifecycleDisarmVerificationUnknownNowayoutTrue(t *testing.T) {
	// A device with nowayout=1 but no state attribute (exotic driver):
	// verification is unknown, but the nowayout probe is definitive.
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "1", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed)

	env.lifecycle.SetDesired(ModeDisarmed)
	env.waitUntilState(t, NodeStateNowayoutHold)
	env.waitUntilPets(t, 1)
}

func TestLifecycleDisarmVerificationUnknownNowayoutFalse(t *testing.T) {
	// No state attribute and nowayout=0: the kernel guarantees the magic
	// close stopped the device. The lifecycle must NOT reopen (that
	// would re-arm it) and must NOT pet; the state is reported unknown
	// and never counts as disarmed.
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "0", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed)

	env.lifecycle.SetDesired(ModeDisarmed)
	env.waitUntilState(t, NodeStateUnknown)

	if env.device.IsOpen() {
		t.Error("the device must not be reopened when nowayout is definitively false")
	}
	if env.device.PetsTotal() != 0 {
		t.Errorf("nothing to pet: the device is (kernel-guaranteed) stopped; got %d pets", env.device.PetsTotal())
	}
	if !env.lifecycle.MaintenanceMode() {
		t.Error("maintenance mode must be set in the unknown state")
	}

	// Re-arm reopens the device and restores fencing.
	env.lifecycle.SetDesired(ModeArmed)
	env.waitUntilState(t, NodeStateArmed)
	if !env.device.IsOpen() || env.device.State() != "active" {
		t.Error("re-arm must reopen the device")
	}
}

func TestLifecycleDisarmVerificationUnknownNowayoutUnknown(t *testing.T) {
	// No state attribute and no nowayout attribute (ancient kernel or
	// out-of-tree driver): fail-safe — keep petting so an
	// actually-running device cannot reboot the node, report unknown.
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed)

	env.lifecycle.SetDesired(ModeDisarmed)
	env.waitUntilState(t, NodeStateUnknown)

	if !env.device.IsOpen() {
		t.Error("fail-safe petting requires reopening the unverifiable device")
	}
	env.waitUntilPets(t, 1)
}

func TestLifecycleGateBlocksDisarm(t *testing.T) {
	blocked := new(atomic.Bool)
	blocked.Store(true)
	gateCalls := new(atomic.Int64)
	maintenanceDuringGate := new(atomic.Bool)

	// lc is assigned before the first SetDesired (the gate only runs
	// after that), so the closure below always sees a valid lifecycle.
	var lc *Lifecycle
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed, func(cfg *LifecycleConfig) {
		cfg.Gate = func(ctx context.Context) (bool, []string, error) {
			gateCalls.Add(1)
			maintenanceDuringGate.Store(lc.MaintenanceMode())
			return blocked.Load(), []string{"SelfNodeRemediation/node-a-unhealthy"}, nil
		}
	})
	lc = env.lifecycle

	env.lifecycle.SetDesired(ModeDisarmed)

	// The disarm stays blocked: still armed, never closed.
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if gateCalls.Load() >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if env.lifecycle.State() != NodeStateArmed {
		t.Fatalf("disarm must stay blocked, got state %q", env.lifecycle.State())
	}
	if gateCalls.Load() < 2 {
		t.Errorf("expected the gate to be retried, got %d calls", gateCalls.Load())
	}
	if !env.device.IsOpen() {
		t.Error("the device must not be closed while the disarm is gated")
	}
	if maintenanceDuringGate.Load() {
		t.Error("the maintenance flag must not be set while the disarm is still gated")
	}
	if got := env.lifecycle.Blockers(); len(got) != 1 || got[0] != "SelfNodeRemediation/node-a-unhealthy" {
		t.Errorf("unexpected blockers %v", got)
	}

	// Unblock: the disarm completes.
	blocked.Store(false)
	env.waitUntilState(t, NodeStateDisarmed)
	if env.device.State() != "inactive" {
		t.Errorf("expected inactive device, got %q", env.device.State())
	}
	if env.lifecycle.Blockers() != nil {
		t.Errorf("blockers must clear after the disarm, got %v", env.lifecycle.Blockers())
	}
}

func TestLifecycleGateErrorIsBlocked(t *testing.T) {
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed, func(cfg *LifecycleConfig) {
		cfg.Gate = func(ctx context.Context) (bool, []string, error) {
			return false, nil, errors.New("api unreachable")
		}
	})

	env.lifecycle.SetDesired(ModeDisarmed)

	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if env.lifecycle.State() != NodeStateArmed {
			t.Fatalf("a failing gate must block the disarm, got %q", env.lifecycle.State())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !env.device.IsOpen() {
		t.Error("device must stay open while the gate cannot answer")
	}
}

func TestLifecycleAllowWithWarningSkipsGate(t *testing.T) {
	gateCalled := new(atomic.Bool)
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed, func(cfg *LifecycleConfig) {
		cfg.AllowWithWarning = true
		cfg.Gate = func(ctx context.Context) (bool, []string, error) {
			gateCalled.Store(true)
			return true, []string{"blocked"}, nil
		}
	})

	env.lifecycle.SetDesired(ModeDisarmed)
	env.waitUntilState(t, NodeStateDisarmed)

	if gateCalled.Load() {
		t.Error("the gate must not be called under AllowWithWarning")
	}
}

func TestLifecycleMagicCloseFailureKeepsMaintenanceAndRetries(t *testing.T) {
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed)

	// First close attempt fails; the retry must succeed.
	env.device.MagicCloseErr = errors.New("write: device busy")
	env.lifecycle.SetDesired(ModeDisarmed)

	// Wait for the failed attempt: maintenance flag set, still armed.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if env.lifecycle.MaintenanceMode() && env.lifecycle.State() == NodeStateArmed {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !env.lifecycle.MaintenanceMode() {
		t.Fatal("maintenance must be set before the (failing) magic close")
	}
	if env.lifecycle.State() != NodeStateArmed {
		t.Fatalf("still armed after a failed close, got %q", env.lifecycle.State())
	}

	// The retry completes the disarm.
	env.device.MagicCloseErr = nil
	env.waitUntilState(t, NodeStateDisarmed)
}

func TestLifecycleReArmFailureRetries(t *testing.T) {
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed)

	env.lifecycle.SetDesired(ModeDisarmed)
	env.waitUntilState(t, NodeStateDisarmed)

	// Re-arm fails at first (device disappeared), succeeds on retry.
	env.device.ArmErr = errors.New("no such device")
	env.lifecycle.SetDesired(ModeArmed)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if env.lifecycle.State() == NodeStateDisarmed && env.lifecycle.MaintenanceMode() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if env.lifecycle.State() != NodeStateDisarmed {
		t.Fatalf("re-arm should stay disarmed while it fails, got %q", env.lifecycle.State())
	}
	if !env.lifecycle.MaintenanceMode() {
		t.Error("maintenance must stay set while re-arm fails")
	}

	env.device.ArmErr = nil
	env.waitUntilState(t, NodeStateArmed)
}

func TestLifecycleMaintenanceFlagSetBeforeMagicClose(t *testing.T) {
	flagAtClose := new(atomic.Bool)
	var lc *Lifecycle
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed, func(cfg *LifecycleConfig) {
		inner := cfg.Device
		cfg.Device = &observedDevice{
			Device: inner,
			onMagicClose: func() {
				flagAtClose.Store(lc.MaintenanceMode())
			},
		}
	})
	lc = env.lifecycle

	env.lifecycle.SetDesired(ModeDisarmed)
	env.waitUntilState(t, NodeStateDisarmed)

	if !flagAtClose.Load() {
		t.Error("the maintenance flag MUST be set before the magic close is written")
	}
}

// observedDevice wraps a Device to observe call ordering.
type observedDevice struct {
	Device
	onMagicClose func()
}

func (o *observedDevice) MagicClose() error {
	o.onMagicClose()
	return o.Device.MagicClose()
}

func TestLifecycleOnChangeCallback(t *testing.T) {
	var mutex sync.Mutex
	var transitions []StateChange
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed, func(cfg *LifecycleConfig) {
		cfg.OnChange = func(change StateChange) {
			mutex.Lock()
			defer mutex.Unlock()
			transitions = append(transitions, change)
		}
	})

	env.lifecycle.SetDesired(ModeDisarmed)
	env.waitUntilState(t, NodeStateDisarmed)

	mutex.Lock()
	defer mutex.Unlock()
	if len(transitions) == 0 {
		t.Fatal("expected at least one state change notification")
	}
	last := transitions[len(transitions)-1]
	if last.From != NodeStateArmed || last.To != NodeStateDisarmed {
		t.Errorf("unexpected transition %+v", last)
	}
	if last.Nowayout != NowayoutFalse {
		t.Errorf("expected the nowayout finding on the change, got %q", last.Nowayout)
	}
	if last.Verification != DisarmVerified {
		t.Errorf("expected verified disarm on the change, got %v", last.Verification)
	}
}

func TestLifecycleConcurrentRequests(t *testing.T) {
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed)

	// Hammer SetDesired from many goroutines while the lifecycle runs.
	// Run with -race: the fencing-gate read (MaintenanceMode) and the
	// state machine must stay consistent.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if (i+j)%2 == 0 {
					env.lifecycle.SetDesired(ModeDisarmed)
				} else {
					env.lifecycle.SetDesired(ModeArmed)
				}
				_ = env.lifecycle.MaintenanceMode()
				_ = env.lifecycle.State()
				_ = env.lifecycle.Blockers()
			}
		}(i)
	}
	wg.Wait()

	// The lifecycle must end in a coherent state for whichever desired
	// mode was requested last.
	env.lifecycle.SetDesired(ModeDisarmed)
	env.waitUntilState(t, NodeStateDisarmed)
}

func TestLifecycleSetDesiredSameModeIsNoOp(t *testing.T) {
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateArmed)

	// Repeated identical requests must not churn the wake channel.
	for i := 0; i < 100; i++ {
		env.lifecycle.SetDesired(ModeArmed)
	}
	select {
	case <-env.lifecycle.wake:
		t.Error("no wake was expected for repeated identical requests")
	default:
	}
}

func TestLifecycleStartsDisarmedStaysDisarmed(t *testing.T) {
	// Agent restart while spec.watchdogMode=Disarmed: the operator arms
	// nothing and constructs the lifecycle as disarmed. A re-request of
	// Disarmed must not open the device.
	env := newLifecycleTest(t, DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "inactive", Identity: "softdog", Dev: "10:130",
		DevNode: "watchdog0",
	}, NodeStateDisarmed)

	env.lifecycle.SetDesired(ModeDisarmed)

	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		if env.device.IsOpen() {
			t.Fatal("a disarmed lifecycle must never open the device")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if env.lifecycle.State() != NodeStateDisarmed {
		t.Errorf("expected to stay disarmed, got %q", env.lifecycle.State())
	}
	if !env.lifecycle.MaintenanceMode() {
		t.Error("maintenance mode must be set while disarmed")
	}
}

func TestLifecycleUnarmedBlockedInitialState(t *testing.T) {
	// A node that deliberately runs without a watchdog (nowayout +
	// Refuse policy) is NOT in maintenance: the software-reboot fallback
	// must stay live, and a re-arm must be attempted (it re-checks the
	// policy via the Device adapter).
	var armed atomic.Bool
	lifecycle := NewLifecycle(LifecycleConfig{
		Device: &observedDevice{
			Device:       &stubDevice{},
			onMagicClose: func() {},
		},
		DevicePath:   "",
		InitialState: NodeStateUnarmedBlocked,
		Logger:       logr.Discard(),
	})
	_ = armed

	if lifecycle.MaintenanceMode() {
		t.Fatal("unarmed-blocked must not be maintenance: the software-reboot fallback stays live")
	}
	if lifecycle.State() != NodeStateUnarmedBlocked {
		t.Fatalf("expected unarmed-blocked, got %q", lifecycle.State())
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = lifecycle.Run(ctx) }()

	// A disarm request is a trivial no-op (nothing was ever armed).
	lifecycle.SetDesired(ModeDisarmed)
	time.Sleep(150 * time.Millisecond)
	if lifecycle.State() != NodeStateUnarmedBlocked {
		t.Errorf("expected to stay unarmed-blocked, got %q", lifecycle.State())
	}

	// A re-arm request attempts the arm (the adapter re-checks the
	// policy; stubDevice always allows, so it succeeds).
	lifecycle.SetDesired(ModeArmed)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && lifecycle.State() != NodeStateArmed {
		time.Sleep(10 * time.Millisecond)
	}
	if lifecycle.State() != NodeStateArmed {
		t.Fatalf("expected re-arm to succeed, got %q", lifecycle.State())
	}
	if lifecycle.MaintenanceMode() {
		t.Error("armed is never maintenance")
	}
}

func TestLifecycleDefaults(t *testing.T) {
	// Zero-ish config must not panic: default prober, default retry
	// interval, discard logger.
	l := NewLifecycle(LifecycleConfig{
		Device:       &stubDevice{},
		InitialState: NodeStateArmed,
	})
	if l.State() != NodeStateArmed {
		t.Errorf("expected initial state, got %q", l.State())
	}
	if l.Nowayout() != NowayoutUnknown {
		t.Error("expected unknown nowayout before the first probe")
	}
}

// stubDevice is a minimal Device with fixed behavior.
type stubDevice struct{}

func (s *stubDevice) Arm() error                 { return nil }
func (s *stubDevice) MagicClose() error          { return nil }
func (s *stubDevice) Pet() error                 { return nil }
func (s *stubDevice) PetInterval() time.Duration { return 10 * time.Millisecond }

func TestFakeDeviceSemantics(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "0", State: "active", Dev: "10:130", DevNode: "watchdog0",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	device, err := NewFakeDevice(f, "watchdog0", "watchdog0")
	if err != nil {
		t.Fatalf("failed to create fake device: %v", err)
	}

	// Normal device: close stops it.
	device.Open = true
	if err := device.MagicClose(); err != nil {
		t.Fatalf("magic close failed: %v", err)
	}
	if device.State() != "inactive" {
		t.Errorf("expected inactive, got %q", device.State())
	}

	// Arm restarts it.
	if err := device.Arm(); err != nil {
		t.Fatalf("arm failed: %v", err)
	}
	if device.State() != "active" || !device.IsOpen() {
		t.Error("expected active+open after arm")
	}

	// Pets are counted.
	before := device.PetsTotal()
	if err := device.Pet(); err != nil {
		t.Fatalf("pet failed: %v", err)
	}
	if device.PetsTotal() != before+1 {
		t.Error("pet count not incremented")
	}

	// nowayout device: close does not stop it.
	if err := f.SetSysfsAttribute("watchdog0", nowayoutFileName, "1"); err != nil {
		t.Fatalf("failed to set nowayout: %v", err)
	}
	if err := device.MagicClose(); err != nil {
		t.Fatalf("magic close failed: %v", err)
	}
	if device.State() != "active" {
		t.Errorf("a nowayout device cannot stop; got %q", device.State())
	}
}

func TestFakeDeviceNoStateAttribute(t *testing.T) {
	f := newFixtureOrFatal(t)
	if err := f.AddDevice(DeviceSpec{
		Name: "watchdog0", Nowayout: "0", Dev: "10:130", DevNode: "watchdog0",
	}); err != nil {
		t.Fatalf("failed to add device: %v", err)
	}
	device, err := NewFakeDevice(f, "watchdog0", "watchdog0")
	if err != nil {
		t.Fatalf("failed to create fake device: %v", err)
	}

	device.Open = true
	if err := device.MagicClose(); err != nil {
		t.Fatalf("magic close failed: %v", err)
	}
	// The state attribute must stay absent (exotic driver simulation).
	if device.State() != "" {
		t.Errorf("state attribute must stay absent, got %q", device.State())
	}
	if device.PetErr != nil {
		t.Fatal("unreachable")
	}
}
