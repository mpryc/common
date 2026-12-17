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
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestAggregateDisarmedStrictSemantics(t *testing.T) {
	now := time.Now()
	generation := int64(7)

	baseReport := func(node string, state NodeState) NodeReport {
		return NodeReport{
			NodeName:           node,
			State:              state,
			Nowayout:           NowayoutFalse,
			ObservedGeneration: generation,
			LastReportTime:     now,
		}
	}

	t.Run("no reports at all is never a success", func(t *testing.T) {
		rollup := Aggregate(ModeDisarmed, generation, nil, now, DefaultFreshnessWindow)
		if rollup.Disarmed.Status != metav1.ConditionFalse ||
			rollup.Disarmed.Reason != ReasonAgentReportsStale {
			t.Errorf("expected False/AgentReportsStale, got %s/%s", rollup.Disarmed.Status, rollup.Disarmed.Reason)
		}
		if !strings.Contains(rollup.Disarmed.Message, "no agent reports") {
			t.Errorf("unexpected message: %q", rollup.Disarmed.Message)
		}
	})

	t.Run("all nodes disarmed is True/AllNodesDisarmed", func(t *testing.T) {
		reports := []NodeReport{baseReport("a", NodeStateDisarmed), baseReport("b", NodeStateDisarmed)}
		rollup := Aggregate(ModeDisarmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.Disarmed.Status != metav1.ConditionTrue ||
			rollup.Disarmed.Reason != ReasonAllNodesDisarmed {
			t.Errorf("expected True/AllNodesDisarmed, got %s/%s", rollup.Disarmed.Status, rollup.Disarmed.Reason)
		}
		if len(rollup.Nodes.Disarmed) != 2 {
			t.Errorf("expected 2 disarmed nodes, got %v", rollup.Nodes.Disarmed)
		}
	})

	t.Run("armed node blocks with PartialDisarm", func(t *testing.T) {
		reports := []NodeReport{baseReport("a", NodeStateDisarmed), baseReport("b", NodeStateArmed)}
		rollup := Aggregate(ModeDisarmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.Disarmed.Status != metav1.ConditionFalse ||
			rollup.Disarmed.Reason != ReasonPartialDisarm {
			t.Errorf("expected False/PartialDisarm, got %s/%s", rollup.Disarmed.Status, rollup.Disarmed.Reason)
		}
		if !strings.Contains(rollup.Disarmed.Message, "still armed on node(s): b") {
			t.Errorf("unexpected message: %q", rollup.Disarmed.Message)
		}
	})

	t.Run("nowayout-hold node blocks with the planned-reboot action", func(t *testing.T) {
		reports := []NodeReport{baseReport("c", NodeStateNowayoutHold)}
		rollup := Aggregate(ModeDisarmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.Disarmed.Status != metav1.ConditionFalse ||
			rollup.Disarmed.Reason != ReasonPartialDisarm {
			t.Errorf("expected False/PartialDisarm, got %s/%s", rollup.Disarmed.Status, rollup.Disarmed.Reason)
		}
		if !strings.Contains(rollup.Disarmed.Message, "nowayout-hold on node(s): c") ||
			!strings.Contains(rollup.Disarmed.Message, "controlled node reboot") {
			t.Errorf("unexpected message: %q", rollup.Disarmed.Message)
		}
	})

	t.Run("stale report blocks with AgentReportsStale", func(t *testing.T) {
		old := baseReport("old", NodeStateDisarmed)
		old.LastReportTime = now.Add(-2 * DefaultFreshnessWindow)
		fresh := baseReport("fresh", NodeStateDisarmed)
		rollup := Aggregate(ModeDisarmed, generation, []NodeReport{old, fresh}, now, DefaultFreshnessWindow)
		if rollup.Disarmed.Status != metav1.ConditionFalse ||
			rollup.Disarmed.Reason != ReasonAgentReportsStale {
			t.Errorf("expected False/AgentReportsStale, got %s/%s", rollup.Disarmed.Status, rollup.Disarmed.Reason)
		}
		if !strings.Contains(rollup.Disarmed.Message, "old") {
			t.Errorf("stale node should be named, got %q", rollup.Disarmed.Message)
		}
		if len(rollup.Nodes.Stale) != 1 || rollup.Nodes.Stale[0] != "old" {
			t.Errorf("expected old in the stale list, got %v", rollup.Nodes.Stale)
		}
		// A stale report never lands in a state list.
		if len(rollup.Nodes.Disarmed) != 1 {
			t.Errorf("expected only the fresh report counted, got %v", rollup.Nodes.Disarmed)
		}
	})

	t.Run("report from an older generation is stale and never confirms", func(t *testing.T) {
		previousGen := baseReport("a", NodeStateDisarmed)
		previousGen.ObservedGeneration = generation - 1
		rollup := Aggregate(ModeDisarmed, generation, []NodeReport{previousGen}, now, DefaultFreshnessWindow)
		if rollup.Disarmed.Status != metav1.ConditionFalse ||
			rollup.Disarmed.Reason != ReasonAgentReportsStale {
			t.Errorf("expected False/AgentReportsStale for old generation, got %s/%s",
				rollup.Disarmed.Status, rollup.Disarmed.Reason)
		}
		if len(rollup.Nodes.Stale) != 1 {
			t.Errorf("expected the old-generation report in Stale, got %v", rollup.Nodes.Stale)
		}
	})

	t.Run("unknown state blocks with PartialDisarm", func(t *testing.T) {
		reports := []NodeReport{baseReport("a", NodeStateDisarmed), baseReport("b", NodeStateUnknown)}
		rollup := Aggregate(ModeDisarmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.Disarmed.Status != metav1.ConditionFalse ||
			rollup.Disarmed.Reason != ReasonPartialDisarm {
			t.Errorf("expected False/PartialDisarm, got %s/%s", rollup.Disarmed.Status, rollup.Disarmed.Reason)
		}
		if !strings.Contains(rollup.Disarmed.Message, "b") {
			t.Errorf("unknown node should be named, got %q", rollup.Disarmed.Message)
		}
	})

	t.Run("unarmed-blocked nodes do not block a disarm", func(t *testing.T) {
		reports := []NodeReport{baseReport("a", NodeStateDisarmed), baseReport("f", NodeStateUnarmedBlocked)}
		rollup := Aggregate(ModeDisarmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.Disarmed.Status != metav1.ConditionTrue ||
			rollup.Disarmed.Reason != ReasonAllNodesDisarmed {
			t.Errorf("expected True/AllNodesDisarmed, got %s/%s", rollup.Disarmed.Status, rollup.Disarmed.Reason)
		}
		if !strings.Contains(rollup.Disarmed.Message, "f") {
			t.Errorf("unarmed node should be called out, got %q", rollup.Disarmed.Message)
		}
		if len(rollup.Nodes.ArmingBlocked) != 1 {
			t.Errorf("expected the unarmed node in ArmingBlocked, got %v", rollup.Nodes.ArmingBlocked)
		}
	})

	t.Run("definitive blockers beat staleness for the reason", func(t *testing.T) {
		stale := baseReport("stale", NodeStateDisarmed)
		stale.LastReportTime = now.Add(-time.Hour)
		reports := []NodeReport{baseReport("hold", NodeStateNowayoutHold), stale}
		rollup := Aggregate(ModeDisarmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.Disarmed.Reason != ReasonPartialDisarm {
			t.Errorf("expected PartialDisarm to win over stale, got %s", rollup.Disarmed.Reason)
		}
		if !strings.Contains(rollup.Disarmed.Message, "stale") {
			t.Errorf("stale node should still be named, got %q", rollup.Disarmed.Message)
		}
	})

	t.Run("freshness window defaults when zero", func(t *testing.T) {
		report := baseReport("a", NodeStateDisarmed)
		report.LastReportTime = now.Add(-DefaultFreshnessWindow + time.Minute)
		rollup := Aggregate(ModeDisarmed, generation, []NodeReport{report}, now, 0)
		if rollup.Disarmed.Status != metav1.ConditionTrue {
			t.Errorf("expected True with the default freshness window, got %s", rollup.Disarmed.Status)
		}
	})
}

func TestAggregateArmedSymmetry(t *testing.T) {
	now := time.Now()
	generation := int64(3)

	report := func(node string, state NodeState) NodeReport {
		return NodeReport{
			NodeName:           node,
			State:              state,
			Nowayout:           NowayoutFalse,
			ObservedGeneration: generation,
			LastReportTime:     now,
		}
	}

	t.Run("all nodes armed is True/AllNodesArmed", func(t *testing.T) {
		reports := []NodeReport{report("a", NodeStateArmed), report("b", NodeStateArmed)}
		rollup := Aggregate(ModeArmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.Armed.Status != metav1.ConditionTrue ||
			rollup.Armed.Reason != ReasonAllNodesArmed {
			t.Errorf("expected True/AllNodesArmed, got %s/%s", rollup.Armed.Status, rollup.Armed.Reason)
		}
	})

	t.Run("disarmed node blocks with PartialArm", func(t *testing.T) {
		reports := []NodeReport{report("a", NodeStateArmed), report("b", NodeStateDisarmed)}
		rollup := Aggregate(ModeArmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.Armed.Status != metav1.ConditionFalse ||
			rollup.Armed.Reason != ReasonPartialArm {
			t.Errorf("expected False/PartialArm, got %s/%s", rollup.Armed.Status, rollup.Armed.Reason)
		}
	})

	t.Run("unarmed-blocked node blocks the armed gate", func(t *testing.T) {
		reports := []NodeReport{report("a", NodeStateArmed), report("f", NodeStateUnarmedBlocked)}
		rollup := Aggregate(ModeArmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.Armed.Status != metav1.ConditionFalse ||
			rollup.Armed.Reason != ReasonPartialArm {
			t.Errorf("expected False/PartialArm, got %s/%s", rollup.Armed.Status, rollup.Armed.Reason)
		}
		if !strings.Contains(rollup.Armed.Message, "unarmed by design") {
			t.Errorf("unexpected message: %q", rollup.Armed.Message)
		}
	})

	t.Run("stale reports block with AgentReportsStale", func(t *testing.T) {
		stale := report("old", NodeStateArmed)
		stale.LastReportTime = now.Add(-time.Hour)
		rollup := Aggregate(ModeArmed, generation, []NodeReport{stale}, now, DefaultFreshnessWindow)
		if rollup.Armed.Status != metav1.ConditionFalse ||
			rollup.Armed.Reason != ReasonAgentReportsStale {
			t.Errorf("expected False/AgentReportsStale, got %s/%s", rollup.Armed.Status, rollup.Armed.Reason)
		}
	})

	t.Run("no reports is never armed", func(t *testing.T) {
		rollup := Aggregate(ModeArmed, generation, nil, now, DefaultFreshnessWindow)
		if rollup.Armed.Status != metav1.ConditionFalse {
			t.Errorf("expected False with no reports, got %s", rollup.Armed.Status)
		}
	})
}

func TestAggregateNowayoutDetected(t *testing.T) {
	now := time.Now()
	generation := int64(1)

	t.Run("nowayout report detected", func(t *testing.T) {
		reports := []NodeReport{{
			NodeName: "node-a", State: NodeStateArmed, Nowayout: NowayoutTrue,
			ObservedGeneration: generation, LastReportTime: now,
		}}
		rollup := Aggregate(ModeArmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.NowayoutDetected.Status != metav1.ConditionTrue ||
			rollup.NowayoutDetected.Reason != ReasonNowayoutDetected {
			t.Errorf("expected True/NowayoutDetected, got %s/%s",
				rollup.NowayoutDetected.Status, rollup.NowayoutDetected.Reason)
		}
		if !strings.Contains(rollup.NowayoutDetected.Message, "node-a") {
			t.Errorf("node should be named, got %q", rollup.NowayoutDetected.Message)
		}
	})

	t.Run("nowayout-hold state implies detected even without the flag", func(t *testing.T) {
		reports := []NodeReport{{
			NodeName: "node-a", State: NodeStateNowayoutHold, Nowayout: NowayoutUnknown,
			ObservedGeneration: generation, LastReportTime: now,
		}}
		rollup := Aggregate(ModeDisarmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.NowayoutDetected.Status != metav1.ConditionTrue {
			t.Errorf("expected True, got %s", rollup.NowayoutDetected.Status)
		}
	})

	t.Run("the finding is durable across stale reports", func(t *testing.T) {
		stale := NodeReport{
			NodeName: "node-a", State: NodeStateNowayoutHold, Nowayout: NowayoutTrue,
			ObservedGeneration: generation - 1, LastReportTime: now.Add(-time.Hour),
		}
		rollup := Aggregate(ModeDisarmed, generation, []NodeReport{stale}, now, DefaultFreshnessWindow)
		if rollup.NowayoutDetected.Status != metav1.ConditionTrue {
			t.Errorf("nowayout must survive stale reports, got %s", rollup.NowayoutDetected.Status)
		}
	})

	t.Run("no nowayout on any reporting node", func(t *testing.T) {
		reports := []NodeReport{{
			NodeName: "node-a", State: NodeStateArmed, Nowayout: NowayoutFalse,
			ObservedGeneration: generation, LastReportTime: now,
		}}
		rollup := Aggregate(ModeArmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.NowayoutDetected.Status != metav1.ConditionFalse ||
			rollup.NowayoutDetected.Reason != ReasonNoNowayoutDetected {
			t.Errorf("expected False/NoNowayoutDetected, got %s/%s",
				rollup.NowayoutDetected.Status, rollup.NowayoutDetected.Reason)
		}
	})

	t.Run("no reports at all", func(t *testing.T) {
		rollup := Aggregate(ModeArmed, generation, nil, now, DefaultFreshnessWindow)
		if rollup.NowayoutDetected.Status != metav1.ConditionFalse {
			t.Errorf("expected False, got %s", rollup.NowayoutDetected.Status)
		}
	})
}

func TestAggregateDisarmBlocked(t *testing.T) {
	now := time.Now()
	generation := int64(5)

	report := func(node string, blockers []string) NodeReport {
		return NodeReport{
			NodeName:           node,
			State:              NodeStateArmed,
			Nowayout:           NowayoutFalse,
			ObservedGeneration: generation,
			LastReportTime:     now,
			DisarmBlockedBy:    blockers,
		}
	}

	t.Run("no blockers", func(t *testing.T) {
		rollup := Aggregate(ModeDisarmed, generation, []NodeReport{report("a", nil)}, now, DefaultFreshnessWindow)
		if rollup.DisarmBlocked.Status != metav1.ConditionFalse ||
			rollup.DisarmBlocked.Reason != ReasonDisarmNotBlocked {
			t.Errorf("expected False/DisarmNotBlocked, got %s/%s",
				rollup.DisarmBlocked.Status, rollup.DisarmBlocked.Reason)
		}
	})

	t.Run("blocked disarm names node and CRs", func(t *testing.T) {
		reports := []NodeReport{
			report("a", nil),
			report("b", []string{"SelfNodeRemediation/b-unhealthy"}),
		}
		rollup := Aggregate(ModeDisarmed, generation, reports, now, DefaultFreshnessWindow)
		if rollup.DisarmBlocked.Status != metav1.ConditionTrue ||
			rollup.DisarmBlocked.Reason != ReasonDisarmBlocked {
			t.Errorf("expected True/DisarmBlocked, got %s/%s",
				rollup.DisarmBlocked.Status, rollup.DisarmBlocked.Reason)
		}
		if !strings.Contains(rollup.DisarmBlocked.Message, "node b") ||
			!strings.Contains(rollup.DisarmBlocked.Message, "SelfNodeRemediation/b-unhealthy") {
			t.Errorf("unexpected message: %q", rollup.DisarmBlocked.Message)
		}
	})
}

func TestAggregateDeterminism(t *testing.T) {
	now := time.Now()
	generation := int64(2)
	reports := []NodeReport{}
	for _, name := range []string{"c", "a", "b"} {
		reports = append(reports, NodeReport{
			NodeName:           name,
			State:              NodeStateDisarmed,
			Nowayout:           NowayoutFalse,
			ObservedGeneration: generation,
			LastReportTime:     now,
		})
	}

	rollup := Aggregate(ModeDisarmed, generation, reports, now, DefaultFreshnessWindow)
	expected := []string{"a", "b", "c"}
	for i, name := range expected {
		if rollup.Nodes.Disarmed[i] != name {
			t.Fatalf("expected sorted list %v, got %v", expected, rollup.Nodes.Disarmed)
		}
	}
	if rollup.Disarmed.ObservedGeneration != generation {
		t.Errorf("expected observed generation %d, got %d", generation, rollup.Disarmed.ObservedGeneration)
	}
}

func TestStringers(t *testing.T) {
	if ModeArmed.String() != "Armed" {
		t.Error("ModeArmed stringer broken")
	}
	if NodeStateNowayoutHold.String() != "nowayout-hold" {
		t.Error("NodeStateNowayoutHold stringer broken")
	}
	if NowayoutTrue.String() != "true" {
		t.Error("NowayoutTrue stringer broken")
	}
}
