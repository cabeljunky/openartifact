// SPDX-FileCopyrightText: The OpenArtifact Authors
//
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package homebrew is the hosted Homebrew repository: it stores bottles, the
// prebuilt packages `brew bottle` makes, and serves them under the file names brew
// asks a formula's root_url for. The formulae themselves live in a tap, a Git
// repository brew clones from elsewhere.
package homebrew

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/openartifact/openartifact/internal/database/models"
	"github.com/openartifact/openartifact/internal/format/base"
	"github.com/openartifact/openartifact/internal/iocopy"
	"github.com/openartifact/openartifact/internal/metrics"
	"github.com/openartifact/openartifact/internal/middleware"
	"github.com/openartifact/openartifact/internal/presign"
	"github.com/openartifact/openartifact/internal/quarantine"
	"github.com/openartifact/openartifact/internal/storage"
	"github.com/openartifact/openartifact/internal/urlparams"
	"github.com/openartifact/openartifact/pkg/homebrew"
	"github.com/openartifact/openartifact/pkg/logger"
)

const contentType = "application/gzip"

// HTTPStore is the part of the database HTTPHandler needs.
type HTTPStore interface {
	quarantine.Checker
	BlobReferenceCount(ctx context.Context, sha256 string) (int, error)
	CreateHomebrewBottle(ctx context.Context, b *models.HomebrewBottle) error
	DecrementStorageUsage(ctx context.Context, repoID string, sizeBytes int64, artifactCount int) error
	DeleteHomebrewBottle(ctx context.Context, repoID, fileID string) error
	GetHomebrewBottle(ctx context.Context, repoID, path string) (*models.HomebrewBottle, error)
	GetOrCreateStorageQuota(ctx context.Context, repoID string) (*models.StorageQuota, error)
	GetRawArtifact(ctx context.Context, repoID string, path string) (*models.RawArtifact, error)
	GetRepositoryByName(ctx context.Context, name string) (*models.Repository, error)
	ReserveStorageUsage(ctx context.Context, repoID string, sizeBytes int64, artifactCount int) (bool, error)
	UpsertRawArtifact(ctx context.Context, artifact *models.RawArtifact) error
}

// HTTPHandler serves the hosted homebrew repositories.
type HTTPHandler struct {
	*base.Handler

	metrics *metrics.Registry
	DB      HTTPStore
}

// NewHTTPHandler returns the handler of the hosted homebrew repositories.
func NewHTTPHandler(log *logger.Logger, db HTTPStore, blobStore storage.BlobStore, baseURL string) *HTTPHandler {
	return &HTTPHandler{Handler: base.New("homebrew", log, db, blobStore, baseURL), DB: db}
}

// WithMetrics counts the uploads in openartifact_uploads_total.
func (h *HTTPHandler) WithMetrics(reg *metrics.Registry) *HTTPHandler {
	h.metrics = reg
	return h
}

// RegisterRepoRoutes registers the routes on a router of hosted homebrew
// repositories alone; the server uses Guard.
func (h *HTTPHandler) RegisterRepoRoutes(r chi.Router) {
	r.HandleFunc("/*", func(w http.ResponseWriter, req *http.Request) {
		file, ok := homebrew.ParseBottlePath(chi.URLParam(req, "*"))
		if !ok {
			http.NotFound(w, req)
			return
		}

		h.serve(w, req, urlparams.Vars(req)["name"], file)
	})
}

// Guard is chi middleware for the shared /repos/{name} subrouter, where
// /bottles/<file> would clash with the parameter routes of other formats.
func (h *HTTPHandler) Guard(next http.Handler) http.Handler {
	return base.Guard(h.Handler, homebrew.ParseBottlePath, h.serve)(next)
}

func (h *HTTPHandler) serve(w http.ResponseWriter, r *http.Request, repoName string, file homebrew.BottleFile) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.handleGet(w, r, repoName, file)
	case http.MethodPut:
		middleware.CountUploads(h.metrics, metrics.FormatHomebrew, func(w http.ResponseWriter, r *http.Request) {
			h.handlePut(w, r, repoName, file)
		})(w, r)
	case http.MethodDelete:
		h.handleDelete(w, r, repoName, file)
	default:
		w.Header().Set("Allow", strings.Join([]string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete}, ", "))
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// bottleOrRespond returns the repository's id and its bottle at file's path, or
// answers the request and returns nil.
func (h *HTTPHandler) bottleOrRespond(
	w http.ResponseWriter, r *http.Request, repoName string, file homebrew.BottleFile,
) (string, *models.HomebrewBottle) {
	repoID := h.ResolveRepoIDOrRespond(w, r, repoName)
	if repoID == "" {
		return "", nil
	}

	bottle, err := h.DB.GetHomebrewBottle(r.Context(), repoID, file.Path())
	if err != nil {
		h.Log.Errorw("failed to get homebrew bottle", "path", file.Path(), "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)

		return "", nil
	}

	if bottle == nil {
		http.NotFound(w, r)
		return "", nil
	}

	return repoID, bottle
}

func (h *HTTPHandler) handleGet(w http.ResponseWriter, r *http.Request, repoName string, file homebrew.BottleFile) {
	repoID, bottle := h.bottleOrRespond(w, r, repoName, file)
	if bottle == nil {
		return
	}

	if h.DenyIfQuarantined(w, r, repoID, quarantine.PathKeys(bottle.ID, bottle.Path, bottle.Filename, r.URL.Path)...) {
		return
	}

	if r.Method != http.MethodHead && h.TryPresign(w, r, presign.Blob{
		SHA256: bottle.BlobKey, Size: bottle.SizeBytes, Filename: bottle.Filename, ContentType: contentType,
	}) {
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.FormatInt(bottle.SizeBytes, 10))
	w.Header().Set("ETag", `"`+bottle.Digest+`"`)

	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}

	rc, err := h.BlobStore.Get(r.Context(), bottle.BlobKey)
	if err != nil {
		h.Log.Errorw("failed to get homebrew blob", "key", bottle.BlobKey, "error", err)
		w.Header().Del("Content-Length")
		w.Header().Del("ETag")
		http.Error(w, "internal error", http.StatusInternalServerError)

		return
	}

	defer func() { _ = rc.Close() }()

	w.WriteHeader(http.StatusOK)

	if _, err := iocopy.Copy(w, rc); err != nil {
		h.Log.Errorw("failed to write homebrew bottle", "path", bottle.Path, "error", err)
	}
}
