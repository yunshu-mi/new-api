package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func snapshotChecksum(path string) ([sha256.Size]byte, error) {
	var result [sha256.Size]byte
	info, err := os.Lstat(path)
	if err != nil {
		return result, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return result, errors.New("snapshot must be a nonempty regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return result, err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return result, err
	}
	copy(result[:], hash.Sum(nil))
	return result, nil
}

func (d composeDeployment) createSnapshot(ctx context.Context, path string) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	partial := path + ".partial"
	if err := d.snapshot(ctx, "backup", partial); err != nil {
		return zero, err
	}
	info, err := os.Lstat(partial)
	if err != nil {
		return zero, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return zero, errors.New("snapshot must be a nonempty regular file")
	}
	if err := os.Chmod(partial, 0600); err != nil {
		return zero, err
	}
	if err := d.snapshot(ctx, "verify", partial); err != nil {
		return zero, err
	}
	sealed, err := os.OpenFile(partial, os.O_RDWR, 0)
	if err != nil {
		return zero, err
	}
	if err := errors.Join(sealed.Sync(), sealed.Close()); err != nil {
		return zero, err
	}
	checksum, err := snapshotChecksum(partial)
	if err != nil {
		return zero, err
	}
	if err := os.Rename(partial, path); err != nil {
		return zero, err
	}
	return checksum, writeAtomic(path+".sha256", fmt.Appendf(nil, "%x  %s\n", checksum, filepath.Base(path)))
}

func (d composeDeployment) restoreSnapshot(ctx context.Context, path string, expected [sha256.Size]byte) error {
	checksum, err := snapshotChecksum(path)
	if err != nil {
		return err
	}
	if checksum != expected {
		return errors.New("snapshot checksum mismatch")
	}
	if err := d.snapshot(ctx, "verify", path); err != nil {
		return err
	}
	return d.snapshot(ctx, "restore", path)
}
