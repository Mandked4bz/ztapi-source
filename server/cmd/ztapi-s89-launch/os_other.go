//go:build !linux

package main

import (
	"errors"
	"os"
	"path/filepath"
)

func checkProtectedFilePerm(info os.FileInfo) bool {
	// Windows NTFS reports 0666 for writable regular files and 0444 for read-only files.
	return info != nil && info.Mode().IsRegular() && info.Mode().Perm()&0200 != 0
}

func lockAttestationDir(dir string) (func(), error) {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil, errors.New("attestation lock unavailable")
	}
	lockPath := filepath.Join(dir, ".s89-attestation.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, errors.New("attestation operation already in progress")
	}
	return func() {
		_ = f.Close()
		_ = os.Remove(lockPath)
	}, nil
}

func applyProtectedFileOwnerAndPerm(tmp *os.File, existing os.FileInfo) error {
	if existing != nil && !checkProtectedFilePerm(existing) {
		return errors.New("unsafe attestation target")
	}
	return tmp.Chmod(0600)
}

func syncAttestationDir(_ string) error {
	return nil
}
