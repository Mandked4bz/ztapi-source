//go:build linux

package main

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func checkProtectedFilePerm(info os.FileInfo) bool {
	return info != nil && info.Mode().IsRegular() && info.Mode().Perm() == 0600
}

func lockAttestationDir(dir string) (func(), error) {
	lock, err := os.Open(dir)
	if err != nil {
		return nil, errors.New("attestation lock unavailable")
	}
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		_ = lock.Close()
		return nil, errors.New("attestation operation already in progress")
	}
	return func() {
		_ = unix.Flock(int(lock.Fd()), unix.LOCK_UN)
		_ = lock.Close()
	}, nil
}

func applyProtectedFileOwnerAndPerm(tmp *os.File, existing os.FileInfo) error {
	if err := tmp.Chmod(0600); err != nil {
		return err
	}
	if existing != nil {
		owner, ok := existing.Sys().(*syscall.Stat_t)
		if !ok || owner == nil || !existing.Mode().IsRegular() || existing.Mode().Perm() != 0600 {
			return errors.New("unsafe attestation target")
		}
		if err := tmp.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
	}
	return nil
}

func syncAttestationDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
