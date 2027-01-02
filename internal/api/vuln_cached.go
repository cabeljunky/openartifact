// SPDX-FileCopyrightText: The OpenArtifact Authors
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	pkgdeb "github.com/M0Rf30/pkgformat/deb"
	pkgrpm "github.com/M0Rf30/pkgformat/rpm"

	"github.com/openartifact/openartifact/internal/database/models"
	"github.com/openartifact/openartifact/internal/format/base"
	"github.com/openartifact/openartifact/internal/proxy"
	"github.com/openartifact/openartifact/internal/repotype"
	"github.com/openartifact/openartifact/internal/vuln"
)

// maxCachedPackageRead bounds the cached package file a scan request reads.
const maxCachedPackageRead = 2 << 30

// maxConcurrentCachedReads bounds the cached packages scan requests read at
// once: a deb is copied to a temporary file first.
const maxConcurrentCachedReads = 2

var (
	// errScanPackageRequired refuses a scan that names no package version and
	// whose artifact is no cached file of a proxy repository.
	errScanPackageRequired = errors.New("artifact_id, package_name, package_version, and ecosystem are required")
	// errNotCachedPackage refuses the scan of a cached file that is no package.
	errNotCachedPackage = errors.New("the cached file is not a package of this ecosystem, or its name has no version")
	// errCachedPackageUnreadable refuses the scan of a damaged cached package.
	errCachedPackageUnreadable = errors.New("the cached package file cannot be read")
	// errCachedReadCanceled ends a request that was canceled while it waited to
	// read its cached package.
	errCachedReadCanceled = errors.New("request canceled")
)

// cachedPackageReaders read the package of a cached file from the file itself,
// for the formats whose file name does not say all a scan needs: a deb's leaves
// out the epoch and the source package, an rpm's the epoch.
var cachedPackageReaders = map[string]func(io.Reader) (vuln.Package, error){ //nolint:gochecknoglobals // constant lookup table
	"deb": readCachedDeb,
	"rpm": readCachedRPM,
}

// WithBlobs lets a scan read the package name and version of a file a proxy
// repository has cached.
func (h *VulnHandler) WithBlobs(blobs vuln.BlobReader) *VulnHandler {
	h.blobs = blobs
	return h
}

// scanPackage returns the package a request scans. A proxy repository lists a
// cached file by its path and without a version, so a request may leave the
// version out for one: the package is then the one the file holds.
func (h *VulnHandler) scanPackage(
	ctx context.Context, repo *models.Repository, artifactID string, asked vuln.Package,
) (vuln.Package, error) {
	if asked.Ecosystem == "" {
		return asked, errScanPackageRequired
	}

	if asked.Version != "" {
		if asked.Name == "" {
			return asked, errScanPackageRequired
		}

		return asked, nil
	}

	// withChart knows the release a cached chart was fetched for; its file name may not say it.
	if vuln.ConfigScanned(asked.Ecosystem) && asked.Name != "" {
		return asked, nil
	}

	if repo.RepoType != repotype.Proxy || !isUUIDString(artifactID) {
		return asked, errScanPackageRequired
	}

	if !strings.EqualFold(asked.Ecosystem, repo.Format) {
		return asked, errNotCachedPackage
	}

	blob, err := h.db.GetRepoComponentBlob(ctx, repo.ID, artifactID)
	if err != nil {
		return asked, fmt.Errorf("look up cached file: %w", err)
	}

	if blob == nil || blob.SHA256 == "" {
		return asked, errScanPackageRequired
	}

	if vuln.ConfigScanned(asked.Ecosystem) {
		asked.Name = blob.Name

		return asked, nil
	}

	pkg, err := h.cachedPackage(ctx, repo.Format, blob)
	if err != nil {
		return asked, err
	}

	pkg.Ecosystem = asked.Ecosystem

	return pkg, nil
}

// cachedPackage returns the package of a cached file: from the file itself when
// its format has a reader, whatever the file is called, else from its path.
func (h *VulnHandler) cachedPackage(ctx context.Context, format string, blob *models.ComponentBlob) (vuln.Package, error) {
	if read, found := cachedPackageReaders[format]; found && h.blobs != nil {
		if !proxy.IsPackageFile(format, blob.Filename) {
			return vuln.Package{}, errNotCachedPackage
		}

		return h.readCached(ctx, blob.SHA256, read)
	}

	name, version, ok := proxy.FileCoordinates(format, blob.Filename)
	if !ok {
		return vuln.Package{}, errNotCachedPackage
	}

	return vuln.Package{Name: name, Version: version}, nil
}

// readCached reads a package from its cached file. The gate also holds for a
// handler that forwards its scans, which has no scan slots.
func (h *VulnHandler) readCached(
	ctx context.Context, sha256 string, read func(io.Reader) (vuln.Package, error),
) (vuln.Package, error) {
	if err := h.cachedReadGate.Acquire(ctx); err != nil {
		return vuln.Package{}, fmt.Errorf("%w: %w", errCachedReadCanceled, err)
	}

	defer h.cachedReadGate.Release()

	rc, err := h.blobs.Get(ctx, sha256)
	if err != nil {
		return vuln.Package{}, fmt.Errorf("open cached file: %w", err)
	}

	defer func() { _ = rc.Close() }()

	pkg, err := read(rc)
	if err != nil {
		return vuln.Package{}, fmt.Errorf("%w: %w", errCachedPackageUnreadable, err)
	}

	if pkg.Name == "" || pkg.Version == "" {
		return vuln.Package{}, errCachedPackageUnreadable
	}

	return pkg, nil
}

func readCachedDeb(r io.Reader) (vuln.Package, error) {
	spool, err := base.SpoolLimited(r, maxCachedPackageRead)
	if err != nil {
		return vuln.Package{}, fmt.Errorf("read deb: %w", err)
	}

	defer spool.Close()

	deb, err := pkgdeb.ParseDebFile(spool, spool.Size(), pkgdeb.ParseOptions{MaxFileSize: maxCachedPackageRead})
	if err != nil {
		return vuln.Package{}, fmt.Errorf("parse deb: %w", err)
	}

	fields := deb.ControlFile.Fields
	pkg := vuln.Package{Name: fields["Package"], Version: fields["Version"]}

	if source := fields["Source"]; source != "" {
		pkg = pkg.WithDebSource(source)
	}

	return pkg, nil
}

func readCachedRPM(r io.Reader) (vuln.Package, error) {
	p, err := pkgrpm.ReadPackage(r)
	if err != nil {
		return vuln.Package{}, fmt.Errorf("parse rpm: %w", err)
	}

	return cachedRPMPackage(p), nil
}

// cachedRPMPackage returns p with the whole "[epoch:]version-release" as its
// version, which osv and the stored scan take as it is. Grype and trivy split
// it again (rpmEVR of internal/vuln).
func cachedRPMPackage(p *pkgrpm.Package) vuln.Package {
	version := p.Version
	if version != "" && p.Release != "" {
		version += "-" + p.Release
	}

	if version != "" && p.Epoch > 0 {
		version = strconv.FormatUint(uint64(p.Epoch), 10) + ":" + version
	}

	return vuln.Package{Name: p.Name, Version: version, Release: p.Release, Epoch: int(p.Epoch)}
}

// writeScanPackageError answers a request whose package scanPackage could not tell.
func (h *VulnHandler) writeScanPackageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errScanPackageRequired), errors.Is(err, errNotCachedPackage):
		writeError(w, http.StatusBadRequest, "validation_failed", err.Error())
	case errors.Is(err, errCachedReadCanceled):
		writeError(w, http.StatusServiceUnavailable, "unavailable", errCachedReadCanceled.Error())
	case errors.Is(err, errCachedPackageUnreadable):
		h.log.Warnw("scan vuln: cached package unreadable", "error", err)
		writeError(w, http.StatusUnprocessableEntity, "unreadable_artifact", errCachedPackageUnreadable.Error())
	default:
		h.dbError(w, "scan vuln: reading the cached package", err)
	}
}
