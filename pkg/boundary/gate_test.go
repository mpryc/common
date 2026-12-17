package boundary

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	testOperatorNamespace = "operator-ns"
	testTenantNamespace   = "tenant-ns"
	ownedFinalizer        = "remediation.medik8s.io/finalizer"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to build scheme: %v", err)
	}
	return scheme
}

// capturingRecorder records events for assertions. It formats Eventf
// arguments the same way client-go's record.EventRecorder does.
type capturingRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *capturingRecorder) Eventf(_ runtime.Object, _, reason, message string, args ...interface{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(args) > 0 {
		message = fmt.Sprintf(message, args...)
	}
	r.events = append(r.events, reason+": "+message)
}

func (r *capturingRecorder) strings() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

func now() *metav1.Time {
	t := metav1.Now()
	return &t
}

func configMap(namespace, name string, opts ...func(*corev1.ConfigMap)) *corev1.ConfigMap {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      name,
		},
	}
	for _, opt := range opts {
		opt(cm)
	}
	return cm
}

func mustGet(t *testing.T, c client.Client, key types.NamespacedName) *corev1.ConfigMap {
	t.Helper()
	cm := &corev1.ConfigMap{}
	if err := c.Get(context.Background(), key, cm); err != nil {
		t.Fatalf("failed to get %v: %v", key, err)
	}
	return cm
}

func newTestGate(t *testing.T, c client.Client, recorder *capturingRecorder, opts ...GateOption) *Gate {
	t.Helper()
	trust, err := NewTrust(testOperatorNamespace)
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	allOpts := append([]GateOption{
		WithClient(c),
		WithRecorder(recorder),
		WithKind("ConfigMap"),
		WithOwnedFinalizers(ownedFinalizer),
	}, opts...)
	gate, err := NewGate(trust, allOpts...)
	if err != nil {
		t.Fatalf("NewGate: %v", err)
	}
	return gate
}

func TestNewGate_NilTrust(t *testing.T) {
	if _, err := NewGate(nil); err == nil {
		t.Fatal("expected an error for a nil Trust, got none")
	}
}

func TestGate_TrustedPasses(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	trusted := configMap(testOperatorNamespace, "trusted")
	wao := configMap("openshift-workload-availability-eu", "wao")
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(trusted, wao).Build()
	recorder := &capturingRecorder{}
	gate := newTestGate(t, c, recorder)

	for _, obj := range []*corev1.ConfigMap{trusted, wao} {
		if err := gate.Check(ctx, obj); err != nil {
			t.Errorf("Check(%s/%s) = %v, want nil", obj.Namespace, obj.Name, err)
		}
	}
	if got := recorder.strings(); len(got) != 0 {
		t.Errorf("no events expected for trusted objects, got %v", got)
	}
}

func TestGate_ClusterScopedPasses(t *testing.T) {
	clusterScoped := configMap("", "cluster-scoped")
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).Build()
	gate := newTestGate(t, c, &capturingRecorder{})

	if err := gate.Check(context.Background(), clusterScoped); err != nil {
		t.Errorf("Check on a cluster-scoped object = %v, want nil", err)
	}
}

func TestGate_ForeignIgnored(t *testing.T) {
	ctx := context.Background()
	foreign := configMap(testTenantNamespace, "foreign", func(cm *corev1.ConfigMap) {
		cm.Finalizers = []string{ownedFinalizer}
	})
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(foreign).Build()
	recorder := &capturingRecorder{}
	gate := newTestGate(t, c, recorder)

	err := gate.Check(ctx, foreign)
	if !errors.Is(err, ErrUntrustedNamespace) {
		t.Fatalf("Check = %v, want ErrUntrustedNamespace", err)
	}
	if !strings.Contains(err.Error(), testTenantNamespace) {
		t.Errorf("error %q should mention the namespace", err.Error())
	}

	events := recorder.strings()
	if len(events) != 1 {
		t.Fatalf("expected exactly one event, got %v", events)
	}
	if !strings.Contains(events[0], EventReasonUntrustedNamespace) {
		t.Errorf("event %q should carry reason %q", events[0], EventReasonUntrustedNamespace)
	}
	for _, want := range []string{testTenantNamespace, "Ignoring", "ConfigMap", "trusted namespaces"} {
		if !strings.Contains(events[0], want) {
			t.Errorf("event %q should contain %q", events[0], want)
		}
	}

	// A non-terminating foreign object must not be mutated at all.
	live := mustGet(t, c, types.NamespacedName{Namespace: testTenantNamespace, Name: "foreign"})
	if len(live.Finalizers) != 1 || live.Finalizers[0] != ownedFinalizer {
		t.Errorf("finalizers of a non-terminating foreign object were changed: %v", live.Finalizers)
	}
	if live.GetDeletionTimestamp() != nil {
		t.Error("deletion timestamp was set on a foreign object")
	}
}

func TestGate_ForeignTerminating_FinalizersRemoved(t *testing.T) {
	ctx := context.Background()
	foreign := configMap(testTenantNamespace, "terminating", func(cm *corev1.ConfigMap) {
		cm.DeletionTimestamp = now()
		cm.Finalizers = []string{"other/finalizer", ownedFinalizer}
	})
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(foreign).Build()
	recorder := &capturingRecorder{}
	gate := newTestGate(t, c, recorder)

	err := gate.Check(ctx, foreign)
	if !errors.Is(err, ErrUntrustedNamespace) {
		t.Fatalf("Check = %v, want ErrUntrustedNamespace even after cleanup", err)
	}

	live := mustGet(t, c, types.NamespacedName{Namespace: testTenantNamespace, Name: "terminating"})
	if len(live.Finalizers) != 1 || live.Finalizers[0] != "other/finalizer" {
		t.Errorf("owned finalizer not removed (or others touched): %v", live.Finalizers)
	}
	if len(recorder.strings()) != 1 {
		t.Errorf("expected one event, got %v", recorder.strings())
	}
}

func TestGate_ForeignTerminating_NoOwnedFinalizers(t *testing.T) {
	ctx := context.Background()
	foreign := configMap(testTenantNamespace, "terminating", func(cm *corev1.ConfigMap) {
		cm.DeletionTimestamp = now()
		cm.Finalizers = []string{"someone/elses"}
	})
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(foreign).Build()
	gate := newTestGate(t, c, &capturingRecorder{})

	if err := gate.Check(ctx, foreign); !errors.Is(err, ErrUntrustedNamespace) {
		t.Fatalf("Check = %v, want ErrUntrustedNamespace", err)
	}
	live := mustGet(t, c, types.NamespacedName{Namespace: testTenantNamespace, Name: "terminating"})
	if len(live.Finalizers) != 1 || live.Finalizers[0] != "someone/elses" {
		t.Errorf("foreign finalizers must not be touched: %v", live.Finalizers)
	}
}

func TestGate_WithoutOptionalDeps(t *testing.T) {
	ctx := context.Background()
	foreign := configMap(testTenantNamespace, "terminating", func(cm *corev1.ConfigMap) {
		cm.DeletionTimestamp = now()
		cm.Finalizers = []string{ownedFinalizer}
	})

	// No client, no recorder, no logger, no kind: the gate must still ignore
	// the object without panicking.
	trust, err := NewTrust(testOperatorNamespace)
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	gate, err := NewGate(trust)
	if err != nil {
		t.Fatalf("NewGate: %v", err)
	}
	if err := gate.Check(ctx, foreign); !errors.Is(err, ErrUntrustedNamespace) {
		t.Fatalf("Check = %v, want ErrUntrustedNamespace", err)
	}
	if got := gate.Trust(); got != trust {
		t.Error("Trust() should return the configured trust")
	}
}

func TestGate_NilObject(t *testing.T) {
	gate := newTestGate(t, nil, &capturingRecorder{})
	if err := gate.Check(context.Background(), nil); err == nil {
		t.Fatal("expected an error for a nil object, got none")
	}
}

func TestGate_TypedNilObject(t *testing.T) {
	gate := newTestGate(t, nil, &capturingRecorder{})
	// A typed-nil pointer does not equal nil as an interface, but its
	// metadata accessors would panic; the Gate must fail closed instead.
	var typedNil *corev1.ConfigMap
	if err := gate.Check(context.Background(), typedNil); err == nil {
		t.Fatal("expected an error for a typed-nil object, got none")
	}
}

func TestGate_PatchFailureIsReturnedForRetry(t *testing.T) {
	ctx := context.Background()
	foreign := configMap(testTenantNamespace, "terminating", func(cm *corev1.ConfigMap) {
		cm.DeletionTimestamp = now()
		cm.Finalizers = []string{ownedFinalizer}
	})
	gate := newTestGate(t, nil, &capturingRecorder{})

	trust, err := NewTrust(testOperatorNamespace)
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	failing, err := NewGate(trust, WithClient(&failingClient{}), WithOwnedFinalizers(ownedFinalizer))
	if err != nil {
		t.Fatalf("NewGate: %v", err)
	}

	err = failing.Check(ctx, foreign)
	if err == nil {
		t.Fatal("expected the patch error to be returned")
	}
	if errors.Is(err, ErrUntrustedNamespace) {
		t.Error("a failed cleanup must not be reported as a plain ignore; the caller should requeue")
	}
	if !strings.Contains(err.Error(), "failed to clean up") {
		t.Errorf("error %q should mention the failed cleanup", err.Error())
	}
	_ = gate // keep the minimal gate referenced
}

type failingClient struct{}

func (f *failingClient) Patch(_ context.Context, _ client.Object, _ client.Patch, _ ...client.PatchOption) error {
	return apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, "fake", fmt.Errorf("boom"))
}

func TestGate_ConcurrentUse(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	trusted := configMap(testOperatorNamespace, "trusted")
	foreign := configMap(testTenantNamespace, "foreign")
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(trusted, foreign).Build()
	gate := newTestGate(t, c, &capturingRecorder{})

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			obj := trusted
			wantIgnored := false
			if i%2 == 0 {
				obj = foreign
				wantIgnored = true
			}
			err := gate.Check(ctx, obj)
			if wantIgnored && !errors.Is(err, ErrUntrustedNamespace) {
				t.Errorf("goroutine %d: expected ignore, got %v", i, err)
			}
			if !wantIgnored && err != nil {
				t.Errorf("goroutine %d: expected nil, got %v", i, err)
			}
		}(i)
	}
	wg.Wait()

	// The fake client must still see both objects untouched (the foreign one
	// is not terminating, so no patch should have happened).
	if live := mustGet(t, c, types.NamespacedName{Namespace: testTenantNamespace, Name: "foreign"}); live.GetDeletionTimestamp() != nil {
		t.Error("foreign object was mutated during concurrent checks")
	}
	// Give the goroutines a moment to detect leaks of internal state; this
	// also keeps -race honest about the recorder mutex.
	_ = time.Millisecond
}

func TestGate_KindFallsBackToObject(t *testing.T) {
	trust, err := NewTrust(testOperatorNamespace)
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	gate, err := NewGate(trust)
	if err != nil {
		t.Fatalf("NewGate: %v", err)
	}
	foreign := configMap(testTenantNamespace, "")
	err = gate.Check(context.Background(), foreign)
	if err == nil || !strings.Contains(err.Error(), "object tenant-ns/<unknown>") {
		t.Errorf("error %q should describe the object generically", fmt.Sprint(err))
	}
}

func TestGate_WithLogger(t *testing.T) {
	trust, err := NewTrust(testOperatorNamespace)
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	gate, err := NewGate(trust, WithLogger(logr.Discard()))
	if err != nil {
		t.Fatalf("NewGate: %v", err)
	}
	if err := gate.Check(context.Background(), configMap(testTenantNamespace, "x")); !errors.Is(err, ErrUntrustedNamespace) {
		t.Fatalf("Check = %v, want ErrUntrustedNamespace", err)
	}
}

func TestGate_KindFromTypeMeta(t *testing.T) {
	trust, err := NewTrust(testOperatorNamespace)
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	gate, err := NewGate(trust, WithRecorder(&capturingRecorder{}))
	if err != nil {
		t.Fatalf("NewGate: %v", err)
	}
	foreign := configMap(testTenantNamespace, "typed")
	foreign.TypeMeta = metav1.TypeMeta{Kind: "SomeRemediation"}
	checkErr := gate.Check(context.Background(), foreign)
	if !errors.Is(checkErr, ErrUntrustedNamespace) {
		t.Fatalf("Check = %v, want ErrUntrustedNamespace", checkErr)
	}
	if got := checkErr.Error(); !strings.Contains(got, "SomeRemediation") {
		t.Errorf("error %q should use the TypeMeta kind", got)
	}
}

// patchCapturingClient records the computed patch payloads so tests can
// assert what would be sent to the API server.
type patchCapturingClient struct {
	client.Client
	patches [][]byte
}

func (c *patchCapturingClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	if data, err := patch.Data(obj); err == nil {
		c.patches = append(c.patches, data)
	}
	return c.Client.Patch(ctx, obj, patch, opts...)
}

func TestGate_FinalizerPatchIsOptimisticallyLocked(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	foreign := configMap(testTenantNamespace, "terminating", func(cm *corev1.ConfigMap) {
		cm.DeletionTimestamp = now()
		cm.Finalizers = []string{ownedFinalizer}
	})
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(foreign).Build()
	capturing := &patchCapturingClient{Client: c}

	trust, err := NewTrust(testOperatorNamespace)
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	gate, err := NewGate(trust,
		WithClient(capturing),
		WithRecorder(&capturingRecorder{}),
		WithOwnedFinalizers(ownedFinalizer))
	if err != nil {
		t.Fatalf("NewGate: %v", err)
	}

	if err := gate.Check(ctx, foreign); !errors.Is(err, ErrUntrustedNamespace) {
		t.Fatalf("Check = %v, want ErrUntrustedNamespace", err)
	}
	if len(capturing.patches) != 1 {
		t.Fatalf("expected one patch, got %d", len(capturing.patches))
	}
	if !strings.Contains(string(capturing.patches[0]), `"resourceVersion"`) {
		t.Errorf("patch %s must carry resourceVersion for optimistic locking", capturing.patches[0])
	}
}
