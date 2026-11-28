// Package jsonlist decodes JSON arrays element by element, so memory stays
// bounded by one element instead of the whole list.
package jsonlist

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ErrTooMany reports an array with more elements than the caller allows.
var ErrTooMany = errors.New("jsonlist: too many elements")

// Each decodes the JSON array (or null) in r and calls fn for every element
// in order. fn returns false to stop early; the rest of r is then not read.
// An array with more than limit elements fails with ErrTooMany before the
// extra element is decoded. After a fully read array only whitespace may
// follow.
func Each[T any](r io.Reader, limit int, fn func(T) bool) error {
	dec := json.NewDecoder(r)
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("jsonlist: read start: %w", err)
	}
	switch tok {
	case nil: // JSON null: empty list
		return trailing(dec)
	case json.Delim('['):
	default:
		return fmt.Errorf("jsonlist: want array, got %v", tok)
	}
	for n := 0; dec.More(); n++ {
		if n == limit {
			return ErrTooMany
		}
		var v T
		if err := dec.Decode(&v); err != nil {
			return fmt.Errorf("jsonlist: element %d: %w", n, err)
		}
		if !fn(v) {
			return nil
		}
	}
	if _, err := dec.Token(); err != nil { // closing ']'
		return fmt.Errorf("jsonlist: read end: %w", err)
	}
	return trailing(dec)
}

// trailing reports an error if anything but whitespace follows the value.
func trailing(dec *json.Decoder) error {
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("jsonlist: trailing data")
	}
	return nil
}
