package boundary

import (
	"os"
	"strings"
	"testing"
)

func TestNewTrust_Errors(t *testing.T) {
	testCases := []struct {
		name              string
		operatorNamespace string
		options           []TrustOption
		wantErrContains   string
	}{
		{
			name:              "empty namespace",
			operatorNamespace: "",
			wantErrContains:   "fail closed",
		},
		{
			name:              "whitespace-only namespace",
			operatorNamespace: "   ",
			wantErrContains:   "fail closed",
		},
		{
			name:              "invalid namespace",
			operatorNamespace: "Bad Namespace!",
			wantErrContains:   "invalid operator namespace",
		},
		{
			name:              "uppercase namespace",
			operatorNamespace: "Operator-Ns",
			wantErrContains:   "invalid operator namespace",
		},
		{
			name:              "empty trusted namespace",
			operatorNamespace: "operator-ns",
			options:           []TrustOption{WithTrustedNamespaces("  ")},
			wantErrContains:   "must not be empty",
		},
		{
			name:              "invalid trusted namespace",
			operatorNamespace: "operator-ns",
			options:           []TrustOption{WithTrustedNamespaces("not a ns!")},
			wantErrContains:   "invalid trusted namespace",
		},
		{
			name:              "empty prefix",
			operatorNamespace: "operator-ns",
			options:           []TrustOption{WithTrustedPrefixes(" ")},
			wantErrContains:   "must not be empty",
		},
		{
			name:              "invalid prefix",
			operatorNamespace: "operator-ns",
			options:           []TrustOption{WithTrustedPrefixes("bad prefix")},
			wantErrContains:   "invalid trusted prefix",
		},
		{
			// Namespace names are RFC 1123 labels: dotted names can
			// never exist as namespaces.
			name:              "dotted operator namespace",
			operatorNamespace: "operator.ns",
			wantErrContains:   "invalid operator namespace",
		},
		{
			name:              "dotted trusted namespace",
			operatorNamespace: "operator-ns",
			options:           []TrustOption{WithTrustedNamespaces("trusted.example")},
			wantErrContains:   "invalid trusted namespace",
		},
		{
			// A dotted prefix could only ever match namespaces with
			// dots, which cannot exist - reject the configuration.
			name:              "dotted prefix",
			operatorNamespace: "operator-ns",
			options:           []TrustOption{WithTrustedPrefixes("openshift.example")},
			wantErrContains:   "invalid trusted prefix",
		},
		{
			// RFC 1123 labels cap at 63 characters; 64 would still be
			// a valid subdomain but never a namespace.
			name:              "64-character operator namespace",
			operatorNamespace: strings.Repeat("a", 64),
			wantErrContains:   "invalid operator namespace",
		},
		{
			name:              "64-character trusted namespace",
			operatorNamespace: "operator-ns",
			options:           []TrustOption{WithTrustedNamespaces(strings.Repeat("b", 64))},
			wantErrContains:   "invalid trusted namespace",
		},
		{
			name:              "64-character prefix",
			operatorNamespace: "operator-ns",
			options:           []TrustOption{WithTrustedPrefixes(strings.Repeat("c", 64))},
			wantErrContains:   "invalid trusted prefix",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			trust, err := NewTrust(tc.operatorNamespace, tc.options...)
			if err == nil {
				t.Fatalf("expected an error, got trust %+v", trust)
			}
			if !strings.Contains(err.Error(), tc.wantErrContains) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantErrContains)
			}
		})
	}
}

func TestNewTrust_MaxLengthLabels(t *testing.T) {
	// Namespace names are RFC 1123 labels, capped at 63 characters: the
	// maximum length itself is valid for the operator namespace, trusted
	// namespaces and prefixes alike.
	maxOperator := strings.Repeat("a", 63)
	maxNamespace := strings.Repeat("b", 63)
	maxPrefix := strings.Repeat("c", 63)

	trust, err := NewTrust(maxOperator,
		WithTrustedNamespaces(maxNamespace),
		WithTrustedPrefixes(maxPrefix),
	)
	if err != nil {
		t.Fatalf("NewTrust must accept 63-character labels: %v", err)
	}
	if !trust.IsTrusted(maxOperator) {
		t.Error("the 63-character operator namespace must be trusted")
	}
	if !trust.IsTrusted(maxNamespace) {
		t.Error("the 63-character trusted namespace must be trusted")
	}
	if !trust.IsTrusted(maxPrefix) {
		t.Error("the 63-character prefix itself must be trusted")
	}
}

func TestTrust_IsTrusted(t *testing.T) {
	trust, err := NewTrust("operator-ns",
		WithTrustedPrefixes("openshift-workload-availability", "platform"),
		WithTrustedNamespaces("extra-ns"),
	)
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}

	testCases := []struct {
		namespace string
		trusted   bool
	}{
		{"operator-ns", true},
		{"extra-ns", true},
		{"openshift-workload-availability", true},
		{"openshift-workload-availability-anything", true},
		{"platform", true},
		{"platform-eu", true},
		{"", true}, // cluster-scoped
		{"tenant-ns", false},
		{"operator-ns-evil", false},
		{"openshift-workload-availabilityevil", false}, // no dash: must not match
		{"platformevil", false},
		{"Operator-Ns", false}, // namespaces are case-sensitive
		{"", true},
		{"prefixless-evil", false},
	}
	for _, tc := range testCases {
		t.Run("namespace_"+tc.namespace, func(t *testing.T) {
			if got := trust.IsTrusted(tc.namespace); got != tc.trusted {
				t.Errorf("IsTrusted(%q) = %v, want %v", tc.namespace, got, tc.trusted)
			}
		})
	}
}

func TestTrust_DefaultPrefixes(t *testing.T) {
	withDefaults, err := NewTrust("operator-ns")
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	if !withDefaults.IsTrusted("openshift-workload-availability-eu") {
		t.Error("default prefix openshift-workload-availability should be trusted")
	}

	custom, err := NewTrust("operator-ns", WithTrustedPrefixes("custom-prefix"))
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	if !custom.IsTrusted("custom-prefix-x") {
		t.Error("custom prefix should be trusted")
	}
	if custom.IsTrusted("openshift-workload-availability-x") {
		t.Error("default prefixes must be replaced, not extended, by WithTrustedPrefixes")
	}
}

func TestTrust_Accessors(t *testing.T) {
	trust, err := NewTrust("operator-ns", WithTrustedPrefixes("p1", "p2"))
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	if got := trust.OperatorNamespace(); got != "operator-ns" {
		t.Errorf("OperatorNamespace() = %q, want operator-ns", got)
	}

	prefixes := trust.TrustedPrefixes()
	if len(prefixes) != 2 || prefixes[0] != "p1" || prefixes[1] != "p2" {
		t.Errorf("TrustedPrefixes() = %v, want [p1 p2] (sorted)", prefixes)
	}
	prefixes[0] = "mutated"
	if got := trust.TrustedPrefixes(); got[0] != "p1" {
		t.Error("TrustedPrefixes() must return a copy")

	}
	names := trust.TrustedNamespaces()
	if len(names) != 1 || names[0] != "operator-ns" {
		t.Errorf("TrustedNamespaces() = %v, want [operator-ns]", names)
	}

	extras, err := NewTrust("operator-ns", WithTrustedNamespaces("b", "a"))
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	if got := extras.TrustedNamespaces(); len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "operator-ns" {
		t.Errorf("TrustedNamespaces() = %v, want [a b operator-ns] (sorted)", got)
	}
}

func TestTrust_Describe(t *testing.T) {
	trust, err := NewTrust("operator-ns",
		WithTrustedPrefixes("openshift-workload-availability"),
		WithTrustedNamespaces("extra-ns"),
	)
	if err != nil {
		t.Fatalf("NewTrust: %v", err)
	}
	// A prefix renders both forms it actually trusts: the exact prefix
	// namespace and the dash-delimited pattern - never a bare "P*" glob,
	// which would wrongly suggest Pevil (no dash) matches.
	want := "operator-ns, extra-ns, openshift-workload-availability, openshift-workload-availability-*"
	if got := trust.Describe(); got != want {
		t.Errorf("Describe() = %q, want %q", got, want)
	}
}

func TestResolveOperatorNamespace(t *testing.T) {
	t.Run("explicit env name", func(t *testing.T) {
		t.Setenv(DefaultOperatorNamespaceEnv, "operator-ns")
		got, err := ResolveOperatorNamespace(DefaultOperatorNamespaceEnv)
		if err != nil || got != "operator-ns" {
			t.Fatalf("got (%q, %v), want operator-ns", got, err)
		}
	})

	t.Run("first name wins", func(t *testing.T) {
		t.Setenv("PRIMARY_ENV", "primary-ns")
		t.Setenv("SECONDARY_ENV", "secondary-ns")
		got, err := ResolveOperatorNamespace("PRIMARY_ENV", "SECONDARY_ENV")
		if err != nil || got != "primary-ns" {
			t.Fatalf("got (%q, %v), want primary-ns", got, err)
		}
	})

	t.Run("blank values are skipped", func(t *testing.T) {
		t.Setenv("PRIMARY_ENV", "  ")
		t.Setenv("SECONDARY_ENV", " secondary-ns ")
		got, err := ResolveOperatorNamespace("PRIMARY_ENV", "SECONDARY_ENV")
		if err != nil || got != "secondary-ns" {
			t.Fatalf("got (%q, %v), want secondary-ns (trimmed)", got, err)
		}
	})

	t.Run("no env names is an error (fail closed)", func(t *testing.T) {
		_, err := ResolveOperatorNamespace()
		if err == nil {
			t.Fatal("expected an error when no env names are given, got none")
		}
		if !strings.Contains(err.Error(), "fail closed") {
			t.Errorf("error %q should mention fail closed", err.Error())
		}
	})

	t.Run("unset env is an error (fail closed)", func(t *testing.T) {
		os.Unsetenv(DefaultOperatorNamespaceEnv)
		_, err := ResolveOperatorNamespace(DefaultOperatorNamespaceEnv)
		if err == nil {
			t.Fatal("expected an error when the env is unset, got none")
		}
		if !strings.Contains(err.Error(), DefaultOperatorNamespaceEnv) {
			t.Errorf("error %q should name the environment variable", err.Error())
		}
		if strings.Contains(err.Error(), "POD_NAMESPACE") ||
			strings.Contains(err.Error(), "serviceaccount") {
			t.Errorf("error %q must not mention implicit fallbacks", err.Error())
		}
	})

	t.Run("no implicit POD_NAMESPACE fallback", func(t *testing.T) {
		// even with POD_NAMESPACE set, it is only consulted when the caller
		// names it explicitly
		t.Setenv("POD_NAMESPACE", "pod-ns")
		os.Unsetenv(DefaultOperatorNamespaceEnv)
		_, err := ResolveOperatorNamespace(DefaultOperatorNamespaceEnv)
		if err == nil {
			t.Fatal("POD_NAMESPACE must not be an implicit fallback")
		}
		got, err := ResolveOperatorNamespace(DefaultOperatorNamespaceEnv, "POD_NAMESPACE")
		if err != nil || got != "pod-ns" {
			t.Fatalf("got (%q, %v), want pod-ns when explicitly requested", got, err)
		}
	})
}

func TestNewTrust_ExtraTrustedNamespacesEnv(t *testing.T) {
	testCases := []struct {
		name        string
		env         string
		options     []TrustOption
		wantErrText string // non-empty: NewTrust must fail containing this
		wantTrusted []string
		wantNot     []string
	}{
		{
			name:    "unset or blank adds nothing",
			env:     "",
			wantNot: []string{"extra-ns"},
		},
		{
			name:        "single namespace",
			env:         "extra-ns",
			wantTrusted: []string{"extra-ns"},
		},
		{
			name:        "comma separated",
			env:         "extra-one,extra-two",
			wantTrusted: []string{"extra-one", "extra-two"},
		},
		{
			name:        "whitespace tolerated",
			env:         " extra-one , extra-two ",
			wantTrusted: []string{"extra-one", "extra-two"},
		},
		{
			name:        "duplicates deduped",
			env:         "extra-ns,extra-ns",
			wantTrusted: []string{"extra-ns"},
		},
		{
			// Entries are exact names only: no prefix semantics.
			name:        "exact names only",
			env:         "extra-ns",
			wantTrusted: []string{"extra-ns"},
			wantNot:     []string{"extra-ns-tenant"},
		},
		{
			name:        "combines with options",
			env:         "extra-ns",
			options:     []TrustOption{WithTrustedNamespaces("opt-ns")},
			wantTrusted: []string{"extra-ns", "opt-ns"},
		},
		{
			name:        "empty entry fails closed",
			env:         "extra-ns,,extra-two",
			wantErrText: ExtraTrustedNamespacesEnv,
		},
		{
			name:        "invalid name fails closed",
			env:         "not a ns!",
			wantErrText: ExtraTrustedNamespacesEnv,
		},
		{
			// Namespace names are RFC 1123 labels: dotted names can
			// never exist as namespaces.
			name:        "dotted name fails closed",
			env:         "extra.example",
			wantErrText: ExtraTrustedNamespacesEnv,
		},
		{
			name:        "wildcard rejected",
			env:         "*",
			wantErrText: ExtraTrustedNamespacesEnv,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(ExtraTrustedNamespacesEnv, tc.env)
			trust, err := NewTrust("operator-ns", tc.options...)
			if tc.wantErrText != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil (trusted set: %s)", tc.wantErrText, trust.Describe())
				}
				if !strings.Contains(err.Error(), tc.wantErrText) {
					t.Fatalf("error %q does not contain %q", err.Error(), tc.wantErrText)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			for _, ns := range tc.wantTrusted {
				if !trust.IsTrusted(ns) {
					t.Errorf("expected %q to be trusted; trusted set: %s", ns, trust.Describe())
				}
			}
			for _, ns := range tc.wantNot {
				if trust.IsTrusted(ns) {
					t.Errorf("expected %q NOT to be trusted; trusted set: %s", ns, trust.Describe())
				}
			}
		})
	}
}
