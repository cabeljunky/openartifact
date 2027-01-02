// SPDX-FileCopyrightText: The OpenArtifact Authors
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package homebrew

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/openartifact/openartifact/internal/database"
	"github.com/openartifact/openartifact/internal/database/models"
	"github.com/openartifact/openartifact/internal/format/formattest"
	"github.com/openartifact/openartifact/internal/webhook"
)

const helloPath = "bottles/hello-1.0.sonoma.bottle.tar.gz"

// bottleDB is an in-memory store of bottles.
type bottleDB struct {
	*formattest.DB

	bottles []*models.HomebrewBottle
	failAdd error

	limit int64 // 0 = unlimited
	used  int64
	count int
}

func (d *bottleDB) CreateHomebrewBottle(_ context.Context, b *models.HomebrewBottle) error {
	if d.failAdd != nil {
		return d.failAdd
	}

	b.ID = fmt.Sprintf("file-%d", len(d.bottles)+1)
	d.bottles = append(d.bottles, b)

	return nil
}

func (d *bottleDB) GetHomebrewBottle(_ context.Context, _, path string) (*models.HomebrewBottle, error) {
	for _, b := range d.bottles {
		if b.Path == path {
			return b, nil
		}
	}

	return nil, nil
}

func (d *bottleDB) DeleteHomebrewBottle(_ context.Context, _, id string) error {
	for i, b := range d.bottles {
		if b.ID == id {
			d.bottles = append(d.bottles[:i], d.bottles[i+1:]...)
			return nil
		}
	}

	return database.ErrTrashNotFound
}

func (d *bottleDB) ReserveStorageUsage(_ context.Context, _ string, size int64, count int) (bool, error) {
	if d.limit > 0 && d.used+size > d.limit {
		return false, nil
	}

	d.used += size
	d.count += count

	return true, nil
}

func (d *bottleDB) DecrementStorageUsage(_ context.Context, _ string, size int64, count int) error {
	d.used -= size
	d.count -= count

	return nil
}

func (d *bottleDB) GetOrCreateStorageQuota(context.Context, string) (*models.StorageQuota, error) {
	return &models.StorageQuota{MaxSizeBytes: d.limit}, nil
}

type fixture struct {
	h   *HTTPHandler
	db  *bottleDB
	bs  *formattest.BlobStore
	pub *formattest.Publisher
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	f := &fixture{db: &bottleDB{DB: formattest.NewDB("homebrew")}, bs: formattest.NewBlobStore(), pub: &formattest.Publisher{}}
	f.h = NewHTTPHandler(formattest.NewLogger(t), f.db, f.bs, "http://localhost")
	f.h.SetPublisher(f.pub)

	return f
}

func (f *fixture) do(method, path string, body []byte) *httptest.ResponseRecorder {
	return formattest.Do(f.h.RegisterRepoRoutes, formattest.Request(method, "/repos/myrepo/"+path, bytes.NewReader(body)))
}

func bottle(t *testing.T, formula, version string) []byte {
	t.Helper()

	var buf bytes.Buffer

	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	source := "class X < Formula\n  desc \"Says hello\"\n  license \"MIT\"\nend\n"

	if err := tw.WriteHeader(&tar.Header{
		Name: formula + "/" + version + "/.brew/" + formula + ".rb", Mode: 0o644, Size: int64(len(source)), Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := tw.Write([]byte(source)); err != nil {
		t.Fatal(err)
	}

	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

func TestUploadAndDownload(t *testing.T) {
	check := formattest.IsolatedTemp(t)
	f := newFixture(t)
	body := bottle(t, "gtk+3", "3.24_1")

	// The name `brew bottle` writes is stored under the name brew downloads.
	if w := f.do(http.MethodPut, "bottles/gtk+3--3.24_1.sonoma.bottle.tar.gz", body); w.Code != http.StatusCreated {
		t.Fatalf("PUT = %d: %s", w.Code, w.Body)
	}

	check()

	b := f.db.bottles[0]
	if b.Formula != "gtk+3" || b.Version != "3.24_1" || b.Tag != "sonoma" || b.Path != "bottles/gtk+3-3.24_1.sonoma.bottle.tar.gz" ||
		b.Description != "Says hello" || b.License != "MIT" {
		t.Errorf("bottle = %+v", b)
	}

	if f.db.used != int64(len(body)) || f.db.count != 1 {
		t.Errorf("quota used=%d count=%d, want %d/1", f.db.used, f.db.count, len(body))
	}

	evs := f.pub.Events()
	if len(evs) != 1 || evs[0].Type != webhook.EventArtifactUploaded || evs[0].Artifact()["name"] != "gtk+3" {
		t.Errorf("events = %+v", evs)
	}

	w := f.do(http.MethodGet, "bottles/gtk%2B3-3.24_1.sonoma.bottle.tar.gz", nil)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), body) || w.Header().Get("ETag") != `"`+b.Digest+`"` {
		t.Errorf("GET = %d, %d bytes, ETag %q", w.Code, w.Body.Len(), w.Header().Get("ETag"))
	}

	w = f.do(http.MethodHead, b.Path, nil)
	if w.Code != http.StatusOK || w.Body.Len() != 0 || w.Header().Get("Content-Length") != strconv.Itoa(len(body)) {
		t.Errorf("HEAD = %d, %d bytes, length %q", w.Code, w.Body.Len(), w.Header().Get("Content-Length"))
	}
}

func TestUploadRefuses(t *testing.T) {
	good := bottle(t, "hello", "1.0")

	tests := []struct {
		name, path string
		body       []byte
		prepare    func(*bottleDB)
		want       int
	}{
		{"other version", "bottles/hello-2.0.sonoma.bottle.tar.gz", good, nil, http.StatusBadRequest},
		{"other formula", "bottles/hullo-1.0.sonoma.bottle.tar.gz", good, nil, http.StatusBadRequest},
		{"no archive", helloPath, []byte("x"), nil, http.StatusBadRequest},
		{"no bottle name", "bottles/hello.tar.gz", good, nil, http.StatusNotFound},
		{"over quota", helloPath, good, func(d *bottleDB) { d.limit = 1 }, http.StatusInsufficientStorage},
		{"written meanwhile", helloPath, good, func(d *bottleDB) { d.failAdd = database.ErrDuplicate }, http.StatusConflict},
		{"database error", helloPath, good, func(d *bottleDB) { d.failAdd = errors.New("boom") }, http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			if tt.prepare != nil {
				tt.prepare(f.db)
			}

			if w := f.do(http.MethodPut, tt.path, tt.body); w.Code != tt.want {
				t.Errorf("PUT = %d (%s), want %d", w.Code, w.Body, tt.want)
			}

			if len(f.bs.Blobs) != 0 || f.db.used != 0 || len(f.pub.Events()) != 0 {
				t.Errorf("left behind: %d blobs, %d bytes reserved, %d events", len(f.bs.Blobs), f.db.used, len(f.pub.Events()))
			}
		})
	}
}

func TestBottlesAreImmutableAndDeletable(t *testing.T) {
	f := newFixture(t)
	body := bottle(t, "hello", "1.0")

	for i, want := range []int{http.StatusCreated, http.StatusConflict} {
		if w := f.do(http.MethodPut, helloPath, body); w.Code != want {
			t.Fatalf("PUT %d = %d, want %d", i+1, w.Code, want)
		}
	}

	if w := f.do(http.MethodPost, helloPath, body); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") == "" {
		t.Errorf("POST = %d, Allow %q", w.Code, w.Header().Get("Allow"))
	}

	if w := f.do(http.MethodDelete, helloPath, nil); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d: %s", w.Code, w.Body)
	}

	if f.db.used != 0 || len(f.bs.Blobs) != 0 {
		t.Errorf("after DELETE: %d bytes used, %d blobs", f.db.used, len(f.bs.Blobs))
	}

	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		if w := f.do(method, helloPath, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s after DELETE = %d, want 404", method, w.Code)
		}
	}
}

func TestQuarantinedBottleIsRefused(t *testing.T) {
	f := newFixture(t)
	other := "bottles/hello-1.0.arm64_tahoe.bottle.tar.gz"

	for _, p := range []string{helloPath, other} {
		if w := f.do(http.MethodPut, p, bottle(t, "hello", "1.0")); w.Code != http.StatusCreated {
			t.Fatalf("PUT %s = %d", p, w.Code)
		}
	}

	get := func(path string) int { return f.do(http.MethodGet, path, nil).Code }
	formattest.AssertQuarantinedByID(t, &f.db.Quarantine, f.db.bottles[0].ID, get, helloPath, other)
}

// TestGuard claims the bottle paths of homebrew repositories only.
func TestGuard(t *testing.T) {
	f := newFixture(t)
	f.do(http.MethodPut, helloPath, bottle(t, "hello", "1.0"))

	guarded := func(r chi.Router) {
		r.Use(f.h.Guard)
		r.Get("/*", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	}
	status := formattest.StatusOf(guarded)

	if got := status("/repos/myrepo/" + helloPath); got != http.StatusOK {
		t.Errorf("bottle = %d, want 200", got)
	}

	if got := status("/repos/myrepo/bottles/1.0.0"); got != http.StatusTeapot {
		t.Errorf("other path = %d, want it passed on", got)
	}

	f.db.Repo.Format = "npm"

	if got := status("/repos/myrepo/" + helloPath); got != http.StatusTeapot {
		t.Errorf("repository of another format = %d, want it passed on", got)
	}
}
