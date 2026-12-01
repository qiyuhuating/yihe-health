package rekey

import (
	"database/sql"
	"encoding/binary"
	"strings"
	"testing"
	"yihe-care/internal/db/dbtest"
	"yihe-care/internal/health"
	"yihe-care/internal/securestore"
)

func TestCompactHistoryRotation(t *testing.T) {
	old, current, retired, legacy := boxes(t)
	var target target
	for _, v := range targets() {
		if v.table == "health_change" {
			target = v
			break
		}
	}
	keys := []any{int64(1), int64(2), "01234567890123456789012345678901"}
	scope := target.fieldScope(keys)
	for _, box := range []*securestore.Box{old, legacy, current} {
		cipher, err := box.SealCompactBytes([]byte("history"), scope)
		if err != nil {
			t.Fatal(err)
		}
		var counts Counts
		next, changed, err := convert(current, target, keys, sql.NullString{String: string(cipher), Valid: true}, true, &counts)
		if err != nil || changed != (box != current) {
			t.Fatal(counts, changed, err)
		}
		if changed {
			got, err := retired.OpenCompactBytes(next, scope, nil)
			if err != nil || string(got) != "history" {
				t.Fatal("rotation", err)
			}
		}
		cipher[len(cipher)-1] ^= 1
		counts = Counts{}
		_, changed, err = convert(current, target, keys, sql.NullString{String: string(cipher), Valid: true}, true, &counts)
		if err != nil || changed || counts.Invalid != 1 {
			t.Fatal("corrupt compact", counts, err)
		}
	}
}

func TestCompactHistoryRotationMySQL(t *testing.T) {
	p := dbtest.MySQL(t)
	ctx := t.Context()
	old, current, retired, _ := boxes(t)
	var target target
	for _, v := range targets() {
		if v.table == "health_change" {
			target = v
			break
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := p.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL")
	exec("INSERT INTO oldperson(old_id,name) VALUES(2,'fixture')")
	id := strings.Repeat("ab", 32)
	keys := []any{int64(1), int64(2), strings.Repeat("\xab", 32)}
	scope := health.ChangePayloadScope("1", "2", id)
	cipher, err := old.SealCompactBytes([]byte(`{"sampleId":"`+id+`"}`), scope)
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO health_change(revision,old_id,sample_id,payload_cipher) VALUES(1,2,UNHEX(?),?)", id, cipher)
	var counts Counts
	next, changed, err := convert(current, target, keys, sql.NullString{String: string(cipher), Valid: true}, true, &counts)
	if err != nil || !changed {
		t.Fatal(counts, err)
	}
	if ok, err := compareSwap(ctx, p.DB, target, keys, string(cipher), next); err != nil || !ok {
		t.Fatal("binary CAS", ok, err)
	}
	if ok, err := compareSwap(ctx, p.DB, target, keys, string(cipher), next); err != nil || ok {
		t.Fatal("stale CAS", ok, err)
	}
	page, err := health.ListChanges(ctx, p, 2, 0, 10, retired)
	if err != nil || len(page.Items) != 1 {
		t.Fatal("rotated reader", err)
	}
	// Explicit authenticated downgrade of this fixture, before narrowing schema.
	plain, err := retired.OpenCompactBytes(next, scope, nil)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := retired.SealBytes(plain, scope)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := compareSwap(ctx, p.DB, target, keys, next, legacy); err != nil || !ok {
		t.Fatal("materialize text", ok, err)
	}
	exec("ALTER TABLE health_change MODIFY payload_cipher MEDIUMTEXT NULL")
	after, err := health.ListChanges(ctx, p, 2, 0, 10, retired)
	if err != nil || len(after.Items) != 1 || string(after.Items[0]) != string(page.Items[0]) {
		t.Fatal("downgrade roundtrip", err)
	}
	// Packed plaintext is opaque to key rotation but must expand before a text downgrade.
	exec("ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL")
	packed := binary.AppendVarint([]byte{3, 0}, 7)
	packed = append(packed, `{"recordId":"packed","version":1}`...)
	keys[0] = int64(2)
	scope = health.ChangePayloadScope("2", "2", id)
	cipher, err = old.SealCompactBytes(packed, scope)
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO health_change(revision,old_id,sample_id,payload_cipher) VALUES(2,2,UNHEX(?),?)", id, cipher)
	before, err := health.ListChanges(ctx, p, 2, 1, 10, old)
	if err != nil || len(before.Items) != 1 {
		t.Fatal("packed read", err)
	}
	counts = Counts{}
	next, changed, err = convert(current, target, keys, sql.NullString{String: string(cipher), Valid: true}, true, &counts)
	if err != nil || !changed {
		t.Fatal("packed rotation", counts, err)
	}
	if ok, err := compareSwap(ctx, p.DB, target, keys, string(cipher), next); err != nil || !ok {
		t.Fatal("packed CAS", ok, err)
	}
	expanded, err := (health.ProjectionPayload{Cipher: &next}).Open(retired, scope)
	if err != nil || string(expanded) != string(before.Items[0]) {
		t.Fatal("packed rotation content", err)
	}
	legacy, err = retired.SealBytes(expanded, scope)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := compareSwap(ctx, p.DB, target, keys, next, legacy); err != nil || !ok {
		t.Fatal("packed materialization", ok, err)
	}
	exec("ALTER TABLE health_change MODIFY payload_cipher MEDIUMTEXT NULL")
	after, err = health.ListChanges(ctx, p, 2, 1, 10, retired)
	if err != nil || len(after.Items) != 1 || string(after.Items[0]) != string(before.Items[0]) {
		t.Fatal("packed downgrade", err)
	}

}
