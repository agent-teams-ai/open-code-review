// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
)

func shortHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:10])
}

// syncDir flushes a directory entry so a rename survives a crash. Directory
// fsync is not supported on every platform (notably Windows), where the rename
// itself is already durable, so a failure here is not fatal.
func syncDir(dir string) {
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	defer f.Close()
	_ = f.Sync()
}
