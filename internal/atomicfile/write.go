// Package atomicfile replaces files using a same-directory rename.
package atomicfile

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"syscall"
)

// Write atomically replaces path with data. The process umask applies to perm.
func Write(path string, data []byte, perm os.FileMode) error {
	tmp := filepath.Join(filepath.Dir(path), ".atc-"+rand.Text()+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)

	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LockDir serializes read-modify-write operations across atomic renames.
// Close the returned directory descriptor to release the lock.
func LockDir(path string) (*os.File, error) {
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil // closing the descriptor releases the lock
}
