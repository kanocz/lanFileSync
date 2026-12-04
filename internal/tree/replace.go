package tree

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const (
	metaDir      = ".lansync"
	keepVersions = 10
)

// TempFile creates a file under root/.lansync/tmp. It sits on the same
// filesystem as the folder, so moving it into place is a rename.
func TempFile(root string) (*os.File, error) {
	dir := filepath.Join(root, metaDir, "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return os.CreateTemp(dir, "*")
}

// ErrDirInWay reports a directory with content where a file should go.
// Retrying does not help; someone has to decide what happens to it.
var ErrDirInWay = errors.New("a directory with files is in the way")

func abs(root, rel string) string {
	return filepath.Join(root, filepath.FromSlash(rel))
}

// check compares the file at p with what the caller believes is there:
// nil means no file, otherwise size and mtime must match.
func check(p string, expect *Entry) error {
	fi, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if expect != nil {
			return fmt.Errorf("%s is gone: %w", p, ErrChanged)
		}
		return nil
	case err != nil:
		return err
	case expect == nil && fi.IsDir():
		// Deleting every file of a directory leaves it behind, empty. Only
		// an empty directory can be removed this way.
		if os.Remove(p) == nil {
			return nil
		}
		return fmt.Errorf("%s: %w", p, ErrDirInWay)
	case expect == nil:
		return fmt.Errorf("%s appeared: %w", p, ErrChanged)
	case !expect.Matches(fi):
		return fmt.Errorf("%s: %w", p, ErrChanged)
	}
	return nil
}

// versionPath returns where the current content of rel is kept, creating
// the directory. Names sort chronologically.
func versionPath(root, rel string) (string, error) {
	dir := filepath.Join(root, metaDir, "versions", filepath.FromSlash(rel))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, time.Now().UTC().Format("20060102-150405.000000000")), nil
}

func prune(root, rel string) {
	dir := filepath.Join(root, metaDir, "versions", filepath.FromSlash(rel))
	des, err := os.ReadDir(dir) // sorted by name, oldest first
	if err != nil {
		return
	}
	for i := 0; i < len(des)-keepVersions; i++ {
		os.Remove(filepath.Join(dir, des[i].Name()))
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Replace moves tmp over root/rel and sets its mtime. The previous
// content is kept as a version.
//
// expect is what the caller believes is on disk now. On a mismatch
// Replace returns ErrChanged and changes nothing. On any error tmp is
// left for the caller to remove.
//
// The previous content is kept through a hard link, so the name never
// stops existing. KeePassXC treats a database file that vanished as an
// unsaved change.
func Replace(root, rel, tmp string, mtime int64, expect *Entry) error {
	target := abs(root, rel)
	if err := check(target, expect); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if expect != nil {
		v, err := versionPath(root, rel)
		if err != nil {
			return err
		}
		if os.Link(target, v) != nil { // no hard links here (FAT, some FUSE mounts)
			if err := copyFile(target, v); err != nil {
				return err
			}
		}
	}
	t := time.Unix(0, mtime)
	if err := os.Chtimes(tmp, t, t); err != nil {
		return err
	}
	// ponytail: a write landing between check and this rename ends up in
	// versions/ instead of under the main name. Closing the window needs
	// renameat2(RENAME_EXCHANGE) on Linux and renamex_np on macOS.
	if err := os.Rename(tmp, target); err != nil {
		return err
	}
	prune(root, rel)
	return nil
}

// Remove moves root/rel into its versions. expect must describe the file.
func Remove(root, rel string, expect *Entry) error {
	target := abs(root, rel)
	if err := check(target, expect); err != nil {
		return err
	}
	if expect == nil {
		return nil
	}
	v, err := versionPath(root, rel)
	if err != nil {
		return err
	}
	if err := os.Rename(target, v); err != nil {
		return err
	}
	prune(root, rel)
	// Directories emptied by the removal go too, so that a file may later
	// take the name of one. Remove fails on the first one that has content.
	top := filepath.Clean(root)
	for dir := filepath.Dir(target); len(dir) > len(top); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			break
		}
	}
	return nil
}

// Keep gives the content of root/from a second name, root/to, and
// leaves root/from where it is. It refuses to overwrite.
func Keep(root, from, to string, expect *Entry) error {
	src, dst := abs(root, from), abs(root, to)
	if err := check(src, expect); err != nil {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%s: %w", dst, fs.ErrExist)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if os.Link(src, dst) != nil { // no hard links here
		return copyFile(src, dst)
	}
	return nil
}
