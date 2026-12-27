// Package jsonsafe rejects duplicate keys, excessive nesting and trailing JSON.
package jsonsafe

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

var ErrJSON = errors.New("invalid_json")

func Validate(b []byte) error {
	if !utf8.Valid(b) {
		return fmt.Errorf("%w: payload is not valid UTF-8", ErrJSON)
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 64 {
			return fmt.Errorf("%w: JSON nesting depth exceeds maximum of 64", ErrJSON)
		}
		tok, e := d.Token()
		if e != nil {
			return fmt.Errorf("%w: syntax error reading JSON token at depth %d: %v", ErrJSON, depth, e)
		}
		if delim, ok := tok.(json.Delim); ok {
			switch delim {
			case '{':
				seen := map[string]bool{}
				for d.More() {
					key, e := d.Token()
					if e != nil {
						return fmt.Errorf("%w: failed reading JSON object key at depth %d: %v", ErrJSON, depth, e)
					}
					s, ok := key.(string)
					if !ok {
						return fmt.Errorf("%w: expected string JSON object key at depth %d", ErrJSON, depth)
					}
					if seen[s] {
						return fmt.Errorf("%w: duplicate JSON object key %q at depth %d", ErrJSON, s, depth)
					}
					seen[s] = true
					if e = walk(depth + 1); e != nil {
						return e
					}
				}
				end, e := d.Token()
				if e != nil || end != json.Delim('}') {
					return fmt.Errorf("%w: expected closing '}' for JSON object at depth %d", ErrJSON, depth)
				}
			case '[':
				for d.More() {
					if e := walk(depth + 1); e != nil {
						return e
					}
				}
				end, e := d.Token()
				if e != nil || end != json.Delim(']') {
					return fmt.Errorf("%w: expected closing ']' for JSON array at depth %d", ErrJSON, depth)
				}
			default:
				return fmt.Errorf("%w: unexpected JSON delimiter %q at depth %d", ErrJSON, delim, depth)
			}
		}
		return nil
	}
	if e := walk(0); e != nil {
		return e
	}
	if _, e := d.Token(); e != io.EOF {
		return fmt.Errorf("%w: unexpected trailing tokens after root JSON value", ErrJSON)
	}
	return nil
}
