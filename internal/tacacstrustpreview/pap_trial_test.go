package tacacstrustpreview

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

func TestPAPTrialReturnsBoundedResultsFromFreshMutualTLS(t *testing.T) {
	fixture := newLiveTLSFixture(t)
	const user = "synthetic-trial-user"
	password := []byte("synthetic-fixture-password")
	for _, c := range []struct {
		name   string
		status byte
		mutate bool
		want   PAPTrialOutcome
		err    error
	}{
		{name: "PASS", status: 0x01, want: PAPTrialAccepted},
		{name: "FAIL", status: 0x02, want: PAPTrialRejected},
		{name: "ERROR", status: 0x07, want: PAPTrialError},
		{name: "unsupported continuation", status: 0x05, err: PAPTrialBadReply},
		{name: "foreign session", status: 0x01, mutate: true, err: PAPTrialBadReply},
	} {
		t.Run(c.name, func(t *testing.T) {
			var exchanges atomic.Int32
			address := servePAPTrialFixture(t, &tls.Config{
				MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert,
				ClientCAs: fixture.clientRoots, Certificates: []tls.Certificate{fixture.serverCertificate},
			}, func(conn *tls.Conn) {
				session, verified := readFixturePAPStart(conn, user, password)
				if !verified {
					return // The three preceding handshakes write no PAP data.
				}
				exchanges.Add(1)
				if c.mutate {
					session++
				}
				// Server messages are deliberately not returned by the trial.
				const serverMessage = "synthetic response message"
				reply := make([]byte, headerSize+replyFixed+len(serverMessage))
				copy(reply, []byte{papVersion, authentication, replySeq, unobfuscated})
				binary.BigEndian.PutUint32(reply[4:8], session)
				binary.BigEndian.PutUint32(reply[8:12], uint32(len(reply)-headerSize))
				reply[headerSize] = c.status
				binary.BigEndian.PutUint16(reply[headerSize+2:], uint16(len(serverMessage)))
				copy(reply[headerSize+replyFixed:], serverMessage)
				_, _ = conn.Write(reply)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 2500*time.Millisecond)
			defer cancel()
			got, err := TrialPAP(ctx, address, fixture.server, fixture.client, fixture.stored, user, password)
			if got != c.want || !errors.Is(err, c.err) || exchanges.Load() != 1 {
				t.Fatalf("outcome %q error %v, observed %d exchanges", got, err, exchanges.Load())
			}
		})
	}
}

func TestPAPTrialClassifiesMissingReplyAfterOneVerifiedExchange(t *testing.T) {
	fixture := newLiveTLSFixture(t)
	const user = "synthetic-trial-user"
	password := []byte("synthetic-fixture-password")
	for _, test := range []struct {
		name     string
		keepOpen bool
		want     error
	}{
		{"peer closes after request", false, PAPTrialUnavailable},
		{"peer withholds reply", true, PAPTrialTimedOut},
	} {
		t.Run(test.name, func(t *testing.T) {
			var handshakes, exchanges atomic.Int32
			closed := make(chan int, 1)
			address := servePAPTrialFixture(t, &tls.Config{
				MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert,
				ClientCAs: fixture.clientRoots, Certificates: []tls.Certificate{fixture.serverCertificate},
				GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
					handshakes.Add(1)
					return nil, nil
				},
			}, func(conn *tls.Conn) {
				if _, verified := readFixturePAPStart(conn, user, password); !verified {
					return
				}
				exchanges.Add(1)
				if test.keepOpen {
					// The peer stays open longer than the caller's deadline.
					if conn.SetReadDeadline(time.Now().Add(5*time.Second)) != nil {
						closed <- -1
						return
					}
					var extra [1]byte
					n, _ := conn.Read(extra[:])
					closed <- n
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 2500*time.Millisecond)
			defer cancel()
			got, err := TrialPAP(ctx, address, fixture.server, fixture.client, fixture.stored, user, password)
			if got != "" || !errors.Is(err, test.want) || exchanges.Load() != 1 || handshakes.Load() != 4 {
				t.Fatalf("got %q/%v after %d verified exchanges and %d handshakes", got, err, exchanges.Load(), handshakes.Load())
			}
			if test.keepOpen {
				select {
				case n := <-closed:
					if n != 0 {
						t.Fatal("client sent more data after the single PAP request")
					}
				case <-time.After(time.Second):
					t.Fatal("client did not close the timed-out exchange")
				}
			}
		})
	}
}

func readFixturePAPStart(conn *tls.Conn, user string, password []byte) (uint32, bool) {
	var header [headerSize]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return 0, false
	}
	session := binary.BigEndian.Uint32(header[4:8])
	want, err := encodePAPStart(session, []byte(user), password)
	if err != nil || conn.ConnectionState().DidResume || !bytes.Equal(want[:headerSize], header[:]) {
		return 0, false
	}
	defer clear(want)
	body := make([]byte, len(want)-headerSize)
	defer clear(body)
	_, err = io.ReadFull(conn, body)
	return session, err == nil && bytes.Equal(want[headerSize:], body)
}

func TestPAPTrialDoesNotSendCredentialsWithoutPeerAndClientControls(t *testing.T) {
	fixture := newLiveTLSFixture(t)
	address, applicationData := serveLiveTLSFixture(t, &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13,
		ClientAuth: tls.RequestClientCert, ClientCAs: fixture.clientRoots,
		Certificates: []tls.Certificate{fixture.serverCertificate},
	})
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	got, err := TrialPAP(ctx, address, fixture.server, fixture.client, fixture.stored, "synthetic", []byte("fixture-credential"))
	if got != "" || !errors.Is(err, LiveMissingControl) || applicationData.Load() {
		t.Fatal("withheld peer unexpectedly received application input or produced an outcome")
	}
}

func TestPAPTrialRequiresClientReceiptOnItsOwnConnection(t *testing.T) {
	fixture := newLiveTLSFixture(t)
	config := &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13,
		ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: fixture.clientRoots,
		Certificates: []tls.Certificate{fixture.serverCertificate},
	}
	ticketless := config.Clone()
	ticketless.SessionTicketsDisabled = true
	var connections atomic.Int32
	config.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		if connections.Add(1) == 4 {
			return ticketless, nil
		}
		return nil, nil
	}
	var applicationData atomic.Bool
	address := servePAPTrialFixture(t, config, func(conn *tls.Conn) {
		var sample [1]byte
		if n, _ := conn.Read(sample[:]); n != 0 {
			applicationData.Store(true)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2500*time.Millisecond)
	defer cancel()
	got, err := TrialPAP(ctx, address, fixture.server, fixture.client, fixture.stored, "synthetic", []byte("fixture-credential"))
	if got != "" || !errors.Is(err, LiveReceiptUnknown) || applicationData.Load() || connections.Load() != 4 {
		t.Fatalf("expected four handshakes, no application data and an unproven receipt, got %q %v", got, err)
	}
}

func servePAPTrialFixture(t *testing.T, config *tls.Config, onTLS func(*tls.Conn)) netip.AddrPort {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			_ = raw.SetDeadline(time.Now().Add(time.Second))
			conn := tls.Server(raw, config)
			if conn.Handshake() == nil {
				onTLS(conn)
			}
			_ = raw.Close()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return listener.Addr().(*net.TCPAddr).AddrPort()
}
