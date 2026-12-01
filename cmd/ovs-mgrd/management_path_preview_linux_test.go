//go:build linux

package main

import (
	"bytes"
	"flag"
	"testing"
)

func TestManagementPathPreviewScope(t *testing.T) {
	links, valid := parseManagementPathPreview("ens-1:12,br0:20")
	if !valid || links != [2]previewInterface{{name: "ens-1", index: 12}, {name: "br0", index: 20}} {
		t.Fatalf("exact device scope not recognized: %+v", links)
	}
	for _, value := range []string{
		"", "eth0:3", "eth0:3,int0:4,int1:5", "eth0:3,eth0:4", "eth0:3,int0:3", "eth0:3,lo:1",
		"eth0:0,br0:4", "eth0:03,br0:4", "eth0:2147483648,br0:4", "eth0:3,br0:4 ", "../eth:3,br0:4",
	} {
		if _, ok := parseManagementPathPreview(value); ok {
			t.Fatalf("unexpected device scope accepted: %q", value)
		}
	}
	flags := flag.NewFlagSet("preview", flag.ContinueOnError)
	value := flags.String(managementPathPreviewFlag, "", "")
	flags.Bool("init-database", false, "")
	if err := flags.Parse([]string{"--inspect-management-path=ens-1:12,br0:20", "--init-database"}); err != nil {
		t.Fatal(err)
	}
	var output, failure bytes.Buffer
	if !requestedManagementPathPreview(flags) || runManagementPathPreview(flags, *value, &output, &failure) != 2 ||
		output.Len() != 0 || failure.String() != "MANAGEMENT_PATH_PREVIEW_CONFIGURATION_INVALID\n" {
		t.Fatalf("ambiguous preview and mutation flags were not refused: %q %q", output.String(), failure.String())
	}
}
