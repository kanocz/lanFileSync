// Package tree reads and changes a synced folder on disk.
package tree

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Entry describes one file. Size and Mtime double as the hash cache key
// and as the "is the file still what I scanned" check before a replace.
type Entry struct {
	Hash  string `json:"hash"` // sha256, lowercase hex
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"` // unix nanoseconds
}

// Index maps a slash-separated path relative to the folder root to its file.
type Index map[string]Entry

// ErrChanged reports that a file is not in the state the caller expected.
var ErrChanged = errors.New("file changed")

var ignoredNames = map[string]bool{
	".lansync": true, ".DS_Store": true,
	".stfolder": true, ".stversions": true, ".stignore": true,
}

var ignoredPatterns = []string{"~$*", ".~lock.*", "*.tmp", "*.part", ".*.swp", ".syncthing.*"}

// Ignored reports whether any component of rel is on the built-in ignore list.
func Ignored(rel string) bool {
	for name := range strings.SplitSeq(rel, "/") {
		if ignoredNames[name] {
			return true
		}
		for _, p := range ignoredPatterns {
			if ok, _ := path.Match(p, name); ok {
				return true
			}
		}
	}
	return false
}

// SafeRel reports whether rel, as received from a peer, names a file
// inside the folder that is allowed to sync.
func SafeRel(rel string) bool {
	return rel != "" && rel != "." && rel != ".." &&
		path.Clean(rel) == rel &&
		!path.IsAbs(rel) &&
		!strings.HasPrefix(rel, "../") &&
		!strings.ContainsAny(rel, "\\\x00") &&
		!Ignored(rel)
}

// EntryOf returns the size and mtime of fi with no hash.
func EntryOf(fi fs.FileInfo) Entry {
	return Entry{Size: fi.Size(), Mtime: fi.ModTime().UnixNano()}
}

// Matches reports whether fi still describes the file e was built from.
func (e Entry) Matches(fi fs.FileInfo) bool {
	return fi.Mode().IsRegular() && e.Size == fi.Size() && e.Mtime == fi.ModTime().UnixNano()
}

// HashFile hashes path. It returns ErrChanged if the file was written or
// replaced while being read, so a torn read never yields a hash.
func HashFile(p string) (Entry, error) {
	f, err := os.Open(p)
	if err != nil {
		return Entry{}, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return Entry{}, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return Entry{}, err
	}
	e := EntryOf(before)
	after, err := os.Stat(p)
	if err != nil || !e.Matches(after) {
		return Entry{}, ErrChanged
	}
	e.Hash = hex.EncodeToString(h.Sum(nil))
	return e, nil
}

// Scan lists the regular files under root. A file whose size and mtime
// match its cache entry keeps the cached hash.
//
// Any read failure aborts the scan. Skipping an unreadable file would
// make it look deleted, and the deletion would then be synced.
func Scan(root string, cache Index) (Index, error) {
	idx := Index{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p != root && errors.Is(err, fs.ErrNotExist) {
				return nil // vanished during the walk
			}
			return err
		}
		if p == root {
			return nil
		}
		r, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(r)
		if Ignored(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // directories are walked; symlinks and devices are not synced
		}
		fi, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if c, ok := cache[rel]; ok && c.Matches(fi) {
			idx[rel] = c
			return nil
		}
		e, err := HashFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		idx[rel] = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return idx, nil
}
