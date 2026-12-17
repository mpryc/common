package boundary

import (
	"context"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type failingLister struct{}

func (f *failingLister) List(_ context.Context, _ client.ObjectList, _ ...client.ListOption) error {
	return fmt.Errorf("list boom")
}

func TestPreflight(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	trust := mustTrust(t)

	terminating := configMap(testTenantNamespace, "dying", func(cm *corev1.ConfigMap) {
		cm.DeletionTimestamp = now()
		cm.Finalizers = []string{ownedFinalizer}
	})

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		configMap(testOperatorNamespace, "mine"),
		configMap("openshift-workload-availability-eu", "wao"),
		configMap(testTenantNamespace, "foreign"),
		terminating,
	).Build()

	result, err := Preflight(ctx, c, trust, &corev1.ConfigMapList{})
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if !result.HasIgnored() {
		t.Fatal("expected ignored objects, got none")
	}
	if len(result.Ignored) != 2 {
		t.Fatalf("expected 2 ignored objects, got %d: %+v", len(result.Ignored), result.Ignored)
	}

	byName := map[string]IgnoredObject{}
	for _, o := range result.Ignored {
		byName[o.Name] = o
	}
	foreign, ok := byName["foreign"]
	if !ok {
		t.Fatalf("foreign object missing from %v", byName)
	}
	if foreign.Kind != "ConfigMap" || foreign.Namespace != testTenantNamespace || foreign.Terminating {
		t.Errorf("unexpected foreign entry: %+v", foreign)
	}
	dying, ok := byName["dying"]
	if !ok {
		t.Fatalf("terminating object missing from %v", byName)
	}
	if !dying.Terminating {
		t.Error("terminating flag not set")
	}
	if len(dying.Finalizers) != 1 || dying.Finalizers[0] != ownedFinalizer {
		t.Errorf("finalizers not reported: %v", dying.Finalizers)
	}

	summary := result.String()
	for _, want := range []string{"2 object(s)", "ConfigMap tenant-ns/foreign", "ConfigMap tenant-ns/dying"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary %q should contain %q", summary, want)
		}
	}
}

func TestPreflight_EmptyCluster(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).Build()
	result, err := Preflight(context.Background(), c, mustTrust(t), &corev1.ConfigMapList{})
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if result.HasIgnored() {
		t.Errorf("expected no ignored objects, got %v", result.Ignored)
	}
	if got := result.String(); got != "" {
		t.Errorf("String() = %q, want empty", got)
	}
}

func TestPreflight_PrototypeNotMutated(t *testing.T) {
	prototype := &corev1.ConfigMapList{}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(
		configMap(testTenantNamespace, "foreign"),
	).Build()

	if _, err := Preflight(context.Background(), c, mustTrust(t), prototype); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if len(prototype.Items) != 0 {
		t.Errorf("prototype list was mutated: %d items", len(prototype.Items))
	}
}

func TestPreflight_Errors(t *testing.T) {
	ctx := context.Background()
	trust := mustTrust(t)

	if _, err := Preflight(ctx, nil, trust, &corev1.ConfigMapList{}); err == nil {
		t.Error("expected an error for a nil lister")
	}
	if _, err := Preflight(ctx, &failingLister{}, trust, &corev1.ConfigMapList{}); err == nil {
		t.Error("expected the lister error to propagate")
	}
	if _, err := Preflight(ctx, &failingLister{}, trust, nil); err == nil {
		t.Error("expected an error for a nil list prototype, got none")
	}
	if _, err := Preflight(ctx, &failingLister{}, nil, &corev1.ConfigMapList{}); err == nil {
		t.Error("expected an error for a nil trust")
	}
}

func TestKindOf(t *testing.T) {
	if got := kindOf(nil); got != "object" {
		t.Errorf("kindOf(nil) = %q, want object", got)
	}
	if got := kindOf(&corev1.ConfigMap{}); got != "ConfigMap" {
		t.Errorf("kindOf(&ConfigMap{}) = %q, want ConfigMap", got)
	}
}
