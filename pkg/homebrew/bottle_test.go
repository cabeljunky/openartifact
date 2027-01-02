// SPDX-FileCopyrightText: The OpenArtifact Authors
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package homebrew

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"strings"
	"testing"
)

func TestParseBottlePath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, rel string
		want      BottleFile
		ok        bool
	}{
		{"bottle", "/bottles/jq-1.7.1.arm64_tahoe.bottle.tar.gz", BottleFile{"jq-1.7.1.arm64_tahoe.bottle.tar.gz", "arm64_tahoe"}, true},
		{"rebuild", "bottles/jq-1.7.1.all.bottle.2.tar.gz", BottleFile{"jq-1.7.1.all.bottle.2.tar.gz", "all"}, true},
		{
			"name brew bottle writes", "bottles/openssl@3--3.5.1_1.x86_64_linux.bottle.tar.gz",
			BottleFile{"openssl@3-3.5.1_1.x86_64_linux.bottle.tar.gz", "x86_64_linux"}, true,
		},
		{
			"name as brew escapes it", "bottles/gtk%2B3-3.24.52_1.sonoma.bottle.tar.gz",
			BottleFile{"gtk+3-3.24.52_1.sonoma.bottle.tar.gz", "sonoma"}, true,
		},
		{"no tag", "bottles/jq.bottle.tar.gz", BottleFile{}, false},
		{"rebuild zero", "bottles/jq-1.sonoma.bottle.0.tar.gz", BottleFile{}, false},
		{"other file", "bottles/jq-1.7.1.sonoma.bottle.json", BottleFile{}, false},
		{"other directory", "files/jq-1.7.1.sonoma.bottle.tar.gz", BottleFile{}, false},
		{"escaped separator", "bottles/..%2Fjq-1.sonoma.bottle.tar.gz", BottleFile{}, false},
		{"bad escape", "bottles/jq%zz-1.sonoma.bottle.tar.gz", BottleFile{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got, ok := ParseBottlePath(tt.rel); got != tt.want || ok != tt.ok {
				t.Errorf("ParseBottlePath(%q) = %+v, %v, want %+v, %v", tt.rel, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestBottleFileHolds(t *testing.T) {
	t.Parallel()

	f := BottleFile{Name: "foo-bar-1.2.sonoma.bottle.1.tar.gz", Tag: "sonoma"}

	for _, tt := range []struct {
		formula, version string
		want             bool
	}{{"foo-bar", "1.2", true}, {"foo", "bar-1.2", true}, {"foo-bar", "1", false}, {"foo-bar", "1.2.3", false}, {"bar", "1.2", false}} {
		if got := f.Holds(tt.formula, tt.version); got != tt.want {
			t.Errorf("Holds(%q, %q) = %v, want %v", tt.formula, tt.version, got, tt.want)
		}
	}
}

func TestReadBottle(t *testing.T) {
	t.Parallel()

	const formula = `class Hello < Formula
  desc "Says hello"
  homepage "https://example.com/"
  license "MIT"

  resource "x" do
    homepage "https://other.example.com/"
  end

  bin.install "hello"
end
`

	described := BottleInfo{
		Formula: "hello", Version: "1.0_1", Description: "Says hello", Homepage: "https://example.com/", License: "MIT",
	}

	tests := []struct {
		name  string
		files [][2]string
		want  BottleInfo
		ok    bool
	}{
		{"with its formula", [][2]string{{"hello/1.0_1/.brew/hello.rb", formula}, {"hello/1.0_1/bin/hello", "x"}}, described, true},
		{"with a leading dot", [][2]string{{"./hello/1.0_1/.brew/hello.rb", formula}}, described, true},
		{"no formula", [][2]string{{"hello/1.0/bin/hello", "x"}}, BottleInfo{Formula: "hello", Version: "1.0"}, true},
		{
			"license that is an expression",
			[][2]string{{"hello/1.0/.brew/hello.rb", "  desc \"Hi\"\n  license any_of: [\"MIT\", \"0BSD\"]\n"}},
			BottleInfo{Formula: "hello", Version: "1.0", Description: "Hi"}, true,
		},
		{"another archive", [][2]string{{"README", "x"}}, BottleInfo{}, false},
		{"parent directory", [][2]string{{"hello/../x", "x"}}, BottleInfo{}, false},
		{"empty", nil, BottleInfo{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := ReadBottle(bytes.NewReader(bottleWith(t, tt.files)))
			if got != tt.want || (err == nil) != tt.ok || (err != nil && !errors.Is(err, ErrBottle)) {
				t.Errorf("ReadBottle = %+v, %v, want %+v, ok %v", got, err, tt.want, tt.ok)
			}
		})
	}

	if _, err := ReadBottle(strings.NewReader("no gzip")); !errors.Is(err, ErrBottle) {
		t.Errorf("ReadBottle(no gzip) = %v, want ErrBottle", err)
	}
}

func bottleWith(t *testing.T, files [][2]string) []byte {
	t.Helper()

	var buf bytes.Buffer

	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f[0], Mode: 0o644, Size: int64(len(f[1])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}

		if _, err := tw.Write([]byte(f[1])); err != nil {
			t.Fatal(err)
		}
	}

	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}
