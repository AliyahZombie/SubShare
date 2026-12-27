package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type Settings struct {
	Currency  string `json:"currency"`
	USDToBase string `json:"usd_to_base"`
	FXVersion int64  `json:"fx_version"`
}

// Configure is called by migrate, never by a public route. Currency can change
// only before all postings, and while every wallet is empty with no holds.
func (s *Store) Configure(ctx context.Context, currency string) error {
	if currency != "CNY" && currency != "USD" {
		return fmt.Errorf("store.Configure: unsupported ledger currency %q (expected CNY or USD)", currency)
	}
	return s.Write(ctx, func(tx *Tx) error {
		var old string
		err := tx.Row(ctx, "SELECT currency FROM installation_config WHERE id=1").Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.Exec(ctx, "INSERT INTO installation_config(id,currency,fx_usd_to_base,fx_version) VALUES(1,?,'1.0',1)", currency)
		} else if err == nil && old != currency {
			var entries, nonempty int
			if err = tx.Row(ctx, "SELECT count(*) FROM wallet_entries").Scan(&entries); err != nil {
				return err
			}
			if err = tx.Row(ctx, "SELECT count(*) FROM wallets WHERE balance_nanos<>0 OR open_holds_nanos<>0").Scan(&nonempty); err != nil {
				return err
			}
			if entries != 0 || nonempty != 0 {
				return fmt.Errorf("store.Configure: cannot change ledger currency from %q to %q after funding or posting (wallet_entries=%d, nonempty_wallets=%d)", old, currency, entries, nonempty)
			}
			_, err = tx.Exec(ctx, "UPDATE installation_config SET currency=?,fx_usd_to_base='1.0',fx_version=fx_version+1 WHERE id=1", currency)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "INSERT INTO billing_groups(id,name,multiplier,version) VALUES('default','default','1.0',1) ON CONFLICT(id) DO NOTHING")
		if err != nil {
			return err
		}
		var name, multiplier string
		if err = tx.Row(ctx, "SELECT name,multiplier FROM billing_groups WHERE id='default'").Scan(&name, &multiplier); err != nil {
			return err
		}
		if name != "default" || multiplier != "1.0" {
			return fmt.Errorf("store.Configure: default billing group corrupted (name=%q, multiplier=%q; expected default/1.0)", name, multiplier)
		}
		return nil
	})
}
func (s *Store) Settings(ctx context.Context) (Settings, error) {
	var c Settings
	e := s.QueryRow(ctx, "SELECT currency,fx_usd_to_base,fx_version FROM installation_config WHERE id=1").Scan(&c.Currency, &c.USDToBase, &c.FXVersion)
	return c, e
}
