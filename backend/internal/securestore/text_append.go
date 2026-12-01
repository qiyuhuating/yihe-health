package securestore

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"slices"
)

// EncodedSize returns the text-envelope size for a bounded plaintext length.
func (b *Box) EncodedSize(plaintextLen int) int {
	n := len(Prefix) + base64.RawStdEncoding.EncodedLen(plaintextLen+b.aead.NonceSize()+b.aead.Overhead())
	if b.active != "" {
		n += len("v2:") + len(b.active) + 1
	}
	return n
}

// AppendEncodedBytes appends an independently authenticated text envelope.
// Scratch is private to the sequential caller and reused only for ciphertext.
// Neither text nor dst may alias scratch or each other. Previously appended
// envelopes remain valid while dst storage is retained. No format changes.
func (b *Box) AppendEncodedBytes(dst, text []byte, scope string, scratch *[]byte) ([]byte, error) {
	return b.AppendEncodedBytesAAD(dst, text, []byte(scope), scratch)
}

// AppendEncodedBytesAAD accepts private, reusable AAD bytes. The active key
// suffix may occupy spare scope capacity; its existing bytes are not modified.
// The scope must not alias text, dst or scratch.
func (b *Box) AppendEncodedBytesAAD(dst, text, scope []byte, scratch *[]byte) ([]byte, error) {
	if b == nil {
		return nil, errors.New("encryption key is not configured")
	}
	n := b.aead.NonceSize()
	data := slices.Grow((*scratch)[:0], n+len(text)+b.aead.Overhead())[:n]
	if _, err := rand.Read(data); err != nil {
		return nil, err
	}
	if b.active != "" {
		scope = append(scope, 0)
		scope = append(scope, b.active...)
	}
	data = b.aead.Seal(data, data, text, scope)
	*scratch = data[:0]
	dst = append(dst, Prefix...)
	if b.active != "" {
		dst = append(dst, "v2:"...)
		dst = append(dst, b.active...)
		dst = append(dst, ':')
	}
	return base64.RawStdEncoding.AppendEncode(dst, data), nil
}
