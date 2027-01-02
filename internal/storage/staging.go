// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// Staged collects the attachments of a product that is being imported
// (FR-179). Nothing is visible under the product until Commit, so a failed
// import leaves no files behind.
type Staged interface {
	// Save stores a payload and returns the path it has once committed. The
	// upload limit does not apply: the file has been accepted before.
	Save(ctx context.Context, attachmentID string, r io.Reader) (path string, size int64, err error)
	// Commit makes the files the product's storage, replacing whatever an
	// earlier product with this ID may have left.
	Commit(ctx context.Context) error
	// Discard removes the files unless they were committed.
	Discard()
}

// scratchDir holds unfinished work. Its name cannot be a product ID.
const scratchDir = ".tmp"

// staleScratch is the age at which unfinished work counts as abandoned by a
// server that was stopped. Other instances may share the directory, so
// starting up must not take away what they are working on.
const staleScratch = 24 * time.Hour

// sweepScratch removes abandoned unfinished work.
func (f *FS) sweepScratch() {
	dir := filepath.Join(f.Root, scratchDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return // usually: there is none
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < staleScratch {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			slog.Warn("remove abandoned temporary files", "err", err)
		}
	}
}

func (f *FS) scratch() (string, error) {
	dir := filepath.Join(f.Root, scratchDir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("create temporary dir: %w", err)
	}
	return dir, nil
}

// scratchFile is a temporary file that Close removes.
type scratchFile struct{ *os.File }

func (s scratchFile) Close() error {
	return errors.Join(s.File.Close(), os.Remove(s.Name()))
}

func (f *FS) Scratch(_ context.Context) (Scratch, error) {
	dir, err := f.scratch()
	if err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(dir, "file-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary file: %w", err)
	}
	return scratchFile{file}, nil
}

type stagedFS struct {
	fs        *FS
	dir       string
	productID string
	done      bool
}

func (f *FS) Stage(_ context.Context, productID string) (Staged, error) {
	if err := safeSegment(productID); err != nil {
		return nil, err
	}
	parent, err := f.scratch()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(parent, "product-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary dir: %w", err)
	}
	return &stagedFS{fs: f, dir: dir, productID: productID}, nil
}

func (s *stagedFS) Save(_ context.Context, attachmentID string, r io.Reader) (string, int64, error) {
	if err := safeSegment(attachmentID); err != nil {
		return "", 0, err
	}
	dst, err := os.OpenFile(filepath.Join(s.dir, attachmentID), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return "", 0, fmt.Errorf("create file: %w", err)
	}
	size, err := io.Copy(dst, r)
	if err := errors.Join(err, dst.Close()); err != nil {
		return "", 0, fmt.Errorf("write file: %w", err)
	}
	return s.productID + "/" + attachmentID, size, nil
}

func (s *stagedFS) Commit(ctx context.Context) error {
	if err := s.fs.DeleteProduct(ctx, s.productID); err != nil {
		return err
	}
	if err := os.Chmod(s.dir, 0o750); err != nil { // MkdirTemp makes it private
		return fmt.Errorf("prepare product dir: %w", err)
	}
	if err := os.Rename(s.dir, filepath.Join(s.fs.Root, s.productID)); err != nil {
		return fmt.Errorf("move product dir: %w", err)
	}
	s.done = true
	return nil
}

func (s *stagedFS) Discard() {
	if s.done {
		return
	}
	if err := os.RemoveAll(s.dir); err != nil {
		slog.Warn("remove temporary files", "err", err)
	}
}
