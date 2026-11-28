package securestore

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestAppendEncodedBytesInteroperability(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32))
	single, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	ring, err := NewKeyring("current", map[string]string{"current": key}, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, box := range []*Box{single, ring} {
		var scratch []byte
		dst := []byte("prefix")
		start := len(dst)
		plain := bytes.Repeat([]byte("sample"), 64)
		dst, err = box.AppendEncodedBytes(dst, plain, "scope-a", &scratch)
		if err != nil || len(dst)-start != box.EncodedSize(len(plain)) {
			t.Fatal("size", err)
		}
		firstEnd := len(dst)
		first := append([]byte(nil), dst[start:firstEnd]...)
		dst, err = box.AppendEncodedBytes(dst, plain, "scope-a", &scratch)
		if err != nil || !bytes.Equal(first, dst[start:firstEnd]) || bytes.Equal(first, dst[firstEnd:]) {
			t.Fatal("nonce or append lifetime", err)
		}
		for _, encoded := range [][]byte{dst[start:firstEnd], dst[firstEnd:]} {
			raw, err := box.OpenEncodedBytes(encoded, "scope-a")
			if err != nil || !bytes.Equal(raw, plain) {
				t.Fatal("old reader", err)
			}
			if _, err = box.OpenEncodedBytes(encoded, "scope-b"); err == nil {
				t.Fatal("wrong scope accepted")
			}
		}
		raw, err := box.SealEncodedBytes(plain, "scope-a")
		if err != nil || len(raw) != len(first) {
			t.Fatal("format changed", err)
		}
		dst[start+len(Prefix)+len(first)/2] ^= 1
		if _, err = box.OpenEncodedBytes(dst[start:firstEnd], "scope-a"); err == nil {
			t.Fatal("tamper accepted")
		}
		if _, err = box.OpenEncodedBytes(dst[firstEnd:], "scope-a"); err != nil {
			t.Fatal("adjacent envelope damaged", err)
		}
	}
}

func TestAppendEncodedBytesAADPrivateBuffer(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32))
	box, err := NewKeyring("current", map[string]string{"current": key}, key)
	if err != nil {
		t.Fatal(err)
	}
	var scopeBuf [128]byte
	var scratch []byte
	var dst []byte
	for _, scope := range []string{"owner:1", "owner:2", "owner:1:longer"} {
		aad := append(scopeBuf[:0], scope...)
		start := len(dst)
		dst, err = box.AppendEncodedBytesAAD(dst, []byte("sample"), aad, &scratch)
		if err != nil || string(aad) != scope {
			t.Fatal("scope modified", err)
		}
		plain, err := box.OpenEncodedBytes(dst[start:], scope)
		if err != nil || string(plain) != "sample" {
			t.Fatal("incompatible AAD", err)
		}
		if _, err = box.OpenEncodedBytes(dst[start:], scope+"wrong"); err == nil {
			t.Fatal("wrong AAD accepted")
		}
	}
}
