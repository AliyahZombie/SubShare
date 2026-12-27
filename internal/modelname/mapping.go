package modelname

import (
	"context"
	"database/sql"
)

// Matcher adds verified native mappings to the suffix naming convention.
// Pricing-only admin aliases never grant credential authorization.
type Matcher map[string]string

// LoadMatcher accepts either Store.Query or Tx.Rows so authorization inside a
// write transaction sees the same mapping evidence without nested DB access.
func LoadMatcher(ctx context.Context, query func(context.Context, string, ...any) (*sql.Rows, error)) (Matcher, error) {
	rows, err := query(ctx, `SELECT m.native,m.canonical FROM model_mappings m WHERE m.fixture=0 AND m.version=(SELECT MAX(v.version) FROM model_mappings v WHERE v.native=m.native)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	aliases := Matcher{}
	for rows.Next() {
		var native, canonical string
		if err := rows.Scan(&native, &canonical); err != nil {
			return nil, err
		}
		aliases[Manufacturer(native)] = Identity(canonical)
	}
	return aliases, rows.Err()
}

func (m Matcher) Equal(a, b string) bool { return m.identity(a) == m.identity(b) }

func (m Matcher) identity(name string) string {
	name = Manufacturer(name)
	if mapped, ok := m[name]; ok {
		return mapped
	}
	base := Base(name)
	if mapped, ok := m[base]; ok {
		return mapped
	}
	return base
}
