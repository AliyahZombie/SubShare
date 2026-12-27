package testutil

import "net/url"

func withSearchPath(dsn, schema string) string {
	u, e := url.Parse(dsn)
	if e != nil {
		panic(e)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}
