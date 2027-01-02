// SPDX-FileCopyrightText: The OpenArtifact Authors
//
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build integration

package database

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/openartifact/openartifact/internal/database/models"
)

// TestHomebrewStoreRoundTrip writes the bottles of two systems of one version,
// reads them back and deletes them.
func TestHomebrewStoreRoundTrip(t *testing.T) {
	pg := newQuotaTestDB(t, 4)
	ctx := context.Background()
	repo := newQuotaRepo(t, pg, "brew-rt", 1<<30, 1000)
	other := newQuotaRepo(t, pg, "brew-rt-other", 0, 0)

	bottle := func(tag string) *models.HomebrewBottle {
		name := "gtk+3-3.24_1." + tag + ".bottle.tar.gz"
		sum := sha256.Sum256([]byte(name))
		sha := hex.EncodeToString(sum[:])

		return &models.HomebrewBottle{
			RepositoryID: repo, Formula: "gtk+3", Version: "3.24_1", Path: "bottles/" + name, Filename: name, Tag: tag,
			Description: "Toolkit", Homepage: "https://gtk.org/", License: "LGPL-2.0-or-later",
			Digest: sha, BlobKey: sha, SizeBytes: int64(len(name)),
		}
	}

	bottles := []*models.HomebrewBottle{bottle("sonoma"), bottle("arm64_tahoe")}
	for _, b := range bottles {
		reserveN(t, pg, repo, b.SizeBytes, 1)

		if err := pg.CreateHomebrewBottle(ctx, b); err != nil {
			t.Fatalf("CreateHomebrewBottle(%s): %v", b.Path, err)
		}
	}

	if err := pg.CreateHomebrewBottle(ctx, bottle("sonoma")); !errors.Is(err, ErrDuplicate) {
		t.Errorf("second write of a path = %v, want ErrDuplicate", err)
	}

	for _, want := range bottles {
		got, err := pg.GetHomebrewBottle(ctx, repo, want.Path)
		if err != nil || got == nil {
			t.Fatalf("GetHomebrewBottle(%s) = %v, %v", want.Path, got, err)
		}

		// The store sets the row's own times.
		want.CreatedAt, want.UpdatedAt = got.CreatedAt, got.UpdatedAt
		if *got != *want {
			t.Errorf("GetHomebrewBottle(%s) = %+v, want %+v", want.Path, got, want)
		}
	}

	if got, err := pg.GetHomebrewBottle(ctx, other, bottles[0].Path); err != nil || got != nil {
		t.Errorf("bottle of another repository = %v, %v, want none", got, err)
	}

	if err := pg.DeleteHomebrewBottle(ctx, repo, bottles[0].ID); err != nil {
		t.Fatal(err)
	}

	if got, err := pg.GetHomebrewBottle(ctx, repo, bottles[0].Path); err != nil || got != nil {
		t.Errorf("deleted bottle = %v, %v, want none", got, err)
	}

	if got, err := pg.GetHomebrewBottle(ctx, repo, bottles[1].Path); err != nil || got == nil {
		t.Errorf("the bottle of the other system = %v, %v, want it kept", got, err)
	}
}
