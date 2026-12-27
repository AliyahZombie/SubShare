package upstream

import (
	"net/url"
	"os"
	"strings"
)

func postgresDSN(schema string) string {
	dsn := os.Getenv("SUBSHARE_TEST_POSTGRES")
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, _ := url.Parse(dsn)
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		return u.String()
	}
	return dsn + " search_path=" + schema
}
