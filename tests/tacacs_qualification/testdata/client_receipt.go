package main

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"time"
)

type receiptCache struct {
	offered, received *tls.ClientSessionState
	count             int
}

func (c *receiptCache) Get(string) (*tls.ClientSessionState, bool) {
	return c.offered, c.offered != nil
}

func (c *receiptCache) Put(_ string, state *tls.ClientSessionState) {
	if state != nil {
		c.received = state
		c.count++
	}
}

type receiptOfferConn struct {
	net.Conn
	ticket              []byte
	firstWrite, offered bool
}

func (c *receiptOfferConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if !c.firstWrite {
		c.firstWrite = true
		c.offered = err == nil && offeredFixtureTicket(p[:n], c.ticket)
	}
	return n, err
}

// The reviewed Go fixture writes its small ClientHello in one TLS record.
// Any fragmentation or unrecognized format leaves the offer unproven.
func offeredFixtureTicket(record, ticket []byte) bool {
	if len(ticket) == 0 || len(record) < 9 || record[0] != 22 || len(record) > 5+(1<<14) {
		return false
	}
	message, _ := tlsVector(record[3:], 2)
	if len(message) < 38 || message[0] != 1 || message[1] != 0 ||
		int(binary.BigEndian.Uint16(message[2:4])) != len(message)-4 {
		return false
	}
	_, tail := tlsVector(message[38:], 1)
	_, tail = tlsVector(tail, 2)
	_, tail = tlsVector(tail, 1)
	extensions, tail := tlsVector(tail, 2)
	if len(tail) != 0 {
		return false
	}
	for len(extensions) >= 4 {
		typ := binary.BigEndian.Uint16(extensions[:2])
		data, next := tlsVector(extensions[2:], 2)
		if typ == 41 && len(next) == 0 { // pre_shared_key must be the last extension.
			identities, binders := tlsVector(data, 2)
			identity, age := tlsVector(identities, 2)
			return len(age) == 4 && len(binders) > 2 && bytes.Equal(identity, ticket)
		}
		extensions = next
	}
	return false
}

func tlsVector(data []byte, lengthBytes int) (value, tail []byte) {
	if len(data) < lengthBytes {
		return nil, nil
	}
	length := int(data[0])
	if lengthBytes == 2 {
		length = int(binary.BigEndian.Uint16(data[:2]))
	}
	data = data[lengthBytes:]
	if length > len(data) {
		return nil, nil
	}
	return data[:length], data[length:]
}

func fixtureReceiptPair(dir, name string) (tls.Certificate, error) {
	chain, err := readSmall(dir, name+".pem")
	if err != nil {
		return tls.Certificate{}, err
	}
	key, err := readSmall(dir, name+".key")
	if err != nil {
		return tls.Certificate{}, err
	}
	defer clear(key)
	return tls.X509KeyPair(chain, key)
}

func fixtureReceiptTrial(config *tls.Config, cert tls.Certificate, cache *receiptCache, ticket []byte, denial string) bool {
	config = config.Clone()
	config.ClientSessionCache = cache
	requested := false
	config.GetClientCertificate = func(info *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		requested = true
		if len(cert.Certificate) == 0 {
			return &cert, nil
		}
		return &cert, info.SupportsCertificate(&cert)
	}
	raw, err := net.DialTimeout("tcp4", serverAddr, 2*time.Second)
	if err != nil {
		return false
	}
	defer raw.Close()
	if raw.SetDeadline(time.Now().Add(2*time.Second)) != nil {
		return false
	}
	offer := &receiptOfferConn{Conn: raw, ticket: ticket}
	conn := tls.Client(offer, config)
	if err = conn.Handshake(); err != nil || !requested || conn.ConnectionState().DidResume ||
		(len(ticket) != 0 && !offer.offered) {
		return false
	}
	var unexpected [1]byte
	n, err := conn.Read(unexpected[:])
	if n != 0 || err == nil {
		return false
	}
	switch denial {
	case "missing":
		var remote *net.OpError
		return cache.count == 0 && errors.As(err, &remote) && remote.Op == "remote error" &&
			remote.Err != nil && remote.Err.Error() == tls.AlertError(116).Error()
	case "marker":
		return cache.count == 0 && !errors.Is(err, os.ErrDeadlineExceeded)
	default:
		return cache.count == 1 && errors.Is(err, os.ErrDeadlineExceeded)
	}
}

// The transport control writes no application data. The disposable ticket
// stays in this process and is offered only to the same approved listener.
func proveFixtureReceipt(dir string) bool {
	c, _ := selectCase("pass")
	trust, roots, err := trustFor(dir, c.ca, c.crl, c.host)
	if err != nil {
		return false
	}
	config := fixtureTLSConfig(c, trust, roots)
	valid, err := fixtureReceiptPair(dir, "client")
	if err != nil {
		return false
	}
	revoked, err := fixtureReceiptPair(dir, "marked-client")
	if err != nil || !fixtureReceiptTrial(config, revoked, &receiptCache{}, nil, "marker") {
		return false
	}
	first := &receiptCache{}
	if !fixtureReceiptTrial(config, valid, first, nil, "") || first.received == nil {
		return false
	}
	ticket, _, err := first.received.ResumptionState()
	defer clear(ticket)
	return err == nil && len(ticket) != 0 &&
		fixtureReceiptTrial(config, valid, &receiptCache{offered: first.received}, ticket, "") &&
		fixtureReceiptTrial(config, tls.Certificate{}, &receiptCache{offered: first.received}, ticket, "missing")
}
