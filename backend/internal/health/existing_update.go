package health

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
)

type existingUpdateKey struct{}

// WithExperimentalExistingUpdate uses an UPDATE only when every target row
// was observed under the owner clock. New or mixed identities use UPSERT.
func WithExperimentalExistingUpdate(ctx context.Context) context.Context {
	return context.WithValue(ctx, existingUpdateKey{}, true)
}
func existingUpdateEnabled(ctx context.Context) bool {
	enabled, _ := ctx.Value(existingUpdateKey{}).(bool)
	return enabled
}

var existingUpdateStatements [201]atomic.Pointer[string]

func existingUpdateSQL(rows int) string {
	if rows < 1 || rows > 200 {
		panic("invalid existing update row count")
	}
	slot := &existingUpdateStatements[rows]
	if v := slot.Load(); v != nil {
		return *v
	}
	var b strings.Builder
	b.WriteString("UPDATE (VALUES ")
	for i := 0; i < rows; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("ROW(?,?,?,?,?,?,?,?,?,?,?,?)")
	}
	b.WriteString(") AS v(sample_id,version,revision,payload,payload_cipher,source,source_device,metric,semantics,sample_start,sample_end,deleted) STRAIGHT_JOIN health_sample AS s FORCE INDEX (PRIMARY) ON s.sample_id=UNHEX(v.sample_id) SET s.version=v.version,s.revision=v.revision,s.payload=CAST(v.payload AS JSON),s.payload_cipher=v.payload_cipher,s.source=v.source,s.source_device=v.source_device,s.metric=v.metric,s.semantics=v.semantics,s.sample_start=v.sample_start,s.sample_end=v.sample_end,s.deleted=v.deleted")
	q := b.String()
	if slot.CompareAndSwap(nil, &q) {
		return q
	}
	return *slot.Load()
}
func executeExistingUpdate(ctx context.Context, tx *sql.Tx, args []any, rows int) error {
	// Every accepted final version differs from the stored version. A missing
	// row is an invariant failure; never fall back after partial UPDATE.
	result, err := tx.ExecContext(ctx, existingUpdateSQL(rows), args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != int64(rows) {
		return fmt.Errorf("existing sample update affected %d of %d rows", n, rows)
	}
	return nil
}
