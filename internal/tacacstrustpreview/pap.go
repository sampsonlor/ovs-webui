package tacacstrustpreview

import (
	"encoding/binary"
	"errors"
)

const (
	headerSize      = 12
	papStartFixed   = 8
	replyFixed      = 6
	maxStartField   = 255
	maxReplyBody    = 4096
	papVersion      = 0xc1
	authentication  = 0x01
	startSeq        = 1
	replySeq        = 2
	unobfuscated    = 0x01
	loginRequest    = 0x01
	regularUser     = 0x01
	papAuthType     = 0x02
	loginService    = 0x01
	servicePortName = "ovs-webui"
)

type papOutcome uint8

const (
	papNoOutcome papOutcome = iota
	papPass
	papFail
	papProviderError
)

var (
	errPAPInput = errors.New("unsupported TACACS+ PAP login input")
	errPAPReply = errors.New("invalid TACACS+ PAP login reply")
)

// encodePAPStart builds the application packet for a mutually authenticated
// TLS connection. The eventual caller must generate a fresh cryptographic
// session ID and avoid logging or storing the returned credential bytes.
func encodePAPStart(sessionID uint32, username, password []byte) ([]byte, error) {
	if !validStartField(username) || !validStartField(password) {
		return nil, errPAPInput
	}
	bodySize := papStartFixed + len(username) + len(servicePortName) + len(password)
	packet := make([]byte, headerSize+bodySize)
	packet[0] = papVersion
	packet[1] = authentication
	packet[2] = startSeq
	packet[3] = unobfuscated
	binary.BigEndian.PutUint32(packet[4:8], sessionID)
	binary.BigEndian.PutUint32(packet[8:12], uint32(bodySize))

	body := packet[headerSize:]
	body[0] = loginRequest
	body[1] = regularUser
	body[2] = papAuthType
	body[3] = loginService
	body[4] = byte(len(username))
	body[5] = byte(len(servicePortName))
	body[6] = 0 // No origin address is asserted by this profile.
	body[7] = byte(len(password))
	offset := papStartFixed
	offset += copy(body[offset:], username)
	offset += copy(body[offset:], servicePortName)
	copy(body[offset:], password)
	return packet, nil
}

// This bounded profile keeps PAP fields printable ASCII and rejects an input
// that would require truncation, substitution or other credential rewriting.
func validStartField(value []byte) bool {
	if len(value) == 0 || len(value) > maxStartField {
		return false
	}
	for _, b := range value {
		if b < 0x20 || b > 0x7e {
			return false
		}
	}
	return true
}

// papReplyBodyLength verifies the response frame before a future transport
// allocates the body. RFC 8907 §4.1 requires ignoring unused flag bits.
func papReplyBodyLength(sessionID uint32, header []byte) (int, error) {
	if len(header) != headerSize || header[0] != papVersion || header[1] != authentication ||
		header[2] != replySeq || header[3]&unobfuscated == 0 ||
		binary.BigEndian.Uint32(header[4:8]) != sessionID {
		return 0, errPAPReply
	}
	size := binary.BigEndian.Uint32(header[8:12])
	if size < replyFixed || size > maxReplyBody {
		return 0, errPAPReply
	}
	return int(size), nil
}

func decodePAPReply(sessionID uint32, header, body []byte) (papOutcome, error) {
	size, err := papReplyBodyLength(sessionID, header)
	if err != nil || size != len(body) {
		return papNoOutcome, errPAPReply
	}
	messageSize := int(binary.BigEndian.Uint16(body[2:4]))
	dataSize := int(binary.BigEndian.Uint16(body[4:6]))
	if size != replyFixed+messageSize+dataSize {
		return papNoOutcome, errPAPReply
	}
	// Only three terminal replies are allowed in the one-shot PAP exchange.
	// Do not return the server message or data to any caller.
	switch body[0] {
	case 0x01:
		return papPass, nil
	case 0x02:
		return papFail, nil
	case 0x07:
		return papProviderError, nil
	default:
		return papNoOutcome, errPAPReply
	}
}
