//go:build linux

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	linuxprovider "github.com/sampsonlor/ovs-webui/internal/provider/linux"
)

const managementPathPreviewFlag = "inspect-management-path"

var managementPathPreviewName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,14}$`)

type previewInterface struct {
	name  string
	index int32
}

func parseManagementPathPreview(value string) ([2]previewInterface, bool) {
	var interfaces [2]previewInterface
	source, destination, split := strings.Cut(value, ",")
	if !split {
		return interfaces, false
	}
	for i, input := range [2]string{source, destination} {
		name, rawIndex, split := strings.Cut(input, ":")
		index, err := strconv.ParseUint(rawIndex, 10, 31)
		if !split || !managementPathPreviewName.MatchString(name) || name == "lo" ||
			err != nil || index == 0 || rawIndex != strconv.FormatUint(index, 10) {
			return interfaces, false
		}
		interfaces[i] = previewInterface{name: name, index: int32(index)}
	}
	return interfaces, interfaces[0].name != interfaces[1].name && interfaces[0].index != interfaces[1].index
}

func requestedManagementPathPreview(flags *flag.FlagSet) bool {
	requested := false
	flags.Visit(func(f *flag.Flag) { requested = requested || f.Name == managementPathPreviewFlag })
	return requested
}

func runManagementPathPreview(flags *flag.FlagSet, value string, output, failure io.Writer) int {
	interfaces, valid := parseManagementPathPreview(value)
	if os.Geteuid() != 0 || flags.NArg() != 0 || flags.NFlag() != 1 || !valid {
		fmt.Fprintln(failure, "MANAGEMENT_PATH_PREVIEW_CONFIGURATION_INVALID")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()

	preview := linuxprovider.ReadManagementPathPreview(ctx,
		linuxprovider.ManagementPathDevice{Name: interfaces[0].name, IfIndex: interfaces[0].index},
		linuxprovider.ManagementPathDevice{Name: interfaces[1].name, IfIndex: interfaces[1].index})
	report := struct {
		Scope string `json:"scope"`
		linuxprovider.ManagementPathPreview
	}{"linux-management-path-preview", preview}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		fmt.Fprintln(failure, "MANAGEMENT_PATH_PREVIEW_REPORT_UNAVAILABLE")
		return 1
	}
	if preview.Status == "unavailable" {
		return 1
	}
	return 0
}
