// SPDX-FileCopyrightText: The OpenArtifact Authors
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package database

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/openartifact/openartifact/internal/database/dbsqlc"
	"github.com/openartifact/openartifact/internal/database/models"
)

// HomebrewStore owns the bottles of the hosted homebrew repositories.
//
// Mapping of a bottle onto the generic package tables (one version of a formula
// has one file per system, and one more per rebuild):
//
//	packages          name = name_key = formula name, attrs {}
//	package_versions  version = version_key = the version with its revision
//	                  ("1.2_1"); metadata {description, homepage, license} of the
//	                  formula in the bottle uploaded first
//	package_files     path = bottles/<filename>, filename
//	                  <formula>-<version>.<tag>.bottle[.<rebuild>].tar.gz,
//	                  arch = the tag, role primary
//
// A version is not exclusive: the bottle of another system joins it. Writing a
// path that is live is a duplicate (ErrDuplicate). Deleting the last bottle of a
// version removes the version.
type HomebrewStore struct{ *core }

// homebrewMetadata is package_versions.metadata of a formula version.
type homebrewMetadata struct {
	Description string `json:"description,omitempty"`
	Homepage    string `json:"homepage,omitempty"`
	License     string `json:"license,omitempty"`
}

// CreateHomebrewBottle stores one bottle.
func (p *HomebrewStore) CreateHomebrewBottle(ctx context.Context, b *models.HomebrewBottle) error {
	out, err := p.writePackage(ctx, &PackageWrite{
		RepoID:      b.RepositoryID,
		Format:      "homebrew",
		Name:        b.Formula,
		NameKey:     b.Formula,
		Version:     b.Version,
		VersionKey:  b.Version,
		VersionMeta: homebrewMetadata{Description: b.Description, Homepage: b.Homepage, License: b.License},
		CreatedAt:   b.CreatedAt,
		Files: []FileWrite{{
			Path:     b.Path,
			Filename: b.Filename,
			Blob:     BlobWrite{SHA256: b.Digest, Key: b.BlobKey, MediaType: "application/gzip", Size: b.SizeBytes},
			Arch:     b.Tag,
		}},
	})
	if err != nil {
		return fmt.Errorf("failed to create homebrew bottle: %w", err)
	}

	b.ID, b.CreatedAt, b.UpdatedAt = out.Files[0].ID, out.Files[0].CreatedAt, out.Files[0].UpdatedAt

	return nil
}

func homebrewBottleFromRow(row dbsqlc.GetHomebrewBottleRow) *models.HomebrewBottle {
	var meta homebrewMetadata

	_ = json.Unmarshal(row.Metadata, &meta)

	bottle := &models.HomebrewBottle{
		ID:           row.ID,
		RepositoryID: row.RepositoryID,
		Formula:      row.Name,
		Version:      row.Version,
		Path:         row.Path,
		Filename:     row.Filename,
		Tag:          row.Arch,
		BlobKey:      row.BlobKey,
		Digest:       row.Digest,
		SizeBytes:    row.SizeBytes,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
	bottle.Description, bottle.Homepage, bottle.License = meta.Description, meta.Homepage, meta.License

	return bottle
}

// GetHomebrewBottle returns the live bottle at a repository path, nil when there
// is none.
func (p *HomebrewStore) GetHomebrewBottle(ctx context.Context, repoID, path string) (*models.HomebrewBottle, error) {
	row, err := p.q.GetHomebrewBottle(ctx, dbsqlc.GetHomebrewBottleParams{RepositoryID: repoID, Path: path})

	return mapRow(row, err, "get homebrew bottle", homebrewBottleFromRow)
}

// DeleteHomebrewBottle hard-deletes a live bottle; its version and package go
// with their last file.
func (p *HomebrewStore) DeleteHomebrewBottle(ctx context.Context, repoID, fileID string) error {
	if _, err := p.deleteFiles(ctx, repoID, []string{fileID}); err != nil {
		return fmt.Errorf("failed to delete homebrew bottle: %w", err)
	}

	return nil
}
