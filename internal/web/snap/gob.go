package snap

import (
	"bytes"
	"encoding/gob"
	"errors"
	"reflect"
)

// Gob encodes and decodes one page's saved data (page_snaps) with gob. The
// saved bytes carry the shape of T (Shape), so data saved by code whose
// data had another shape is refused (ErrShape) rather than read into the
// wrong fields. Each page's saved data goes through it, so they can't
// drift apart.
type Gob[T any] struct{ shape string }

// NewGob is the Gob of T.
func NewGob[T any]() Gob[T] {
	return Gob[T]{shape: Shape(reflect.TypeFor[T]())}
}

// savedSnap is what is saved: the shape, then the data. Its fields match
// the per-page structs saved before it, so their saved data still reads.
type savedSnap[T any] struct {
	Shape string
	D     T
}

// ErrShape is the refusal of data saved by code whose data had another
// shape.
var ErrShape = errors.New("saved by another version")

func (g Gob[T]) Encode(d T) ([]byte, error) {
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(savedSnap[T]{Shape: g.shape, D: d}); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func (g Gob[T]) Decode(data []byte) (T, error) {
	var sv savedSnap[T]
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&sv); err != nil {
		var zero T
		return zero, err
	}
	if sv.Shape != g.shape {
		var zero T
		return zero, ErrShape
	}
	return sv.D, nil
}
