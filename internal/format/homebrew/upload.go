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
	"github.com/openartifact/openartifact/internal/quota"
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

	uploaded := artifact(bottle, bottle.SizeBytes)
	uploaded.Repository, uploaded.Format = repoName, h.Format
	h.Emit(r.Context(), repoID, webhook.EventArtifactUploaded, webhook.ArtifactPayload(webhook.EventArtifactUploaded, uploaded))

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

// artifact describes a bottle in webhook events.
func artifact(bottle *models.HomebrewBottle, size int64) webhook.Artifact {
	return webhook.Artifact{
		Name:    bottle.Formula,
		Version: bottle.Version,
		Path:    bottle.Path,
		SHA256:  bottle.Digest,
		Size:    size,
	}
}

// storeBottle commits the blob and inserts the row, returning a non-zero status
// and message when the file was not stored.
func (h *HTTPHandler) storeBottle(ctx context.Context, bottle *models.HomebrewBottle, body *base.Spool) (int, string) {
	err := h.CommitBlobRow(ctx, body, bottle.Digest, bottle.Filename, &bottle.BlobKey, &bottle.CreatedAt,
		func(ctx context.Context) error {
			if err := h.DB.CreateHomebrewBottle(ctx, bottle); err != nil {
				return fmt.Errorf("create homebrew bottle: %w", err)
			}

			return nil
		})
	if err == nil {
		return 0, ""
	}

	if errors.Is(err, database.ErrDuplicate) || database.IsUniqueViolation(err) {
		return http.StatusConflict, "bottle already exists"
	}

	h.Log.Errorw("failed to store homebrew bottle", "path", bottle.Path, "error", err)

	return http.StatusInternalServerError, "internal error"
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

	found, err := h.DeleteRelease(r.Context(), &models.Repository{ID: repoID, Name: repoName}, models.TrashKindHomebrew, bottle.ID,
		artifact(bottle, size), func() error {
			return h.DeleteAccounted(r.Context(), repoID, bottle.Digest, size, func(ctx context.Context) error {
				return h.DB.DeleteHomebrewBottle(ctx, repoID, bottle.ID)
			})
		})
	if err != nil {
		h.Log.Errorw("failed to delete homebrew bottle", "path", bottle.Path, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)

		return
	}

	if !found {
		http.NotFound(w, r)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
