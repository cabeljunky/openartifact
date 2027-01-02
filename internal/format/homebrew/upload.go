// SPDX-FileCopyrightText: The OpenArtifact Authors
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package homebrew

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/openartifact/openartifact/internal/database"
	"github.com/openartifact/openartifact/internal/database/models"
	"github.com/openartifact/openartifact/internal/format/base"
	"github.com/openartifact/openartifact/internal/importmeta"
	"github.com/openartifact/openartifact/internal/quota"
	"github.com/openartifact/openartifact/internal/storage"
	"github.com/openartifact/openartifact/internal/trash"
	"github.com/openartifact/openartifact/internal/webhook"
	"github.com/openartifact/openartifact/pkg/homebrew"
)

// maxUploadBytes bounds one bottle. The largest of Homebrew's own are compilers
// and toolchains, in the hundreds of MiB.
const maxUploadBytes = 4 << 30

// handlePut stores a bottle. The formula and version are read from the archive
// and must match the file name, which is where brew will look for it.
func (h *HTTPHandler) handlePut(w http.ResponseWriter, r *http.Request, repoName string, file homebrew.BottleFile) {
	repoID := h.ResolveRepoIDOrRespond(w, r, repoName)
	if repoID == "" {
		return
	}

	// A writer on a full repository must not get to stage the body.
	if err := quota.Precheck(r.Context(), h.DB, repoID, r.ContentLength); err != nil {
		quota.WriteExceeded(w)
		return
	}

	existing, err := h.DB.GetHomebrewBottle(r.Context(), repoID, file.Path())
	if err != nil {
		h.Log.Errorw("failed to check existing homebrew bottle", "path", file.Path(), "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)

		return
	}

	if existing != nil {
		http.Error(w, "bottle already exists", http.StatusConflict)
		return
	}

	defer func() { _ = r.Body.Close() }()

	spool, err := base.SpoolLimited(r.Body, maxUploadBytes)
	if err != nil {
		if errors.Is(err, base.ErrContentTooLarge) {
			http.Error(w, "bottle too large", http.StatusRequestEntityTooLarge)
			return
		}

		h.Log.Errorw("failed to read homebrew upload", "path", file.Path(), "error", err)
		http.Error(w, "failed to read upload", http.StatusBadRequest)

		return
	}
	defer spool.Close()

	info, err := homebrew.ReadBottle(spool.Reader())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if !file.Holds(info.Formula, info.Version) {
		http.Error(w, fmt.Sprintf("the bottle holds %q version %q, which does not match the file name", info.Formula, info.Version),
			http.StatusBadRequest)

		return
	}

	bottle := &models.HomebrewBottle{
		RepositoryID: repoID,
		Formula:      info.Formula,
		Version:      info.Version,
		Path:         file.Path(),
		Filename:     file.Name,
		Tag:          file.Tag,
		Description:  info.Description,
		Homepage:     info.Homepage,
		License:      info.License,
		Digest:       spool.SHA256Hex(),
		SizeBytes:    spool.Size(),
	}

	// Reserve quota before anything is persisted; every failure path below
	// returns the reservation.
	if !h.ReserveQuotaOrRespond(r.Context(), w, repoID, repoName, bottle.SizeBytes) {
		return
	}

	if status, msg := h.storeBottle(r.Context(), bottle, spool); status != 0 {
		h.ReleaseQuota(r.Context(), repoID, repoName, bottle.SizeBytes)

		http.Error(w, msg, status)

		return
	}

	h.emit(r.Context(), webhook.EventArtifactUploaded, repoName, bottle, bottle.SizeBytes)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)

	if encErr := json.NewEncoder(w).Encode(map[string]any{
		"id":      bottle.ID,
		"package": bottle.Formula,
		"version": bottle.Version,
		"tag":     bottle.Tag,
		"path":    bottle.Path,
		"sha256":  bottle.Digest,
		"size":    bottle.SizeBytes,
	}); encErr != nil {
		_ = encErr // response header already written
	}
}

// emit announces an upload or deletion of a bottle.
func (h *HTTPHandler) emit(ctx context.Context, event, repoName string, bottle *models.HomebrewBottle, size int64) {
	h.Emit(ctx, bottle.RepositoryID, event, webhook.ArtifactPayload(event, webhook.Artifact{
		Repository: repoName,
		Format:     "homebrew",
		Name:       bottle.Formula,
		Version:    bottle.Version,
		Path:       bottle.Path,
		SHA256:     bottle.Digest,
		Size:       size,
	}))
}

// storeBottle commits the blob and inserts the row, returning a non-zero status
// and message when the file was not stored.
func (h *HTTPHandler) storeBottle(ctx context.Context, bottle *models.HomebrewBottle, body *base.Spool) (int, string) {
	status, msg := 0, ""

	blob := storage.SeekerBlob(bottle.Digest, body.Reader(), map[string]string{
		"sha256":   bottle.Digest,
		"filename": bottle.Filename,
		"package":  bottle.Formula,
		"version":  bottle.Version,
	})

	lockErr := storage.CommitBlob(ctx, h.DB, h.BlobStore, blob, func(ctx context.Context, blobKey string) error {
		bottle.BlobKey = blobKey
		bottle.CreatedAt = importmeta.CreatedAt(ctx)

		if err := h.DB.CreateHomebrewBottle(ctx, bottle); err != nil {
			if errors.Is(err, database.ErrDuplicate) || database.IsUniqueViolation(err) {
				status, msg = http.StatusConflict, "bottle already exists"

				return err
			}

			h.Log.Errorw("failed to create homebrew bottle record", "path", bottle.Path, "error", err)

			status, msg = http.StatusInternalServerError, "internal error"

			return err
		}

		return nil
	})
	if lockErr == nil {
		return 0, ""
	}

	if status == 0 {
		storeErr, isStore := errors.AsType[*storage.StoreError](lockErr)

		switch {
		case isStore && storeErr.Op == "check":
			h.Log.Errorw("failed to check homebrew blob", "error", lockErr)
		case isStore:
			h.Log.Errorw("failed to store homebrew blob", "error", lockErr)
		default:
			h.Log.Errorw("homebrew blob lock failed", "path", bottle.Path, "error", lockErr)
		}

		status, msg = http.StatusInternalServerError, "internal error"
	}

	// The row was not created: drop the blob if nothing else references it.
	if err := storage.SafeDeleteBlob(ctx, h.DB, h.BlobStore, bottle.Digest); err != nil {
		h.Log.Warnw("failed to clean up homebrew blob", "sha256", bottle.Digest, "error", err)
	}

	return status, msg
}

// handleDelete deletes one bottle (to the trash, like every other format).
func (h *HTTPHandler) handleDelete(w http.ResponseWriter, r *http.Request, repoName string, file homebrew.BottleFile) {
	repoID, bottle := h.bottleOrRespond(w, r, repoName, file)
	if bottle == nil {
		return
	}

	// Resolve the size to release before the blob can go away.
	size := bottle.SizeBytes
	if size <= 0 {
		if n, sizeErr := h.BlobStore.GetSize(r.Context(), bottle.BlobKey); sizeErr == nil {
			size = n
		}
	}

	if gErr := trash.GuardReleaseByName(r, h.DB, repoName, "homebrew", bottle.Version); gErr != nil {
		if errors.Is(gErr, trash.ErrImmutableRelease) {
			http.Error(w, "repository has immutable releases", http.StatusConflict)
			return
		}

		h.Log.Errorw("failed to check release immutability", "package", bottle.Formula, "error", gErr)
		http.Error(w, "internal error", http.StatusInternalServerError)

		return
	}

	err := trash.Delete(r.Context(), h.DB, trash.Request{
		RepoID:   repoID,
		Kind:     models.TrashKindHomebrew,
		IDs:      []string{bottle.ID},
		Resource: bottle.Path,
		Package:  bottle.Formula,
		Version:  bottle.Version,
	}, func() error {
		// Delete the record first, then the blob only if nothing else references it.
		if delErr := h.DB.DeleteHomebrewBottle(r.Context(), repoID, bottle.ID); delErr != nil {
			return fmt.Errorf("delete homebrew bottle record: %w", delErr)
		}

		h.ReleaseQuota(r.Context(), repoID, repoName, size)

		if blobErr := storage.SafeDeleteBlob(r.Context(), h.DB, h.BlobStore, bottle.Digest); blobErr != nil {
			h.Log.Warnw("failed to delete homebrew blob", "sha256", bottle.Digest, "error", blobErr)
		}

		return nil
	})
	if err != nil {
		if errors.Is(err, database.ErrTrashNotFound) {
			http.NotFound(w, r)
			return
		}

		h.Log.Errorw("failed to delete homebrew bottle", "path", bottle.Path, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)

		return
	}

	h.emit(r.Context(), webhook.EventArtifactDeleted, repoName, bottle, size)

	w.WriteHeader(http.StatusNoContent)
}
