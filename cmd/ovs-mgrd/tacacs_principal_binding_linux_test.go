//go:build linux

package main

import (
	"context"
	"strings"
	"testing"
)

func TestTACACSBindingLoaderRejectsTrialScopedProvider(t *testing.T) {
	const raw = `{"format":"ovs-webui.tacacs-principal-binding.v1","provider_manifest":{"path":"/reviewed-provider.json","sha256":"provider-approval"}}`
	read := func(_ context.Context, path, digest string, limit int64) ([]byte, bool) {
		if path != "/reviewed-provider.json" || digest != "provider-approval" || limit != 16<<10 {
			t.Fatal("binding loader attempted an unexpected file read")
		}
		return []byte(`{"format":"ovs-webui.tacacs-pap-trial.v1","trial_principal":"example","destination":"127.0.0.1:300"}`), true
	}
	if review, _, err := loadTACACSBindingReview(t.Context(), []byte(raw), strings.Repeat("a", 64), read); err == nil ||
		err.Error() != "TACACS_BINDING_PROVIDER_UNPROVEN" || review.ProviderSHA256 != "" {
		t.Fatal("account-specific trial manifest was accepted as a provider binding", err)
	}
}
