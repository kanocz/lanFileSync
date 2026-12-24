package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kanocz/lanFileSync/internal/config"
	"github.com/kanocz/lanFileSync/internal/proto"
	"github.com/kanocz/lanFileSync/internal/tlskey"
	"github.com/kanocz/lanFileSync/internal/tree"
)

// Event is something the user should see.
type Event struct {
	Kind      string // "network", "syncing", "synced", "error", "conflict"
	Folder    string
	Path      string // conflict: the copy that was kept; error: the file, "" for the whole folder
	Err       error
	Server    string   // network: the address in use, "" when no rule matches
	Conflicts []string // synced: conflict copies present in the folder, sorted
}

// ErrFolderID means the server now serves a different folder under the
// same name, for example another disk mounted at the same path.
var ErrFolderID = errors.New("server folder id changed")

// maxRounds bounds how often one SyncFolder call starts over because
// either side moved while it was working.
const maxRounds = 5

type Client struct {
	cfg    *config.Config
	hc     *http.Client
	log    *slog.Logger
	notify func(Event)

	kickMu sync.Mutex
	kick   chan struct{} // closed and replaced by SyncNow
}

func New(cfg *config.Config, log *slog.Logger, notify func(Event)) (*Client, error) {
	key, err := cfg.KeyBytes()
	if err != nil {
		return nil, err
	}
	tc, err := tlskey.ClientConfig(key)
	if err != nil {
		return nil, err
	}
	if notify == nil {
		notify = func(Event) {}
	}
	return &Client{
		cfg:    cfg,
		log:    log,
		notify: notify,
		kick:   make(chan struct{}),
		// No overall timeout: file transfers and long-polls are bounded
		// by their contexts instead.
		hc: &http.Client{Transport: &http.Transport{
			TLSClientConfig:       tc,
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 2 * time.Minute, // above the server's long-poll hold
			IdleConnTimeout:       90 * time.Second,
		}},
	}, nil
}

func fileURL(addr, folder, rel string) string {
	return (&url.URL{Scheme: "https", Host: addr, Path: "/v1/file/" + folder + "/" + rel}).String()
}

// do sends a request and returns the response with its body still open.
func (c *Client) do(ctx context.Context, method, u string, hdr map[string]string, body io.Reader, size int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	return c.hc.Do(req)
}

// drain discards the rest of a response so its connection can be reused.
func drain(resp *http.Response) {
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
}

// statusError is an HTTP answer other than the one hoped for.
type statusError struct {
	code int
	msg  string
}

func (e *statusError) Error() string { return e.msg }

func statusErr(what string, resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return &statusError{resp.StatusCode, fmt.Sprintf("%s: %s: %s", what, resp.Status, strings.TrimSpace(string(b)))}
}

// fatal reports whether err ends the whole pass. A broken connection or
// a failing server would fail every remaining file the same way; any
// other error concerns one file, and the rest of the folder goes on.
func fatal(ctx context.Context, err error) bool {
	var ue *url.Error
	var se *statusError
	return ctx.Err() != nil || errors.As(err, &ue) || (errors.As(err, &se) && se.code >= 500)
}

func (c *Client) getJSON(ctx context.Context, u string, v any) error {
	resp, err := c.do(ctx, "GET", u, nil, nil, 0)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return statusErr("GET "+u, resp)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

// Wait blocks until the folder's seq on the server differs from seq, the
// server's hold time runs out, or ctx ends. It returns the current seq.
func (c *Client) Wait(ctx context.Context, addr, folder string, seq uint64) (uint64, error) {
	q := url.Values{"folder": {folder}, "seq": {strconv.FormatUint(seq, 10)}}
	var wr proto.WaitResponse
	err := c.getJSON(ctx, "https://"+addr+"/v1/wait?"+q.Encode(), &wr)
	return wr.Seq, err
}

// SyncFolder brings one folder in line with the server. It returns the
// folder's seq as of the index its last round worked from, for Wait.
func (c *Client) SyncFolder(ctx context.Context, addr string, f config.Folder) (uint64, error) {
	seq, _, err := c.syncFolder(ctx, addr, f)
	return seq, err
}

// SyncAll runs one pass over every folder and reports each through
// syncing, synced and error events. A folder that fails does not stop
// the others; the first error is returned. No connection is left open.
func (c *Client) SyncAll(ctx context.Context, addr string) error {
	defer c.hc.CloseIdleConnections()
	var first error
	for _, f := range c.cfg.Folders {
		if err := ctx.Err(); err != nil {
			return err
		}
		c.notify(Event{Kind: "syncing", Folder: f.Name})
		_, conflicts, err := c.syncFolder(ctx, addr, f)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			c.log.Warn("sync failed", "folder", f.Name, "err", err)
			c.notify(Event{Kind: "error", Folder: f.Name, Err: err})
			if first == nil {
				first = err
			}
		default:
			c.notify(Event{Kind: "synced", Folder: f.Name, Conflicts: conflicts})
		}
	}
	return first
}

// syncFolder is SyncFolder that also lists the conflict copies it saw
// in the folder.
func (c *Client) syncFolder(ctx context.Context, addr string, f config.Folder) (uint64, []string, error) {
	unlock, err := lockFolder(ctx, f.Path, c.log)
	if err != nil {
		return 0, nil, fmt.Errorf("folder %q: %w", f.Name, err)
	}
	defer unlock()
	for range maxRounds {
		p := &pass{c: c, ctx: ctx, addr: addr, f: f}
		seq, err := p.run()
		if err != nil {
			return 0, nil, fmt.Errorf("folder %q: %w", f.Name, err)
		}
		if !p.again {
			return seq, p.conflicts, nil
		}
	}
	return 0, nil, fmt.Errorf("folder %q: still changing after %d rounds", f.Name, maxRounds)
}

// pass is one round over one folder.
type pass struct {
	c    *Client
	ctx  context.Context
	addr string
	f    config.Folder

	st        *State
	again     bool     // something moved under us; another round is needed
	conflicts []string // conflict copies found by the scan, sorted
}

func (p *pass) run() (uint64, error) {
	var err error
	if p.st, err = LoadState(p.f.Path, p.c.cfg.Device); err != nil {
		return 0, err
	}
	var ir proto.IndexResponse
	q := url.Values{"folder": {p.f.Name}}
	if err := p.c.getJSON(p.ctx, "https://"+p.addr+"/v1/index?"+q.Encode(), &ir); err != nil {
		return 0, err
	}
	switch {
	case ir.FolderID == "":
		return 0, errors.New("server sent no folder id")
	case p.st.FolderID == "":
		p.st.FolderID = ir.FolderID
	case p.st.FolderID != ir.FolderID:
		return 0, ErrFolderID
	}

	// A failed scan ends the pass before anything is compared. A file
	// that could not be read must never be mistaken for a deleted one.
	local, err := tree.Scan(p.f.Path, p.st.Cache)
	if err != nil {
		return 0, err
	}
	p.st.Cache = local
	defer func() {
		if serr := p.st.Save(p.f.Path); serr != nil {
			p.c.log.Warn("state not saved", "folder", p.f.Name, "err", serr)
		}
	}()

	paths := slices.Collect(maps.Keys(local))
	paths = slices.AppendSeq(paths, maps.Keys(p.st.Base))
	paths = slices.AppendSeq(paths, maps.Keys(ir.Files))
	slices.Sort(paths)
	paths = slices.Compact(paths)
	// Conflict copies in the folder once this round is done: the ones
	// the scan saw, plus those downloaded, minus those deleted.
	copies := map[string]bool{}
	for rel := range local {
		if IsConflictName(rel) {
			copies[rel] = true
		}
	}
	defer func() { p.conflicts = slices.Sorted(maps.Keys(copies)) }()

	// ponytail: names differing only in case are treated as a collision on
	// every platform, and only by ASCII/Unicode lower-casing; no NFC/NFD
	// folding. Detect the filesystem's real rules if this ever bites.
	type step struct {
		rel    string
		action Action
	}
	var deletes, rest []step
	seen := map[string]string{}
	for _, rel := range paths {
		if !tree.SafeRel(rel) {
			p.fail(rel, errors.New("this name cannot be synced"))
			continue
		}
		if first, dup := seen[strings.ToLower(rel)]; dup {
			p.fail(rel, fmt.Errorf("differs from %q only by case; skipped", first))
			continue
		}
		seen[strings.ToLower(rel)] = rel
		st := step{rel, Decide(local[rel].Hash, p.st.Base[rel], ir.Files[rel].Hash)}
		if st.action == DeleteLocal || st.action == DeleteRemote {
			deletes = append(deletes, st)
		} else {
			rest = append(rest, st)
		}
	}

	// Deletions go first: when a directory was replaced by a file of the
	// same name, or the other way round, the old side must be gone before
	// the new one can arrive.
	for _, st := range append(deletes, rest...) {
		if err := p.ctx.Err(); err != nil {
			return 0, err
		}
		rel := st.rel
		le, lok := local[rel]
		server := ir.Files[rel].Hash
		var expect *tree.Entry
		if lok {
			expect = &le
		}
		var err error
		switch st.action {
		case SetBase:
			p.setBase(rel, le.Hash)
		case Upload:
			err = p.upload(rel, le, server)
		case Download:
			err = p.download(rel, expect, server)
		case DeleteLocal:
			err = p.deleteLocal(rel, le)
		case DeleteRemote:
			err = p.deleteRemote(rel, server)
		case Conflict:
			err = p.conflict(rel, le, server)
		}
		if err != nil {
			if fatal(p.ctx, err) {
				return 0, fmt.Errorf("%s: %w", rel, err)
			}
			p.fail(rel, err)
			continue
		}
		if IsConflictName(rel) {
			switch st.action {
			case Download:
				copies[rel] = true
			case DeleteLocal:
				delete(copies, rel)
			}
		}
	}
	return ir.Seq, nil
}

func (p *pass) fail(rel string, err error) {
	p.c.log.Warn("file skipped", "folder", p.f.Name, "path", rel, "err", err)
	p.c.notify(Event{Kind: "error", Folder: p.f.Name, Path: rel, Err: err})
}

func (p *pass) setBase(rel, hash string) {
	if hash == "" {
		delete(p.st.Base, rel)
	} else {
		p.st.Base[rel] = hash
	}
}

// moved reports whether err means "the file is not what the scan saw".
// Such a file is left alone and picked up by the next round.
func moved(err error) bool {
	return errors.Is(err, tree.ErrChanged) || errors.Is(err, fs.ErrNotExist)
}

// upload sends the local file. server is the hash the server had in the
// index, or "" if it had none; the server rejects the write if that is
// no longer true.
func (p *pass) upload(rel string, le tree.Entry, server string) error {
	file, err := os.Open(filepath.Join(p.f.Path, filepath.FromSlash(rel)))
	if err == nil {
		defer file.Close()
		var fi fs.FileInfo
		if fi, err = file.Stat(); err == nil && !le.Matches(fi) {
			err = tree.ErrChanged
		}
	}
	if err != nil {
		if moved(err) {
			p.again = true
			return nil
		}
		return err
	}
	hdr := map[string]string{
		proto.HeaderHash:  le.Hash,
		proto.HeaderMtime: strconv.FormatInt(le.Mtime, 10),
	}
	if server == "" {
		hdr["If-None-Match"] = "*"
	} else {
		hdr["If-Match"] = proto.ETag(server)
	}
	resp, err := p.c.do(p.ctx, "PUT", fileURL(p.addr, p.f.Name, rel), hdr, file, le.Size)
	if err != nil {
		return err
	}
	defer drain(resp)
	switch resp.StatusCode {
	case http.StatusOK:
		p.st.Base[rel] = le.Hash
		p.c.log.Info("uploaded", "folder", p.f.Name, "path", rel)
	case http.StatusPreconditionFailed:
		p.again = true // the server moved on since the index was read
	case http.StatusBadRequest:
		// The body did not match its hash: the file was written while it
		// was being sent. Nothing was stored; send it again next round.
		p.again = true
	default:
		return statusErr("PUT", resp)
	}
	return nil
}

// fetch downloads the server's version want into a temp file. ok is
// false when the server no longer has that version; the next round
// starts from a fresh index. The caller removes tmp.
func (p *pass) fetch(rel, want string) (tmp string, mtime int64, ok bool, err error) {
	resp, err := p.c.do(p.ctx, "GET", fileURL(p.addr, p.f.Name, rel), nil, nil, 0)
	if err != nil {
		return "", 0, false, err
	}
	defer drain(resp)
	if resp.StatusCode == http.StatusNotFound {
		p.again = true
		return "", 0, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, false, statusErr("GET", resp)
	}
	mtime, err = strconv.ParseInt(resp.Header.Get(proto.HeaderMtime), 10, 64)
	if err != nil {
		return "", 0, false, fmt.Errorf("bad %s header", proto.HeaderMtime)
	}
	f, err := tree.TempFile(p.f.Path)
	if err != nil {
		return "", 0, false, err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), resp.Body)
	if err == nil {
		// On disk before the rename. Otherwise a power cut could leave an
		// empty file under the real name, and the next pass would upload
		// it as an edit.
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		if p.ctx.Err() == nil {
			// The transfer broke off. That is the connection's fault, not
			// this file's, so it ends the pass like any network error.
			err = &url.Error{Op: "GET", URL: rel, Err: err}
		}
		return "", 0, false, err
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		os.Remove(f.Name())
		p.again = true // the server's file changed after the index was read
		return "", 0, false, nil
	}
	return f.Name(), mtime, true, nil
}

// download fetches the server's version want and puts it in place of
// the local file described by expect (nil for none).
func (p *pass) download(rel string, expect *tree.Entry, want string) error {
	tmp, mtime, ok, err := p.fetch(rel, want)
	if !ok {
		return err
	}
	defer os.Remove(tmp) // a no-op once the file has been moved into place
	if err := tree.Replace(p.f.Path, rel, tmp, mtime, expect); err != nil {
		if moved(err) {
			p.again = true // the local file was saved while we were downloading
			return nil
		}
		return err
	}
	delete(p.st.Cache, rel) // rehash on the next scan rather than guess the stored mtime
	p.st.Base[rel] = want
	p.c.log.Info("downloaded", "folder", p.f.Name, "path", rel)
	return nil
}

func (p *pass) deleteLocal(rel string, le tree.Entry) error {
	if err := tree.Remove(p.f.Path, rel, &le); err != nil {
		if moved(err) {
			p.again = true
			return nil
		}
		return err
	}
	delete(p.st.Base, rel)
	delete(p.st.Cache, rel)
	p.c.log.Info("deleted locally", "folder", p.f.Name, "path", rel)
	return nil
}

func (p *pass) deleteRemote(rel, server string) error {
	hdr := map[string]string{"If-Match": proto.ETag(server)}
	resp, err := p.c.do(p.ctx, "DELETE", fileURL(p.addr, p.f.Name, rel), hdr, nil, 0)
	if err != nil {
		return err
	}
	defer drain(resp)
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNotFound:
		delete(p.st.Base, rel)
		p.c.log.Info("deleted on server", "folder", p.f.Name, "path", rel)
	case http.StatusPreconditionFailed:
		p.again = true
	default:
		return statusErr("DELETE", resp)
	}
	return nil
}

// conflict keeps the local file under a conflict name and takes the
// server's version under the original one. The copy is uploaded as a
// new file by the next round.
//
// The server's version is fetched first and the local file is replaced
// in one rename, so the original name never stops existing and a failed
// download leaves the folder as it was.
func (p *pass) conflict(rel string, le tree.Entry, server string) error {
	tmp, mtime, ok, err := p.fetch(rel, server)
	if !ok {
		return err
	}
	defer os.Remove(tmp)
	p.again = true
	name := ConflictName(rel, p.c.cfg.Device, time.Now())
	if err := tree.Keep(p.f.Path, rel, name, &le); err != nil {
		if moved(err) {
			return nil
		}
		return err
	}
	if err := tree.Replace(p.f.Path, rel, tmp, mtime, &le); err != nil {
		// The local file was saved again in between. Drop the copy of the
		// version it no longer is; the next round starts over.
		os.Remove(filepath.Join(p.f.Path, filepath.FromSlash(name)))
		if moved(err) {
			return nil
		}
		return err
	}
	delete(p.st.Cache, rel)
	p.st.Base[rel] = server
	p.c.log.Warn("conflict: local version kept as a copy", "folder", p.f.Name, "path", rel, "copy", name)
	p.c.notify(Event{Kind: "conflict", Folder: p.f.Name, Path: name})
	return nil
}
