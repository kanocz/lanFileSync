// Package proto holds what the server and the client agree on.
package proto

import (
	"strings"

	"github.com/kanocz/lanFileSync/internal/tree"
)

type IndexResponse struct {
	FolderID string     `json:"folder_id"`
	Seq      uint64     `json:"seq"`
	Files    tree.Index `json:"files"`
}

type WaitResponse struct {
	Seq uint64 `json:"seq"`
}

const (
	HeaderMtime = "X-Lansync-Mtime"  // unix nanoseconds, decimal
	HeaderHash  = "X-Lansync-Sha256" // lowercase hex of the request body
)

func ETag(hash string) string { return `"` + hash + `"` }

func ParseETag(v string) string { return strings.Trim(v, `"`) }
