package health

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"yihe-care/internal/db/dbtest"
)

func TestExperimentalLatestReferenceMySQL(t *testing.T) {
	p, box, samples := protectedWriteFixture(t)
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := p.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(ctxMode bool, s ...Sample) {
		t.Helper()
		c := ctx
		if ctxMode {
			c = WithExperimentalLatestReference(WithExperimentalPackedHistory(ctx))
		}
		if _, err := saveProtectedFixture(c, p, box, s); err != nil {
			t.Fatal(err)
		}
	}
	assertLatest := func(want string, ref bool) []byte {
		t.Helper()
		got, err := Latest(ctx, p, 1, box)
		if err != nil || len(got) != 1 || got[0].Sample.RecordID != want {
			t.Fatalf("latest winner: %v %v", got, err)
		}
		var isRef bool
		if err = p.QueryRowContext(ctx, "SELECT payload_cipher=0x01 FROM health_sample_latest WHERE old_id=1").Scan(&isRef); err != nil || isRef != ref {
			t.Fatal("latest representation", isRef, err)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	write(false, samples[0], samples[1])
	assertLatest(samples[1].RecordID, false)
	var originalBytes int64
	if err := p.QueryRowContext(ctx, "SELECT OCTET_LENGTH(payload_cipher) FROM health_sample_latest WHERE old_id=1").Scan(&originalBytes); err != nil {
		t.Fatal(err)
	}
	dry, err := RewriteLatestReferencePage(ctx, p.DB, box, LatestReferenceCursor{}, 16, false, false)
	if err != nil || dry.Verified != 1 || dry.Rewritten != 0 || dry.Unmatched != 0 {
		t.Fatal("migration dry run", dry, err)
	}
	assertLatest(samples[1].RecordID, false)
	migrated, err := RewriteLatestReferencePage(ctx, p.DB, box, LatestReferenceCursor{}, 16, true, false)
	if err != nil || migrated.Rewritten != 1 {
		t.Fatal("migration", migrated, err)
	}
	assertLatest(samples[1].RecordID, true)
	materialized, err := RewriteLatestReferencePage(ctx, p.DB, box, LatestReferenceCursor{}, 16, true, true)
	if err != nil || materialized.Rewritten != 1 {
		t.Fatal("materialization", materialized, err)
	}
	assertLatest(samples[1].RecordID, false)
	t.Logf("LATEST_PROJECTION_BYTES independent=%d reference=1", originalBytes)
	exec("ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL")
	write(true, samples[2])
	original := assertLatest(samples[2].RecordID, true)
	// Cold rebuild from protected history, with the experimental writer enabled.
	exec("DELETE FROM health_sample_latest WHERE old_id=1")
	exec("DELETE FROM health_latest_ready WHERE old_id=1")
	if _, err := Latest(WithExperimentalLatestReference(ctx), p, 1, box); err != nil {
		t.Fatal(err)
	}
	if got := assertLatest(samples[2].RecordID, true); !bytes.Equal(got, original) {
		t.Fatal("cold result changed")
	}
	tombstone := samples[2]
	tombstone.Version++
	tombstone.Deleted = true
	tombstone.Value = nil
	write(true, tombstone)
	assertLatest(samples[1].RecordID, true)
	if err := VerifyLatestReferences(ctx, p.DB, box); err != nil {
		t.Fatal(err)
	}
	// Reference metadata cannot be forged independently of the immutable event.
	exec("UPDATE health_sample_latest SET epoch=epoch+1 WHERE old_id=1")
	if _, err := Latest(ctx, p, 1, box); err == nil {
		t.Fatal("accepted forged epoch")
	}
	if err := VerifyLatestReferences(ctx, p.DB, box); err == nil {
		t.Fatal("maintenance accepted forged epoch")
	}
	exec("UPDATE health_sample_latest SET epoch=epoch-1 WHERE old_id=1")
	want := assertLatest(samples[1].RecordID, true)
	// A stored 0x01 followed by an otherwise valid old ciphertext is not
	// a reference. Only the exact one-byte marker can resolve via SQL.
	exec("UPDATE health_sample_latest l SET l.payload_cipher=CONCAT(0x01,(SELECT c.payload_cipher FROM health_change c WHERE c.revision=l.revision)) WHERE l.old_id=1")
	if _, err := Latest(ctx, p, 1, box); err == nil {
		t.Fatal("accepted inline latest pseudo-reference")
	}
	if err := VerifyLatestReferences(ctx, p.DB, box); err == nil {
		t.Fatal("maintenance accepted inline latest pseudo-reference")
	}
	exec("UPDATE health_sample_latest SET payload_cipher=0x01 WHERE old_id=1")
	exec("UPDATE health_sample s SET s.payload_cipher=CONCAT(0x01,(SELECT c.payload_cipher FROM health_change c WHERE c.revision=s.revision)) WHERE s.sample_id=(SELECT sample_id FROM health_sample_latest WHERE old_id=1)")
	if err := VerifySampleReferenceIntegrity(ctx, p); err == nil {
		t.Fatal("accepted inline sample pseudo-reference")
	}
	var cipher string
	var revision int64
	var id string
	if err := p.QueryRowContext(ctx, "SELECT LOWER(HEX(sample_id)),revision,"+SampleCipherSQL+" FROM health_sample WHERE sample_id=(SELECT sample_id FROM health_sample_latest WHERE old_id=1)").Scan(&id, &revision, &cipher); err != nil {
		t.Fatal(err)
	}
	if _, err := (ProjectionPayload{Cipher: &cipher}).OpenSample(box, id, 1, revision); err == nil {
		t.Fatal("sample read accepted inline pseudo-reference")
	}
	exec("UPDATE health_sample SET payload_cipher=0x01 WHERE sample_id=(SELECT sample_id FROM health_sample_latest WHERE old_id=1)")
	if os.Getenv("TEST_LATEST_REFERENCE_RESTORE") != "1" {
		t.Log("restore drill not enabled")
		return
	}
	archive := dbtest.DumpMySQL(t, ctx, p)
	restored := dbtest.RestoreMySQLCopy(t, ctx, archive)
	got, err := Latest(ctx, restored, 1, box)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got)
	if err != nil || !bytes.Equal(raw, want) {
		t.Fatal("restore changed winner", err)
	}
	if err := VerifyLatestReferences(ctx, restored.DB, box); err != nil {
		t.Fatal(err)
	}
	if err := VerifySampleReferenceIntegrity(ctx, restored); err != nil {
		t.Fatal(err)
	}
	sourceHistory, err := ListChanges(ctx, p, 1, 0, 20, box)
	if err != nil {
		t.Fatal(err)
	}
	restoredHistory, err := ListChanges(ctx, restored, 1, 0, 20, box)
	if err != nil || len(sourceHistory.Items) != len(restoredHistory.Items) {
		t.Fatal("restore history count", err)
	}
	for i := range sourceHistory.Items {
		if !bytes.Equal(sourceHistory.Items[i], restoredHistory.Items[i]) {
			t.Fatal("restore history content")
		}
	}
	t.Logf("LATEST_RESTORE archive_bytes=%d history=%d", len(archive), len(restoredHistory.Items))
	if _, err := restored.ExecContext(ctx, "DELETE FROM health_change WHERE revision=(SELECT revision FROM health_sample_latest WHERE old_id=1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := Latest(ctx, restored, 1, box); err == nil {
		t.Fatal("missing restored history accepted")
	}
	if err := VerifyLatestReferences(ctx, restored.DB, box); err == nil {
		t.Fatal("maintenance accepted missing history")
	}

}
