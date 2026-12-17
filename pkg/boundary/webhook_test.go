package boundary

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func mustTrust(t *testing.T) *Trust {
	t.Helper()
	trust, err := NewTrust(testOperatorNamespace)
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	return trust
}

func TestValidateAdmission(t *testing.T) {
	trust := mustTrust(t)
	deletionTime := metav1.NewTime(time.Now())

	testCases := []struct {
		name          string
		obj           *corev1.ConfigMap
		old           *corev1.ConfigMap
		wantErr       bool
		wantUntrusted bool
	}{
		{
			name: "create in the operator namespace",
			obj:  configMap(testOperatorNamespace, "ok"),
		},
		{
			name: "create in a prefix-trusted namespace",
			obj:  configMap("openshift-workload-availability-eu", "ok"),
		},
		{
			name: "create cluster-scoped",
			obj:  configMap("", "ok"),
		},
		{
			name:          "create in a tenant namespace",
			obj:           configMap(testTenantNamespace, "bad"),
			wantErr:       true,
			wantUntrusted: true,
		},
		{
			name:          "update in a tenant namespace",
			obj:           configMap(testTenantNamespace, "bad"),
			old:           configMap(testTenantNamespace, "bad"),
			wantErr:       true,
			wantUntrusted: true,
		},
		{
			name: "update of a terminating object is exempt",
			obj:  configMap(testTenantNamespace, "dying"),
			old: configMap(testTenantNamespace, "dying", func(cm *corev1.ConfigMap) {
				cm.DeletionTimestamp = &deletionTime
			}),
		},
		{
			name: "update in the operator namespace",
			obj:  configMap(testOperatorNamespace, "ok"),
			old:  configMap(testOperatorNamespace, "ok"),
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var obj, old client.Object
			if tc.obj != nil {
				obj = tc.obj
			}
			if tc.old != nil {
				old = tc.old
			}
			err := trust.ValidateAdmission(obj, old)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got none")
				}
				var untrusted *UntrustedNamespaceError
				if tc.wantUntrusted && !errors.As(err, &untrusted) {
					t.Errorf("error %q should be an *UntrustedNamespaceError", err.Error())
				}
				if tc.wantUntrusted && untrusted != nil {
					if untrusted.Namespace != testTenantNamespace {
						t.Errorf("error namespace = %q, want %q", untrusted.Namespace, testTenantNamespace)
					}
					if !strings.Contains(untrusted.Error(), testTenantNamespace) ||
						!strings.Contains(untrusted.Error(), "trusted namespaces") {
						t.Errorf("message %q should name the namespace and the trusted set", untrusted.Error())
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
		})
	}
}

func TestValidateAdmission_NilObject(t *testing.T) {
	if err := mustTrust(t).ValidateAdmission(nil, nil); err == nil {
		t.Fatal("expected an error for a nil object, got none")
	}
}

func TestValidateAdmission_TypedNil(t *testing.T) {
	trust := mustTrust(t)

	// A typed-nil new object fails closed like a nil one.
	var typedNilObj *corev1.ConfigMap
	if err := trust.ValidateAdmission(typedNilObj, nil); err == nil {
		t.Fatal("expected an error for a typed-nil object, got none")
	}

	// A typed-nil old object is treated as absent (its documented value
	// for creates): validation proceeds on the new object's own merits.
	tenant := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: "cm", Namespace: testTenantNamespace,
	}}
	if err := trust.ValidateAdmission(tenant, typedNilObj); err == nil {
		t.Fatal("expected an untrusted-namespace denial with a typed-nil old object")
	}

	operator := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: "cm", Namespace: testOperatorNamespace,
	}}
	if err := trust.ValidateAdmission(operator, typedNilObj); err != nil {
		t.Fatalf("expected a trusted object to pass with a typed-nil old object, got %v", err)
	}
}

func TestUntrustedNamespaceError_Message(t *testing.T) {
	e := &UntrustedNamespaceError{Namespace: "tenant-ns", Trusted: "operator-ns, prefix*"}
	if got := e.Error(); !strings.Contains(got, "object") || !strings.Contains(got, "<unknown>") {
		t.Errorf("message %q should fall back to object/<unknown>", got)
	}
	e = &UntrustedNamespaceError{Kind: "SelfNodeRemediation", Name: "node-1", Namespace: "tenant-ns", Trusted: "op-ns"}
	want := `SelfNodeRemediation "node-1" is only allowed to be created in trusted namespaces: op-ns (got namespace "tenant-ns")`
	if got := e.Error(); got != want {
		t.Errorf("message =\n%q\nwant\n%q", got, want)
	}
}

func newWebhookHandler(t *testing.T) *WebhookHandler {
	t.Helper()
	handler, err := NewWebhookHandler(mustTrust(t), clientgoscheme.Scheme, &corev1.ConfigMap{}, "ConfigMap")
	if err != nil {
		t.Fatalf("NewWebhookHandler: %v", err)
	}
	return handler
}

func admissionRequest(op admissionv1.Operation, ns string, obj *corev1.ConfigMap) admission.Request {
	req := admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		Operation: op,
		Namespace: ns,
	}}
	if obj != nil {
		raw, err := json.Marshal(obj)
		if err != nil {
			panic(err)
		}
		req.Object = runtime.RawExtension{Raw: raw}
	}
	return req
}

func TestWebhookHandler_Handle(t *testing.T) {
	ctx := context.Background()
	handler := newWebhookHandler(t)

	t.Run("create trusted", func(t *testing.T) {
		resp := handler.Handle(ctx, admissionRequest(admissionv1.Create, testOperatorNamespace,
			configMap(testOperatorNamespace, "cm")))
		if !resp.Allowed {
			t.Errorf("expected Allowed, got %+v", resp)
		}
	})

	t.Run("create foreign", func(t *testing.T) {
		resp := handler.Handle(ctx, admissionRequest(admissionv1.Create, testTenantNamespace,
			configMap(testTenantNamespace, "cm")))
		if resp.Allowed {
			t.Fatal("expected a denial")
		}
		if !strings.Contains(string(resp.Result.Reason), "only allowed to be created in trusted namespaces") {
			t.Errorf("message %q should be the boundary denial", resp.Result.Reason)
		}
		if !strings.Contains(string(resp.Result.Reason), "ConfigMap") {
			t.Errorf("message %q should carry the configured kind", resp.Result.Reason)
		}
	})

	t.Run("update foreign", func(t *testing.T) {
		resp := handler.Handle(ctx, admissionRequest(admissionv1.Update, testTenantNamespace,
			configMap(testTenantNamespace, "cm")))
		if resp.Allowed {
			t.Fatal("expected a denial for a foreign update")
		}
	})

	t.Run("update terminating is allowed", func(t *testing.T) {
		deletionTime := metav1.NewTime(time.Now())
		old := configMap(testTenantNamespace, "cm", func(cm *corev1.ConfigMap) {
			cm.DeletionTimestamp = &deletionTime
		})
		req := admissionRequest(admissionv1.Update, testTenantNamespace,
			configMap(testTenantNamespace, "cm"))
		raw, err := json.Marshal(old)
		if err != nil {
			t.Fatal(err)
		}
		req.OldObject = runtime.RawExtension{Raw: raw}

		if resp := handler.Handle(ctx, req); !resp.Allowed {
			t.Errorf("expected Allowed for a terminating update, got %+v", resp)
		}
	})

	t.Run("delete is always allowed", func(t *testing.T) {
		resp := handler.Handle(ctx, admissionRequest(admissionv1.Delete, testTenantNamespace, nil))
		if !resp.Allowed {
			t.Errorf("expected Allowed for delete, got %+v", resp)
		}
	})

	t.Run("undecodable payload is denied (fail closed)", func(t *testing.T) {
		req := admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			Namespace: testTenantNamespace,
			Object:    runtime.RawExtension{Raw: []byte("this is not json")},
		}}
		resp := handler.Handle(ctx, req)
		if resp.Allowed {
			t.Fatal("expected a denial for an undecodable payload")
		}
		if !strings.Contains(string(resp.Result.Reason), "failed to decode") {
			t.Errorf("message %q should mention the decode failure", resp.Result.Reason)
		}
	})

	t.Run("namespace taken from the request when missing on the object", func(t *testing.T) {
		// Some API versions omit metadata.namespace from the object body and
		// carry it on the request. The handler must use the request value.
		body := map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"metadata":   map[string]interface{}{"name": "cm"},
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			Namespace: testTenantNamespace,
			Object:    runtime.RawExtension{Raw: raw},
		}}
		if resp := handler.Handle(ctx, req); resp.Allowed {
			t.Fatal("expected a denial using the request namespace")
		}

		req.Namespace = testOperatorNamespace
		if resp := handler.Handle(ctx, req); !resp.Allowed {
			t.Errorf("expected Allowed for the operator namespace, got %+v", resp)
		}
	})
}

func TestWebhookHandler_Constructor(t *testing.T) {
	scheme := clientgoscheme.Scheme
	if _, err := NewWebhookHandler(nil, scheme, &corev1.ConfigMap{}, "ConfigMap"); err == nil {
		t.Error("expected an error for a nil Trust")
	}
	if _, err := NewWebhookHandler(mustTrust(t), scheme, nil, "ConfigMap"); err == nil {
		t.Error("expected an error for a nil prototype")
	}
	var typedNilPrototype *corev1.ConfigMap
	if _, err := NewWebhookHandler(mustTrust(t), scheme, typedNilPrototype, "ConfigMap"); err == nil {
		t.Error("expected an error for a typed-nil prototype (its DeepCopyObject would panic)")
	}
	if _, err := NewWebhookHandler(mustTrust(t), nil, &corev1.ConfigMap{}, "ConfigMap"); err == nil {
		t.Error("expected an error for a nil scheme (decoder cannot be built)")
	}
}

func TestWebhookHandler_WithWebhookLogger(t *testing.T) {
	handler, err := NewWebhookHandler(mustTrust(t), clientgoscheme.Scheme, &corev1.ConfigMap{},
		"ConfigMap", WithWebhookLogger(logr.Discard()))
	if err != nil {
		t.Fatalf("NewWebhookHandler: %v", err)
	}
	resp := handler.Handle(context.Background(), admissionRequest(admissionv1.Create, testTenantNamespace,
		configMap(testTenantNamespace, "cm")))
	if resp.Allowed {
		t.Fatal("expected a denial")
	}
}

func TestWebhookHandler_UndecodableOldObjectIsDenied(t *testing.T) {
	handler := newWebhookHandler(t)
	req := admissionRequest(admissionv1.Update, testTenantNamespace,
		configMap(testTenantNamespace, "cm"))
	req.OldObject = runtime.RawExtension{Raw: []byte("not json either")}

	resp := handler.Handle(context.Background(), req)
	if resp.Allowed {
		t.Fatal("expected a denial for an undecodable old object")
	}
	if !strings.Contains(string(resp.Result.Reason), "failed to decode the old object") {
		t.Errorf("reason %q should mention the old object decode failure", resp.Result.Reason)
	}
}
