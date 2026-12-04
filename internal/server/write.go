package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/kanocz/lanFileSync/internal/proto"
	"github.com/kanocz/lanFileSync/internal/tree"
)

// precondition reads If-Match / If-None-Match. wantNew means the caller
// asserts there is no file; otherwise match is the hash it expects.
// It answers 428 or 400 itself when the headers are unusable.
func precondition(w http.ResponseWriter, r *http.Request) (match string, wantNew, ok bool) {
	im, inm := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
	switch {
	case im == "" && inm == "":
		http.Error(w, "If-Match or If-None-Match required", http.StatusPreconditionRequired)
	case im != "" && inm != "":
		http.Error(w, "send only one of If-Match and If-None-Match", http.StatusBadRequest)
	case inm != "" && inm != "*":
		http.Error(w, "If-None-Match must be *", http.StatusBadRequest)
	case inm == "*":
		return "", true, true
	default:
		return proto.ParseETag(im), false, true
	}
	return "", false, false
}

// stale answers 412, naming the current version when there is one.
func stale(w http.ResponseWriter, cur tree.Entry, found bool) {
	if found {
		w.Header().Set("ETag", proto.ETag(cur.Hash))
	}
	http.Error(w, "precondition failed", http.StatusPreconditionFailed)
}

func (s *Server) handlePut(w http.ResponseWriter, r *http.Request) {
	f, rel, ok := s.target(w, r)
	if !ok {
		return
	}
	match, wantNew, ok := precondition(w, r)
	if !ok {
		return
	}
	wantHash := r.Header.Get(proto.HeaderHash)
	mtime, err := strconv.ParseInt(r.Header.Get(proto.HeaderMtime), 10, 64)
	if err != nil || len(wantHash) != sha256.Size*2 {
		http.Error(w, "missing or bad "+proto.HeaderHash+" / "+proto.HeaderMtime, http.StatusBadRequest)
		return
	}

	// Checked before the body is stored: without the marker the folder
	// may be an empty mount point, and nothing must be written there.
	f.mu.Lock()
	err = f.marker()
	f.mu.Unlock()
	if err != nil {
		s.fail(w, r, err)
		return
	}

	tmp, err := tree.TempFile(f.root)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer os.Remove(tmp.Name()) // a no-op once the file has been moved into place
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, h), r.Body)
	if err == nil {
		// On disk before the rename, or a power cut could leave an empty
		// file under the real name, to be served as the newest version.
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		http.Error(w, "upload aborted: "+err.Error(), http.StatusBadRequest)
		return
	}
	// A body that does not match its announced hash was read from a file
	// that changed mid-read, or was cut short.
	if hex.EncodeToString(h.Sum(nil)) != wantHash {
		http.Error(w, "body does not match "+proto.HeaderHash, http.StatusBadRequest)
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.marker(); err != nil {
		s.fail(w, r, err)
		return
	}
	cur, found, err := f.head(rel)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if (wantNew && found) || (!wantNew && (!found || cur.Hash != match)) {
		stale(w, cur, found)
		return
	}
	var expect *tree.Entry
	if found {
		expect = &cur
	}
	if err := tree.Replace(f.root, rel, tmp.Name(), mtime, expect); err != nil {
		switch {
		case errors.Is(err, tree.ErrChanged):
			stale(w, tree.Entry{}, false)
		case errors.Is(err, tree.ErrDirInWay), errors.Is(err, syscall.ENOTDIR):
			// A directory where the file should go, or a file where one
			// of its parent directories should be. Retrying will not help.
			http.Error(w, err.Error(), http.StatusConflict)
		default:
			s.fail(w, r, err)
		}
		return
	}
	// Stat instead of trusting mtime: the filesystem may round it.
	fi, err := os.Stat(filepath.Join(f.root, filepath.FromSlash(rel)))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	e := tree.EntryOf(fi)
	e.Hash = wantHash
	f.idx[rel] = e
	f.bump()
	w.Header().Set("ETag", proto.ETag(wantHash))
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	f, rel, ok := s.target(w, r)
	if !ok {
		return
	}
	match := proto.ParseETag(r.Header.Get("If-Match"))
	if match == "" {
		http.Error(w, "If-Match required", http.StatusPreconditionRequired)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.marker(); err != nil {
		s.fail(w, r, err)
		return
	}
	cur, found, err := f.head(rel)
	switch {
	case err != nil:
		s.fail(w, r, err)
	case !found:
		http.Error(w, "no such file", http.StatusNotFound)
	case cur.Hash != match:
		stale(w, cur, true)
	default:
		if err := tree.Remove(f.root, rel, &cur); err != nil {
			if errors.Is(err, tree.ErrChanged) {
				stale(w, tree.Entry{}, false)
				return
			}
			s.fail(w, r, err)
			return
		}
		delete(f.idx, rel)
		f.bump()
	}
}

// handleWait answers once the folder's seq differs from the one the
// client has, or after WaitTimeout with the unchanged seq.
func (s *Server) handleWait(w http.ResponseWriter, r *http.Request) {
	f, ok := s.folders[r.URL.Query().Get("folder")]
	if !ok {
		http.Error(w, "unknown folder", http.StatusNotFound)
		return
	}
	seq, err := strconv.ParseUint(r.URL.Query().Get("seq"), 10, 64)
	if err != nil {
		http.Error(w, "bad seq", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	cur, wake := f.seq, f.wake
	f.mu.Unlock()
	if cur == seq {
		select {
		case <-wake:
			f.mu.Lock()
			cur = f.seq
			f.mu.Unlock()
		case <-time.After(s.WaitTimeout):
		case <-r.Context().Done():
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(proto.WaitResponse{Seq: cur})
}
