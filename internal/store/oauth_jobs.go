package store

import (
	"context"
	"fmt"
	"time"
)

func UpdateOAuthJobCode(ctx context.Context, s *Store, id string) error {
	return s.Write(ctx, func(tx *Tx) error {
		res, err := tx.Exec(ctx, "UPDATE oauth_login_jobs SET code_submitted=1,state='code_submitted' WHERE id=? AND state='awaiting_code' AND code_submitted=0", id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("store.UpdateOAuthJobCode: oauth job %q already received a code or is no longer in awaiting_code state", id)
		}
		return nil
	})
}

func SetOAuthJobState(ctx context.Context, s *Store, id, state string) error {
	_, err := s.DB.ExecContext(ctx, s.SQL("UPDATE oauth_login_jobs SET state=? WHERE id=? AND state<>'cancelled'"), state, id)
	return err
}

func RecoverOAuthJobs(ctx context.Context, s *Store) error {
	return s.Write(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE oauth_login_jobs SET state='interrupted' WHERE state IN ('starting','awaiting_code','code_submitted')"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM oauth_login_jobs WHERE expires_at<?", nowUnix())
		return err
	})
}

func nowUnix() int64 { return time.Now().Unix() }
