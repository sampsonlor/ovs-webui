//go:build linux

// Package restoreinstall contains a detached pure-data prototype for the
// paired restore journal. It performs no I/O and grants no restore authority.
package backupop

import (
	"encoding/hex"
	"errors"
)

type Decision string

const (
	Install  Decision = "install"
	Rollback Decision = "rollback"
)

var (
	ErrInvalid  = errors.New("invalid paired restore plan")
	ErrConflict = errors.New("current image differs from both recorded versions")
)

type Pair struct {
	Manager string
	Web     string
}

type Images struct {
	Before   Pair
	Prepared Pair
}

type Step struct {
	Slot           string
	ExpectedSHA256 string
	DesiredSHA256  string
	Complete       bool
}

// Next uses only observations already authenticated by the future coordinator.
// The caller must pin both canonical owners and process guards, authenticate the
// durable journal and its decision, and verify both retained source images.
// It must persist the decision before replacing a slot, keep both daemons
// blocked across process death, and recheck this expected digest at dispatch.
func Next(decision Decision, images Images, current Pair) (Step, error) {
	if decision != Install && decision != Rollback {
		return Step{}, ErrInvalid
	}
	for _, digest := range []string{images.Before.Manager, images.Before.Web, images.Prepared.Manager, images.Prepared.Web} {
		decoded, err := hex.DecodeString(digest)
		if err != nil || len(decoded) != 32 || hex.EncodeToString(decoded) != digest {
			return Step{}, ErrInvalid
		}
	}
	// A foreign or missing image blocks both slots. Do not overwrite the other
	// member and make the paired state harder to recover.
	if current.Manager != images.Before.Manager && current.Manager != images.Prepared.Manager ||
		current.Web != images.Before.Web && current.Web != images.Prepared.Web {
		return Step{}, ErrConflict
	}
	desired := images.Prepared
	if decision == Rollback {
		desired = images.Before
	}
	if current.Manager != desired.Manager {
		return Step{Slot: "manager", ExpectedSHA256: current.Manager, DesiredSHA256: desired.Manager}, nil
	}
	if current.Web != desired.Web {
		return Step{Slot: "web", ExpectedSHA256: current.Web, DesiredSHA256: desired.Web}, nil
	}
	return Step{Complete: true}, nil
}
