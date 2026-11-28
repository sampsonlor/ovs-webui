package runtimehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const ovsLifecycleBudget = 2 * time.Second
const ovsDeclarationLimit = 16 << 10

type OVSProofState string

const (
	OVSProofUnknown      OVSProofState = "unknown"
	OVSProofVerified     OVSProofState = "verified"
	OVSProofMissing      OVSProofState = "missing"
	OVSProofContradicted OVSProofState = "contradicted"
)

var (
	ErrOVSLifecycleOptions = errors.New("invalid native OVS lifecycle observation options")
	ovsReleaseVersion      = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}$`)
	ovsPackageRelease      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.:+~_-]{0,127}$`)
	ovsPlatformField       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
)

// OVSDaemonEndpoint is trusted local configuration. It is never request input.
// Executable is the expected on-disk file that must also be running in the peer.
type OVSDaemonEndpoint struct {
	Socket, Executable string
	PeerUID            uint32
}

type OVSLifecycleOptions struct {
	Database, Switch OVSDaemonEndpoint
	// ManifestSHA256 pins the exact bytes of a reviewed local build declaration.
	// Both fields may be omitted when only daemon identity can be observed.
	Manifest, ManifestSHA256 string
}

type OVSDaemonEvidence struct {
	State, VersionState OVSProofState
	Reason              string
	ObservedAt          time.Time
	ProcessIdentity     string
	ExecutableSHA256    string
	Version             string
}

type OVSPackageEvidence struct {
	State                                OVSProofState
	Reason                               string
	ObservedAt                           time.Time
	Distribution, Release, Architecture  string
	Version, PackageRelease, Source      string
	ManifestSHA256, DeclaredSchemaSHA256 string
	DatabaseSHA256, SwitchSHA256         string
}

type OVSLifecycleEvidence struct {
	Database, Switch OVSDaemonEvidence
	Package          OVSPackageEvidence
}

// OVSLifecycleObserver is a read-only witness. It can be shared across callers.
// An uninterruptible native file read keeps its single collection slot until
// the reader exits, even after the requesting caller's deadline.
type OVSLifecycleObserver struct {
	options OVSLifecycleOptions
	active  chan struct{}
}

func NewOVSLifecycleObserver(options OVSLifecycleOptions) (*OVSLifecycleObserver, error) {
	if !validOVSDaemonEndpoint(options.Database) || !validOVSDaemonEndpoint(options.Switch) ||
		options.Database.Socket == options.Switch.Socket ||
		(options.Manifest != "" || options.ManifestSHA256 != "") &&
			(!validOVSLinuxPath(options.Manifest, 4095) || !ovsDigest(options.ManifestSHA256)) {
		return nil, ErrOVSLifecycleOptions
	}
	return &OVSLifecycleObserver{options: options, active: make(chan struct{}, 1)}, nil
}

func (o *OVSLifecycleObserver) Observe(ctx context.Context) OVSLifecycleEvidence {
	if o == nil || o.active == nil {
		return unknownOVSLifecycle("source-unavailable")
	}
	if ctx.Err() != nil {
		return unknownOVSLifecycle("observation-interrupted")
	}
	select {
	case o.active <- struct{}{}:
	default:
		return unknownOVSLifecycle("observation-busy")
	}
	return o.observeNative(ctx)
}

func validOVSLinuxPath(value string, limit int) bool {
	return len(value) > 1 && len(value) <= limit && value[0] == '/' &&
		!strings.HasSuffix(value, "/") && !strings.Contains(value, "//") &&
		!strings.ContainsAny(value, "\\\x00\r\n") &&
		!strings.Contains("/"+value+"/", "/./") && !strings.Contains("/"+value+"/", "/../")
}

func validOVSDaemonEndpoint(endpoint OVSDaemonEndpoint) bool {
	return validOVSLinuxPath(endpoint.Socket, 107) && validOVSLinuxPath(endpoint.Executable, 4095)
}

func unknownOVSDaemon(reason string) OVSDaemonEvidence {
	return OVSDaemonEvidence{State: OVSProofUnknown, VersionState: OVSProofUnknown, Reason: reason}
}

func unknownOVSLifecycle(reason string) OVSLifecycleEvidence {
	return OVSLifecycleEvidence{
		Database: unknownOVSDaemon(reason), Switch: unknownOVSDaemon(reason),
		Package: OVSPackageEvidence{State: OVSProofUnknown, Reason: reason},
	}
}

func ovsDigest(value string) bool {
	return len(value) == 64 && strings.Trim(value, "0123456789abcdef") == ""
}

// Flat declaration encoding lets the reader reject duplicate and unknown
// names without retaining unrecognized structures or treating text as a command.
func decodeOVSDeclaration(raw []byte) (OVSPackageEvidence, bool) {
	if len(raw) == 0 || len(raw) > ovsDeclarationLimit {
		return OVSPackageEvidence{}, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return OVSPackageEvidence{}, false
	}
	vals := make(map[string]string, 10)
	for decoder.More() {
		name, err := decoder.Token()
		key, stringKey := name.(string)
		switch key {
		case "format", "distribution", "release", "architecture", "version", "package_release",
			"source", "schema_sha256", "database_sha256", "switch_sha256":
		default:
			return OVSPackageEvidence{}, false
		}
		_, duplicate := vals[key]
		value, valueErr := decoder.Token()
		str, stringValue := value.(string)
		if err != nil || valueErr != nil || !stringKey || duplicate || !stringValue {
			return OVSPackageEvidence{}, false
		}
		vals[key] = str
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return OVSPackageEvidence{}, false
	}
	if _, err := decoder.Token(); err != io.EOF || vals["format"] != "ovs-webui.lifecycle-build.v1" {
		return OVSPackageEvidence{}, false
	}
	row := OVSPackageEvidence{
		Distribution: vals["distribution"], Release: vals["release"], Architecture: vals["architecture"],
		Version: vals["version"], PackageRelease: vals["package_release"], Source: vals["source"],
		DeclaredSchemaSHA256: vals["schema_sha256"], DatabaseSHA256: vals["database_sha256"], SwitchSHA256: vals["switch_sha256"],
	}
	if !validOVSDeclaration(row) {
		return OVSPackageEvidence{}, false
	}
	return row, true
}

func validOVSDeclaration(row OVSPackageEvidence) bool {
	if !ovsPlatformField.MatchString(row.Distribution) || !ovsPlatformField.MatchString(row.Release) ||
		row.Architecture != runtime.GOARCH || (row.Architecture != "amd64" && row.Architecture != "arm64") ||
		!ovsReleaseVersion.MatchString(row.Version) || !ovsPackageRelease.MatchString(row.PackageRelease) ||
		!ovsDigest(row.DeclaredSchemaSHA256) || !ovsDigest(row.DatabaseSHA256) || !ovsDigest(row.SwitchSHA256) ||
		row.DatabaseSHA256 == row.SwitchSHA256 {
		return false
	}
	switch row.Source {
	case "deb":
		return row.Distribution == "ubuntu" || row.Distribution == "debian"
	case "rpm":
		return row.Distribution == "rhel" || row.Distribution == "rocky" || row.Distribution == "almalinux"
	case "custom":
		return true
	default:
		return false
	}
}

func applyOVSDaemonVersion(evidence *OVSDaemonEvidence, declaredHash, version string) {
	if evidence.State != OVSProofVerified {
		return
	}
	if evidence.ExecutableSHA256 != declaredHash {
		evidence.VersionState = OVSProofContradicted
		evidence.Reason = "running-build-digest-mismatch"
		return
	}
	evidence.VersionState, evidence.Version, evidence.Reason = OVSProofVerified, version, "running-executable-and-version-verified"
}

// A declaration subject is a pair of exact executable builds. Its declared
// schema digest is available for cross-checking by the separate OVSDB provider.
func bindOVSDeclaration(evidence OVSLifecycleEvidence, declaration OVSPackageEvidence, distribution, release string, at time.Time) OVSLifecycleEvidence {
	applyOVSDaemonVersion(&evidence.Database, declaration.DatabaseSHA256, declaration.Version)
	applyOVSDaemonVersion(&evidence.Switch, declaration.SwitchSHA256, declaration.Version)
	evidence.Package = OVSPackageEvidence{State: OVSProofUnknown, Reason: "daemon-builds-unproven"}
	switch {
	case evidence.Database.VersionState == OVSProofContradicted || evidence.Switch.VersionState == OVSProofContradicted:
		evidence.Package = OVSPackageEvidence{State: OVSProofContradicted, Reason: "running-build-digest-mismatch", ObservedAt: at}
	case evidence.Database.VersionState != OVSProofVerified || evidence.Switch.VersionState != OVSProofVerified:
	case evidence.Database.ProcessIdentity == "" || evidence.Switch.ProcessIdentity == "" ||
		evidence.Database.ProcessIdentity == evidence.Switch.ProcessIdentity:
		evidence.Package = OVSPackageEvidence{State: OVSProofContradicted, Reason: "daemon-peer-not-independent", ObservedAt: at}
	case distribution == "" || release == "":
		evidence.Package.Reason = "host-platform-unproven"
	case declaration.Distribution != distribution || declaration.Release != release:
		evidence.Package = OVSPackageEvidence{State: OVSProofContradicted, Reason: "host-platform-mismatch", ObservedAt: at}
	default:
		declaration.State, declaration.Reason, declaration.ObservedAt = OVSProofVerified, "running-build-source-verified", at
		evidence.Package = declaration
	}
	return evidence
}

// Only the two exact scalar identity fields are relevant. Shell syntax,
// duplicate identity fields and unbounded/ambiguous values cannot qualify.
func parseOVSOSRelease(raw []byte) (string, string) {
	if len(raw) == 0 || len(raw) > ovsDeclarationLimit {
		return "", ""
	}
	values := make(map[string]string, 2)
	for line := range strings.SplitSeq(string(raw), "\n") {
		key, value, _ := strings.Cut(line, "=")
		if key != "ID" && key != "VERSION_ID" {
			continue
		}
		if _, exists := values[key]; exists {
			return "", ""
		}
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[0] == value[len(value)-1] {
			value = value[1 : len(value)-1]
		}
		if !ovsPlatformField.MatchString(value) {
			return "", ""
		}
		values[key] = value
	}
	if len(values) != 2 {
		return "", ""
	}
	return values["ID"], values["VERSION_ID"]
}
