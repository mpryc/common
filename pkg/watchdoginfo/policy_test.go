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

import "testing"

func TestNowayoutPolicyMatrix(t *testing.T) {
	testCases := []struct {
		policy   NowayoutPolicy
		nowayout NowayoutValue
		allows   bool
	}{
		// WarnAndArm: zero-regression default, arms everything.
		{PolicyWarnAndArm, NowayoutTrue, true},
		{PolicyWarnAndArm, NowayoutFalse, true},
		{PolicyWarnAndArm, NowayoutUnknown, true},
		// Absent (zero value) behaves exactly like WarnAndArm.
		{"", NowayoutTrue, true},
		{"", NowayoutFalse, true},
		{"", NowayoutUnknown, true},
		// Refuse: only definitively-clean devices arm.
		{PolicyRefuse, NowayoutTrue, false},
		{PolicyRefuse, NowayoutFalse, true},
		// Unknown is treated conservatively as nowayout under Refuse.
		{PolicyRefuse, NowayoutUnknown, false},
		// AllowNowayout: the explicit opt-in.
		{PolicyAllowNowayout, NowayoutTrue, true},
		{PolicyAllowNowayout, NowayoutFalse, true},
		{PolicyAllowNowayout, NowayoutUnknown, true},
		// Hand-edited garbage never widens the gate.
		{"banana", NowayoutTrue, true}, // garbage normalizes to WarnAndArm (today's behavior)
	}

	for _, tc := range testCases {
		if got := tc.policy.AllowsArming(tc.nowayout); got != tc.allows {
			t.Errorf("policy %q + nowayout %q: expected %v, got %v",
				tc.policy, tc.nowayout, tc.allows, got)
		}
	}
}

func TestNowayoutPolicyNormalize(t *testing.T) {
	if (NowayoutPolicy("")).Normalize() != PolicyWarnAndArm {
		t.Error("empty policy must normalize to WarnAndArm")
	}
	if (NowayoutPolicy("Refuse")).Normalize() != PolicyRefuse {
		t.Error("Refuse must normalize to itself")
	}
	if (NowayoutPolicy("garbage")).Normalize() != PolicyWarnAndArm {
		t.Error("garbage policy must normalize to WarnAndArm (never wider than today)")
	}
}

func TestDisarmPolicyNormalize(t *testing.T) {
	if (DisarmPolicy("")).Normalize() != DisarmPolicyBlock {
		t.Error("empty disarm policy must normalize to Block")
	}
	if (DisarmPolicy("AllowWithWarning")).Normalize() != DisarmPolicyAllowWithWarning {
		t.Error("AllowWithWarning must normalize to itself")
	}
	if (DisarmPolicy("garbage")).Normalize() != DisarmPolicyBlock {
		t.Error("garbage disarm policy must normalize to Block (never bypass the gate)")
	}
}

func TestModeNormalize(t *testing.T) {
	if Mode("").Normalize() != ModeArmed {
		t.Error("empty mode must normalize to Armed")
	}
	if Mode("Disarmed").Normalize() != ModeDisarmed {
		t.Error("Disarmed must normalize to itself")
	}
	if Mode("banana").Normalize() != ModeArmed {
		t.Error("garbage mode must normalize to Armed (today's behavior)")
	}
}
