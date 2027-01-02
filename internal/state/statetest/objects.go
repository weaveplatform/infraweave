package statetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// Objects is an in-memory Objects: each object's bytes and state,
// pending, live or deleting. Put reads its whole source before it
// answers, as the store's does, and runs onPut once it has; broken names
// the one method that fails with ErrDown. sizes overrides the size
// LockLive answers of an object, by its key in the store.
type Objects struct {
	Contents map[string][]byte
	States   map[string]string
	Sizes    map[string]int64
	OnPut    func()
	FailOn   string
}

// NewObjects returns empty object stores.
func NewObjects() *Objects {
	return &Objects{Contents: map[string][]byte{}, States: map[string]string{}}
}

func (b *Objects) Put(_ context.Context, store objectstore.Name, key string, r io.Reader, size int64) (objectstore.Object, error) {
	if b.FailOn == "Put" {
		return objectstore.Object{}, ErrDown
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return objectstore.Object{}, err //nolint:wrapcheck // as the store answers it
	}
	if int64(len(data)) != size {
		return objectstore.Object{}, objectstore.ErrSize
	}
	k := string(store) + "/" + key
	b.Contents[k], b.States[k] = data, "pending"
	if b.OnPut != nil {
		b.OnPut()
	}
	return objectstore.Object{Size: size, SHA256: sha256.Sum256(data)}, nil
}

// PutSealed is Put, refusing a key that has an object as blobs does.
func (b *Objects) PutSealed(ctx context.Context, store objectstore.Name, key string, r io.Reader, size int64) (objectstore.Object, error) {
	if _, ok := b.States[string(store)+"/"+key]; ok {
		return objectstore.Object{}, blobs.ErrKeyInUse
	}
	return b.Put(ctx, store, key, r, size)
}

func (b *Objects) Commit(ctx context.Context, store objectstore.Name, key string) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	if b.FailOn == "Commit" {
		return ErrDown
	}
	b.States[string(store)+"/"+key] = "live"
	return nil
}

func (b *Objects) Open(_ context.Context, store objectstore.Name, key string) (io.ReadCloser, error) {
	k := string(store) + "/" + key
	switch {
	case b.FailOn == "Open":
		return nil, ErrDown
	case b.States[k] != "live":
		return nil, objectstore.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b.Contents[k])), nil
}

func (b *Objects) LockLive(ctx context.Context, store objectstore.Name, key string) (objectstore.Object, error) {
	k := string(store) + "/" + key
	switch {
	case !tx.In(ctx):
		return objectstore.Object{}, queue.ErrNoTransaction
	case b.FailOn == "LockLive":
		return objectstore.Object{}, ErrDown
	case b.States[k] != "live":
		return objectstore.Object{}, objectstore.ErrNotFound
	}
	size, ok := b.Sizes[key]
	if !ok {
		size = int64(len(b.Contents[k]))
	}
	return objectstore.Object{Size: size, SHA256: sha256.Sum256(b.Contents[k])}, nil
}

func (b *Objects) Delete(ctx context.Context, store objectstore.Name, key string) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	if b.FailOn == "Delete" {
		return ErrDown
	}
	b.States[string(store)+"/"+key] = "deleting"
	return nil
}

// ByState are the keys of b's objects in each state.
func (b *Objects) ByState() map[string][]string {
	out := map[string][]string{}
	for k, st := range b.States {
		out[st] = append(out[st], k)
	}
	return out
}
