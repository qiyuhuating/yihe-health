package securestore

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestCompactEnvelopeAuthenticationAndRotation(t *testing.T) {
	key := func(n byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{n}, 32)) }
	old, err := NewKeyring("A", map[string]string{"A": key(1)}, key(3))
	if err != nil {
		t.Fatal(err)
	}
	current, err := NewKeyring("B", map[string]string{"A": key(1), "B": key(2)}, key(3))
	if err != nil {
		t.Fatal(err)
	}
	retired, err := NewKeyring("B", map[string]string{"B": key(2)}, key(3))
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := New(key(1))
	if err != nil {
		t.Fatal(err)
	}
	plain := bytes.Repeat([]byte("health history"), 32)
	const scope = "health-change:1:2:id"
	var scratch []byte
	for _, writer := range []*Box{old, legacy, current} {
		cipher, err := writer.SealCompactBytes(plain, scope)
		if err != nil {
			t.Fatal(err)
		}
		other, err := writer.SealCompactBytes(plain, scope)
		if err != nil || bytes.Equal(cipher, other) {
			t.Fatal("nonce reuse", err)
		}
		text, err := writer.SealBytes(plain, scope)
		if err != nil || len(cipher) >= len(text) {
			t.Fatal("compact envelope not smaller", err)
		}
		got, err := current.OpenCompactBytes(string(cipher), scope, &scratch)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatal("roundtrip", err)
		}
		for _, scope := range []string{"health-change:2:2:id", "health-change:1:3:id", "health-change:1:2:other"} {
			if _, err := current.OpenCompactBytes(string(cipher), scope, &scratch); err == nil {
				t.Fatal("wrong scope accepted")
			}
		}
		tampered := bytes.Clone(cipher)
		tampered[len(tampered)-1] ^= 1
		if _, err := current.OpenCompactBytes(string(tampered), scope, &scratch); err == nil {
			t.Fatal("tamper accepted")
		}
		if _, err := current.OpenCompactBytes(string(cipher[:2]), scope, nil); err == nil {
			t.Fatal("truncated envelope accepted")
		}
		if writer != current {
			if _, err := retired.OpenCompactBytes(string(cipher), scope, nil); err == nil {
				t.Fatal("retired key accepted")
			}
		}
	}
}
