package control

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
)

// FileHash is the hex SHA-256 of file, "" when it does not exist.
func FileHash(file string) (string, error) {
	f, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Outside returns the files in files whose content is not tec-h's own last write (plan W.5): the hash differs
// from both the baseline and a pending write (a crash between watch.json's pending step and the file write
// leaves the new file matching pending, which is accepted). A file with no baseline counts as changed when it
// exists, and a baselined file that is gone counts as changed: neither was written by tec-h.
func Outside(files []string, baseline, pending map[string]string) ([]string, error) {
	var out []string
	for _, f := range files {
		h, err := FileHash(f)
		if err != nil {
			return out, err
		}
		b, known := baseline[f]
		if h == "" && !known || h == b || h != "" && h == pending[f] {
			continue
		}
		out = append(out, f)
	}
	return out, nil
}
