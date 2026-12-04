// Package server serves synced folders over HTTP.
//
// The folder on disk is the head version. The server keeps no store of
// its own, only a hash cache, so a file edited locally on the server
// becomes the new head the next time it is looked at.
package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kanocz/lanFileSync/internal/config"
	"github.com/kanocz/lanFileSync/internal/proto"
	"github.com/kanocz/lanFileSync/internal/tree"
)

var errNoMarker = errors.New("folder is not initialized; run `lansync server -init`")

type folder struct {
	name, root string

	mu   sync.Mutex
	id   string        // content of .lansync/id as last read
	idx  tree.Index    // hash cache of the files on disk
	seq  uint64        // changes whenever idx changes
	wake chan struct{} // closed on every seq change
}

type Server struct {
	// WaitTimeout bounds how long /v1/wait holds a request.
	WaitTimeout time.Duration

	cfg     *config.Config
	log     *slog.Logger
	folders map[string]*folder
}

func markerPath(root string) string { return filepath.Join(root, ".lansync", "id") }
func cachePath(root string) string  { return filepath.Join(root, ".lansync", "index.json") }

// Init marks every configured folder as a sync root. The folder itself
// must already exist: creating it here would hide an unmounted disk.
func Init(cfg *config.Config) error {
	for _, f := range cfg.Folders {
		if fi, err := os.Stat(f.Path); err != nil {
			return fmt.Errorf("folder %q: %w", f.Name, err)
		} else if !fi.IsDir() {
			return fmt.Errorf("folder %q: %s is not a directory", f.Name, f.Path)
		}
		if _, err := os.Stat(markerPath(f.Path)); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(markerPath(f.Path)), 0o700); err != nil {
			return err
		}
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return err
		}
		if err := os.WriteFile(markerPath(f.Path), []byte(hex.EncodeToString(id)), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func New(cfg *config.Config, log *slog.Logger) (*Server, error) {
	s := &Server{WaitTimeout: 50 * time.Second, cfg: cfg, log: log, folders: map[string]*folder{}}
	for _, fc := range cfg.Folders {
		f := &folder{
			name: fc.Name,
			root: fc.Path,
			// Starting from the clock makes every restart look like a
			// change to a client still waiting on an old seq.
			seq:  uint64(time.Now().UnixNano()),
			wake: make(chan struct{}),
		}
		s.folders[fc.Name] = f
		f.mu.Lock()
		err := f.refresh()
		f.mu.Unlock()
		if err != nil {
			log.Warn("folder not served", "folder", f.name, "err", err)
		}
	}
	return s, nil
}

// bump records that the index changed. Callers hold f.mu.
func (f *folder) bump() {
	f.seq++
	close(f.wake)
	f.wake = make(chan struct{})
	if b, err := json.Marshal(f.idx); err == nil {
		tmp := cachePath(f.root) + ".new"
		if os.WriteFile(tmp, b, 0o600) == nil {
			os.Rename(tmp, cachePath(f.root))
		}
	}
}

// marker re-reads the folder id. It fails when the folder was never
// initialized or its disk is not mounted. Callers hold f.mu.
func (f *folder) marker() error {
	b, err := os.ReadFile(markerPath(f.root))
	if err != nil {
		f.id = ""
		return errNoMarker
	}
	if id := strings.TrimSpace(string(b)); id != f.id {
		f.id = id
		f.idx = tree.Index{}
		if c, err := os.ReadFile(cachePath(f.root)); err == nil {
			json.Unmarshal(c, &f.idx)
		}
	}
	return nil
}

// refresh brings the index in line with the disk. Callers hold f.mu.
func (f *folder) refresh() error {
	if err := f.marker(); err != nil {
		return err
	}
	idx, err := tree.Scan(f.root, f.idx)
	if err != nil {
		return err
	}
	// Whether a hash is still "racy" is bookkeeping, not a change clients
	// need to hear about.
	changed := !maps.EqualFunc(idx, f.idx, tree.Entry.Same)
	f.idx = idx
	if changed {
		f.bump()
	}
	return nil
}

// head returns the file at rel as it is on disk right now, hashing it
// if the cache is stale. Callers hold f.mu.
func (f *folder) head(rel string) (e tree.Entry, ok bool, err error) {
	p := filepath.Join(f.root, filepath.FromSlash(rel))
	fi, err := os.Lstat(p)
	if err == nil && fi.Mode().IsRegular() {
		if c, hit := f.idx[rel]; hit && c.Cached(fi) {
			return c, true, nil
		}
		e, err = tree.HashFile(p)
		if err == nil {
			f.idx[rel] = e
			f.bump()
			return e, true, nil
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
		return tree.Entry{}, false, err
	}
	if _, had := f.idx[rel]; had {
		delete(f.idx, rel)
		f.bump()
	}
	return tree.Entry{}, false, nil
}

// Rescan re-reads a folder from disk and wakes waiters if it changed.
func (s *Server) Rescan(name string) error {
	f, ok := s.folders[name]
	if !ok {
		return fmt.Errorf("unknown folder %q", name)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refresh()
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/index", s.handleIndex)
	mux.HandleFunc("GET /v1/file/{folder}/{path...}", s.handleGet)
	mux.HandleFunc("PUT /v1/file/{folder}/{path...}", s.handlePut)
	mux.HandleFunc("DELETE /v1/file/{folder}/{path...}", s.handleDelete)
	mux.HandleFunc("GET /v1/wait", s.handleWait)
	return mux
}

// fail maps an internal error to a status code.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	code := http.StatusInternalServerError
	if errors.Is(err, errNoMarker) {
		code = http.StatusServiceUnavailable
	}
	s.log.Warn("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	http.Error(w, err.Error(), code)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	f, ok := s.folders[r.URL.Query().Get("folder")]
	if !ok {
		http.Error(w, "unknown folder", http.StatusNotFound)
		return
	}
	f.mu.Lock()
	// Scanning here keeps the answer right even when a watcher event was
	// lost. The watcher only exists to wake long-polls early.
	err := f.refresh()
	resp := proto.IndexResponse{FolderID: f.id, Seq: f.seq, Files: maps.Clone(f.idx)}
	f.mu.Unlock()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// target resolves the folder and path of a file request, answering 404
// or 400 itself when they are not usable.
func (s *Server) target(w http.ResponseWriter, r *http.Request) (*folder, string, bool) {
	f, ok := s.folders[r.PathValue("folder")]
	if !ok {
		http.Error(w, "unknown folder", http.StatusNotFound)
		return nil, "", false
	}
	rel := r.PathValue("path")
	if !tree.SafeRel(rel) {
		http.Error(w, "bad path", http.StatusBadRequest)
		return nil, "", false
	}
	return f, rel, true
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	f, rel, ok := s.target(w, r)
	if !ok {
		return
	}
	f.mu.Lock()
	err := f.marker()
	var e tree.Entry
	var found bool
	var file *os.File
	if err == nil {
		e, found, err = f.head(rel)
	}
	if err == nil && found {
		// Opened under the lock: a later replace is a rename, so this
		// descriptor keeps reading the content that e describes.
		file, err = os.Open(filepath.Join(f.root, filepath.FromSlash(rel)))
	}
	f.mu.Unlock()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !found {
		http.Error(w, "no such file", http.StatusNotFound)
		return
	}
	defer file.Close()
	if fi, err := file.Stat(); err != nil || !e.Matches(fi) {
		s.fail(w, r, fmt.Errorf("%s: %w", rel, tree.ErrChanged))
		return
	}
	w.Header().Set("ETag", proto.ETag(e.Hash))
	w.Header().Set(proto.HeaderMtime, strconv.FormatInt(e.Mtime, 10))
	w.Header().Set("Content-Length", strconv.FormatInt(e.Size, 10))
	w.Header().Set("Content-Type", "application/octet-stream")
	io.Copy(w, file)
}
