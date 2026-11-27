// Package files stores uploads behind the Storage interface.
package files

import (
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/shared/perm"
)

const (
	PermUpload    = "files:upload"
	PermManageAny = "files:manage:any"
)

var Permissions = []perm.Def{
	{Name: PermUpload, Description: "Upload and manage own files", DefaultRoles: perm.ForUser},
	{Name: PermManageAny, Description: "Read and delete files of all users"},
}

type File struct {
	ID           uuid.UUID `json:"id"`
	OwnerID      uuid.UUID `json:"owner_id"`
	OriginalName string    `json:"original_name"`
	Mime         string    `json:"mime"`
	Size         int64     `json:"size"`
	SHA256       string    `json:"sha256"`
	CreatedAt    time.Time `json:"created_at"`
	StorageKey   string    `json:"-"`
}

// allowed maps a lower-case extension to the MIME type we store and serve.
// Anything else is rejected.
var allowed = map[string]string{
	".txt":  "text/plain; charset=utf-8",
	".md":   "text/markdown; charset=utf-8",
	".pdf":  "application/pdf",
	".csv":  "text/csv; charset=utf-8",
	".json": "application/json",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
}
