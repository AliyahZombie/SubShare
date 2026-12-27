package cli

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/AliyahZombie/SubShare/internal/core"
	"github.com/AliyahZombie/SubShare/internal/money"
)

type accountAction func(context.Context, *core.Session, []string) error

func (c *commandLine) remote(use, desc string, args cobra.PositionalArgs, f accountAction) *cobra.Command {
	var direct bool
	var origin string
	cmd := c.command(use, desc, args, func(ctx context.Context, args []string) error {
		if direct != (origin != "") {
			c.exit = 2
			return errors.New("direct_login: --server and --key-stdin must be used together")
		}
		var s *core.Session
		var e error
		if direct {
			key, err := c.key()
			if err != nil {
				return err
			}
			s, e = c.core.Direct(origin, key)
		} else {
			s, e = c.core.Session("")
		}
		if e != nil {
			return e
		}
		return f(ctx, s, args)
	})
	cmd.Flags().BoolVar(&direct, "key-stdin", false, "Use a key from stdin without saving a profile")
	cmd.Flags().StringVar(&origin, "server", "", "Origin to use with --key-stdin")
	return cmd
}
func decimal(v string) string {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return "—"
	}
	return strings.TrimSuffix(strings.TrimRight(money.Amount(n).String(), "0"), ".")
}
func (c *commandLine) account() {
	balance := c.remote("balance", "Show available, posted and reserved funds", cobra.NoArgs, func(ctx context.Context, s *core.Session, _ []string) error {
		b, e := s.Balance(ctx)
		if e != nil {
			return e
		}
		return c.piped(b, fmt.Sprintf("%s (%s)\nAvailable  %s\nPosted     %s\nOn hold    %s", c.heading("Wallet"), b.Currency, decimal(b.Available), decimal(b.Posted), decimal(b.Holds)))
	})
	requests := c.remote("requests", "List up to 100 recent requests", cobra.NoArgs, func(ctx context.Context, s *core.Session, _ []string) error {
		p, e := s.Requests(ctx)
		if e != nil {
			return e
		}
		var b strings.Builder
		fmt.Fprintln(&b, c.heading("REQUEST                             STATE          MODEL"))
		for _, v := range p.Attempts {
			fmt.Fprintf(&b, "%-35s %-14s %s\n", clean(v.ID), clean(v.State), clean(v.Model))
		}
		return c.piped(p, b.String())
	})
	var before string
	bill := c.remote("billing [attempt-id]", "Read ledger entries or the bill for one request", cobra.MaximumNArgs(1), func(ctx context.Context, s *core.Session, args []string) error {
		if len(args) > 0 {
			if before != "" {
				c.exit = 2
				return errors.New("billing_cursor: --before applies only to the ledger")
			}
			v, e := s.Bill(ctx, args[0])
			if e != nil {
				return e
			}
			r := v.Reservation
			return c.write(v, fmt.Sprintf("Request   %s\nPhase     %s\nReserved  %s %s\nCharged   %s %s\nRevisions %d", r.ID, clean(r.Phase), decimal(r.Hold), r.Snapshot.Currency, decimal(r.Charge), r.Snapshot.Currency, len(v.Settlements)))
		}
		p, e := s.Ledger(ctx, before)
		if e != nil {
			return e
		}
		var b strings.Builder
		fmt.Fprintln(&b, c.heading("VERSION    CHANGE           BALANCE          REASON"))
		for _, v := range p.Entries {
			fmt.Fprintf(&b, "%-10s %-16s %-16s %s\n", clean(v.Version), decimal(v.Delta)+" "+v.Currency, decimal(v.After), clean(v.Reason))
		}
		if p.Next != "" {
			fmt.Fprintf(&b, "Next page: subshare billing --before %s\n", p.Next)
		}
		return c.write(p, b.String())
	})
	bill.Flags().StringVar(&before, "before", "", "Read entries before this ledger version")
	cancel := c.remote("cancel ATTEMPT-ID", "Request cancellation of your running request", cobra.ExactArgs(1), func(ctx context.Context, s *core.Session, args []string) error {
		if e := s.Cancel(ctx, args[0]); e != nil {
			return e
		}
		return c.write(map[string]bool{"cancel_requested": true}, "Cancellation requested")
	})
	models := c.remote("models", "List models advertised by the selected server", cobra.NoArgs, func(ctx context.Context, s *core.Session, _ []string) error {
		p, e := s.Models(ctx)
		if e != nil {
			return e
		}
		return c.write(p, fmt.Sprintf("Models (%d)\n%s", len(p.Models), cleanLines(p.Models)))
	})
	c.root.AddCommand(balance, requests, bill, cancel, models)
}

func cleanLines(items []string) string {
	var lines []string
	for _, s := range items {
		lines = append(lines, clean(s))
	}
	return strings.Join(lines, "\n")
}
