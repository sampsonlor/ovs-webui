package tacacstrustpreview

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"os"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/secret"
)

type PAPTrialOutcome string

const (
	PAPTrialAccepted PAPTrialOutcome = "accepted"
	PAPTrialRejected PAPTrialOutcome = "rejected"
	PAPTrialError    PAPTrialOutcome = "provider-error"

	PAPTrialInvalidInput     ClientAdmissionError = "TACACS_PAP_TRIAL_INVALID_INPUT"
	PAPTrialUnavailable      ClientAdmissionError = "TACACS_PAP_TRIAL_UNAVAILABLE"
	PAPTrialTimedOut         ClientAdmissionError = "TACACS_PAP_TRIAL_TIMED_OUT"
	PAPTrialBadReply         ClientAdmissionError = "TACACS_PAP_TRIAL_INVALID_REPLY"
	PAPTrialEvidenceUnproven ClientAdmissionError = "TACACS_CUTOVER_PAP_TRIAL_UNPROVEN"
)

// ValidPAPTrialPrincipal accepts the unchanged account identifier for a
// reviewed provider test. Provider tests cannot issue any Manager grant.
func ValidPAPTrialPrincipal(value string) bool {
	return validStartField([]byte(value))
}

// TrialPAP observes one credential exchange against the reviewed server. The
// sealed certificate is freshly selected on the connection used for the
// trial, after separate empty and unrelated identity controls have passed.
func TrialPAP(ctx context.Context, address netip.AddrPort, server LiveServerTrust, client ClientTrust, stored secret.Value, principal string, password []byte) (PAPTrialOutcome, error) {
	if !ValidPAPTrialPrincipal(principal) || !validStartField(password) {
		return "", PAPTrialInvalidInput
	}
	if err := ProbeMutualTLS(ctx, address, server, client, stored); err != nil {
		return "", err
	}
	now := time.Now()
	target, err := newLiveServer(server, now)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	var result PAPTrialOutcome
	receipt := &tlsReceipt{}
	err = target.withTLS(ctx, address, func(info *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		key, err := loadAdmittedClientTLS(stored, client, time.Now())
		if err != nil {
			return nil, err
		}
		if info.SupportsCertificate(key) != nil {
			return nil, LiveClientNotAdmitted
		}
		return key, nil
	}, receipt, func(conn *tls.Conn) error {
		if err := observeClientReceipt(ctx, conn, receipt); err != nil {
			return err
		}
		now := time.Now()
		if target.verifyPeer(conn.ConnectionState()) != nil {
			return LiveServerUnproven
		}
		if _, err := loadAdmittedClientTLS(stored, client, now); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return PAPTrialUnavailable
		}
		var err error
		result, err = exchangePAP(conn, principal, password)
		return err
	})
	if ctx.Err() == context.DeadlineExceeded || errors.Is(err, os.ErrDeadlineExceeded) {
		return "", PAPTrialTimedOut
	}
	if ctx.Err() != nil {
		return "", PAPTrialUnavailable
	}
	return result, err
}

func exchangePAP(connection io.ReadWriter, principal string, password []byte) (PAPTrialOutcome, error) {
	var entropy [4]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", PAPTrialUnavailable
	}
	session := binary.BigEndian.Uint32(entropy[:])
	packet, err := encodePAPStart(session, []byte(principal), password)
	if err != nil {
		return "", PAPTrialInvalidInput
	}
	defer clear(packet)
	if n, err := connection.Write(packet); err != nil || n != len(packet) {
		return "", trialTransportError(err)
	}
	var header [headerSize]byte
	if _, err := io.ReadFull(connection, header[:]); err != nil {
		return "", trialTransportError(err)
	}
	size, err := papReplyBodyLength(session, header[:])
	if err != nil {
		return "", PAPTrialBadReply
	}
	body := make([]byte, size)
	defer clear(body)
	if _, err := io.ReadFull(connection, body); err != nil {
		return "", trialTransportError(err)
	}
	outcome, err := decodePAPReply(session, header[:], body)
	if err != nil {
		return "", PAPTrialBadReply
	}
	switch outcome {
	case papPass:
		return PAPTrialAccepted, nil
	case papFail:
		return PAPTrialRejected, nil
	case papProviderError:
		return PAPTrialError, nil
	default:
		return "", PAPTrialBadReply
	}
}

func trialTransportError(err error) error {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return PAPTrialTimedOut
	}
	return PAPTrialUnavailable
}
