// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

// Package storage persists attachment payloads outside the database.
package storage

import (
	"context"
	"errors"
	"io"
)

// ErrTooLarge is returned when an upload exceeds the configured size limit.
var ErrTooLarge = errors.New("file exceeds the maximum upload size")

// ErrNotFound is returned when a stored object is missing.
var ErrNotFound = errors.New("stored file not found")

// Store persists and retrieves attachment payloads.
//
// Save returns an opaque path that callers must persist alongside the
// attachment row and pass back to Open and Delete. Callers never construct
// paths themselves: the identifiers given to Save are validated, so a
// hostile value cannot escape the storage root.
// Copy stores what is at path for another product as well, for an attachment
// that moves there (FR-180), and returns the new path. The upload limit does
// not apply: the file has been accepted before.
// DeleteProduct discards a product's whole storage — every object it holds and
// whatever container they live in. It is idempotent: a product that never
// stored anything is not an error.
// Stage prepares a whole product's storage for an import (FR-179); Scratch
// opens a temporary file on the same volume, for work too large for memory.
type Store interface {
	Save(ctx context.Context, productID, attachmentID string, r io.Reader) (path string, size int64, err error)
	Open(ctx context.Context, path string) (io.ReadCloser, error)
	Copy(ctx context.Context, path, productID, attachmentID string) (newPath string, err error)
	Delete(ctx context.Context, path string) error
	DeleteProduct(ctx context.Context, productID string) error
	Stage(ctx context.Context, productID string) (Staged, error)
	Scratch(ctx context.Context) (Scratch, error)
}

// Scratch is a temporary file; closing it removes it.
type Scratch interface {
	io.Reader
	io.ReaderAt
	io.Writer
	io.Seeker
	io.Closer
}
