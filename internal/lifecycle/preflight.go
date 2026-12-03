// Package lifecycle evaluates read-only OVS lifecycle evidence. It neither
// discovers files/packages nor authorizes, queues, or performs transitions.
package lifecycle

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	MaxReviewedTransitions = 32
	ObservationTTL         = 5 * time.Second
)

var ErrInvalidReview = errors.New("invalid lifecycle review declarations")

type PackageSource string

const (
	SourceUnknown PackageSource = "unknown"
	SourceDEB     PackageSource = "deb"
	SourceRPM     PackageSource = "rpm"
	SourceCustom  PackageSource = "custom"
)

type Platform struct {
	Distribution string `json:"distribution"`
	Release      string `json:"release"`
	Architecture string `json:"architecture"`
}

// Build describes an exact reviewed package or an independently identified
// installation. ManifestSHA256 identifies the canonical provider artifact set
// (provenance, package release and exact payloads), not a URL or file path.
type Build struct {
	Version        string        `json:"version"`
	PackageRelease string        `json:"package_release"`
	Source         PackageSource `json:"source"`
	ManifestSHA256 string        `json:"manifest_sha256"`
	SchemaSHA256   string        `json:"schema_sha256"`
	DatabaseSHA256 string        `json:"database_sha256"`
	SwitchSHA256   string        `json:"switch_sha256"`
}

type RollbackStatus string

const (
	RollbackUnknown     RollbackStatus = "unknown"
	RollbackSupported   RollbackStatus = "supported"
	RollbackPartial     RollbackStatus = "partial"
	RollbackUnsupported RollbackStatus = "unsupported"
)

type RollbackDeclaration struct {
	Packages            RollbackStatus `json:"packages"`
	NativeConfiguration RollbackStatus `json:"native_configuration"`
	ManagementPath      RollbackStatus `json:"management_path"`
}

type Declaration struct {
	Platform            Platform
	From, To            Build
	ReviewSHA256        string
	AllowsExplicitMajor bool
	Rollback            RollbackDeclaration
}

// Policy contains provider declarations verified by the caller's root-owned
// review boundary. Do not construct it from a browser request or a version
// match to an otherwise unqualified schema fixture.
type Policy struct{ reviewed []Declaration }

func NewPolicy(reviewed []Declaration) (*Policy, error) {
	if len(reviewed) > MaxReviewedTransitions {
		return nil, ErrInvalidReview
	}
	for i, row := range reviewed {
		if !validDeclaration(row) {
			return nil, ErrInvalidReview
		}
		for _, previous := range reviewed[:i] {
			if previous.Platform == row.Platform && previous.From == row.From &&
				previous.To.ManifestSHA256 == row.To.ManifestSHA256 {
				return nil, ErrInvalidReview
			}
		}
	}
	return &Policy{reviewed: slices.Clone(reviewed)}, nil
}

type ProofState string

const (
	ProofUnknown      ProofState = "unknown"
	ProofVerified     ProofState = "verified"
	ProofMissing      ProofState = "missing"
	ProofContradicted ProofState = "contradicted"
)

type Proof struct {
	State ProofState
	// ObservedAt is when the provider last checked the witness's binding.
	ObservedAt time.Time
}

type PackageObservation struct {
	Proof
	Platform Platform
	Build    Build
}

type DaemonObservation struct {
	Proof
	Version, ExecutableSHA256 string
}

type BoundObservation struct {
	Proof
	Value string
}

// NativeRecoveryObservation must witness the native OVS configuration backup
// and reviewed recovery checkpoint for this exact generation and schema.
type NativeRecoveryObservation struct {
	Proof
	GenerationID, SchemaSHA256 string
}

// ManagementBackupObservation refers to a verified #48 pair assessed as
// usable for this generation by the recovery coordinator. Pair integrity
// alone does not demonstrate native OVS or management-path recovery.
type ManagementBackupObservation struct {
	Proof
	PairID, GenerationID string
}

type Observations struct {
	Installed                                               PackageObservation
	InstalledPackageState, TransitionArchives               BoundObservation
	Database, Switch                                        DaemonObservation
	Schema, Generation, TargetArtifacts, LiveManagementPath BoundObservation
	ManagementBackup                                        ManagementBackupObservation
	PreviousPackages, RecoverablePath                       BoundObservation
	NativeConfiguration                                     NativeRecoveryObservation
}

type Intent struct {
	TargetManifestSHA256 string
	ExpectedGenerationID string
	ExplicitMajor        bool
}

type State string

const (
	Unknown State = "unknown"
	// EvidenceCurrent reports the checked facts. Rollback grade and
	// execution admission remain separate decisions.
	EvidenceCurrent State = "evidence-current"
	Missing         State = "missing-prerequisites"
	Unsupported     State = "unsupported"
)

type Check struct {
	Key   string     `json:"key"`
	State ProofState `json:"state"`
}

type RollbackAxis struct {
	Declared  RollbackStatus `json:"declared"`
	Effective RollbackStatus `json:"effective"`
	Evidence  ProofState     `json:"evidence"`
}

type Assessment struct {
	State                                         State
	Reason                                        string
	Source                                        PackageSource
	InstalledVersion, TargetVersion               string
	ReviewSHA256                                  string
	ProviderRollback, Rollback                    RollbackStatus
	Packages, NativeConfiguration, ManagementPath RollbackAxis
	Checks                                        []Check
}

// Evaluate is advisory and point-in-time. Admission must separately authorize
// the operation and re-observe every binding, policy and recovery dependency.
func (p *Policy) Evaluate(now time.Time, intent Intent, observations Observations) Assessment {
	result := Assessment{
		State: Unknown, Reason: "installation-unproven", Source: SourceUnknown,
		ProviderRollback: RollbackUnknown, Rollback: RollbackUnknown,
		Packages: unknownAxis(), NativeConfiguration: unknownAxis(), ManagementPath: unknownAxis(),
	}
	installed := observations.Installed
	switch installed.Proof.at(now) {
	case ProofMissing, ProofContradicted:
		result.State, result.Reason = Missing, "installation-unavailable"
		return result
	case ProofVerified:
	default:
		return result
	}
	if _, valid := releaseVersion(installed.Build.Version); valid {
		result.InstalledVersion = installed.Build.Version
	}
	if installed.Build.Source == SourceCustom {
		result.State, result.Reason, result.Source = Unsupported, "custom-package-observe-only", SourceCustom
		return result
	}
	if !validBuild(installed.Platform, installed.Build) {
		result.Reason = "package-source-unproven"
		return result
	}
	result.Source = installed.Build.Source
	if !digest(intent.TargetManifestSHA256) || !generationID.MatchString(intent.ExpectedGenerationID) {
		result.State, result.Reason = Missing, "target-or-generation-unbound"
		return result
	}
	review, ok := p.find(installed.Platform, installed.Build, intent.TargetManifestSHA256)
	if !ok {
		result.Reason = "transition-not-reviewed"
		return result
	}
	result.TargetVersion, result.ReviewSHA256 = review.To.Version, review.ReviewSHA256
	result.ProviderRollback = aggregate(review.Rollback.Packages, review.Rollback.NativeConfiguration, review.Rollback.ManagementPath)
	result.Packages = assessRollback(review.Rollback.Packages, matchDigest(now, observations.PreviousPackages, review.From.ManifestSHA256))
	result.NativeConfiguration = assessRollback(review.Rollback.NativeConfiguration, matchNativeRecovery(now, observations.NativeConfiguration, intent.ExpectedGenerationID, review.From.SchemaSHA256))
	result.ManagementPath = assessRollback(review.Rollback.ManagementPath, matchGeneration(now, observations.RecoverablePath, intent.ExpectedGenerationID))
	result.Rollback = aggregate(result.Packages.Effective, result.NativeConfiguration.Effective, result.ManagementPath.Effective)

	result.Checks = []Check{
		{"ovsdb-server", matchDaemon(now, observations.Database, review.From.Version, review.From.DatabaseSHA256)},
		{"ovs-vswitchd", matchDaemon(now, observations.Switch, review.From.Version, review.From.SwitchSHA256)},
		{"native-schema", matchDigest(now, observations.Schema, review.From.SchemaSHA256)},
		{"instance-generation", matchGeneration(now, observations.Generation, intent.ExpectedGenerationID)},
		{"target-artifacts", matchDigest(now, observations.TargetArtifacts, review.To.ManifestSHA256)},
		{"live-management-path", matchGeneration(now, observations.LiveManagementPath, intent.ExpectedGenerationID)},
		{"management-backup-pair", matchManagementBackup(now, observations.ManagementBackup, intent.ExpectedGenerationID)},
		{"package-recovery", result.Packages.Evidence},
		{"native-configuration-recovery", result.NativeConfiguration.Evidence},
		{"management-path-recovery", result.ManagementPath.Evidence},
	}
	if installedState := observations.InstalledPackageState; installedState.State != "" {
		state := match(now, installedState.Proof, digest(installedState.Value), true)
		result.Checks = append(result.Checks, Check{"installed-package-state", state})
	}
	from, _ := releaseVersion(review.From.Version)
	to, _ := releaseVersion(review.To.Version)
	switch {
	case from[0] != to[0] && !intent.ExplicitMajor:
		result.State, result.Reason = Missing, "explicit-major-review-required"
	default:
		result.State, result.Reason = preflightEvidence(result.Checks)
	}
	// Report the optional archive-set check alongside the existing evidence.
	// Retaining the archives does not qualify package execution or recovery.
	if archives := observations.TransitionArchives; archives.State != "" {
		result.Checks = append(result.Checks, Check{"transition-package-archives", matchDigest(now, archives, review.To.ManifestSHA256)})
	}
	return result
}

func (p *Policy) find(platform Platform, installed Build, target string) (Declaration, bool) {
	if p != nil {
		for _, row := range p.reviewed {
			if row.Platform == platform && row.From == installed && row.To.ManifestSHA256 == target {
				return row, true
			}
		}
	}
	return Declaration{}, false
}

func preflightEvidence(checks []Check) (State, string) {
	unknown := false
	for _, check := range checks {
		switch check.State {
		case ProofVerified:
		case ProofMissing, ProofContradicted:
			return Missing, "required-evidence-failed"
		default:
			unknown = true
		}
	}
	if unknown {
		return Unknown, "required-evidence-unproven"
	}
	return EvidenceCurrent, "review-and-evidence-current"
}

func (p Proof) at(now time.Time) ProofState {
	if now.IsZero() || p.ObservedAt.IsZero() || p.ObservedAt.After(now) || now.Sub(p.ObservedAt) > ObservationTTL {
		return ProofUnknown
	}
	switch p.State {
	case ProofVerified, ProofMissing, ProofContradicted:
		return p.State
	default:
		return ProofUnknown
	}
}

func match(now time.Time, proof Proof, valid, equal bool) ProofState {
	if state := proof.at(now); state != ProofVerified {
		return state
	}
	if !valid {
		return ProofUnknown
	}
	if !equal {
		return ProofContradicted
	}
	return ProofVerified
}

func matchDigest(now time.Time, o BoundObservation, expected string) ProofState {
	return match(now, o.Proof, digest(o.Value), o.Value == expected)
}

func matchGeneration(now time.Time, o BoundObservation, expected string) ProofState {
	return match(now, o.Proof, generationID.MatchString(o.Value), o.Value == expected)
}

func matchDaemon(now time.Time, o DaemonObservation, version, executable string) ProofState {
	_, validVersion := releaseVersion(o.Version)
	return match(now, o.Proof, validVersion && digest(o.ExecutableSHA256),
		o.Version == version && o.ExecutableSHA256 == executable)
}

func matchNativeRecovery(now time.Time, o NativeRecoveryObservation, generation, schema string) ProofState {
	return match(now, o.Proof, generationID.MatchString(o.GenerationID) && digest(o.SchemaSHA256),
		o.GenerationID == generation && o.SchemaSHA256 == schema)
}

func matchManagementBackup(now time.Time, o ManagementBackupObservation, expected string) ProofState {
	return match(now, o.Proof, generationID.MatchString(o.PairID) && generationID.MatchString(o.GenerationID),
		o.GenerationID == expected)
}

func unknownAxis() RollbackAxis {
	return RollbackAxis{Declared: RollbackUnknown, Effective: RollbackUnknown, Evidence: ProofUnknown}
}

func assessRollback(declared RollbackStatus, proof ProofState) RollbackAxis {
	axis := RollbackAxis{Declared: declared, Evidence: proof, Effective: RollbackUnknown}
	switch {
	case declared == RollbackUnsupported, proof == ProofMissing, proof == ProofContradicted:
		axis.Effective = RollbackUnsupported
	case proof == ProofVerified:
		axis.Effective = declared
	}
	return axis
}

func aggregate(packages, native, path RollbackStatus) RollbackStatus {
	axes := [...]RollbackStatus{packages, native, path}
	supported, unsupported := 0, 0
	for _, axis := range axes {
		switch axis {
		case RollbackSupported:
			supported++
		case RollbackUnsupported:
			unsupported++
		case RollbackPartial:
		default:
			return RollbackUnknown
		}
	}
	switch len(axes) {
	case supported:
		return RollbackSupported
	case unsupported:
		return RollbackUnsupported
	}
	return RollbackPartial
}

var (
	numericRelease = regexp.MustCompile(`^(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})$`)
	distroRelease  = regexp.MustCompile(`^[0-9]{1,4}(\.[0-9]{1,4}){0,2}$`)
	packageRelease = regexp.MustCompile(`^[0-9][0-9A-Za-z.:+~_-]{0,95}$`)
	generationID   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
)

func digest(value string) bool {
	return len(value) == 64 && strings.Trim(value, "0123456789abcdef") == ""
}

func validBuild(platform Platform, b Build) bool {
	_, versionOK := releaseVersion(b.Version)
	return versionOK && validSource(platform, b.Source) && packageRelease.MatchString(b.PackageRelease) &&
		digest(b.ManifestSHA256) && digest(b.SchemaSHA256) && digest(b.DatabaseSHA256) && digest(b.SwitchSHA256)
}

func validSource(platform Platform, source PackageSource) bool {
	if !distroRelease.MatchString(platform.Release) || (platform.Architecture != "amd64" && platform.Architecture != "arm64") {
		return false
	}
	switch platform.Distribution {
	case "ubuntu", "debian":
		return source == SourceDEB
	case "rhel", "rocky", "almalinux":
		return source == SourceRPM
	}
	return false
}

func validDeclaration(row Declaration) bool {
	if !validBuild(row.Platform, row.From) || !validBuild(row.Platform, row.To) || !digest(row.ReviewSHA256) ||
		row.From.ManifestSHA256 == row.To.ManifestSHA256 {
		return false
	}
	from, _ := releaseVersion(row.From.Version)
	to, _ := releaseVersion(row.To.Version)
	if slices.Compare(to[:], from[:]) < 0 || (from[0] != to[0]) != row.AllowsExplicitMajor {
		return false
	}
	for _, axis := range []RollbackStatus{row.Rollback.Packages, row.Rollback.NativeConfiguration, row.Rollback.ManagementPath} {
		switch axis {
		case RollbackSupported, RollbackPartial, RollbackUnsupported:
		default:
			return false
		}
	}
	return true
}

func releaseVersion(value string) ([3]uint16, bool) {
	var components [3]uint16
	if !numericRelease.MatchString(value) {
		return components, false
	}
	for i, text := range strings.Split(value, ".") {
		n, err := strconv.ParseUint(text, 10, 16)
		if err != nil {
			return [3]uint16{}, false
		}
		components[i] = uint16(n)
	}
	return components, true
}
