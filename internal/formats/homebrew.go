// SPDX-FileCopyrightText: The OpenArtifact Authors
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package formats

import (
	"github.com/openartifact/openartifact/internal/clientsetup"
	"github.com/openartifact/openartifact/internal/database/models"
	formathomebrew "github.com/openartifact/openartifact/internal/format/homebrew"
	"github.com/openartifact/openartifact/internal/format/lifecycle"
	"github.com/openartifact/openartifact/internal/format/plugin"
	"github.com/openartifact/openartifact/internal/format/storage"
	"github.com/openartifact/openartifact/internal/proxy"
)

// homebrewFormat is the registration of the homebrew format: hosted repositories
// of bottles, whose formulae live in a tap elsewhere, and proxy repositories of
// Homebrew's package index and bottles. There are no group repositories:
// Homebrew signs the index, so a merged one would be refused by brew.
func homebrewFormat() plugin.Format {
	return plugin.Definition{
		ID: "homebrew",
		NewHosted: func(d *plugin.Deps) (plugin.Hosted, error) {
			return formathomebrew.NewHTTPHandler(d.Log, d.DB, d.Served, d.BaseURL).WithMetrics(d.Metrics), nil
		},
		Supply:   plugin.NoAnalysis,
		Snippets: clientsetup.HomebrewBuilder,
		Mirror:   plugin.ProxyOf(proxy.HomebrewHooks),
		Merge:    plugin.NoGroup,
		Meta:     lifecycle.None,
		Store:    homebrewStorage(),
	}
}

// homebrewStorage describes how the generic engines treat homebrew rows: one row
// per bottle, shown by its file name. The bottles of a version are independent
// files, one per system.
func homebrewStorage() storage.Storage {
	return storage.Storage{
		Trash: storage.Trash{Kind: string(models.TrashKindHomebrew), NameExpr: "f.filename"},
		Detail: storage.Detail{
			Summary: fromV("description"), License: fromV("license"), Homepage: fromV("homepage"),
			Info: []storage.InfoField{entry("tag", fromK("arch"))},
		},
		Promotion: storage.Promotion{SharedVersion: true, Licenses: licenseList("sv.metadata->'license'")},
	}
}
