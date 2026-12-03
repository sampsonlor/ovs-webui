package main

import (
	"flag"
	"strings"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestProfileBindingRecoveryFlagIsolation(t *testing.T) {
	port := repository.NewID()
	digest := strings.Repeat("a", 64)
	request := apitypes.RequestID(time.Now())
	review := "-" + reviewProfileOrphanFlag + "=" + port
	release := "-" + releaseProfileOrphanFlag + "=" + port
	digestArg := "-" + profileOrphanDigestFlag + "=" + digest
	requestArg := "-" + profileOrphanRequestIDFlag + "=" + request
	for _, tc := range []struct {
		name       string
		args       []string
		requested  bool
		admissible bool
	}{
		{"daemon-flags", []string{"-version"}, false, false},
		{"review", []string{review, "-database=/private/manager.db"}, true, true},
		{"release", []string{release, digestArg, requestArg, "-auth-key-file=/private/auth.key"}, true, true},
		{"both", []string{review, release, digestArg, requestArg}, true, false},
		{"review-with-digest", []string{review, digestArg}, true, false},
		{"release-without-request", []string{release, digestArg}, true, false},
		{"supporting-flag-alone", []string{requestArg}, true, false},
		{"empty-review", []string{"-" + reviewProfileOrphanFlag + "="}, true, false},
		{"mixed-offline-action", []string{release, digestArg, requestArg, "-version"}, true, false},
		{"unexpected-position", []string{review, "trailing"}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := flag.NewFlagSet("orphan-review-test", flag.ContinueOnError)
			flags.String("database", "/private/default.db", "")
			flags.String("auth-key-file", "", "")
			flags.Bool("version", false, "")
			config := registerProfileBindingRecoveryFlags(flags)
			if err := flags.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if config.requested(flags) != tc.requested || config.valid(flags) != tc.admissible {
				t.Fatal("incorrect offline dispatch for", tc.args)
			}
		})
	}
}
