package securestore

import (
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
)

// CompactPrefix is disjoint from the text envelope and the health history
// reference marker. Layout: version, key ID length, key ID, nonce, GCM data.
// It is for binary columns only; never insert it into a text/JSON field.
const CompactPrefix = "\x02"

func IsCompact(text string) bool { return strings.HasPrefix(text, CompactPrefix) }

func compactScope(scope, id string) string {
	// Domain-separate the binary envelope and authenticate its version/key ID.
	return scope + "\x00compact-v1\x00" + id
}

func (b *Box) SealCompactBytes(text []byte, scope string) ([]byte, error) {
	return b.AppendCompactBytes(nil, text, scope)
}

// CompactOverhead reports exact header, nonce and tag length for this key.
func (b *Box) CompactOverhead() int {
	return 2 + len(b.active) + b.aead.NonceSize() + b.aead.Overhead()
}

// AppendCompactBytes appends one independent authenticated envelope. The
// caller owns dst and must keep its backing storage immutable until I/O ends.
// The plaintext must not alias dst. Each envelope uses its own random nonce.
func (b *Box) AppendCompactBytes(dst, text []byte, scope string) ([]byte, error) {
	return b.AppendCompactBytesAAD(dst, text, []byte(scope))
}

// AppendCompactBytesAAD accepts caller-private AAD with reusable capacity.
// Its existing prefix is preserved; spare capacity may hold the domain suffix.
// AAD, plaintext and dst must not alias. The wire format is unchanged.
func (b *Box) AppendCompactBytesAAD(dst, text, scope []byte) ([]byte, error) {
	if b == nil {
		return nil, errors.New("encryption key is not configured")
	}
	id := b.active
	n := b.aead.NonceSize()
	header := 2 + len(id)
	start := len(dst)
	dst = slices.Grow(dst, len(text)+b.CompactOverhead())
	dst = dst[:start+header+n]
	dst[start], dst[start+1] = CompactPrefix[0], byte(len(id))
	copy(dst[start+2:], id)
	nonce := dst[start+header:]
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	scope = append(scope, "\x00compact-v1\x00"...)
	scope = append(scope, id...)
	return b.aead.Seal(dst, nonce, text, scope), nil
}

func compactHeader(text string) (id, body string, err error) {
	if !IsCompact(text) || len(text) < 2 {
		return "", "", errors.New("invalid compact envelope")
	}
	n := int(text[1])
	if n > 32 || len(text) < 2+n {
		return "", "", errors.New("invalid compact key ID")
	}
	id = text[2 : 2+n]
	if n != 0 && !keyID.MatchString(id) {
		return "", "", errors.New("invalid compact key ID")
	}
	return id, text[2+n:], nil
}

// CompactKeyID is metadata only; authenticate the envelope before trusting it.
func CompactKeyID(text string) (string, error) {
	id, _, err := compactHeader(text)
	return id, err
}

func (b *Box) OpenCompactBytes(text, scope string, scratch *[]byte) ([]byte, error) {
	if b == nil {
		return nil, errors.New("encryption key is not configured")
	}
	id, body, err := compactHeader(text)
	if err != nil {
		return nil, err
	}
	open := func(aead cipher.AEAD) ([]byte, error) {
		n := aead.NonceSize()
		if len(body) < n+aead.Overhead() {
			return nil, errors.New("truncated compact envelope")
		}
		var data []byte
		if scratch == nil {
			data = []byte(body)
		} else {
			data = append((*scratch)[:0], body...)
			*scratch = data[:0]
		}
		plain, err := aead.Open(data[n:n], data[:n], data[n:], []byte(compactScope(scope, id)))
		if err != nil {
			return nil, errors.New("compact envelope authentication failed")
		}
		return plain[:len(plain):len(plain)], nil
	}
	if id != "" {
		aead := b.readers[id]
		if aead == nil {
			return nil, errors.New("compact encryption key unavailable")
		}
		return open(aead)
	}
	if len(b.readers) == 0 {
		return open(b.aead)
	}
	for _, reader := range b.readers {
		if plain, err := open(reader); err == nil {
			return plain, nil
		}
	}
	return nil, errors.New("compact envelope authentication failed")
}
