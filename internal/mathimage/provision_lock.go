package mathimage

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// Acquire before launching Node so even a force-killed child has an owner the
// Go parent can clean up after its entire process tree has exited.
func acquireProvisionLock(dir string) (string, func(), error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", nil, err
	}
	token := hex.EncodeToString(random[:])
	lock := dir + ".provision-lock"
	if err := os.MkdirAll(filepath.Dir(dir), 0755); err != nil {
		return "", nil, err
	}
	if err := os.Mkdir(lock, 0700); err != nil {
		return "", nil, fmt.Errorf("math runtime provisioning is already active: %w", err)
	}
	owner := filepath.Join(lock, "owner")
	if err := os.WriteFile(owner, []byte(token), 0600); err != nil {
		_ = os.Remove(lock)
		return "", nil, err
	}
	return token, func() { cleanupProvisionLock(dir, token) }, nil
}

func cleanupProvisionLock(dir, token string) {
	owner := filepath.Join(dir+".provision-lock", "owner")
	found, err := os.ReadFile(owner)
	if err != nil || string(found) != token {
		return
	}
	backup := dir + ".previous-" + token
	if _, err := os.Stat(backup); err == nil {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			// The child may have been killed between its two directory renames.
			// Keep every recovery artifact if restoring the old runtime fails.
			if err := os.Rename(backup, dir); err != nil {
				return
			}
		} else if err != nil {
			return
		} else {
			if err := os.RemoveAll(backup); err != nil {
				return
			}
		}
	} else if !os.IsNotExist(err) {
		return
	}
	// dir is the selected runtime target; the random hex token cannot contain
	// path separators. This is exactly the staging path handed to this child.
	_ = os.RemoveAll(dir + ".staging-" + token)
	_ = os.Remove(owner)
	_ = os.Remove(dir + ".provision-lock")
}
