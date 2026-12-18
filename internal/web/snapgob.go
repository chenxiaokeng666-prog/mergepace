package web

import "github.com/mergepace/mergepace/internal/web/snap"

// snapGob encodes and decodes one page's saved data (snap.Gob).
type snapGob[T any] struct{ g snap.Gob[T] }

func newSnapGob[T any]() snapGob[T] { return snapGob[T]{snap.NewGob[T]()} }

func (g snapGob[T]) encode(d T) ([]byte, error) { return g.g.Encode(d) }

func (g snapGob[T]) decode(data []byte) (T, error) { return g.g.Decode(data) }
