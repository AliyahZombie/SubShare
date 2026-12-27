package proxy

import (
	"net/url"
)

type DeniedRoute struct {
	Route, Method string
	Query         []QueryField
}
type QueryField struct {
	Key   string
	Bytes int
}

func (p *Proxy) deniedRoute(method, raw string) {
	if p.observe == nil {
		return
	}
	u, e := url.Parse(raw)
	if e != nil {
		return
	}
	route := "unknown"
	for _, r := range p.adapter.Routes() {
		if r.Host == u.Host && r.Path == u.Path {
			route = r.Name
			break
		}
	}
	m := "other"
	for _, v := range []string{"GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS"} {
		if method == v {
			m = v
		}
	}
	o := DeniedRoute{Route: route, Method: m}
	q, e := url.ParseQuery(u.RawQuery)
	if e == nil {
		for k, values := range q {
			safe := "?"
			switch k {
			case "platform", "filter", "pageSize", "pageToken", "page_size", "alt", "access_token":
				safe = k
			}
			for _, v := range values {
				if len(o.Query) < 16 {
					o.Query = append(o.Query, QueryField{safe, len(v)})
				}
			}
		}
	}
	p.observe(o)
}
