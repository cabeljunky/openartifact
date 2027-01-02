// SPDX-FileCopyrightText: The OpenArtifact Authors
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package homebrew

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/openartifact/openartifact/internal/lazyre"
)

// BottleDir is the directory of a hosted repository that holds its bottles: the
// root_url of a formula's bottle block is <repository>/bottles.
const BottleDir = "bottles"

// ErrBottle marks an archive that is not a bottle.
var ErrBottle = errors.New("invalid bottle")

var (
	bottleFileRE = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9@+._~-]*\.([a-z0-9_]+)\.bottle(?:\.[1-9][0-9]*)?\.tar\.gz$`)
	formulaRE    = lazyre.New(`(?m)^  (desc|homepage|license) "([^"\\\n]*)"[ \t]*$`)
)

// BottleFile is the file name of a hosted bottle.
type BottleFile struct {
	// Name is the file name brew downloads: "jq-1.7.1.arm64_tahoe.bottle.tar.gz".
	Name string
	// Tag is the system the bottle is for: "arm64_tahoe".
	Tag string
}

// Path is the file's path below the repository.
func (f BottleFile) Path() string { return BottleDir + "/" + f.Name }

// Holds reports whether the file name is that of a bottle of the formula at version.
func (f BottleFile) Holds(formula, version string) bool {
	return strings.HasPrefix(f.Name, formula+"-"+version+"."+f.Tag+".bottle.")
}

// ParseBottlePath parses the escaped path of a hosted bottle. `brew bottle`
// writes "<name>--<version>..." to disk and downloads "<name>-<version>...":
// both name the same file.
func ParseBottlePath(rel string) (BottleFile, bool) {
	rel, err := url.PathUnescape(strings.TrimPrefix(rel, "/"))
	if err != nil {
		return BottleFile{}, false
	}

	name, ok := strings.CutPrefix(rel, BottleDir+"/")
	if !ok {
		return BottleFile{}, false
	}

	name = strings.Replace(name, "--", "-", 1)

	m := bottleFileRE().FindStringSubmatch(name)
	if m == nil {
		return BottleFile{}, false
	}

	return BottleFile{Name: name, Tag: m[1]}, true
}

// BottleInfo is what a bottle says about itself.
type BottleInfo struct {
	Formula string
	// Version is the version with its revision: "3.24.52_1".
	Version string
	// Description, Homepage and License are those of the formula in the bottle,
	// "" when it has none or writes them as something else than one string.
	Description string
	Homepage    string
	License     string
}

// ReadBottle reads the formula and version of a bottle from the directory its
// files lie in, "<formula>/<version>/", and the description from the copy of the
// formula brew puts at the start of the archive.
func ReadBottle(r io.Reader) (BottleInfo, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return BottleInfo{}, fmt.Errorf("%w: %w", ErrBottle, err)
	}

	tr := tar.NewReader(io.LimitReader(gz, maxBottleHead))

	head, err := tr.Next()
	if err != nil {
		return BottleInfo{}, fmt.Errorf("%w: %w", ErrBottle, err)
	}

	formula, version, ok := releaseOf(head.Name)
	if !ok {
		return BottleInfo{}, fmt.Errorf("%w: files are not below <formula>/<version>/", ErrBottle)
	}

	info := BottleInfo{Formula: formula, Version: version}
	source := formula + "/" + version + "/.brew/" + formula + ".rb"

	// The description is optional: an archive without a formula near its start is
	// still a bottle.
	for ; err == nil; head, err = tr.Next() {
		if strings.TrimPrefix(head.Name, "./") != source {
			continue
		}

		if body, readErr := io.ReadAll(tr); readErr == nil {
			info.describe(string(body))
		}

		break
	}

	return info, nil
}

// describe takes the description from the source of the formula.
func (i *BottleInfo) describe(source string) {
	for _, m := range formulaRE().FindAllStringSubmatch(source, -1) {
		switch {
		case m[1] == "desc" && i.Description == "":
			i.Description = m[2]
		case m[1] == "homepage" && i.Homepage == "":
			i.Homepage = m[2]
		case m[1] == "license" && i.License == "":
			i.License = m[2]
		}
	}
}

// releaseOf reads "<formula>/<version>/..." from the name of an archive entry.
func releaseOf(entry string) (string, string, bool) {
	parts := strings.Split(strings.TrimPrefix(entry, "./"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" || parts[0] == ".." || parts[1] == ".." {
		return "", "", false
	}

	return parts[0], parts[1], true
}
