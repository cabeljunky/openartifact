// SPDX-FileCopyrightText: The OpenArtifact Authors
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import "time"

// HomebrewBottle is one stored bottle: the prebuilt package of one version of a
// formula for one system.
type HomebrewBottle struct {
	ID           string
	RepositoryID string
	// Formula and Version are as brew shows them; Version has the revision ("1.2_1").
	Formula string
	Version string
	// Path is the repository path of the file, Filename its last element, Tag the
	// system it is for ("arm64_tahoe").
	Path     string
	Filename string
	Tag      string
	// Description, Homepage and License are those of the formula.
	Description string
	Homepage    string
	License     string
	BlobKey     string
	Digest      string
	SizeBytes   int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}
