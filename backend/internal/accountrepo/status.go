// Package accountrepo owns persisted administrator account lifecycle state.
package accountrepo

import (
	"context"
	"database/sql"
	"errors"
)

type Account struct {
	Role   string
	Status string
}

func Lock(ctx context.Context, tx *sql.Tx, id int64) (Account, error) {
	var account Account
	err := tx.QueryRowContext(ctx,
		"SELECT COALESCE(role,''),account_status FROM users WHERE user_id=? FOR UPDATE", id).
		Scan(&account.Role, &account.Status)
	return account, err
}

func SetStatus(ctx context.Context, tx *sql.Tx, id int64, status string) error {
	result, err := tx.ExecContext(ctx, "UPDATE users SET account_status=? WHERE user_id=? AND role='1'", status, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return errors.New("administrator status did not change")
	}
	return nil
}
